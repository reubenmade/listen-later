/*
 * hfmic — open a Bluetooth hands-free (HFP) service link and a voice
 * (SCO/eSCO) audio link to a bonded headset/microphone, through the MediaTek
 * Bluetooth middleware already running on the Kobo (btservice), using the
 * hands-free CLIENT role (the Kobo plays "car kit", the peer plays "phone"),
 * or — the default, and the one the DJI Mic Mini needs — the AUDIO GATEWAY
 * role (the Kobo plays "phone"), through libhfag.so injected into btservice
 * (see hfag.c and run.sh).
 *
 * Client role:
 * It is an RPC client of /usr/bin/btservice, like Kobo's mtkbtd, via
 * /usr/lib/libmtk_bt_service_client.so (+ libipcrpc). Both clients can be
 * attached at once: mtkbtd never registers an hfclient callback, so ours is
 * the only one. Bluetooth must already be powered on (see run.sh).
 *
 * The API (signatures, structs) follows MediaTek's public bluetooth_mw
 * headers (u_bt_mw_hfclient.h, mtk_bt_service_hfclient_wrapper.h), checked
 * against this build's binaries: argument types from the client wrappers'
 * RPC arg tables, struct sizes from libmtk_bt_ipcrpc_struct.so's descriptor
 * table (connection cb 32 bytes, audio cb 24, union 108, event param 112).
 *
 * The peer address is taken at run time from the bonded-device list
 * (/data/misc/bluedroid/bt_config.conf) and is never printed.
 *
 * Build note: never touch stdin/stdout/stderr (the FILE* globals). The
 * device's glibc is 2.11; zig links against 2.17 stubs, and a copy-relocated
 * stdio global crashes at start-up. Output goes through write()/dprintf().
 *
 * usage: hfmic [--role ag|client] [--hold SECONDS] [--no-audio] [--cvsd|--msbc]
 *              [--name SUBSTR] [--connect-wait SECONDS] [--keep-enabled]
 */
#include <ctype.h>
#include <poll.h>
#include <strings.h>
#include <sys/syscall.h>
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/select.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>

/* ---- middleware ABI (32-bit ARM, enums are 4 bytes) ---- */
#define MAX_BDADDR_LEN 18

typedef struct { int state; } ability_cb_t;                       /* 4  */
typedef struct {                                                  /* 32 */
	int state;          /* 0 disc, 1 connecting, 2 connected, 3 SLC, 4 disconnecting */
	unsigned peer_feat; /* AG's +BRSF features */
	unsigned chld_feat;
	char addr[MAX_BDADDR_LEN];
} conn_cb_t;
typedef struct {                                                  /* 24 */
	int state;          /* 0 disc, 1 connecting, 2 connected (CVSD), 3 connected mSBC */
	char addr[MAX_BDADDR_LEN];
} audio_cb_t;
typedef struct { int type; int value; } pair_cb_t;
typedef union {
	ability_cb_t ability;
	conn_cb_t conn;
	audio_cb_t audio;
	int i;
	pair_cb_t pair;
	char text[33];
	unsigned char raw[108];
} hf_data_t;
typedef struct { int event; hf_data_t data; } hf_event_t;        /* 112 */

typedef void (*hf_cb)(hf_event_t *p, void *tag);

/* Resolved at run time with dlopen: the device's libraries were linked by
 * an old binutils whose symbol tables modern lld refuses to link against. */
static void (*a_mtk_bt_service_init)(void);
static int (*a_mtkapi_bt_hfclient_register_callback)(hf_cb cb, void *tag);
static int (*a_mtkapi_bt_hfclient_enable)(void);
static int (*a_mtkapi_bt_hfclient_disable)(void);
static int (*a_mtkapi_bt_hfclient_connect)(char *addr);
static int (*a_mtkapi_bt_hfclient_disconnect)(char *addr);
static int (*a_mtkapi_bt_hfclient_connect_audio)(char *addr);
static int (*a_mtkapi_bt_hfclient_disconnect_audio)(char *addr);
static int (*a_mtkapi_bt_gap_set_connectable_and_discoverable)(unsigned char conn, unsigned char disc);
static int (*a_mtkapi_bt_gap_send_hci)(char *hex);

static int load_api(void)
{
	void *h = dlopen("libmtk_bt_service_client.so", RTLD_NOW | RTLD_GLOBAL);
	if (!h) { dprintf(2, "dlopen: %s\n", dlerror()); return -1; }
#define SYM(n) if (!(*(void **)&n = dlsym(h, #n))) { dprintf(2, "missing %s\n", #n); return -1; }
	SYM(a_mtk_bt_service_init);
	SYM(a_mtkapi_bt_hfclient_register_callback);
	SYM(a_mtkapi_bt_hfclient_enable);
	SYM(a_mtkapi_bt_hfclient_disable);
	SYM(a_mtkapi_bt_hfclient_connect);
	SYM(a_mtkapi_bt_hfclient_disconnect);
	SYM(a_mtkapi_bt_hfclient_connect_audio);
	SYM(a_mtkapi_bt_hfclient_disconnect_audio);
	SYM(a_mtkapi_bt_gap_set_connectable_and_discoverable);
	SYM(a_mtkapi_bt_gap_send_hci);
#undef SYM
	return 0;
}

