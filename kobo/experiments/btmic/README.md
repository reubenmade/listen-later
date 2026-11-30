# btmic — Bluetooth headset microphone on the Libra Colour

Two halves:

- `hfmic/` — user space: opening the HFP/SCO voice link through Kobo's
  `mtkbtd`/`btservice` stack.
- `kmod/` — a small kernel module, `btcvsd.ko`, that exposes the SCO audio the
  chip receives as a character device, `/dev/btcvsd`. Kobo's kernel has the
  device-tree node for MediaTek's BT CVSD shared-memory interface but no
  driver for it. The stock driver, `mtk-btcvsd.c`, is ASoC-based, and this
  kernel has no ASoC.

## Where the audio comes from

On MT8512/mt8113t the Bluetooth controller (connsys) can be configured to
deliver SCO packets to the AP through a shared SRAM window rather than a PCM
bus:

| what | where (from the DT node `mtk-btcvsd-snd@18050000`) |
|---|---|
| PKV registers | `0x18050000`, size `0x1000` |
| SRAM bank 2 (packets) | `0x18080000`, size `0x10000` |
| interrupt | GIC SPI 130, level-low (Linux irq is assigned at probe) |
| IRQ enable | infracfg (`syscon@10001000`) offset `0xf00`, mask `0x800` |
| RX packet address | PKV + `0x140` (connsys address; low 16 bits = SRAM offset) |
| TX packet address | PKV + `0x144` |
| packet control | PKV + `0x148`: bit 31 = packet ready, bits 20:18 = packet type, low bits = per-packet valid flags; bits 21–24 and 31 are cleared to acknowledge |

Each interrupt (one per SCO interval) carries one group of packets. The packet
type gives the air packet length and count: 30×6, 60×3, 90×2, 120×1, 10×18 or
20×9 bytes. That is 180 bytes per interrupt (120 for the 120-byte type). The
driver re-slices each group into 30-byte units.

## What `/dev/btcvsd` delivers

`read()` returns whole **32-byte records**. This is the same layout the
original driver put into its ALSA capture buffer:

```
offset 0..29   30 bytes of the SCO air payload, in order
offset 30..31  u16 little-endian: 1 = this 30-byte unit was received valid,
               0 = the controller flagged it bad (do packet-loss concealment)
```

The payload is **not PCM**. It is the raw 64 kbit/s SCO stream: 30 bytes
equal 3.75 ms of audio. The original driver computes time as
`bytes * 16 * 1000 / 2 / 64`. The ALSA format it advertised ("S16_LE") only
described the buffer; MediaTek's audio HAL encoded and decoded the stream in
software. The codec depends on the negotiated HFP codec ("band"):

- **Narrowband (CVSD, HFP codec 1)** — the payload is the **CVSD bitstream**:
  1 bit per sample at 64 kHz. Decode it with a CVSD decoder (Bluetooth
  parameters: syllabic companding, 4-bit run detector), then low-pass and
  decimate by 8 to get **8 kHz mono 16-bit PCM**. That is 30 samples per
  record. The idle or silence pattern is `0xAA` repeating, which is what the
  original writes for "TX mute".
- **Wideband (mSBC, HFP codec 2)** — the payload is a sequence of
  **60-byte transparent-mode frames**: a 2-byte H2 header (`0x01`, then
  `0x08`/`0x38`/`0xc8`/`0xf8`, the sequence number), a 57-byte mSBC frame that
  starts with syncword `0xAD`, and 1 pad byte. Each frame decodes to 120
  samples of **16 kHz mono 16-bit PCM** (7.5 ms). Concatenate the 30-byte
  payloads of consecutive records, find `0x01 ?8 0xAD` alignment, and decode
  with any SBC decoder in mSBC mode (for example libsbc `sbc_init_msbc`). If
  either 30-byte half of a frame is marked invalid, treat the frame as lost.

Which band is in use is decided by codec negotiation in the HFP stack, not
by this driver. `stats` shows `last_type`: 60-byte air packets (type 1) are
typical for mSBC (eSCO 2-EV3); 30-byte packets (type 0) are typical for CVSD
(HV3).

