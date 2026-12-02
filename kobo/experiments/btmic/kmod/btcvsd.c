// SPDX-License-Identifier: GPL-2.0
//
// btcvsd — Bluetooth SCO receive tap for the MediaTek BT CVSD/mSBC shared
// memory interface, as a misc character device (/dev/btcvsd).
//
// Derived from sound/soc/mediatek/common/mtk-btcvsd.c
// ("Mediatek ALSA BT SCO CVSD/MSBC Driver"),
//   Copyright (c) 2019 MediaTek Inc.
//   Author: KaiChieh Chuang <kaichieh.chuang@mediatek.com>
// as shipped in Kobo's kernel source for the Libra Colour (mt8113t, 4.9.77).
//
// What is taken from that driver, unchanged in behaviour:
//   - the device-tree binding (compatible, the two reg regions, the IRQ,
//     "mediatek,infracfg" + "mediatek,offset"),
//   - the register meanings: PKV+offset[2] = connsys RX packet address,
//     PKV+offset[3] = TX packet address, PKV+offset[4] = packet control,
//     infracfg[offset[0]] bit offset[1] = the CVSD interrupt enable,
//   - the interrupt protocol: read control, packet type = bits 20:18, bit 31
//     must be set, copy packet_length * packet_num bytes from SRAM bank 2 at
//     (rx address & 0xffff) using the same 16/32-bit access pattern (30/90/10
//     byte blocks have a 2-byte gap after each block), split into 30-byte
//     packets each tagged with a 2-byte valid flag taken from the control
//     word, then acknowledge by clearing BT_CVSD_CLEAR in the control word,
//   - the enable/disable order (enable_irq, then infracfg mask set; disable
//     irq, then infracfg mask clear),
//   - the packet tables and the encoded-silence patterns (for the optional
//     tx_silence mode, which mirrors the original's "Tx Mute" path).
// What is new: no ASoC/ALSA (this kernel has no ASoC), a kfifo + misc device
// with blocking read()/poll(), sysfs counters, the IRQ is left disabled until
// the device is opened, bounds checks on the SRAM window, and an interrupt
// storm guard. The transmit (playback) path is not implemented.
//
// Output format of read(): a stream of 32-byte records, exactly the layout
// the original driver handed to its ALSA capture buffer:
//   bytes 0..29  payload, 30 bytes of the 64 kbit/s SCO air stream
//   bytes 30..31 little-endian u16: 1 = packet valid, 0 = not
// See experiments/btmic/README.md for what the payload is (CVSD bitstream
// for narrowband, mSBC frames with H2 headers for wideband).

#include <linux/module.h>
#include <linux/platform_device.h>
#include <linux/of.h>
#include <linux/of_address.h>
#include <linux/of_irq.h>
#include <linux/interrupt.h>
#include <linux/irq.h>
#include <linux/io.h>
#include <linux/mfd/syscon.h>
#include <linux/regmap.h>
#include <linux/miscdevice.h>
#include <linux/kfifo.h>
#include <linux/fs.h>
#include <linux/poll.h>
#include <linux/wait.h>
#include <linux/sched.h>
#include <linux/jiffies.h>
#include <linux/mutex.h>
#include <linux/uaccess.h>

#define DRV_NAME "btcvsd"

/* from mtk-btcvsd.c */
#define BT_CVSD_TX_NREADY	BIT(21)
#define BT_CVSD_RX_READY	BIT(22)
#define BT_CVSD_TX_UNDERFLOW	BIT(23)
#define BT_CVSD_RX_OVERFLOW	BIT(24)
#define BT_CVSD_INTERRUPT	BIT(31)
#define BT_CVSD_CLEAR \
	(BT_CVSD_TX_NREADY | BT_CVSD_RX_READY | BT_CVSD_TX_UNDERFLOW |\
	 BT_CVSD_RX_OVERFLOW | BT_CVSD_INTERRUPT)

#define SCO_TX_ENCODE_SIZE (60)
#define SCO_RX_PLC_SIZE (30)
#define SCO_CVSD_PACKET_VALID_SIZE 2
#define SCO_PACKET_120 120
#define SCO_PACKET_180 180
#define BTCVSD_RX_PACKET_SIZE (SCO_RX_PLC_SIZE + SCO_CVSD_PACKET_VALID_SIZE)

