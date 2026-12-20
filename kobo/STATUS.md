# reubenOS — status, footguns, unfinished work

Written 2026-11-30 at the end of the session that took this project from "USB
deploy of experiments" to "our app is the Kobo's main UI, synced with a server
and a web reader". Read this before picking the work back up. Device facts
live in `FIELD-NOTES.md`; how things are built lives in `CLAUDE.md`.

One repository, two halves (they were two repositories, `kobo-pkm` and
`listen-later`, until December 2026):

- **`kobo/`** (this directory): the device app, the OS layer, the dev tooling.
  A commit that only touches it deploys nothing.
- **everything else**: the server — sync API, web reader, Instapaper,
  enrichment. A push to `main` that touches it deploys to production.

Secrets are NOT in either repo: the device token is in the Kobo's
`config.cfg`, the Instapaper token is in the server's database, the Anthropic
key is in the server's `.env`. The `/kobo` admin page on the server shows the
device and agent tokens.

---

## 1. What works

### Dev loop (`dev/`)
- `kobod`: a pure-Go ssh agent on the device — key auth, sftp, `kobo.local`
  via mDNS, self-restarting (supervisor), started at boot by a udev rule.
- **ssh over USB**: the same agent speaks ssh on a USB serial gadget whenever
  Nickel is not running, so every `dev` command works with Wi-Fi down. The
  CLI falls back to it automatically.
- `dev run APP`: build → verified push → relaunch in ~1.5s (Nickel stays dead
  between runs). `dev shot` (screenshot), `log`, `status`, `stop`, `config`,
  `battery`, `os …`.
- Pushes are checksummed on the device and synced before being swapped in; a
  build that dies within 5s of launch is rolled back to the previous one.

### reubenOS (`os/`)
- `rcS` is patched (two lines wrapped) so boot runs `boot.sh`, which starts
  our app instead of Nickel. App on screen ~6s after power-on, Wi-Fi ~14s.
- Ways back to stock, all verified on device except the last two: hold a page
  button during boot; two failed boots in a row (crash-loop guard);
  `dev os default nickel`; `dev os uninstall`; a firmware update (rewrites
  rcS); factory reset (recovery partition untouched).
- One supervisor (`session.sh`) for boot / NickelMenu / dev. Clean exit =
  switch to Kobo; crash after a healthy run = relaunch.
- Cold Wi-Fi bring-up without Nickel (`wifi.sh`), clock sync, status LED.

### The app (`app/`, deployed as `listenlater`)
- Runs on the kit runtime: sleep/wake, stall watchdog, battery ledger.
- **Control center** (tap the status bar): Wi-Fi toggle, sleep, switch to
  Kobo, brightness + warmth sliders, battery detail, pen status, sync now,
  layout, restart / power off.
- **Library** synced from the server: articles and books as paragraph blocks
  with headings, lists, quotes and images.
- **Reader**: three fonts, sizes, line spacing, margins (shared with the web
  reader); resumes at the saved position; document menu (layout, contents,
  mark finished, archive); highlights, margin ink.
- Reading position, reading sessions (active time, pages, words), opens and
  finishes are recorded and pushed.
- Index filters (to read / reading / finished / all, kind, length); a
  designed queue cover on the home stack.
- **Immersive reader**: no status bar or running head while reading. A tap on
  the top edge brings both up (status bar → control center, running head →
  document menu); the next page turn puts them away. The footer is one
  hairline that fills as you read plus "page / pages" — the pager's dot
  ladder and "HOLD — UP" hint are not drawn inside a document. The document
  menu has "Back to the queue" (long-pressing a page button still works).
- **Power, measured 2026-11-30** (awake, `current_now`, noisy ±20 mA):
  floor with Wi-Fi off and light off ≈ 25–65 mA; Wi-Fi associated adds
  ≈ 100 mA; frontlight at 10–15% adds ≈ 60–90 mA. The kit loop used to spin
  every 3 ms (3.7% CPU, ≈ 30–40 mA); with `cfg.IdleTickMs` it parks on input
  after 1.5 s of quiet (0.3% CPU). "Wi-Fi kept on" is the big one.