/* Expected order of BTAPP_HFCLIENT_CB_EVENT (public header). Raw numbers are
 * always logged too, in case this build's enum differs. */
static const char *evname[] = {
	"CONNECTION", "AUDIO_CONNECTION", "BVRA", "IND_SERVICE", "IND_ROAM",
	"IND_SIGNAL", "IND_BATTCH", "COPS", "IND_CALL", "IND_CALLSETUP",
	"IND_CALLHELD", "BTRH", "CLIP", "CCWA", "CLCC", "VGM_VGS",
	"CMD_COMPLETE", "CNUM", "BSIR", "BINP", "RING_IND", "ABILITY",
	"CPBR_ENTRY", "CPBR_READY", "CPBR_DONE",
};
enum { EV_CONN = 0, EV_AUDIO = 1, EV_ABILITY = 21 };
static const char *connst[] = {"DISCONNECTED", "CONNECTING", "CONNECTED", "SLC_CONNECTED", "DISCONNECTING"};
static const char *audst[] = {"DISCONNECTED", "CONNECTING", "CONNECTED(CVSD)", "CONNECTED(mSBC)"};

static volatile int g_conn = -1, g_audio = -1, g_ability = -1, g_events;
static volatile sig_atomic_t g_stop;
static struct timeval g_t0;

static void logf_(const char *fmt, ...)
{
	struct timeval tv;
	struct tm tm;
	char buf[512];
	int n;
	va_list ap;
	gettimeofday(&tv, NULL);
	localtime_r(&tv.tv_sec, &tm);
	n = snprintf(buf, sizeof buf, "%02d:%02d:%02d.%03d +%7.3f ", tm.tm_hour, tm.tm_min,
	             tm.tm_sec, (int)(tv.tv_usec / 1000),
	             (tv.tv_sec - g_t0.tv_sec) + (tv.tv_usec - g_t0.tv_usec) / 1e6);
	va_start(ap, fmt);
	n += vsnprintf(buf + n, sizeof buf - n, fmt, ap);
	va_end(ap);
	if (n > (int)sizeof buf - 2) n = sizeof buf - 2;
	buf[n++] = '\n';
	write(1, buf, n);
}

static const char *nm(const char **t, int n, int v) { return v >= 0 && v < n ? t[v] : "?"; }

static void cb(hf_event_t *p, void *tag)
{
	(void)tag;
	if (!p) { logf_("cb: NULL param"); return; }
	g_events++;
	int ev = p->event;
	const char *en = nm(evname, sizeof evname / sizeof *evname, ev);
	switch (ev) {
	case EV_CONN:
		logf_("cb event=%d %s state=%d %s peer_feat=0x%x chld_feat=0x%x", ev, en,
		      p->data.conn.state, nm(connst, 5, p->data.conn.state),
		      p->data.conn.peer_feat, p->data.conn.chld_feat);
		g_conn = p->data.conn.state;
		break;
	case EV_AUDIO:
		logf_("cb event=%d %s state=%d %s", ev, en, p->data.audio.state,
		      nm(audst, 4, p->data.audio.state));
		g_audio = p->data.audio.state;
		break;
	case EV_ABILITY:
		logf_("cb event=%d %s state=%d (%s)", ev, en, p->data.ability.state,
		      p->data.ability.state == 0 ? "enabled" : "disabled");
		g_ability = p->data.ability.state;
		break;
	case 7: case 12: case 13: case 17: case 19: { /* text payloads */
		char t[34];
		memcpy(t, p->data.text, 33); t[33] = 0;
		logf_("cb event=%d %s text=\"%s\"", ev, en, t);
		break;
	}
	default: {
		char hex[3 * 16 + 1];
		for (int i = 0; i < 16; i++) sprintf(hex + 3 * i, "%02x ", p->data.raw[i]);
		logf_("cb event=%d %s ints=%d,%d raw=%s", ev, en, p->data.pair.type,
		      p->data.pair.value, hex);
	}
	}
}

static void on_sig(int s) { (void)s; g_stop = 1; }

/* Pick the bonded device: a [xx:xx:..] section with a LinkKey, preferring one
 * whose Name contains `want`, else one offering a hands-free UUID. */
static const char *g_want_addr; /* exact bonded address to use, if given */