#define BT_DEADFEED 0xdeadfeed

enum bt_sco_packet_len {
	BT_SCO_CVSD_30 = 0,
	BT_SCO_CVSD_60,
	BT_SCO_CVSD_90,
	BT_SCO_CVSD_120,
	BT_SCO_CVSD_10,
	BT_SCO_CVSD_20,
	BT_SCO_CVSD_MAX,
};

static const unsigned int btsco_packet_valid_mask[BT_SCO_CVSD_MAX][6] = {
	{0x1, 0x1 << 1, 0x1 << 2, 0x1 << 3, 0x1 << 4, 0x1 << 5},
	{0x1, 0x1, 0x2, 0x2, 0x4, 0x4},
	{0x1, 0x1, 0x1, 0x2, 0x2, 0x2},
	{0x1, 0x1, 0x1, 0x1, 0x0, 0x0},
	{0x7, 0x7 << 3, 0x7 << 6, 0x7 << 9, 0x7 << 12, 0x7 << 15},
	{0x3, 0x3 << 1, 0x3 << 3, 0x3 << 4, 0x3 << 6, 0x3 << 7},
};

/* {packet_length, packet_num, tx buf count, rx buf count} */
static const unsigned int btsco_packet_info[BT_SCO_CVSD_MAX][4] = {
	{30, 6, SCO_PACKET_180 / SCO_TX_ENCODE_SIZE,
	 SCO_PACKET_180 / SCO_RX_PLC_SIZE},
	{60, 3, SCO_PACKET_180 / SCO_TX_ENCODE_SIZE,
	 SCO_PACKET_180 / SCO_RX_PLC_SIZE},
	{90, 2, SCO_PACKET_180 / SCO_TX_ENCODE_SIZE,
	 SCO_PACKET_180 / SCO_RX_PLC_SIZE},
	{120, 1, SCO_PACKET_120 / SCO_TX_ENCODE_SIZE,
	 SCO_PACKET_120 / SCO_RX_PLC_SIZE},
	{10, 18, SCO_PACKET_180 / SCO_TX_ENCODE_SIZE,
	 SCO_PACKET_180 / SCO_RX_PLC_SIZE},
	{20, 9, SCO_PACKET_180 / SCO_TX_ENCODE_SIZE,
	 SCO_PACKET_180 / SCO_RX_PLC_SIZE},
};

static const u8 table_msbc_silence[SCO_PACKET_180] = {
	0x01, 0x38, 0xad, 0x00, 0x00, 0xc5, 0x00, 0x00, 0x00, 0x00,
	0x77, 0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6d,
	0xdd, 0xb6, 0xdb, 0x77, 0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7,
	0x76, 0xdb, 0x6d, 0xdd, 0xb6, 0xdb, 0x77, 0x6d, 0xb6, 0xdd,
	0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6d, 0xdd, 0xb6, 0xdb, 0x77,
	0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6c, 0x00,
	0x01, 0xc8, 0xad, 0x00, 0x00, 0xc5, 0x00, 0x00, 0x00, 0x00,
	0x77, 0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6d,
	0xdd, 0xb6, 0xdb, 0x77, 0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7,
	0x76, 0xdb, 0x6d, 0xdd, 0xb6, 0xdb, 0x77, 0x6d, 0xb6, 0xdd,
	0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6d, 0xdd, 0xb6, 0xdb, 0x77,
	0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6c, 0x00,
	0x01, 0xf8, 0xad, 0x00, 0x00, 0xc5, 0x00, 0x00, 0x00, 0x00,
	0x77, 0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6d,
	0xdd, 0xb6, 0xdb, 0x77, 0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7,
	0x76, 0xdb, 0x6d, 0xdd, 0xb6, 0xdb, 0x77, 0x6d, 0xb6, 0xdd,
	0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6d, 0xdd, 0xb6, 0xdb, 0x77,
	0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6c, 0x00
};

/* 0 = leave TX SRAM alone (default); 1 = write CVSD silence (0xAA) to the
 * TX packet on every interrupt; 2 = write mSBC silence. Mirrors the original
 * driver's "BTCVSD Tx Mute Switch" path (btcvsd_tx_clean_buffer). */
static int tx_silence;
module_param(tx_silence, int, 0644);
MODULE_PARM_DESC(tx_silence, "0=off, 1=CVSD silence, 2=mSBC silence to TX SRAM");