- **Rotation** (deployed, auto-rotate OFF until the sensor is calibrated):
  `rt.SetTurn(k)` turns the canvas in quarter-turns, touches are remapped in
  the kit loop, `kit.Orienter` reports the held pose from the kx122
  accelerometer (raw ABS x/y/z). The driver's events are rare, so the kit polls its sysfs `xyz`
  every 500 ms, and every 120 ms for 1.5 s once the pose moves or the sensor
  raises an event (two matching reads confirm a turn, ≈ 0.25 s). While a turn is
  settling the loop does not light-sleep: dozing between polls used to swallow
  turns, so it took several wiggles. `accel_map` default 1,3,2,0 was calibrated on the device
  (upright = gravity along -y).
  Page-button swap for turns 2 and 3 rests on the same guess. The app
  re-lays out (`App.SetTurn`), landscape caps the text column at 1100 px and
  the contents page shows 3 entries. State in `data/rotation.json`; control
  center "Rotate" tile = follow the device / locked. Notebooks and the deck
  have not been looked at in landscape.
- **Word-anchored ink** (`MarginInk.Pts`): flat wide strokes over text are
  underlines, tied per point to the words of one line and re-wrapped with
  them; everything else is rigid, tied to one word (on text) or to its line
  and the paragraph edge (margins); a stroke written within 2.5 s beside the
  last one shares its anchor so a note moves as one. Old strokes keep the old
  behaviour. A margin note too wide for a narrower margin slides onto the text.
- **Highlights**: a new highlight that touches or overlaps existing ones is
  merged with them (old ones deleted, note kept). A noted highlight always
  has a small raised asterisk after its last word, plus one in the margin
  when the margin is at least 90 px.
- **Reader footer**: tick on the hairline at the next chapter (tap the line
  for all chapter marks); the figure at the right cycles on tap — time left
  in chapter, pages left in chapter, time left in book, pages left in book,
  page of pages (`data/footer.json`). Time uses the server's minutes estimate
  for the document's pace (230 wpm without one). Chapters = book headings of
  level <= 2, any heading in an article.
- **Page-turn refresh** (`Pager.turnRefresh`): quiet (driver auto) for plain
  text; GC16 partial for pages with highlights or ink; full flash for images,
  after the chrome was up, or when the ghost score reaches `ghostBudget` (8;
  quiet +1, clean +3). Decisions that flash are logged as `turn:`. UNTUNED on
  the panel.
- **Pondering deck and notebooks removed** (code and assets; the store's
  ponder functions and the server ops remain, unused). The home loop is now
  dashboard <-> queue cover.
- **Queue rebuilt** (`app/queue.go`; `cover.go` / `index.go` are gone): the
  desk (open documents, "next" = agent suggestions then newest unread, five
  doors), the library grouped by length / type / topic / source
  (`LvlGroups`), and a plain list at 11 rows a page (8 in landscape) with a
  reading-state filter. Footer everywhere but a document is a breadcrumb and
  page count (the dot ladder and "HOLD — UP" are no longer drawn). Topics,
  doc_type, summary and suggestions come from `/api/kobo/sync` (server commit
  6642c8f); until a sync after that deploy, "by type" and "by topic" show one
  "not catalogued" group. Simulator only so far; design reference:
  https://claude.ai/artifact/SdP7UrdzUKor7WSBYpvu7P
- **Server curator** (listen-later `curator.py`, live): one Claude call over
  the whole library + reading signals -> threads (ordered, names kept stable),
  up to 7 "next" with reasons (stored as agent suggestions), up to 8 prune
  proposals, a note. Runs in the background after a device sync (min gap 3 h;
  when something changed, or daily) or `POST /api/kobo/curator/run`; status
  at `GET /api/kobo/curator`. Results ride in `/api/kobo/sync`
  (`threads` per document, `curator`, `suggestions`). First real runs:
  45 documents -> 8 threads, 7 next, 4 prune, ~9.5k tokens in / 1.7k out.
  Nothing is archived by the server: the device's "Review to drop" screen
  sends `archive` (Drop) or a `keep` event the curator honours.
- **Device side of the curator**: "Threads" door (falls back to shared topic
  tags before the first run), the note on the desk, "Review to drop"
  (`LvlPrune`). Sync must not delete `suggestions.json` / `curator.json`.
- **External keyboards** (`kit/keyboard_linux.go`): while Bluetooth is on,
  new `/dev/input/event*` keyboards are grabbed and their keys delivered via
  `App.TypeKey` — into the text note editor (Enter saves, Esc cancels), else
  arrows / space / page keys turn pages. With a keyboard connected a new note
  opens typed. US layout only. NOT tested with a real keyboard.