Precondition, **not verified yet**: the controller only delivers SCO here if
the Bluetooth stack routes SCO "over the AP shared memory" instead of over
the PCM/I2S pins. Whether Kobo's `mtkbtd` firmware or config does this is
unknown. If `irqs` stays 0 while a voice link is up, SCO is going somewhere
else, or the stack needs a vendor command to select this path.

## Using it

```
insmod /tmp/btmic/btcvsd.ko            # probes the existing DT platform device
cat /sys/class/misc/btcvsd/stats       # counters; no MMIO
cat /sys/class/misc/btcvsd/regs        # reads PKV + infracfg (connsys must be powered: Wi-Fi or BT on)
cat /dev/btcvsd > /tmp/sco.raw         # open = enable IRQ + infracfg bit; blocks for data
rmmod btcvsd                           # fails with "in use" while the device is open
```

- The IRQ is requested with `IRQ_NOAUTOEN`. Nothing is enabled, and no
  register is touched, until the device is opened. Only one opener is
  allowed.
- `O_NONBLOCK` and `poll()` are supported. Reads shorter than 32 bytes get
  `EINVAL`.
- The FIFO holds 64 KiB, about 7.7 s. When it is full, whole interrupts are
  dropped and counted in `overruns`.
- Module parameters:
  - `tx_silence=0|1|2`: write CVSD (`1`) or mSBC (`2`) silence to the TX
    packet on each interrupt, as the original's "Tx Mute" does. This
    stops the headset from hearing stale SRAM. The default is off.
  - `storm_limit=1000`: interrupts per second before the IRQ is shut off.
    After that, `read` returns `EIO`; reopen to re-arm.
  - `read_timeout_ms=1000`: a blocking `read` that sees no audio for this
    long fails with `ETIMEDOUT`, so a reader is never stuck after the voice
    link closes. `0` waits forever.

## The microphone helper (`hfmic/`)

The DJI Mic Mini is a hands-free unit: its SDP record is Handsfree (0x111E)
and it has no Audio Gateway record. So the Kobo has to be the **gateway**
(the "phone"). MediaTek's middleware only exposes the hands-free client, but
the Bluedroid stack inside `btservice` (Android 7.x `btif_hf.c`) has a full
gateway. `libhfag.so` is LD_PRELOADed into `btservice`, through mtkbtd,
whose environment btservice inherits. It drives the stack's own
`bthf_interface_t` and listens on `/tmp/hfag.sock`. Nothing on disk is
changed.

`micd.sh` is the long-lived helper the app starts. It (re)starts the daemons
with libhfag only if needed, powers the adapter, loads `btcvsd.ko`, and then
`exec`s `hfmic --serve`:

- stdin: `listen`, `idle`, `quit`; `scan none|known|wide [page_ms]
  [standard|interlaced]`. Closing stdin also quits.
- stdout: only `STATE starting | searching | connected |
  listening codec=msbc|cvsd | lost link | lost audio | error <why> | bye`.
- Logs go to `$MICD_LOG` (default `/tmp/micd.log`).
- Mic choice: `--addr-file PATH`, else `$HFMIC_ADDR`, else `--name SUBSTR`,
  else the first bonded device offering Handsfree. Addresses are never
  printed.
- While it runs, the Kobo is connectable but not discoverable, so the mic's
  own power-on page is accepted in every state.
- A killed helper's link is adopted on restart (libhfag's `status`).

Raw HCI goes through `a_mtkapi_bt_gap_send_hci` (`hfmic --hci`, used by
`scan` and the sniff guard). The format is opcode (LE) + length + params,
**without** the H4 `01` byte, whatever MediaTek's header says. With the
`01` the middleware sends a malformed command, and the controller hangs
until the whole combo chip resets, taking Wi-Fi down with it. `hfmic`
refuses anything whose length byte does not match.

Findings that matter:

- **Sniff causes the losses.** Seven seconds after the voice link opens,
  the stack's power manager puts the ACL into sniff (interval up to 150
  slots). The sniff anchors then steal eSCO slots: 2 of about every 13 mSBC
  frames are lost, the "12–17 % invalid" seen. `hfmic` forbids sniff on the
  ACL while listening (link policy 0x0001 plus Exit Sniff) and restores
  0x0005 on idle. Measured loss afterwards: about 0.2 %.
- The first 0.45–0.6 s after `listening` is always flagged invalid. Discard
  it.
- About 2.5 % of mSBC frames, always the third packet of an interrupt group,
  are CRC-valid but out of H2 sequence (one skipped or repeated at the group
  boundary). This looks like timing between the controller's ring and the
  read. It is not fixed; drop repeats by sequence number.
- `/dev/btcvsd` invalid flags agree exactly with content: every flagged
  frame failed the H2/mSBC check, and every unflagged one passed the mSBC
  CRC. `hfmic/msbcscan.py` does this analysis on a capture.
- **Never suspend with Bluetooth powered.** `mem` suspend itself works, and
  the link appears to survive it. But after resume the controller does not
  answer: an audio request fails, and the next Wi-Fi power-on fails with
  "LP cannot be own back". That leads to a firmware assert, a whole-chip
  reset, the death of btservice, and minutes without Wi-Fi. Reproduced 3/3
  times. Wi-Fi off and on with Bluetooth up and no suspend is fine.

Test tools in `hfmic/`, all run on the device:

- `mictest.sh` drives micd from a FIFO.
- `timing.sh` measures start-to-listening timings.
- `robust.sh` checks repeated commands, SIGKILL/restart and SIGTERM.
- `power.sh` and `powerrun.sh` average battery current.
- `susp.sh` runs the suspend experiment. It restores Wi-Fi itself.
- `snoop.py` and `msbcscan.py` run on the Mac.

## Rebuilding

`experiments/btmic/kmod/build.sh` copies the source into the Lima VM, builds,
and copies `btcvsd.ko` back. To set the environment up from scratch (Apple
silicon Mac, about 15 minutes):

```
brew install lima
limactl create --name=kbuild --cpus=8 --memory=8 --disk=40 --tty=false template:default
limactl start kbuild
# case-sensitive ext4 inside the VM; the Mac copy of the tree is case-damaged
limactl shell --workdir / kbuild -- bash -c 'mkdir -p ~/k && cd ~/k &&
  cat /Users/reubenposthuma/DEV/kobo-kernel-src/kernel.tar.zst.part-a? | zstd -d | tar -x'
limactl shell --workdir / kbuild -- bash -c 'nerdctl run -d --name kb -v $HOME/k:/k ubuntu:18.04 sleep infinity &&
  nerdctl exec kb bash -c "apt-get update && apt-get install -y gcc-arm-linux-gnueabihf make gcc bc bison flex libssl-dev kmod perl"'
# the device's config, saved from /proc/config.gz
cat config | limactl shell --workdir / kbuild -- bash -c 'mkdir -p ~/k/out && cat > ~/k/out/.config'
limactl shell --workdir / kbuild -- nerdctl exec -w /k/linux/v4.9 kb bash -c '
  M="make O=/k/out ARCH=arm CROSS_COMPILE=arm-linux-gnueabihf-"
  $M olddefconfig &&
  $M KCFLAGS="-Wno-error=misleading-indentation -Wno-error=stringop-overflow" -j10 vmlinux modules'
```

The build must be out of tree (`O=`): MediaTek's Makefiles depend on the
`-I$(obj)` that kbuild adds only for O= builds. The two `-Wno-error`s are
needed because gcc 7 has newer warnings than Kobo's gcc 4.9 and the vendor
code uses `-Werror`. `olddefconfig` makes no changes to the device config.
The resulting `Module.symvers` matches the CRCs of all 246 symbols imported by
Kobo's shipped `/drivers/mt8113t-ntx/mt66xx/*.ko`, including `module_layout`.

`kmod/hello/` is the trivial module that proved the pipeline.