/* interrupts per second above which the IRQ is shut off (storm guard) */
static int storm_limit = 1000;
module_param(storm_limit, int, 0644);
MODULE_PARM_DESC(storm_limit, "IRQs/s before the IRQ is disabled as a storm");

/* A blocking read() waits at most this long for audio, then fails with
 * ETIMEDOUT, so a reader is never stuck when the voice link goes away
 * (no link = no interrupts = nothing would ever wake it). 0 = wait forever. */
static int read_timeout_ms = 1000;
module_param(read_timeout_ms, int, 0644);
MODULE_PARM_DESC(read_timeout_ms, "max wait of a blocking read for data (ms), 0 = forever");

#define FIFO_BYTES (64 * 1024) /* 2048 records, ~7.7 s of audio */

struct btcvsd_stats {
	u32 irqs;		/* handler entries */
	u32 irq_not_ready;	/* control bit 31 clear */
	u32 irq_bad_type;	/* packet type >= BT_SCO_CVSD_MAX */
	u32 irq_deadfeed;	/* rx address read as 0xdeadfeed (bt asleep) */
	u32 irq_out_of_range;	/* rx address outside the SRAM window */
	u32 packets;		/* 30-byte packets queued */
	u32 packets_invalid;	/* of which flagged not valid */
	u32 bytes;		/* record bytes queued (32 per packet) */
	u32 overruns;		/* interrupts dropped because the fifo was full */
	u32 storms;		/* times the storm guard fired */
	u32 tx_writes;		/* tx_silence writes */
	u32 last_control;
	u32 last_type;
	u32 last_rx_addr;
	u32 last_tx_addr;
};

struct btcvsd {
	struct device *dev;
	int irq;
	bool irq_enabled;
	bool stormed;

	struct regmap *infra;
	void __iomem *pkv;
	void __iomem *sram;
	resource_size_t pkv_size;
	resource_size_t sram_size;

	u32 infra_misc_offset;
	u32 conn_bt_cvsd_mask;
	u32 cvsd_mcu_read_offset;
	u32 cvsd_mcu_write_offset;
	u32 cvsd_packet_indicator;

	struct miscdevice misc;
	struct mutex lock;		/* open/close/read */
	unsigned long in_use;
	wait_queue_head_t wait;
	DECLARE_KFIFO_PTR(fifo, u8);

	unsigned long storm_window;
	u32 storm_count;

	u8 temp[SCO_PACKET_180];
	u8 rec[BTCVSD_RX_PACKET_SIZE * (SCO_PACKET_180 / SCO_RX_PLC_SIZE)];
	struct btcvsd_stats st;
};

static struct btcvsd *the_bt;

/* mtk_btcvsd_snd_data_transfer, BT2ARM direction, with io accessors */
static void sram_read(const void __iomem *src, u8 *dst,
		      unsigned int blk_size, unsigned int blk_num)
{
	unsigned int i, j;

	if (blk_size == 60 || blk_size == 120 || blk_size == 20) {
		u32 *d = (u32 *)dst;

		for (i = 0; i < (blk_size * blk_num / 4); i++)
			*d++ = __raw_readl(src + 4 * i);
	} else {
		u16 *d = (u16 *)dst;
		const void __iomem *s = src;

		for (j = 0; j < blk_num; j++) {
			for (i = 0; i < (blk_size / 2); i++) {
				*d++ = __raw_readw(s);
				s += 2;
			}
			s += 2;	/* skip the 2-byte gap after each block */
		}
	}
}

/* ARM2BT direction, used only by tx_silence */
static void sram_write(void __iomem *dst, const u8 *src,
		       unsigned int blk_size, unsigned int blk_num)
{
	unsigned int i, j;

	if (blk_size == 60 || blk_size == 120 || blk_size == 20) {
		const u32 *s = (const u32 *)src;

		for (i = 0; i < (blk_size * blk_num / 4); i++)
			__raw_writel(*s++, dst + 4 * i);
	} else {
		const u16 *s = (const u16 *)src;
		void __iomem *d = dst;

		for (j = 0; j < blk_num; j++) {
			for (i = 0; i < (blk_size / 2); i++) {
				__raw_writew(*s++, d);
				d += 2;
			}
			d += 2;
		}
	}
}