- **Bluetooth audio**: mtkbtd is A2DP source + AVRCP + HID host only — **no
  HFP/HSP, so no microphone over Bluetooth with this stack**. Playback goes
  through its BlueALSA interface (`/org/bluealsa`, `Manager1.GetPCMs`,
  `PCM1.Open` -> two fds); the panel's "Test sound" writes a three-note chime.
  NOT tested with real headphones.
- **No ambient light sensor found**: I2C holds only the EPD PMICs (jd9930,
  sy7636), the frontlight driver (lm3630a), the PMIC (bd71828), the touch
  controller and the accelerometer; nothing in sysfs, dmesg or the device
  tree. Nickel's binary contains AmbientLightManager, but that code is shared
  with models that have one. Not excluded: a photodiode on one of the SoC's
  ADC channels (untested).
- **Chapter list**: tap the reader's footer line. Read / reading / ahead per
  chapter, counts of highlights, notes and pen marks, tap to jump.
- **Margin notes make room**: a note whose stroke reaches further out than
  this layout's margin pushes its paragraph in (auto tab stops, text column
  never under 520 px).
- **Sleep/wake, 2026-12-02**: state-extended `1` was tried for a night and
  dropped — after one such suspend the Wi-Fi chip scans forever and joins
  nothing until a reboot (power-cycling `/dev/wmtWifi` and restarting the
  daemons does not help). Back on `0`, with the wake source read from
  `/sys/power/pm_wakeup_irq` + `/proc/interrupts` (45 kx122 tilt, 48 elan
  touch, 58 Hall cover, 90 PMIC power key/RTC): a tilt or touch wake goes
  straight back down. Also from the logs: the first `mem` write is refused
  (EPERM) nearly every time and taken on the retry; the write sometimes
  returns nil at once with no wake irq (retried now). Cover position is read
  with EVIOCGKEY. Untested on hardware: the wake filter, the cover logic, the
  RTC alarm. A hard reset with a page button held triggered a factory restore
  — do not use button-holds at boot until the combination is known.
- **Sleep goes deep after 30 min, 2026-12-08 (untested on the device):**
  with the gauge read right (`unstaleWakes`), a whole night in the
  state-extended `0` sleep drew 13-14 mA every night since 2 Dec (~16% a
  day); the 5.3 mA "baseline" was the gauge not counting in sleep. A sleep
  now starts shallow (page buttons, tilt and touch still armed) and, once it
  has lasted `kit.DeepSleepAfter` (control centre → Wakes to sync → change:
  10 min / 30 min / 2 h / never), the RTC wakes it for a moment and it goes
  down with state-extended `1`: power button, cover and the alarm only. The
  2 Dec deaf-radio night on `1` is believed to be the CONSYS core left
  powered (fixed 3 Dec); if a radio comes back deaf after a deep sleep, the
  app turns deep sleep off by itself and says why in that sheet. To check:
  the log's "going deep" line, Wi-Fi after the 01:00 sync, and the Battery
  page's Asleep mA after a night.
- **Factory resets, 2026-12 (twice): an empty battery, no clean shutdown.**
  Once after a forced power-off (long power press), once after days asleep in
  a bag. Both came back on the 4.39 recovery firmware with the onboard
  partition formatted (all logs gone). The app had no low-battery handling:
  Nickel powers the Kobo off when the battery runs low, the app only ever
  slept, so it ran the cell flat and browned out. The Libra Colour's manual
  factory reset is a page button held while powering on from off (Kobo help
  article 18259230340887), easy for a bag to press on a dead Kobo being
  power-cycled by its PMIC. Fix (`kit/lowbatt_linux.go`): off the charger at
  ≤3 % (with the voltage agreeing) or under 3.50 V, the app paints "Battery
  empty" and runs `poweroff`; asleep it wakes at least every 6 h (1 h under
  15 %) to check. Untested on the device: the thresholds against the gauge
  near empty, and the RTC check wake. Restore after a reset: stage a
  KoboRoot.tgz with NickelMenu + nm-heal + kobod's boot hook, eject, join
  Wi-Fi, then `dev run listenlater` and `dev os install`.