static int find_peer(const char *want, char *addr, char *name, size_t namesz)
{
	FILE *f = fopen("/data/misc/bluedroid/bt_config.conf", "r");
	if (!f) { logf_("cannot read bt_config.conf: %s", strerror(errno)); return -1; }
	char line[1024], cur[MAX_BDADDR_LEN] = "", curname[128] = "", cursvc[1024] = "";
	int curkey = 0, best = 0;
	for (;;) {
		char *l = fgets(line, sizeof line, f);
		if (!l || line[0] == '[') {
			if (cur[0] && curkey) {
				int score = 1;
				if (strstr(cursvc, "00001108") || strstr(cursvc, "00001112")) score = 2;
				if (strstr(cursvc, "0000111e")) score = 3; /* offers Handsfree */
				if (want && *want && strstr(curname, want)) score = 4;
				if (g_want_addr) score = strcasecmp(cur, g_want_addr) ? 0 : 5;
				if (score > best) {
					best = score;
					strcpy(addr, cur);
					snprintf(name, namesz, "%s", curname);
					logf_("bonded candidate: name=\"%s\"", curname);
				}
			}
			if (!l) break;
			cur[0] = 0; curname[0] = 0; cursvc[0] = 0; curkey = 0;
			char *e = strchr(line, ']');
			if (e && e - line == 18) { memcpy(cur, line + 1, 17); cur[17] = 0; }
			continue;
		}
		line[strcspn(line, "\r\n")] = 0;
		if (!strncmp(line, "Name = ", 7)) snprintf(curname, sizeof curname, "%s", line + 7);
		else if (!strncmp(line, "LinkKey = ", 10)) curkey = 1;
		else if (!strncmp(line, "Service = ", 10)) {
			snprintf(cursvc, sizeof cursvc, "%s", line + 10);
			for (char *c = cursvc; *c; c++) *c = tolower((unsigned char)*c);
		}
	}
	fclose(f);
	return best ? 0 : -1;
}

static int wait_for(volatile int *v, int want1, int want2, int secs)
{
	for (int i = 0; i < secs * 10 && !g_stop; i++) {
		if (*v == want1 || *v == want2) return 1;
		usleep(100000);
	}
	return *v == want1 || *v == want2;
}

static int run_client(char *addr, int hold, int audio, int keep, int connect_wait)
{
	if (load_api() < 0) return 1;
	a_mtk_bt_service_init();
	logf_("a_mtk_bt_service_init done");
	int r = a_mtkapi_bt_hfclient_register_callback(cb, NULL);
	logf_("register_callback -> %d", r);
	r = a_mtkapi_bt_hfclient_enable();
	logf_("hfclient_enable -> %d", r);
	wait_for(&g_ability, 0, 0, 3);
	sleep(1); /* let the SDP record / RFCOMM server settle */

	int rc = 1;
	r = a_mtkapi_bt_hfclient_connect(addr);
	logf_("hfclient_connect -> %d", r);
	if (!wait_for(&g_conn, 3, 3, connect_wait)) {
		logf_("RESULT: service-level connection NOT established (last state %d %s)",
		      g_conn, nm(connst, 5, g_conn));
		goto out;
	}
	logf_("RESULT: service-level connection UP");
	if (!audio) { rc = 0; goto holdit; }

	r = a_mtkapi_bt_hfclient_connect_audio(addr);
	logf_("hfclient_connect_audio -> %d", r);
	if (!wait_for(&g_audio, 2, 3, 15)) {
		logf_("RESULT: audio link NOT up (last state %d %s)", g_audio, nm(audst, 4, g_audio));
		goto out;
	}
	logf_("RESULT: audio link UP: %s", nm(audst, 4, g_audio));
	rc = 0;
holdit:
	logf_("holding for %d s (SIGINT/SIGTERM to end early)", hold);
	for (int i = 0; i < hold * 10 && !g_stop; i++) {
		if (g_conn == 0 || (audio && g_audio == 0)) { logf_("link dropped by peer"); break; }
		usleep(100000);
	}
out:
	g_stop = 0;
	if (g_audio == 2 || g_audio == 3 || g_audio == 1) {
		r = a_mtkapi_bt_hfclient_disconnect_audio(addr);
		logf_("hfclient_disconnect_audio -> %d", r);
		wait_for(&g_audio, 0, 0, 5);
	}
	if (g_conn != 0) {
		r = a_mtkapi_bt_hfclient_disconnect(addr);
		logf_("hfclient_disconnect -> %d", r);
		wait_for(&g_conn, 0, 0, 8);
	}
	if (!keep) {
		r = a_mtkapi_bt_hfclient_disable();
		logf_("hfclient_disable -> %d", r);
		sleep(1);
	}
	logf_("done: %d callbacks, exit %d", g_events, rc);
	return rc;
}

/* ---- AG role: drive libhfag.so inside btservice over /tmp/hfag.sock ---- */
static int g_sock = -1;
static char g_rbuf[2048];
static int g_rlen;
static volatile int g_ret, g_ret_seen;

static void (*g_evhook)(char kind, int v);
static int g_status[4];

static void ag_line(char *l)
{
	int v;
	char w[64];
	logf_("ag: %s", l);
	if (sscanf(l, "ret status %d %d %d %d", &g_status[0], &g_status[1], &g_status[2], &g_status[3]) == 4) {
		g_ret = 0; g_ret_seen = 1;
		return;
	}
	if (sscanf(l, "ev conn %d", &v) == 1) { g_conn = v; g_events++; if (g_evhook) g_evhook('c', v); }
	else if (sscanf(l, "ev audio %d", &v) == 1) { g_audio = v; g_events++; if (g_evhook) g_evhook('a', v); }
	else if (sscanf(l, "ev wbs %d", &v) == 1) { g_events++; if (g_evhook) g_evhook('w', v); }
	else if (!strncmp(l, "ev ", 3)) g_events++;
	else if (sscanf(l, "ret %63s %d", w, &v) == 2) { g_ret = v; g_ret_seen = 1; }
}