/* bytes of SRAM touched by one packet group, gaps included */
static unsigned int sram_span(unsigned int blk_size, unsigned int blk_num)
{
	if (blk_size == 60 || blk_size == 120 || blk_size == 20)
		return blk_size * blk_num;
	return (blk_size + 2) * blk_num;
}

static void ack(struct btcvsd *bt)
{
	void __iomem *ctl = bt->pkv + bt->cvsd_packet_indicator;

	writel(readl(ctl) & ~BT_CVSD_CLEAR, ctl);
}

static void rx_packets(struct btcvsd *bt, unsigned int type,
		       unsigned int control)
{
	unsigned int len = btsco_packet_info[type][0];
	unsigned int num = btsco_packet_info[type][1];
	unsigned int cnt = btsco_packet_info[type][3];
	u32 addr, off;
	unsigned int i;

	addr = readl(bt->pkv + bt->cvsd_mcu_read_offset);
	bt->st.last_rx_addr = addr;
	if (addr == BT_DEADFEED) {
		bt->st.irq_deadfeed++;
		return;
	}
	off = addr & 0xFFFF;
	if (off + sram_span(len, num) > bt->sram_size) {
		bt->st.irq_out_of_range++;
		return;
	}
	if (kfifo_avail(&bt->fifo) < cnt * BTCVSD_RX_PACKET_SIZE) {
		bt->st.overruns++;
		return;
	}

	sram_read(bt->sram + off, bt->temp, len, num);

	for (i = 0; i < cnt; i++) {
		u8 *r = bt->rec + i * BTCVSD_RX_PACKET_SIZE;
		unsigned int m = btsco_packet_valid_mask[type][i];
		u16 pv = (control & m) == m ? 1 : 0;

		memcpy(r, bt->temp + SCO_RX_PLC_SIZE * i, SCO_RX_PLC_SIZE);
		r[SCO_RX_PLC_SIZE] = pv & 0xff;
		r[SCO_RX_PLC_SIZE + 1] = pv >> 8;
		if (!pv)
			bt->st.packets_invalid++;
	}
	kfifo_in(&bt->fifo, bt->rec, cnt * BTCVSD_RX_PACKET_SIZE);
	bt->st.packets += cnt;
	bt->st.bytes += cnt * BTCVSD_RX_PACKET_SIZE;
}

static void tx_fill_silence(struct btcvsd *bt, unsigned int type)
{
	unsigned int len = btsco_packet_info[type][0];
	unsigned int num = btsco_packet_info[type][1];
	u32 addr, off;

	addr = readl(bt->pkv + bt->cvsd_mcu_write_offset);
	bt->st.last_tx_addr = addr;
	if (addr == BT_DEADFEED)
		return;
	off = addr & 0xFFFF;
	if (off + sram_span(len, num) > bt->sram_size)
		return;
	if (tx_silence == 1)
		memset(bt->temp, 170, SCO_PACKET_180);
	else
		memcpy(bt->temp, table_msbc_silence, SCO_PACKET_180);
	sram_write(bt->sram + off, bt->temp, len, num);
	bt->st.tx_writes++;
}

static irqreturn_t btcvsd_irq(int irq, void *data)
{
	struct btcvsd *bt = data;
	unsigned int control, type;

	bt->st.irqs++;

	/* storm guard: a level-low line nobody acknowledges would wedge us */
	if (time_after(jiffies, bt->storm_window + HZ)) {
		bt->storm_window = jiffies;
		bt->storm_count = 0;
	}
	if (++bt->storm_count > storm_limit) {
		bt->st.storms++;
		bt->stormed = true;
		disable_irq_nosync(irq);
		ack(bt);
		return IRQ_HANDLED;
	}

	control = readl(bt->pkv + bt->cvsd_packet_indicator);
	bt->st.last_control = control;
	type = (control >> 18) & 0x7;
	bt->st.last_type = type;

	if (((control >> 31) & 1) == 0) {
		bt->st.irq_not_ready++;
		goto out;
	}
	if (type >= BT_SCO_CVSD_MAX) {
		bt->st.irq_bad_type++;
		goto out;
	}

	rx_packets(bt, type, control);
	if (tx_silence == 1 || tx_silence == 2)
		tx_fill_silence(bt, type);

out:
	ack(bt);
	wake_up_interruptible(&bt->wait);
	return IRQ_HANDLED;
}

