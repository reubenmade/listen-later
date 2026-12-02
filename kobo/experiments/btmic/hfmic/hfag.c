/*
 * libhfag.so — a hands-free AUDIO GATEWAY (the "phone" side of HFP) inside
 * Kobo's btservice, for hfmic.
 *
 * Why: the DJI Mic Mini is a hands-free unit (its SDP record is Handsfree,
 * 0x111E; it has no Audio Gateway record), so the Kobo must play the gateway.
 * The Bluedroid stack in btservice (libbluetooth.default.so, Android 7.x
 * btif_hf.c) contains a complete AG, but MediaTek's middleware never exposes
 * it over RPC. This library is LD_PRELOADed into btservice (via mtkbtd, whose
 * environment btservice inherits — see run.sh) and drives the stack's own
 * bthf_interface_t directly. Nothing on disk is modified; restarting the
 * daemons without LD_PRELOAD removes it.
 *
 * It does nothing unless the process is /usr/bin/btservice. It then listens
 * on /tmp/hfag.sock for one line-based client (hfmic):
 *   init | connect AA:BB:.. | audio AA:.. | noaudio AA:.. | disconnect AA:..
 *   | wbs AA:.. N | status | cleanup
 * ("status" answers "ret status <inited> <conn> <audio> <codec>" from the
 * last callbacks, so a client that was killed can pick up where it was.)
 * and streams "ev ..." lines back. Addresses are never logged.
 *
 * Build-specific: the interface table offset below is for the
 * libbluetooth.default.so with md5 fdb35b0b47d6bd8b1bee7474c758070d; the
 * library refuses to run if the table does not look right.
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>
#include <fcntl.h>

#define SOCK_PATH "/tmp/hfag.sock"
#define LOG_PATH "/tmp/hfag.log"
#define IFACE_OFF 0x2a7a08u /* btif_hf.c's bthfInterface */
#define INIT_OFF 0xbcef0u   /* its init() */

typedef struct { uint8_t a[6]; } bdaddr_t;

/* Android 7.x bt_hf.h (multi-HF variant: callbacks carry the peer address),
 * verified against this build: 17 callbacks at offsets 4..68, sizeof 72. */
typedef struct {
	size_t size;
	void (*connection_state_cb)(int state, bdaddr_t *bd);
	void (*audio_state_cb)(int state, bdaddr_t *bd);
	void (*vr_cmd_cb)(int state, bdaddr_t *bd);
	void (*answer_call_cmd_cb)(bdaddr_t *bd);
	void (*hangup_call_cmd_cb)(bdaddr_t *bd);
	void (*volume_cmd_cb)(int type, int volume, bdaddr_t *bd);
	void (*dial_call_cmd_cb)(char *number, bdaddr_t *bd);
	void (*dtmf_cmd_cb)(char tone, bdaddr_t *bd);
	void (*nrec_cmd_cb)(int nrec, bdaddr_t *bd);
	void (*wbs_cb)(int wbs, bdaddr_t *bd);
	void (*chld_cmd_cb)(int chld, bdaddr_t *bd);
	void (*cnum_cmd_cb)(bdaddr_t *bd);
	void (*cind_cmd_cb)(bdaddr_t *bd);
	void (*cops_cmd_cb)(bdaddr_t *bd);
	void (*clcc_cmd_cb)(bdaddr_t *bd);
	void (*unknown_at_cmd_cb)(char *at, bdaddr_t *bd);
	void (*key_pressed_cmd_cb)(bdaddr_t *bd);
} bthf_callbacks_t;

/* 18 words: size + 17 functions, names checked against the build's strings. */
typedef struct {
	size_t size;
	int (*init)(bthf_callbacks_t *cb, int max_hf_clients);
	int (*connect)(bdaddr_t *bd);
	int (*disconnect)(bdaddr_t *bd);
	int (*connect_audio)(bdaddr_t *bd);
	int (*disconnect_audio)(bdaddr_t *bd);
	int (*start_voice_recognition)(bdaddr_t *bd);
	int (*stop_voice_recognition)(bdaddr_t *bd);
	int (*volume_control)(int type, int volume, bdaddr_t *bd);
	int (*device_status_notification)(int ntk_state, int svc_type, int signal, int batt_chg);
	int (*cops_response)(const char *cops, bdaddr_t *bd);
	int (*cind_response)(int svc, int num_active, int num_held, int call_setup_state,
	                     int signal, int roam, int batt_chg, bdaddr_t *bd);
	int (*formatted_at_response)(const char *rsp, bdaddr_t *bd);
	int (*at_response)(int response_code, int error_code, bdaddr_t *bd);
	int (*clcc_response)(int index, int dir, int state, int mode, int mpty,
	                     const char *number, int type, bdaddr_t *bd);
	int (*phone_state_change)(int num_active, int num_held, int call_setup_state,
	                          const char *number, int type);
	void (*cleanup)(void);
	int (*configure_wbs)(bdaddr_t *bd, int config);
} bthf_interface_t;