/* read and log whatever arrives within ms */
static void ag_pump(int ms)
{
	struct timeval tv = {ms / 1000, (ms % 1000) * 1000};
	fd_set fs;
	FD_ZERO(&fs);
	FD_SET(g_sock, &fs);
	if (select(g_sock + 1, &fs, NULL, NULL, &tv) <= 0) return;
	int r = read(g_sock, g_rbuf + g_rlen, sizeof g_rbuf - 1 - g_rlen);
	if (r <= 0) {
		logf_("ag: socket closed (btservice gone?)");
		g_stop = 1;
		if (g_evhook) g_evhook('x', 0);
		return;
	}
	g_rlen += r;
	g_rbuf[g_rlen] = 0;
	char *nl;
	while ((nl = strchr(g_rbuf, '\n'))) {
		*nl = 0;
		ag_line(g_rbuf);
		g_rlen -= nl + 1 - g_rbuf;
		memmove(g_rbuf, nl + 1, g_rlen + 1);
	}
}

static int ag_cmd(const char *cmd, const char *addr, int n)
{
	char l[96];
	int len = addr ? snprintf(l, sizeof l, "%s %s %d\n", cmd, addr, n)
	               : snprintf(l, sizeof l, "%s\n", cmd);
	g_ret_seen = 0;
	if (write(g_sock, l, len) != len) return -1000;
	for (int i = 0; i < 50 && !g_ret_seen && g_sock >= 0; i++) ag_pump(100);
	logf_("%s -> %d", cmd, g_ret_seen ? g_ret : -999);
	return g_ret_seen ? g_ret : -999;
}

static int ag_wait(volatile int *v, int a, int b, int secs)
{
	for (int i = 0; i < secs * 10 && !g_stop; i++) {
		if (*v == a || *v == b) return 1;
		ag_pump(100);
	}
	return *v == a || *v == b;
}

static int run_ag(char *addr, int hold, int audio, int connect_wait, int wbs)
{
	struct sockaddr_un sa = {.sun_family = AF_UNIX};
	strcpy(sa.sun_path, "/tmp/hfag.sock");
	g_sock = socket(AF_UNIX, SOCK_STREAM, 0);
	if (connect(g_sock, (struct sockaddr *)&sa, sizeof sa) < 0) {
		logf_("cannot reach libhfag in btservice (/tmp/hfag.sock): %s — start the "
		      "daemons with run.sh", strerror(errno));
		return 1;
	}
	int rc = 1, scan = 0;
	ag_pump(200);
	if (ag_cmd("init", NULL, 0) != 0) goto out;
	/* Page scan on (not discoverable) so the peer can also connect in when it
	 * wakes; the stack leaves it off by default. Via the middleware RPC. */
	if (load_api() == 0) {
		a_mtk_bt_service_init();
		int r = a_mtkapi_bt_gap_set_connectable_and_discoverable(1, 0);
		logf_("set connectable -> %d", r);
		scan = (r == 0);
	}
	ag_pump(1500); /* AG registration + SDP record */
	/* Page, and page again while time remains (a sleeping peer times out
	 * after ~13 s). An incoming connection from the peer counts too. */
	{
		struct timeval t;
		gettimeofday(&t, NULL);
		long end = t.tv_sec + connect_wait;
		int tries = 0;
		while (!g_stop && g_conn != 3) {
			gettimeofday(&t, NULL);
			if (t.tv_sec >= end) break;
			g_conn = -1;
			logf_("connect attempt %d", ++tries);
			ag_cmd("connect", addr, 0);
			/* a page times out after ~13 s; SLC takes a few more */
			for (int i = 0; i < 250 && g_conn != 0 && g_conn != 3 && !g_stop; i++) ag_pump(100);
			if (g_conn == 0) ag_pump(3000);
		}
	}
	if (g_conn != 3) {
		logf_("RESULT: service-level connection NOT established (last state %d %s)",
		      g_conn, nm(connst, 5, g_conn));
		goto out;
	}
	logf_("RESULT: service-level connection UP (SLC)");
	if (!audio) { rc = 0; goto holdit; }
	ag_pump(500);
	/* codec choice must be made on a live SLC: 1 = CVSD, 2 = mSBC */
	if (wbs >= 0) ag_cmd("wbs", addr, wbs);
	ag_cmd("audio", addr, 0);
	if (!ag_wait(&g_audio, 2, 2, 15)) {
		logf_("RESULT: audio link NOT up (last state %d)", g_audio);
		goto out;
	}
	logf_("RESULT: audio link UP (SCO/eSCO)");
	rc = 0;
holdit:
	logf_("holding for %d s (SIGINT/SIGTERM to end early)", hold);
	for (int i = 0; i < hold * 10 && !g_stop; i++) {
		if (g_conn == 0 || (audio && g_audio == 0)) { logf_("link dropped by peer"); break; }
		ag_pump(100);
	}
out:
	g_stop = 0;
	if (g_audio == 1 || g_audio == 2) {
		ag_cmd("noaudio", addr, 0);
		ag_wait(&g_audio, 0, 0, 5);
	}
	if (g_conn > 0 || g_conn == -1) {
		ag_cmd("disconnect", addr, 0);
		ag_wait(&g_conn, 0, 0, 8);
	}
	ag_cmd("cleanup", NULL, 0);
	if (scan) logf_("set not connectable -> %d", a_mtkapi_bt_gap_set_connectable_and_discoverable(0, 0));
	ag_pump(500);
	logf_("done: %d events, exit %d", g_events, rc);
	return rc;
}