/* ---- char device ---- */

static int btcvsd_open(struct inode *inode, struct file *f)
{
	struct btcvsd *bt = the_bt;

	if (test_and_set_bit(0, &bt->in_use))
		return -EBUSY;
	f->private_data = bt;

	mutex_lock(&bt->lock);
	kfifo_reset(&bt->fifo);
	bt->stormed = false;
	bt->storm_window = jiffies;
	bt->storm_count = 0;
	/* same order as mtk_btcvsd_snd_set_state() leaving idle */
	enable_irq(bt->irq);
	bt->irq_enabled = true;
	regmap_update_bits(bt->infra, bt->infra_misc_offset,
			   bt->conn_bt_cvsd_mask, bt->conn_bt_cvsd_mask);
	mutex_unlock(&bt->lock);
	dev_info(bt->dev, "opened: cvsd irq enabled\n");
	return 0;
}

static int btcvsd_release(struct inode *inode, struct file *f)
{
	struct btcvsd *bt = f->private_data;

	mutex_lock(&bt->lock);
	/* same order as mtk_btcvsd_snd_set_state() entering idle */
	if (bt->irq_enabled) {
		if (bt->stormed)
			synchronize_irq(bt->irq); /* already disabled */
		else
			disable_irq(bt->irq);
		bt->irq_enabled = false;
	}
	regmap_update_bits(bt->infra, bt->infra_misc_offset,
			   bt->conn_bt_cvsd_mask, 0);
	mutex_unlock(&bt->lock);
	clear_bit(0, &bt->in_use);
	dev_info(bt->dev, "closed: cvsd irq disabled\n");
	return 0;
}

static ssize_t btcvsd_read(struct file *f, char __user *buf, size_t count,
			   loff_t *ppos)
{
	struct btcvsd *bt = f->private_data;
	unsigned int copied = 0;
	int ret;

	count -= count % BTCVSD_RX_PACKET_SIZE;
	if (!count)
		return -EINVAL;

	if (kfifo_is_empty(&bt->fifo)) {
		if (f->f_flags & O_NONBLOCK)
			return -EAGAIN;
		if (read_timeout_ms > 0) {
			long t = wait_event_interruptible_timeout(bt->wait,
						!kfifo_is_empty(&bt->fifo) || bt->stormed,
						msecs_to_jiffies(read_timeout_ms));
			if (t < 0)
				return t;
			if (t == 0 && kfifo_is_empty(&bt->fifo))
				return -ETIMEDOUT; /* no voice link (or it stalled) */
		} else {
			ret = wait_event_interruptible(bt->wait,
						       !kfifo_is_empty(&bt->fifo) ||
						       bt->stormed);
			if (ret)
				return ret;
		}
		if (kfifo_is_empty(&bt->fifo))
			return -EIO; /* storm guard tripped */
	}

	mutex_lock(&bt->lock);
	count = min_t(size_t, count,
		      kfifo_len(&bt->fifo) -
		      kfifo_len(&bt->fifo) % BTCVSD_RX_PACKET_SIZE);
	ret = kfifo_to_user(&bt->fifo, buf, count, &copied);
	mutex_unlock(&bt->lock);
	return ret ? ret : copied;
}

static unsigned int btcvsd_poll(struct file *f, poll_table *wait)
{
	struct btcvsd *bt = f->private_data;

	poll_wait(f, &bt->wait, wait);
	if (kfifo_len(&bt->fifo) >= BTCVSD_RX_PACKET_SIZE)
		return POLLIN | POLLRDNORM;
	if (bt->stormed)
		return POLLERR;
	return 0;
}

static const struct file_operations btcvsd_fops = {
	.owner = THIS_MODULE,
	.open = btcvsd_open,
	.release = btcvsd_release,
	.read = btcvsd_read,
	.poll = btcvsd_poll,
	.llseek = no_llseek,
};

/* ---- sysfs: /sys/class/misc/btcvsd/{stats,regs} ---- */