enum { AT_ERROR = 0, AT_OK = 1 };
enum { CALL_IDLE = 6 };

static const bthf_interface_t *g_if;
static int g_client = -1, g_logfd = -1;
static pthread_mutex_t g_mu = PTHREAD_MUTEX_INITIALIZER;
static int g_inited;
/* last states reported by the stack, so a restarted client can resync */
static volatile int g_conn_st, g_audio_st, g_codec;
static long g_logbytes;

static void emit(const char *fmt, ...)
{
	char buf[384];
	struct timeval tv;
	struct tm tm;
	gettimeofday(&tv, NULL);
	localtime_r(&tv.tv_sec, &tm);
	int n = snprintf(buf, sizeof buf, "%02d:%02d:%02d.%03d ", tm.tm_hour, tm.tm_min, tm.tm_sec,
	                 (int)(tv.tv_usec / 1000));
	va_list ap;
	va_start(ap, fmt);
	n += vsnprintf(buf + n, sizeof buf - n, fmt, ap);
	va_end(ap);
	if (n > (int)sizeof buf - 2) n = sizeof buf - 2;
	buf[n++] = '\n';
	pthread_mutex_lock(&g_mu);
	if (g_logfd >= 0) {
		if ((g_logbytes += n) > 1 << 20) { ftruncate(g_logfd, 0); g_logbytes = n; }
		write(g_logfd, buf, n);
	}
	if (g_client >= 0 && send(g_client, buf + 13, n - 13, MSG_NOSIGNAL) < 0) {
		close(g_client);
		g_client = -1;
	}
	pthread_mutex_unlock(&g_mu);
}

/* ---- callbacks (stack's btif thread) ---- */
static void cb_conn(int s, bdaddr_t *bd) { (void)bd; g_conn_st = s; emit("ev conn %d", s); }
static void cb_audio(int s, bdaddr_t *bd) { (void)bd; g_audio_st = s; emit("ev audio %d", s); }
static void cb_vr(int s, bdaddr_t *bd) { (void)bd; emit("ev vr %d", s); }
static void cb_answer(bdaddr_t *bd) { (void)bd; emit("ev at answer(ATA)"); }
static void cb_hangup(bdaddr_t *bd) { (void)bd; emit("ev at hangup(CHUP)"); }
static void cb_volume(int t, int v, bdaddr_t *bd) { (void)bd; emit("ev at volume %s=%d", t ? "mic(VGM)" : "spk(VGS)", v); }
static void cb_dial(char *n, bdaddr_t *bd) { (void)n; emit("ev at dial"); g_if->at_response(AT_ERROR, 0, bd); }
static void cb_dtmf(char t, bdaddr_t *bd) { (void)bd; emit("ev at dtmf %c", t); }
static void cb_nrec(int n, bdaddr_t *bd) { (void)bd; emit("ev at nrec %d", n); }
static void cb_wbs(int w, bdaddr_t *bd) { (void)bd; g_codec = w; emit("ev wbs %d (%s)", w, w == 2 ? "mSBC" : w == 1 ? "CVSD" : "none"); }
static void cb_chld(int c, bdaddr_t *bd) { emit("ev at chld %d", c); g_if->at_response(AT_OK, 0, bd); }
static void cb_cnum(bdaddr_t *bd) { emit("ev at cnum"); g_if->at_response(AT_OK, 0, bd); }
static void cb_cind(bdaddr_t *bd)
{
	/* service up, no calls, call setup idle, signal 5, home, battery 5 */
	int r = g_if->cind_response(1, 0, 0, CALL_IDLE, 5, 0, 5, bd);
	emit("ev at cind -> cind_response %d", r);
}
static void cb_cops(bdaddr_t *bd) { emit("ev at cops"); g_if->cops_response("", bd); }
static void cb_clcc(bdaddr_t *bd) { emit("ev at clcc"); g_if->clcc_response(0, 0, 0, 0, 0, "", 0, bd); }
static void cb_unknown(char *at, bdaddr_t *bd)
{
	char s[64];
	snprintf(s, sizeof s, "%s", at ? at : "");
	for (char *c = s; *c; c++) if (*c < 32 || *c > 126) *c = '.';
	emit("ev at unknown \"%s\" -> ERROR", s);
	g_if->at_response(AT_ERROR, 0, bd);
}
static void cb_key(bdaddr_t *bd) { (void)bd; emit("ev at key_pressed(CKPD)"); }

static bthf_callbacks_t g_cbs = {
	sizeof(bthf_callbacks_t), cb_conn, cb_audio, cb_vr, cb_answer, cb_hangup, cb_volume,
	cb_dial, cb_dtmf, cb_nrec, cb_wbs, cb_chld, cb_cnum, cb_cind, cb_cops, cb_clcc,
	cb_unknown, cb_key,
};