/* Raw HCI through the middleware (a_mtkapi_bt_gap_send_hci). Format: opcode
 * (LE) + length + parameters, hex, WITHOUT the H4 "01" byte - MediaTek's
 * header says to include it, but then the middleware sends "01" as the first
 * opcode byte, the length no longer matches, and the controller hangs: that
 * reset the whole combo chip (Wi-Fi included) twice. So always validate. */
static int hci_wellformed(const char *h)
{
	size_t L = strlen(h);
	unsigned plen = 0;
	return !(L < 6 || L % 2 || strspn(h, "0123456789abcdefABCDEF") != L ||
	         sscanf(h + 4, "%2x", &plen) != 1 || plen != (L - 6) / 2);
}

static int g_api_ok;
static int hci(const char *fmt, ...)
{
	char h[64];
	va_list ap;
	va_start(ap, fmt);
	vsnprintf(h, sizeof h, fmt, ap);
	va_end(ap);
	if (!g_api_ok || !hci_wellformed(h)) { logf_("hci %s refused", h); return -1; }
	return a_mtkapi_bt_gap_send_hci(h);
}

/* The stack's power manager puts the ACL into sniff (interval up to 150
 * slots) 7 s after the voice link opens. On this controller sniff anchor
 * points then steal eSCO slots: 2 of every ~13 mSBC frames are lost (the
 * 12-17 % "invalid" records). While listening we disallow sniff on the ACL
 * (link policy = role switch only) and leave sniff if already in it; on idle
 * the stack's own policy (role switch + sniff, 0x0005) is restored so an idle
 * service connection can still save power in sniff. We cannot learn the ACL
 * handle through the middleware, so the few handles this controller hands
 * out are covered (0x0032..0x0037); a command for a handle that does not
 * exist just fails with "unknown connection". */
static void sniff_guard(int on)
{
	for (int h = 0x32; h <= 0x37; h++) {
		hci("0d0804%02x00%s", h, on ? "0100" : "0500");
		if (on) hci("040802%02x00", h);
	}
	logf_("sniff %s on the ACL", on ? "disallowed" : "allowed again");
}

/* scan modes: none = not connectable; known = page scan only (bonded devices
 * can reconnect; not discoverable); wide = discoverable + connectable.
 * page_ms > 0 sets the page scan interval (window 11.25 ms); il = interlaced. */
static int g_scan_mode = -1;
static int set_scan(int mode, int page_ms, int il)
{
	if (!g_api_ok) return -1;
	int r = a_mtkapi_bt_gap_set_connectable_and_discoverable(mode >= 1, mode == 2);
	if (mode >= 1 && page_ms > 0) {
		int iv = page_ms * 16 / 10; /* 0.625 ms slots */
		if (iv < 0x12) iv = 0x12;
		if (iv > 0x1000) iv = 0x1000;
		hci("1c0c04%02x%02x1200", iv & 0xff, iv >> 8);
	}
	if (mode >= 1 && il >= 0) hci("470c01%02x", il ? 1 : 0);
	g_scan_mode = mode;
	logf_("scan %s page_ms=%d type=%s -> %d", mode == 2 ? "wide" : mode == 1 ? "known" : "none",
	      page_ms, il < 0 ? "unchanged" : il ? "interlaced" : "standard", r);
	return r;
}

static int parse_scan(char *args, int *mode, int *ms, int *il)
{
	char m[16] = "", t[16] = "";
	*ms = 0; *il = -1;
	if (sscanf(args, "%15s %d %15s", m, ms, t) < 1) return -1;
	if (!strcmp(m, "none")) *mode = 0;
	else if (!strcmp(m, "known")) *mode = 1;
	else if (!strcmp(m, "wide")) *mode = 2;
	else return -1;
	if (!strcmp(t, "interlaced")) *il = 1;
	else if (!strcmp(t, "standard")) *il = 0;
	return 0;
}

/* ===================================================================== */
/* --serve: the long-lived microphone helper driven by the reader app.     */
/*   stdin:  listen | idle | quit                                         */
/*   stdout: STATE starting|searching|connected|listening codec=..|        */
/*           lost <reason>|error <reason>|bye   (nothing else)            */
/* ===================================================================== */
static int g_out = -1;              /* the real stdout; fd 1 goes to stderr */
static char g_pubstate[64] = "";
static double sv_t0;

static double now_s(void)
{
	struct timespec ts;
	syscall(SYS_clock_gettime, CLOCK_MONOTONIC, &ts); /* no librt on glibc 2.11 */
	return ts.tv_sec + ts.tv_nsec / 1e9;
}

static void state(const char *fmt, ...)
{
	char b[96];
	va_list ap;
	va_start(ap, fmt);
	int n = vsnprintf(b, sizeof b - 8, fmt, ap);
	va_end(ap);
	if (!strncmp(b, "lost", 4) || strcmp(b, g_pubstate)) {
		if (strncmp(b, "lost", 4)) snprintf(g_pubstate, sizeof g_pubstate, "%s", b);
		char o[112];
		int m = snprintf(o, sizeof o, "STATE %s\n", b);
		write(g_out, o, m);
		logf_(">>> STATE %s   (t=%.3f)", b, now_s() - sv_t0);
	}
	(void)n;
}