static ssize_t stats_show(struct device *d, struct device_attribute *a,
			  char *buf)
{
	struct btcvsd *bt = the_bt;
	struct btcvsd_stats s = bt->st;

	return scnprintf(buf, PAGE_SIZE,
		"open %d\nirq %d\nirq_enabled %d\nstormed %d\n"
		"irqs %u\nirq_not_ready %u\nirq_bad_type %u\nirq_deadfeed %u\n"
		"irq_out_of_range %u\npackets %u\npackets_invalid %u\n"
		"bytes %u\noverruns %u\nstorms %u\ntx_writes %u\n"
		"fifo_bytes %u\nlast_control 0x%08x\nlast_type %u\n"
		"last_rx_addr 0x%08x\nlast_tx_addr 0x%08x\n",
		test_bit(0, &bt->in_use) ? 1 : 0, bt->irq, bt->irq_enabled,
		bt->stormed, s.irqs, s.irq_not_ready, s.irq_bad_type,
		s.irq_deadfeed, s.irq_out_of_range, s.packets,
		s.packets_invalid, s.bytes, s.overruns, s.storms, s.tx_writes,
		kfifo_len(&bt->fifo), s.last_control, s.last_type,
		s.last_rx_addr, s.last_tx_addr);
}
static DEVICE_ATTR_RO(stats);

/* Reads the three PKV registers and the infracfg word. Connsys must be
 * powered (Wi-Fi or BT on) — this is the only place MMIO is touched outside
 * an open device, and only when this file is read. */
static ssize_t regs_show(struct device *d, struct device_attribute *a,
			 char *buf)
{
	struct btcvsd *bt = the_bt;
	unsigned int infra = 0;
	int iret;

	iret = regmap_read(bt->infra, bt->infra_misc_offset, &infra);
	return scnprintf(buf, PAGE_SIZE,
		"pkt_r(0x%03x) 0x%08x\npkt_w(0x%03x) 0x%08x\n"
		"control(0x%03x) 0x%08x\ninfra(0x%03x) 0x%08x%s mask 0x%x\n",
		bt->cvsd_mcu_read_offset,
		readl(bt->pkv + bt->cvsd_mcu_read_offset),
		bt->cvsd_mcu_write_offset,
		readl(bt->pkv + bt->cvsd_mcu_write_offset),
		bt->cvsd_packet_indicator,
		readl(bt->pkv + bt->cvsd_packet_indicator),
		bt->infra_misc_offset, infra, iret ? " (read failed)" : "",
		bt->conn_bt_cvsd_mask);
}
static DEVICE_ATTR_RO(regs);

static struct attribute *btcvsd_attrs[] = {
	&dev_attr_stats.attr,
	&dev_attr_regs.attr,
	NULL,
};
ATTRIBUTE_GROUPS(btcvsd);

/* ---- platform driver ---- */