- **Wake from sleep** repaints before reviving Wi-Fi (now in a goroutine).
- **Light sleep** (`cfg.LightSleepSec`, 4 s under reubenOS; `light_sleep_sec
  = 0` in config.cfg turns it off): after 4 s without input on any screen
  with nothing open, the kit suspends (`mem`, state-extended 0) and the
  touchscreen, pen, page buttons, tilt sensor or power button wake it; the
  screen keeps its image and the frontlight stays on. Verified on the device:
  dozes of 59 s ending on the RTC, taps wake it and the waking tap is
  delivered. It wakes at least once a minute (clock, housekeeping) and in
  time for the sleep-screen auto-sleep. NOT done while charging, with Wi-Fi
  up ("Wi-Fi kept on" disables it entirely) or with Bluetooth on. The kernel
  refuses for a few seconds after a screen update ("xon off timer pending");
  the loop retries every 2 s. Battery saving NOT measured yet. Everything
  that measures elapsed time across a doze must use wall-clock time
  (`wallNow()`): Go's monotonic clock stops in suspend. Anything else on the
  device (ssh agent, shell `sleep`) is frozen too — a detached script's
  `sleep 150` took ten minutes.
- **Bluetooth panel** (control center → Bluetooth; `app/bt*.go`, godbus):
  on/off, scan, paired/nearby lists, pair (+trust +connect), connect,
  disconnect, forget, and a pairing agent that shows PIN prompts. Verified on
  the device via `listenlater bttest` over ssh: power on (0.7 s), scan (40
  devices), power off. Pairing, the agent, HID keyboards reaching the app and
  audio are NOT tested. A paired keyboard is not read by the app yet.
- **Page swipe**: a finger swipe sideways turns the page at every level of
  the pager (left = on, right = back). Fingers only.
- **Highlights**: drawn as one band per line (no seams between words). A tap
  on a highlight — finger or pen — opens the note for the whole highlight; a
  tap with the side button held opens its menu (colour, note, remove). A
  highlight with a note has an asterisk in the margin beside its first line.
- **Pen writes anywhere** in the reader, over the text as well as beside it;
  a finger only taps (the kit now reports pen vs finger as `Touch.Pen`).
  Highlighting needs the side button. Tapping an existing highlight opens the
  colour / note menu for it (or its note).
- **Headings by level** (part 1.5×, chapter 1.25×, section 1.1× body size); a
  short unpunctuated line directly under a heading is treated as its subtitle.
  A book chapter opens on a new page only if the current page is at least
  half used; otherwise it follows on after a wide gap.
- **Pen side button, two modes** by where the stroke starts. *On a word*:
  drag across text and it is highlighted on release in the last colour used,
  no menu. *Beside the text*: a sideways swipe pushes that paragraph's left
  or right edge in by one tab stop (84px) — left half of the screen works
  the left edge, right half the right edge; swipe the other way to pull it
  back. The text column itself is centred, with even margins. Stored per paragraph (`shifts.json`, op
  `para-margin`).
- **Margin ink is anchored to its line**: a stroke that starts beside the
  text (not on a word) is ink, tied to the first word of the nearest line, so
  it follows the text through re-layout. There is no fixed gutter any more.
- **Eraser end**: rubs out margin ink it passes over; a tap on a highlight
  removes the highlight; also erases notebook ink.
- **Books**: chapter headings (level 1–2) start a new page.
- **Auto-sleep**: suspends after 10 idle minutes (`auto_sleep_min` in
  `config.cfg`; kit default is off, the app turns it on under reubenOS).
  Never while charging (the 10-minute sleep on charge is a pretence: FEATURES DEV-06).