static struct {
	int want_audio, quit;
	int conn, audio, codec;     /* stack states as last reported */
	int page_busy, fails;
	double page_at, page_started;
	int audio_busy, noaudio_busy, audio_fails;
	double audio_at, audio_started;
	int had_slc;
	int dead;                   /* btservice / libhfag gone */
} S;
static int sv_force_codec = -1;
static int sv_guard;
static int sv_page_ms = 0, sv_page_il = -1;

static void sv_event(char k, int v)
{
	double t = now_s();
	if (k == 'x') { S.dead = 1; return; }
	if (k == 'w') { S.codec = v; return; }
	if (k == 'c') {
		int was = S.conn;
		S.conn = v;
		if (v == 3) { S.page_busy = 0; S.fails = 0; S.had_slc = 1; }
		if (v == 0) {
			if (S.page_busy) {
				S.page_busy = 0;
				S.fails++;
				/* page failed (mic away/asleep): stay connectable and back off
				 * so the mic's own reconnect can come in and Wi-Fi gets air */
				static const int back[] = {0, 1, 2, 4, 8, 15, 20};
				int i = S.fails < 7 ? S.fails : 6;
				S.page_at = t + back[i];
			} else {
				S.page_at = t; /* dropped: try again at once */
			}
			S.audio = 0; S.audio_busy = 0; S.noaudio_busy = 0;
			if ((was == 3 || was == 2) && !S.quit) state("lost link");
		}
		return;
	}
	if (k == 'a') {
		int was = S.audio;
		S.audio = v;
		if (v == 2) { S.audio_busy = 0; S.audio_fails = 0; }
		if (v == 0) {
			if (S.audio_busy) { /* audio request refused / failed */
				S.audio_busy = 0;
				S.audio_fails++;
				S.audio_at = t + (S.audio_fails < 3 ? 0.5 : 3);
			}
			S.noaudio_busy = 0;
			if (was == 2 && S.want_audio && S.conn == 3) { state("lost audio"); S.audio_at = t + 0.2; }
		}
	}
}

static void sv_publish(void)
{
	/* audio we did not ask for (adopted from a killed predecessor, or still
	 * closing after idle) is not announced: the app must not open the device */
	int listening = S.conn == 3 && S.audio == 2 && S.want_audio;
	if (listening != sv_guard && !(sv_guard == 0 && S.conn != 3) && !(sv_guard && S.audio_busy)) {
		sv_guard = listening;
		sniff_guard(listening);
	} else if (S.conn != 3) {
		sv_guard = 0;
	}
	if (listening)
		state("listening codec=%s", S.codec == 1 ? "cvsd" : "msbc");
	else if (S.conn == 3)
		state("connected");
	else
		state("searching");
}

static int sv_cmd(const char *cmd, const char *addr, int n)
{
	int r = ag_cmd(cmd, addr, n);
	return r;
}

static void sv_drive(char *addr)
{
	double t = now_s();
	if (S.page_busy && t - S.page_started > 25) S.page_busy = 0; /* no answer at all */
	if (S.audio_busy && t - S.audio_started > 8) { S.audio_busy = 0; S.audio_at = t + 1; }
	if (S.conn <= 0 && !S.page_busy && t >= S.page_at) {
		S.page_busy = 1;
		S.page_started = t;
		S.conn = -1;
		if (sv_cmd("connect", addr, 0) != 0) { S.page_busy = 0; S.page_at = t + 2; }
	}
	if (S.conn == 3 && S.want_audio && S.audio == 0 && !S.audio_busy && t >= S.audio_at) {
		if (sv_force_codec > 0) sv_cmd("wbs", addr, sv_force_codec);
		/* leave sniff (an idle link sits in it) before the voice link
		 * opens, so the first frames are not lost to the exit */
		if (!sv_guard) { sniff_guard(1); sv_guard = 1; }
		S.audio_busy = 1;
		S.audio_started = t;
		if (sv_cmd("audio", addr, 0) != 0) { S.audio_busy = 0; S.audio_at = t + 1; }
	}
	if (S.conn == 3 && !S.want_audio && (S.audio == 2 || S.audio == 1) && !S.noaudio_busy) {
		S.noaudio_busy = 1;
		sv_cmd("noaudio", addr, 0);
	}
}

/* next deadline the loop must wake for, in ms (-1 = none) */
static int sv_timeout(void)
{
	double t = now_s(), d = 1e9;
	if (S.conn <= 0 && !S.page_busy) d = S.page_at - t;
	if (S.page_busy) d = d < 1 ? d : 1;
	if (S.conn == 3 && S.want_audio && S.audio == 0 && !S.audio_busy) d = (S.audio_at - t) < d ? S.audio_at - t : d;
	if (S.audio_busy) d = d < 1 ? d : 1;
	if (d >= 1e9) return -1;
	return d <= 0 ? 0 : (int)(d * 1000) + 1;
}