static int find_iface(void)
{
	void *h = dlopen("libbluetooth.default.so", RTLD_NOW | RTLD_NOLOAD);
	if (!h) return -1;
	void *sym = dlsym(h, "open_bluetooth_stack");
	Dl_info di;
	if (!sym || !dladdr(sym, &di)) return -1;
	uintptr_t base = (uintptr_t)di.dli_fbase;
	const bthf_interface_t *i = (const bthf_interface_t *)(base + IFACE_OFF);
	if (i->size != sizeof(bthf_interface_t) || (uintptr_t)i->init != base + INIT_OFF) {
		emit("hfag: interface table mismatch (size %u) — wrong stack build, refusing",
		     (unsigned)i->size);
		return -2;
	}
	g_if = i;
	return 0;
}

static int parse_addr(const char *s, bdaddr_t *bd)
{
	unsigned v[6];
	if (sscanf(s, "%x:%x:%x:%x:%x:%x", &v[0], &v[1], &v[2], &v[3], &v[4], &v[5]) != 6) return -1;
	for (int i = 0; i < 6; i++) bd->a[i] = v[i];
	return 0;
}

static void handle(char *line)
{
	char cmd[32] = "", arg[32] = "";
	int n = 0;
	bdaddr_t bd;
	sscanf(line, "%31s %31s %d", cmd, arg, &n);
	if (!g_if && find_iface() < 0) { emit("ret %s -100 (stack not loaded)", cmd); return; }
	if (!strcmp(cmd, "init")) {
		if (g_inited) { emit("ret init 0 (already)"); return; }
		int r = g_if->init(&g_cbs, 1);
		g_inited = (r == 0);
		emit("ret init %d", r);
		return;
	}
	if (!strcmp(cmd, "status")) { /* inited conn audio codec */
		emit("ret status %d %d %d %d", g_inited, g_conn_st, g_audio_st, g_codec);
		return;
	}
	if (!strcmp(cmd, "cleanup")) {
		if (g_inited) g_if->cleanup();
		g_inited = 0;
		g_conn_st = g_audio_st = g_codec = 0;
		emit("ret cleanup 0");
		return;
	}
	if (parse_addr(arg, &bd) < 0) { emit("ret %s -101 (bad address)", cmd); return; }
	int r;
	if (!strcmp(cmd, "connect")) r = g_if->connect(&bd);
	else if (!strcmp(cmd, "disconnect")) r = g_if->disconnect(&bd);
	else if (!strcmp(cmd, "audio")) r = g_if->connect_audio(&bd);
	else if (!strcmp(cmd, "noaudio")) r = g_if->disconnect_audio(&bd);
	else if (!strcmp(cmd, "wbs")) r = g_if->configure_wbs(&bd, n);
	else { emit("ret %s -102 (unknown)", cmd); return; }
	emit("ret %s %d", cmd, r);
}

static void *server(void *unused)
{
	(void)unused;
	int s = socket(AF_UNIX, SOCK_STREAM, 0);
	struct sockaddr_un sa = {.sun_family = AF_UNIX};
	strcpy(sa.sun_path, SOCK_PATH);
	unlink(SOCK_PATH);
	if (s < 0 || bind(s, (struct sockaddr *)&sa, sizeof sa) < 0 || listen(s, 1) < 0) {
		emit("hfag: cannot listen on %s: %s", SOCK_PATH, strerror(errno));
		return NULL;
	}
	emit("hfag: loaded in btservice pid %d, listening", (int)getpid());
	for (;;) {
		int c = accept(s, NULL, NULL);
		if (c < 0) continue;
		pthread_mutex_lock(&g_mu);
		if (g_client >= 0) close(g_client);
		g_client = c;
		pthread_mutex_unlock(&g_mu);
		emit("hfag: client attached");
		char buf[256];
		int len = 0;
		for (;;) {
			int r = recv(c, buf + len, sizeof buf - 1 - len, 0);
			if (r <= 0) break;
			len += r;
			buf[len] = 0;
			char *nl;
			while ((nl = strchr(buf, '\n'))) {
				*nl = 0;
				handle(buf);
				len -= nl + 1 - buf;
				memmove(buf, nl + 1, len + 1);
			}
			if (len >= (int)sizeof buf - 1) len = 0;
		}
		emit("hfag: client detached");
		pthread_mutex_lock(&g_mu);
		if (g_client == c) { close(c); g_client = -1; }
		pthread_mutex_unlock(&g_mu);
	}
	return NULL;
}

__attribute__((constructor)) static void hfag_init(void)
{
	char exe[256];
	ssize_t n = readlink("/proc/self/exe", exe, sizeof exe - 1);
	if (n <= 0) return;
	exe[n] = 0;
	if (strcmp(exe, "/usr/bin/btservice") != 0) return;
	g_logfd = open(LOG_PATH, O_WRONLY | O_CREAT | O_APPEND, 0644);
	pthread_t t;
	pthread_attr_t a;
	pthread_attr_init(&a);
	pthread_attr_setdetachstate(&a, PTHREAD_CREATE_DETACHED);
	pthread_create(&t, &a, server, NULL);
}