- **Agent-native server + home feed** (listen-later `pkm/`, `docs/AGENT-NATIVE.md`;
  device: `app/feed.go`, `app/notes.go`). The home screen is a feed of cards
  the server composes from what agents write (brief, list, agenda, document,
  quote, question; unknown kinds fall back to title + text). Ticks, answers,
  dismissals and opens go back as `card-action` ops. Agent notes arrive with
  the annotations (`kind: note`), are kept in `library/agent-notes.json`, drawn
  as a dashed underline + margin diamond, opened by a tap, answered with
  `reply` ops; the document menu lists them all. Documents an agent sent show
  "from X, expires in N h" and have a Keep item in the document menu. Verified
  on device: the live feed (the curator's brief) draws after a sync. NOT yet
  exercised with real data: every card kind other than brief, card actions
  reaching an agent, agent notes, expiry labels.
- **Dictation** (`app/mic*.go`, listen-later `voice.py`, `experiments/btmic/`):
  a mic key on the keyboard; audio from a Bluetooth hands-free microphone via
  an injected gateway role (libhfag in btservice) and a kernel module
  (btcvsd.ko -> /dev/btcvsd), relayed in chunks, transcribed on the server.
  Capture + decode proven end to end with a silent clip; the helper the app
  drives (`micd.sh`, `hfmic --serve`) is still being built, so the key does
  not appear yet. Full sleep switches Bluetooth off and waking restores it.
- **Wi-Fi networks panel** (`app/wifi.go`, backend `app/wifi_device.go`): the
  control center's Wi-Fi tile opens it. Scan, join (password on the on-screen
  keyboard, which gained a symbols layer), forget, and the "keep on 4 h"
  toggle that used to be the tile itself. It drives wpa_supplicant through
  `wpa_cli` with Nickel's own `wpa_supplicant.conf`, so networks are shared
  with Kobo mode. A failed join removes the attempt and goes back to the
  network that was in use (verified on device with a made-up network). After
  a join every saved network is left enabled (Nickel leaves only one), so the
  radio picks whichever known network is in range. Not supported: username
  logins (eduroam), WEP, hidden networks, sign-in pages. WPA3-only is written
  but untested. `listenlater wifitest [bogus]` over ssh exercises the backend.
  **Joining a real new network has not been tried yet.**
  **The deaf radio, 2026-12-02 (cause found in the log, fix untested on the
  device):** the panel listed no network at all and joins got no answer
  until a restart. "Is the radio on" was judged by operstate, which reads
  down for a radio that is powered but has joined nothing (a place with no
  saved network). From 15:39 the chip was in that state: the policy never
  dropped it (it only drops a joined radio), light sleep dozed over it some
  fifty times and full sleep did not power it down first. By 15:51 the
  supplicant sat in SCANNING for good. Sleep and the policy now go by
  `kit.WifiPowered()` (the interface's up flag). This is very likely what
  the state-extended `1` night was really about, too. Also: a scan that
  hears nothing logs `SCAN HEARD NOTHING` with the supplicant state, the
  processes and the kernel's wlan/wmt lines; the panel then says the radio
  is probably stuck instead of "not in range"; the scan waits for results
  (up to 12 s, asking again) instead of reading them after a fixed 4 s.
  **The deaf radio again, 2026-12-03 (cause narrowed, fix not yet seen
  curing a deaf chip):** the powered-radio fix held, and the chip went deaf
  anyway after a clean full sleep (radio down first, 32 min asleep). Both
  deaf episodes on record (12-02 15:06, 12-03 19:47) were the first full
  sleep of a session **started from Kobo mode**, i.e. running on the radio,
  driver state and daemons Nickel had raised; radios the app raised itself
  came back from dozens of sleeps, up to 8 h. Power-cycling `/dev/wmtWifi`
  and fresh daemons never cleared it; **reloading `wlan_drv_gen4m` does
  work cleanly** (6 s on a healthy chip; whether it cures a deaf one is the
  thing still to see). Now: at launch a radio without the `wifi-ours` mark
  is reloaded and raised our way (`wifiAdopt`); a bring-up whose scan hears
  nothing after the power-cycle reloads the driver (`wifiReload`); every
  shell and `wpa_cli` call on the radio path has a timeout, and a watchdog
  (`wifiWatchdog`, 150 s) frees a stuck up/down, logs every process stuck
  in the kernel (`wifi: stuck:`) and powers the chip down so the next use
  starts clean. Also fixed from the same log: a cover shut with the cable in
  (suspend EPERM ×20) woke the app every 30 s, which raised the radio, then
  the still-shut cover powered it down mid-bring-up (supplicant left
  `INTERFACE_DISABLED`). The kit now holds the sleep screen and retries each
  minute instead of waking, and sleep waits for a radio up/down in flight
  (`kit.RadioUser`). Logs of the episode: `dev/.state/wifi-hang-20261203/`.
  **Later the same evening: the real cause, the chip core never powered
  down.** Our own radios went deaf too (21:07, after one 4 s doze), and
  neither a power-cycle nor the driver reload cured it. `echo 0 >
  /dev/wmtWifi` only switches the Wi-Fi *function* off; the chip core
  (CONSYS) stays powered while any WMT function holds it, and the cold start
  (Nickel's sequence, copied into `wifi.sh`) leaves the loopback function on
  (`7 9 1` → `lpbk:2` in `wmt_core_dump_func_state`). So the core rode
  through every suspend half-on, and every "power-cycle" left it up.
  `echo '7 9 0'` with Wi-Fi off powers it down (`CONSYS-HW-PWR-OFF`); the
  next `echo 1 > /dev/wmtWifi` powers it up from scratch and joins in
  seconds (verified on the device). Every way down now does this
  (`radioOff`, and `kit` before a suspend); the driver reload stays as a
  last resort. Also: `pkill -0 dhcpcd` matched Kobo mode's `dhcpcd-dbus`,
  so no DHCP client was started and a joined radio had no address
  ("lookup … on [::1]:53"); exact `pidof` now. **Not yet seen: a night of
  sleeps with the core going down each time.**
- **The nib** (`app/nib.go`, FEATURES INK-04): ink is as wide as pressure and
  speed make it, the width stored with every point (`[x, y, w]`, old points
  read as the old single width), one renderer for live and redrawn ink. The
  constants are first guesses: **not yet seen on the device and not tuned
  against real handwriting.** To tune: `touch pen-trace.on` beside the binary
  (records every pen event with the digitizer's own time to `pen-trace.txt`),
  write, pull the file, `build/ll-sim inkbench pen-trace.txt out.png` (draws
  it with the current nib, grey and 1-bit, and prints the pressure, speed and
  sample-gap distributions). Known gaps: the note view still drops strokes of
  1–2 samples (dots on i, full stops); the web reader draws one width.
- **Wi-Fi policy** (`app/wifipolicy.go`): the radio is off by default and
  raised only for a sync (launch, a wake after 30+ minutes, "Sync now"), then
  dropped 90s later. The Wi-Fi panel toggles "kept on" for
  4 hours (development: ssh needs it), with a warning in the panel and
  "wifi kept on" in the status bar while it lasts. With the radio down, the
  USB cable is the dev channel.
- **Frontlight without looking**: swipe up or down along the left edge
  (64px strip) to raise or lower the light. There is no ambient light sensor.

### Server (listen-later)
- `kobo_sync.py`: the one API every client uses — queue, article blocks,
  images, push of annotations/events/progress/archive, shared layout
  settings, stats, EPUB upload (`?replace=<id>` re-imports in place).
- `reader_web.py` + `templates/reader.html`: the web reader at `/read`
  (library, paginated/scroll reader, highlights, progress, sessions, stats,
  upload, home-screen install).
- `instapaper_sync.py`: Instapaper's official v2 API with a personal access
  token. Imports unread bookmarks, links bookmarks that point at documents
  hosted here, mirrors archive state both ways. Automatic (≤ every 20 min, on
  client syncs).
- `enrich.py`: per document, once — duplicate detection (no model), and one
  Claude call for a catalogue entry (title fix, author, summary, topics,
  type, difficulty, garbled flag). Needs `ANTHROPIC_API_KEY`.
- `agent_api.py`: a read-only library for an external reading agent with its
  own token (documents + catalogue + engagement facts + reading habits +
  highlights + plain text per document), and a suggestions channel back.
- Nothing expires. Opens, sessions, finishes are events; pruning is meant to
  be a deliberate (agent-assisted) act.

### The data model worth remembering
- A reading **position is a block index (+ word)**, never a page or scroll
  offset. It means the same thing at any font size on any client.
- A **highlight is an inclusive global word range**, counting the
  whitespace-separated words of every non-image block in order.
- Device paragraph N **is** server block N. Nothing may be dropped or merged
  between the two.
- The device writes one file per mutation into `data/queue/`; the server
  replies with the ids it stored and only those are deleted. Ops are
  idempotent by id.

---

## 2. Footguns (each one cost time today)

### Device / OS
- **Cold Wi-Fi needs Nickel's exact sequence**: `insmod wmt_drv` →
  `wmt_loader` → `wmt_launcher` → the other modules → the `wmt_dbg` poke →
  `echo 1 > /dev/wmtWifi`. Skipping `wmt_loader` resets the device seconds
  after boot. (The crash-loop guard caught it.)
- **Never hand a radio we started to a freshly launched Nickel.** It worked
  once and twice left the chip's Bluetooth side in a reset loop (load 7,
  Wi-Fi menu hung, password re-prompt). From an app-booted device, "switch to
  Kobo" is now a one-shot **reboot** into Nickel (`nickel-once` flag). A
  Nickel that was merely killed by a takeover can still be restarted in place
  — its own radio processes are left running.
- **`echo 0 > /dev/wmtWifi` does not power the chip down.** The loopback
  function the cold start turns on keeps the core up; `echo 0xDB9DB9` then
  `echo '7 9 0'` into `/proc/driver/wmt_dbg` releases it. `cat` the func
  state from dmesg (`wmt_core_dump_func_state`) to see what holds it.
- **Reload the Wi-Fi driver, never the WMT core.** `rmmod wlan_drv_gen4m`
  + `insmod` is clean; unloading `wmt_drv` (with `wmt_chrdev_wifi`,
  `wmt_cdev_bt`, `wmt_launcher`) to redo the cold start reset the device.
- **Two `wmt_launcher` processes** = `WMT_open … -EIO` every 2s and no Wi-Fi.
- **A Nickel started from ssh/udev has no environment** (dbus session
  address, `NICKEL_HOME`, `WIFI_MODULE`…). `nickel.sh` restores it from
  `/tmp/reubenos/nickel.env`, captured from rcS or from the live Nickel.
- **The status LED blinks forever by default** (kernel trigger `timer`).
  `session.sh` sets it to charging-or-full.
- **FAT loses unsynced writes on a hard power-off.** A half-written app binary
  segfaulted at boot and dropped the device into Nickel. Hence verified,
  synced, atomic pushes and the rollback.
- **Three taps in a top corner used to quit the app** — and the status bar is
  in the top corners. Under reubenOS it is six taps, top-left only; the status
  bar's tap target also extends 30px below the drawn bar.
- **A sync right after boot is slow** when documents changed: every figure is
  re-requested (most are decorative 404s, remembered as empty `.dat` files).
- macOS has **no RNDIS driver** (no USB networking); the Mac may show an
  "Allow accessory" prompt the first time the serial gadget appears. A stale
  shell left on `/dev/ttyGS0` by an older agent eats the ssh handshake.
- The device has **no sound card at all** (`/proc/asound/cards` is empty): no
  microphone, no speaker. Bluetooth is run by Nickel's own daemons and is
  unavailable in app mode.
- The **Kobo Stylus 2 reports no charge level**, at most a low/ok signal, and
  that signal is **not decoded**: on 2026-12-02 the pen's light flashed red
  and the control centre showed nothing. Candidates, all now recorded and
  shown raw on the control centre's pen line: keys 41/42 (never seen), the
  axes 41/42, and key 236 — read so far as "pen in range", but 236 is Linux's
  `KEY_BATTERY`. Next time the pen is low, read that line and the log
  (`pen aux axis`, `PEN BATTERY KEY`) against a charged pen.
- zsh: `GID` is a read-only-ish special variable; a script that assigns a
  UUID to it dies with "bad math expression". (Also `UID`, `EUID`, `status`.)
- A foreground `sleep` in a chained shell command is blocked by the harness
  and makes the chain report failure. `[ … ] && cmd` as the last line of a
  `case` arm returns 1 when the test is false.

### Server
- **Every push to `main` that touches anything outside `kobo/` deploys to production**, and the
  deploy lags the push by several minutes: the server watches the registry
  and pulls the new image itself (there is no deploy workflow), so a green
  build is not proof it is serving. Probing "is the new version live?"
  with a request that has side effects on the *old* version creates mess (a
  duplicate book, here). Make the request self-cleaning instead (check the reply, undo if the
  old version answered).
- **SQLite is shared by two web workers, the download worker and background
  threads.** Opening a write transaction and then doing anything that writes
  on another connection (parsing a document writes the parse cache) is a
  self-deadlock: "database is locked" for everyone. Resolve first, then open
  the writing connection. Connections now wait 30s.
- **Bumping the parser version re-fingerprints every document**, so every
  client re-fetches everything and enrichment re-runs.
- **Instapaper's website is a JavaScript app**; the list pages are empty
  shells. Use the official v2 API (`/api/2/…`, bearer token from the user's
  own application under instapaper.com/developers). Its terms: parsed text is
  for showing the article to the person who saved it — not for redistribution
  or building a corpus.
- The **Kobo's built-in Instapaper reader never reports progress back** to
  Instapaper; positions were imported once from a copy of Nickel's database
  (`POST /api/kobo/instapaper/progress`). **Never edit
  `KoboReader.sqlite` in place** — copy it off and read the copy.
- **DRM**: library loans and Kobo-store books cannot be opened in our reader
  and will not be made to. They stay in Kobo mode.
- Model IDs and API shapes: enrichment uses `claude-opus-5-5` with structured
  output and server-side fallbacks. It was written without a key to test
  against; the first real calls happened in production.

---

## 3. Unfinished / untested

### Never exercised on the device
- **Reactive instants** (INST-02, 2026-12-20): simulator and Go tests only.
  The ARM build was not run in that session. On the device check: pen hover and
  side-button events reach `Article.Touch` (`TouchHover`), DU on accent blue,
  the 350 ms settle (GC16 partial) and the colour refresh on pages with
  charts, slider feel at 110 ms, and that a sync fetches spec and images.
- **Instants** (INST-01, 2026-12-19): hardware verdict 2026-12-19: instants
  work and the awake both-buttons chord works (awake button behaviour is
  frozen: do not change it). **Chord from sleep** failed: one button wakes and
  the wake swallows its press. Fix, unverified on the device: a 4-second wake
  window (`app/chord.go`, `kit.Waker`): the kernel's held-button state at wake
  seeds the chord, and an orphan release (its press drained) completes it.
  Check on the device: wake by holding one page button, tap the other within
  4 s → "Fetching instants…". `dev log` shows `keys: woke, page buttons down
  per kernel: [...]` and `keys: wake+NNNms code=… press=…`: the first line
  says whether the kernel still reports the waking button (rule 1) or not
  (rule 2 then does the work); if neither fires, those lines are the real
  wake key-event facts, and the next step is in `kit/app_linux.go`
  (`drainInput` after wake). The device was unreachable when this was written
  and the ARM build was not run in that session (`GOARCH=arm go vet`). Still
  to see on the device: the ribbon's size and place; the swallowtail on e-ink.
- **Eraser, margin push, anchored ink, chapter page breaks**: simulator only.
  The eraser relies on the kit reporting `Touch.Eraser` for the pen's tail
  (key 331), which the field notes say works but this app had never used.
  Every margin push re-paginates the whole document (slow on a long book).
- **Auto-sleep, the Wi-Fi policy dropping the radio, and the edge swipe**
  were built last and pushed with Wi-Fi "kept on"; none has been watched
  working. The first auto-sleep will also be the first suspend as the main OS.
- **Sleep/wake as the main OS** (the device was on USB all session; the kit
  will not suspend while charging). This also gates all battery numbers — the
  ledger has no discharging data yet.
- **Wall-charger behaviour** (the app should now only exit for a computer).
- **Control center, document menu, layout panel, filters, queue cover**: all
  verified in the simulator and by screenshot, none by an actual tap session.
- **Opening a 215,000-word book** on the device: pagination lays out the
  whole book at once. Likely needs per-chapter layout.
- **Archiving from our side to Instapaper** (the move endpoint has not been
  called for real).
- The **reboot path for switch-to-Kobo** and the **LED trigger at boot**
  (applied live; not yet seen across a restart).

### Known gaps
- Bluetooth in app mode; a pen battery reading; justified text on e-ink;
  bold/italic inside paragraphs (dropped at ingest); image captions.
- Highlights deleted on one client are not removed from the others. Margin
  ink and pen notes do not sync down at all (they are page-positioned).
- Archived documents cannot be listed or restored; "finished" cannot be unset.
- The web reader has only been tested in a headless desktop browser. On a real
  iPhone the highlight menu appeared but colours did nothing; a fix (act on
  touch release) is deployed and **unconfirmed**.
- Agent suggestions are stored but shown nowhere. Catalogue topics are not
  used for filtering. Instapaper likes/tags are stored, not displayed.
- Reading stats exist on the web only, not on the Kobo.
- The dashboard is still mock data (calendar, todos, weather, highlight loop).
- Kit `sim` has no test for the OS scripts; `os/*.sh` are only tested on the
  device.
- `experiments/riddle` and `experiments/unclench` have not been run since the
  kit changes (they compile).

### Decided, not built
- **Notes** (next): needs architecture. The device has no microphone, so a
  "voice keyboard" means the phone records and the server transcribes, with
  the note appearing on the Kobo at its next sync — or pen notes transcribed
  by Claude on the server (strokes are already captured and pushed).
- **Handwriting to text, pen-mark commands, glosses** (Claude, server side).
- **Obsidian export** (one-way, from the server's database).
- **Simple native todos**, and the real dashboard (Google Calendar).
- **Library loans**: show them in our library and hand off to Nickel for
  reading; possibly browse/borrow through Libby's unofficial API.
- A tidy redesign of the whole home stack.
- A proper "home" for the agent: suggestions on the Kobo and web home screens,
  a finish/archive prompt ("more like this / less like this").

### Housekeeping
- The Kobo code is in this repository under `kobo/`; the old `kobo-pkm` repository and its `reubenos` branch are history.
- The Instapaper consumer secret and access token were shown in screenshots in
  the chat; regenerate the token if that transcript is ever shared.
- `oddessy.mp4` and `experiments/odyssey/assets` are large and ignored /
  untracked by design.