static int sv_connect_sock(double secs)
{
	struct sockaddr_un sa = {.sun_family = AF_UNIX};
	strcpy(sa.sun_path, "/tmp/hfag.sock");
	double end = now_s() + secs;
	for (;;) {
		g_sock = socket(AF_UNIX, SOCK_STREAM, 0);
		if (connect(g_sock, (struct sockaddr *)&sa, sizeof sa) == 0) return 0;
		close(g_sock);
		g_sock = -1;
		if (now_s() > end || g_stop) return -1;
		usleep(50000);
	}
}

static int run_serve(const char *want)
{
	sv_t0 = now_s();
	g_out = dup(1);
	dup2(2, 1); /* the MediaTek client library printf()s; keep it off our stdout */
	state("starting");
	char addr[MAX_BDADDR_LEN] = "", name[128] = "";
	if (find_peer(want, addr, name, sizeof name) < 0) {
		state("error %s", g_want_addr ? "mic-not-bonded" : "no-bonded-mic");
		state("bye");
		return 1;
	}
	logf_("peer: \"%s\" (address not shown)", name);
	if (sv_connect_sock(15) < 0) {
		state("error no-libhfag (start through micd.sh)");
		state("bye");
		return 1;
	}
	g_evhook = sv_event;
	S.conn = S.audio = 0;
	S.codec = 2;
	S.page_at = now_s();
	ag_pump(50);
	int r = ag_cmd("init", NULL, 0);
	if (r != 0) {
		state("error %s", r == -100 ? "stack-mismatch" : "ag-init-failed");
		state("bye");
		return 1;
	}
	/* a killed predecessor may have left a link up: adopt it */
	if (ag_cmd("status", NULL, 0) == 0) {
		S.conn = g_status[1];
		S.audio = g_status[2];
		if (g_status[3]) S.codec = g_status[3];
		if (S.conn == 1 || S.conn == 2) { S.page_busy = 1; S.page_started = now_s(); }
		logf_("adopted stack state conn=%d audio=%d codec=%d", S.conn, S.audio, S.codec);
	}
	int scan_auto = 0;
	if (load_api() == 0) {
		a_mtk_bt_service_init();
		g_api_ok = 1;
		/* connectable (not discoverable) while the helper runs, so the mic's
		 * own power-on reconnect is accepted in every state */
		scan_auto = set_scan(1, sv_page_ms, sv_page_il) == 0;
	}
	char in[256];
	int inlen = 0, in_open = 1;
	while (!S.quit) {
		if (g_stop) S.quit = 1;
		if (S.dead) { state("error btservice-gone"); break; }
		sv_drive(addr);
		sv_publish();
		if (S.quit || S.dead) break;
		struct pollfd p[2] = {{g_sock, POLLIN, 0}, {0, POLLIN, 0}};
		int np = in_open ? 2 : 1;
		int pr = poll(p, np, sv_timeout());
		if (pr < 0) continue; /* EINTR: signal */
		if (p[0].revents) ag_pump(0);
		if (np == 2 && p[1].revents) {
			int k = read(0, in + inlen, sizeof in - 1 - inlen);
			if (k <= 0) { in_open = 0; S.quit = 1; logf_("stdin closed: quitting"); }
			else {
				inlen += k;
				in[inlen] = 0;
				char *nl;
				while ((nl = strchr(in, '\n'))) {
					*nl = 0;
					char *c = in;
					while (*c == ' ' || *c == '\r') c++;
					c[strcspn(c, "\r")] = 0;
					if (!strncmp(c, "scan ", 5)) c[4] = 0; /* args follow at c+5 */
					else c[strcspn(c, " ")] = 0;
					logf_("<<< %s", c);
					if (!strcmp(c, "listen")) { S.want_audio = 1; S.audio_fails = 0; S.audio_at = now_s(); }
					else if (!strcmp(c, "idle")) S.want_audio = 0;
					else if (!strcmp(c, "quit")) S.quit = 1;
					else if (!strcmp(c, "scan")) {
						int m, ms, il;
						if (parse_scan(c + 5, &m, &ms, &il) == 0) { set_scan(m, ms, il); scan_auto = 0; }
						else logf_("usage: scan none|known|wide [page_ms] [standard|interlaced]");
					}
					else if (*c) logf_("unknown command \"%s\"", c);
					inlen -= nl + 1 - in;
					memmove(in, nl + 1, inlen + 1);
				}
				if (inlen >= (int)sizeof in - 1) inlen = 0;
			}
		}
	}
	/* quit: close everything, leave Bluetooth powered */
	g_stop = 0;
	S.quit = 1;
	S.want_audio = 0;
	if (!S.dead) {
		if (S.audio == 1 || S.audio == 2) {
			ag_cmd("noaudio", addr, 0);
			for (int i = 0; i < 30 && S.audio != 0 && !S.dead; i++) ag_pump(100);
		}
		if (S.conn > 0 || S.page_busy) {
			ag_cmd("disconnect", addr, 0);
			for (int i = 0; i < 30 && S.conn != 0 && !S.dead; i++) ag_pump(100);
		}
		ag_cmd("cleanup", NULL, 0);
		if (sv_guard) sniff_guard(0);
		/* the scan mode the app chose stays; the helper's own default goes */
		if (scan_auto) a_mtkapi_bt_gap_set_connectable_and_discoverable(0, 0);
	}
	state("bye");
	return S.dead ? 1 : 0;
}