static int btcvsd_probe(struct platform_device *pdev)
{
	struct device *dev = &pdev->dev;
	struct btcvsd *bt;
	struct resource res, res_pkv;
	u32 offset[5] = {0, 0, 0, 0, 0};
	int ret;

	if (the_bt)
		return -EBUSY;

	bt = devm_kzalloc(dev, sizeof(*bt), GFP_KERNEL);
	if (!bt)
		return -ENOMEM;
	bt->dev = dev;
	mutex_init(&bt->lock);
	init_waitqueue_head(&bt->wait);
	platform_set_drvdata(pdev, bt);

	ret = of_property_read_u32_array(dev->of_node, "mediatek,offset",
					 offset, ARRAY_SIZE(offset));
	if (ret) {
		dev_err(dev, "mediatek,offset missing: %d\n", ret);
		return ret;
	}
	bt->infra_misc_offset = offset[0];
	bt->conn_bt_cvsd_mask = offset[1];
	bt->cvsd_mcu_read_offset = offset[2];
	bt->cvsd_mcu_write_offset = offset[3];
	bt->cvsd_packet_indicator = offset[4];

	if (of_address_to_resource(dev->of_node, 0, &res_pkv))
		return -EINVAL;
	bt->pkv_size = resource_size(&res_pkv);
	if (of_address_to_resource(dev->of_node, 1, &res))
		return -EINVAL;
	bt->sram_size = resource_size(&res);
	if (bt->cvsd_mcu_read_offset + 4 > bt->pkv_size ||
	    bt->cvsd_mcu_write_offset + 4 > bt->pkv_size ||
	    bt->cvsd_packet_indicator + 4 > bt->pkv_size) {
		dev_err(dev, "register offsets outside PKV window\n");
		return -EINVAL;
	}

	bt->infra = syscon_regmap_lookup_by_phandle(dev->of_node,
						    "mediatek,infracfg");
	if (IS_ERR(bt->infra)) {
		dev_err(dev, "no infracfg syscon: %ld\n", PTR_ERR(bt->infra));
		return PTR_ERR(bt->infra);
	}

	ret = kfifo_alloc(&bt->fifo, FIFO_BYTES, GFP_KERNEL);
	if (ret)
		return ret;

	bt->pkv = of_iomap(dev->of_node, 0);
	bt->sram = of_iomap(dev->of_node, 1);
	if (!bt->pkv || !bt->sram) {
		dev_err(dev, "iomap failed\n");
		ret = -EIO;
		goto err_unmap;
	}

	bt->irq = platform_get_irq(pdev, 0);
	if (bt->irq <= 0) {
		dev_err(dev, "no irq\n");
		ret = bt->irq < 0 ? bt->irq : -ENXIO;
		goto err_unmap;
	}
	/* Unlike the original we do not let request_irq enable the line:
	 * it stays off until /dev/btcvsd is opened. */
	irq_set_status_flags(bt->irq, IRQ_NOAUTOEN);
	ret = request_irq(bt->irq, btcvsd_irq, IRQF_TRIGGER_LOW,
			  "BTCVSD_ISR_Handle", bt);
	if (ret) {
		dev_err(dev, "request_irq %d failed: %d\n", bt->irq, ret);
		irq_clear_status_flags(bt->irq, IRQ_NOAUTOEN);
		goto err_unmap;
	}

	the_bt = bt;
	bt->misc.minor = MISC_DYNAMIC_MINOR;
	bt->misc.name = DRV_NAME;
	bt->misc.fops = &btcvsd_fops;
	bt->misc.groups = btcvsd_groups;
	bt->misc.mode = 0600;
	ret = misc_register(&bt->misc);
	if (ret) {
		dev_err(dev, "misc_register failed: %d\n", ret);
		goto err_irq;
	}

	dev_info(dev, "probed: pkv %pa+0x%x sram %pa+0x%x irq %d infra off 0x%x mask 0x%x rd 0x%x wr 0x%x ctl 0x%x\n",
		 &res_pkv.start, (unsigned int)bt->pkv_size,
		 &res.start, (unsigned int)bt->sram_size, bt->irq, bt->infra_misc_offset,
		 bt->conn_bt_cvsd_mask, bt->cvsd_mcu_read_offset,
		 bt->cvsd_mcu_write_offset, bt->cvsd_packet_indicator);
	return 0;

err_irq:
	the_bt = NULL;
	free_irq(bt->irq, bt);
	irq_clear_status_flags(bt->irq, IRQ_NOAUTOEN);
err_unmap:
	if (bt->pkv)
		iounmap(bt->pkv);
	if (bt->sram)
		iounmap(bt->sram);
	kfifo_free(&bt->fifo);
	return ret;
}

static int btcvsd_remove(struct platform_device *pdev)
{
	struct btcvsd *bt = platform_get_drvdata(pdev);

	misc_deregister(&bt->misc);	/* no opener: fops hold the module */
	free_irq(bt->irq, bt);
	irq_clear_status_flags(bt->irq, IRQ_NOAUTOEN);
	the_bt = NULL;
	iounmap(bt->pkv);
	iounmap(bt->sram);
	kfifo_free(&bt->fifo);
	dev_info(&pdev->dev, "removed\n");
	return 0;
}

static const struct of_device_id btcvsd_dt_match[] = {
	{ .compatible = "mediatek,mtk-btcvsd-snd", },
	{},
};
MODULE_DEVICE_TABLE(of, btcvsd_dt_match);

static struct platform_driver btcvsd_driver = {
	.driver = {
		.name = DRV_NAME,
		.of_match_table = btcvsd_dt_match,
	},
	.probe = btcvsd_probe,
	.remove = btcvsd_remove,
};
module_platform_driver(btcvsd_driver);

MODULE_DESCRIPTION("MediaTek BT SCO CVSD/mSBC receive tap as a char device (derived from mtk-btcvsd.c)");
MODULE_AUTHOR("KaiChieh Chuang <kaichieh.chuang@mediatek.com> (original driver)");
MODULE_LICENSE("GPL v2");