int main(int argc, char **argv)
{
	int hold = 20, audio = 1, keep = 0, connect_wait = 30, ag = 1, wbs = -1, serve = 0;
	const char *want = NULL, *addr_file = NULL;
	for (int i = 1; i < argc; i++) {
		if ((!strcmp(argv[i], "--hci") || !strcmp(argv[i], "--scan")) && i == 1) break;
		if (!strcmp(argv[i], "--hold") && i + 1 < argc) hold = atoi(argv[++i]);
		else if (!strcmp(argv[i], "--no-audio")) audio = 0;
		else if (!strcmp(argv[i], "--keep-enabled")) keep = 1;
		else if (!strcmp(argv[i], "--name") && i + 1 < argc) want = argv[++i];
		else if (!strcmp(argv[i], "--connect-wait") && i + 1 < argc) connect_wait = atoi(argv[++i]);
		else if (!strcmp(argv[i], "--role") && i + 1 < argc) ag = strcmp(argv[++i], "client") != 0;
		else if (!strcmp(argv[i], "--cvsd")) wbs = 1;
		else if (!strcmp(argv[i], "--msbc")) wbs = 2;
		else if (!strcmp(argv[i], "--serve")) serve = 1;
		else if (!strcmp(argv[i], "--page-ms") && i + 1 < argc) sv_page_ms = atoi(argv[++i]);
		else if (!strcmp(argv[i], "--page-type") && i + 1 < argc) sv_page_il = !strcmp(argv[++i], "interlaced");
		else if (!strcmp(argv[i], "--addr-file") && i + 1 < argc) addr_file = argv[++i];
		else {
			dprintf(2, "usage: %s --serve [--cvsd|--msbc] [--name SUBSTR | --addr-file PATH]\n"
			        "       %s [--role ag|client] [--hold SECONDS] [--no-audio] [--cvsd|--msbc]\n"
			        "          [--name SUBSTR | --addr-file PATH] [--connect-wait SECONDS] [--keep-enabled]\n"
			        "  mic choice: --addr-file, else $HFMIC_ADDR, else --name, else the first bonded\n"
			        "  device offering Handsfree (0x111E)\n",
			        argv[0], argv[0]);
			return 2;
		}
	}
	gettimeofday(&g_t0, NULL);
	struct sigaction sa = {.sa_handler = on_sig}; /* no SA_RESTART: poll() must wake */
	sigaction(SIGINT, &sa, NULL);
	sigaction(SIGTERM, &sa, NULL);
	sigaction(SIGHUP, &sa, NULL);
	signal(SIGPIPE, SIG_IGN);

	static char fileaddr[32];
	if (addr_file) {
		int fd = open(addr_file, O_RDONLY);
		int n = fd >= 0 ? read(fd, fileaddr, sizeof fileaddr - 1) : -1;
		if (fd >= 0) close(fd);
		if (n > 0) { fileaddr[n] = 0; fileaddr[strcspn(fileaddr, " \r\n")] = 0; g_want_addr = fileaddr; }
	} else if (getenv("HFMIC_ADDR") && *getenv("HFMIC_ADDR")) {
		g_want_addr = getenv("HFMIC_ADDR");
	}
	if (g_want_addr && strlen(g_want_addr) != 17) g_want_addr = "invalid";
	if (serve) { sv_force_codec = wbs; return run_serve(want); }
	if (argc == 3 && !strcmp(argv[1], "--hci")) { /* one-shot raw HCI, e.g. 030c00 = Reset */
		if (!hci_wellformed(argv[2])) {
			dprintf(2, "refusing malformed HCI command (want opcode LE + len + params, no 01 prefix)\n");
			return 2;
		}
		if (load_api() < 0) return 1;
		int o = dup(1);
		dup2(2, 1);
		a_mtk_bt_service_init();
		g_api_ok = 1;
		int r = hci("%s", argv[2]);
		dprintf(o, "send_hci -> %d\n", r);
		return r != 0;
	}
	if (argc >= 3 && !strcmp(argv[1], "--scan")) { /* one-shot: --scan known [ms] [standard|interlaced] */
		char args[64] = "";
		for (int i = 2; i < argc; i++) { strncat(args, argv[i], 20); strcat(args, " "); }
		int m, ms, il;
		if (parse_scan(args, &m, &ms, &il) < 0) { dprintf(2, "usage: %s --scan none|known|wide [page_ms] [standard|interlaced]\n", argv[0]); return 2; }
		if (load_api() < 0) return 1;
		dup2(2, 1);
		a_mtk_bt_service_init();
		g_api_ok = 1;
		return set_scan(m, ms, il) != 0;
	}

	char addr[MAX_BDADDR_LEN] = "", name[128] = "";
	if (find_peer(want, addr, name, sizeof name) < 0) {
		logf_("no bonded device found");
		return 1;
	}
	logf_("peer: \"%s\" (address from bond list, not shown); role %s", name,
	      ag ? "audio gateway (via libhfag in btservice)" : "hands-free client (middleware RPC)");
	return ag ? run_ag(addr, hold, audio, connect_wait, wbs)
	          : run_client(addr, hold, audio, keep, connect_wait);
}
