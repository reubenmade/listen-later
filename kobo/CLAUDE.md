# The Kobo app (`kobo/`) — Claude Code context

This directory was the `kobo-pkm` repository; it now lives in the listen-later
repository beside the server it talks to. Paths below are relative to `kobo/`.
A commit that only touches `kobo/` does not deploy the server; see the root
`CLAUDE.md`.

Native Go apps for a **Kobo Libra Colour** e-reader: a reading/annotation POC
(`app/`) and a series of pen-interaction experiments (`experiments/`). Everything
is a single static ARM binary that takes over the device (framebuffer + input),
launched from NickelMenu, restoring stock Nickel on exit.

## Read these first

- **`DESIGN.md`** — how it should *feel*: the north star (a well-loved,
  well-kept Moleskine), the principles behind the organic highlighter and the
  nib, and the backlog of soul not yet built. Read it before changing
  anything a person sees or touches.
- **`STATUS.md`** — where the project stands: what works, the footguns that
  cost time, and what is unfinished or untested. Start here.
- **`FIELD-NOTES.md`** — every hard-won device fact (display driver, waveforms,
  stylus protocol, suspend ritual, NickelMenu hazards). If something about the
  hardware surprises you, the answer is almost certainly already in here.
- **`INTERACTION-PATTERNS.md`** — the navigation model and the interaction ideas
  (Ponderings, margin-boosting, gloss cards) and how to build them.
- **`ARCHITECTURE.md`** — where notes/annotations should live (device vs
  listen-later server vs PKM vault).

## Layout

```
kit/                     shared infra — the layer new experiments build on
  draw.go   text.go   ink.go   bbox.go   config.go   display.go   (portable)
  fb_linux.go   input_linux.go   power_linux.go   app_linux.go     (device)
  sim.go                                                            (-tags sim)
  scripts/  run.sh.tmpl  restart-nickel.sh.tmpl                     (takeover)
experiments/
  tangle/   Bret Victor Tangle-style reactive docs (pen-scrub) — uses kit
  unclench/ howtounclench.com as a native reader: block-document (proto-DSL),
            highlights/notes/ink, native interactive figures — uses kit
  riddle/   Tom Riddle diary port (own module, predates kit)
app/         reading/annotation POC (own module, predates kit)
dev/         the ssh dev loop: `dev` CLI (Mac) + kobod agent (device) — own module
vendor/      fbink/fbdepth binaries + NickelMenu installers (incl. boot-heal)
```

`kit/` is the Go module `github.com/reubenmade/kobo-pkm/kit` (the name is
historical; nothing fetches it). `app/`, `dev/` and each experiment have their
**own** go.mod and reach the kit through a relative `replace`, so there is no
module at the top of `kobo/`: run `go` from inside `app/`, `kit/`, `dev/` or
an experiment. New experiments should import the kit.

## The kit (`kit/`)

The best-of device + drawing layer, extracted from `app/` and `riddle`. A new
experiment implements one interface and gets the whole takeover loop for free:

```go
type Handler interface {
    Start()                    // first paint
    Touch(t kit.Touch)         // pen/finger (pressure-gated; .Button = pen side btn)
    Key(code int)              // physical buttons (193/194 = page turn)
    Step()                     // per-tick, for animation
    SleepScreen(c *image.RGBA) // drawn before suspend
    ExitScreen(c *image.RGBA)  // the "app closed" splash
}
kit.Run(cfg, base, func(rt *kit.Runtime) Handler { ... })
```

`kit.Run` owns: framebuffer open, input grab, the accelerometer drain, the stall
watchdog, corner-exit (3 taps top corner), USB-connect exit, power-button/cover
→ suspend, and the Nickel-safe exit splash. Handlers draw into `rt.Canvas()` and
call `rt.Refresh(rect, mode)` themselves (partial refreshes are the whole game on
e-ink — see below). Suspend save/restore is automatic; the handler only paints
the sleep screen.

What lives in the kit:
- **Display** — `RefreshMode` (Fast=DU, Auto, Full=GC16 flash, Pen=A2 force),
  the hwtcon 36-byte ioctl, RGBA→panel blit with rotation.
- **Input** — full MT-slot evdev parse; **contact is pressure-gated, never
  BTN_TOUCH**; hover streams as `TouchHover`; pen side button → `Touch.Button`;
  `KeyReader` for physical buttons.
- **Power** — the MTK suspend ritual (wifi down, `state-extended`, disarm
  autosleep, blocking `mem` write whose return IS the wake signal), frontlight,
  charging guard. Don't reinvent this; it cost days.
- **Draw** — mono primitives, `BBox` dirty-region, `Ink` pen-stroke capture /
  erase / dissolve.
- **Text** — legible Go-font faces (`kit.Body/H1/Bold/...`) + word layout, for
  reactive prose. (riddle's Dancing-Script handwriting rendering stayed in
  riddle; it's reply-animation, not a general primitive.)
- **Config** — device/calibration/sleep keys, plus a `cfg.Extra` map for
  experiment-specific keys parsed from the same `config.cfg`.
- **Sim** — `-tags sim` renders to PNGs. **Build every state in the sim before
  touching hardware** — it caught nearly every bug; on-device debugging is a
  slow plug/eject/launch cycle.

## Golden rules (all earned the hard way — details in FIELD-NOTES.md)

- **Never issue an e-ink update per input event.** Draw into the canvas freely;
  Refresh a bounded rect ≤16 Hz with DU/A2; one Auto/Full settling pass on
  gesture end. Unthrottled refreshes queue *seconds* of latency.
- **Contact = pressure ≥ threshold.** The elan holds BTN_TOUCH and keeps the
  tracking ID alive while the pen merely hovers.
- **Never SIGSTOP nickel** (watchdog reboot). The takeover *kills* it and
  restarts it on exit — `run.sh` + `restart-nickel.sh` handle the NickelMenu
  failsafe race; don't kill nickel within ~20s of a Nickel start.
- **Never suspend (light or full) with the Wi-Fi chip powered** — joined or
  not; go by `kit.WifiPowered()`, not operstate. It leaves the radio deaf
  until a restart.
- **Wi-Fi off means the chip core off too** (`radioOff`): `echo 0 >
  /dev/wmtWifi` alone leaves CONSYS powered by the loopback function, and a
  half-on core through a suspend is the deaf radio. Never unload `wmt_drv`
  (it resets the device); `wlan_drv_gen4m` reloads safely.
- **Suspend only when not charging, wifi down first**, and trust the blocking
  `mem` write's return, not any success counter (this kernel has none).
- **FAT loses unsynced writes on a hard restart** — the log is fsync'd every 2s
  and is the only debugger. A wedge with input grabbed looks like a kernel hang.

## Over-the-air updates (no ssh, no Mac)

`./dev/dev publish listenlater` signs a build and leaves it on the server; the
device pulls it at sync and offers "install" (`app/update.go`). GitHub Actions
does the same on every push to `main` touching `app/`, `kit/` or
`dev/publish/` (`.github/workflows/kobo-build.yml`), once `./dev/dev
ci-secrets` has given it the key (`KOBO_UPDATE_KEY`, hex seed), device token
and server. The workflow refuses a key whose public half isn't the
`updatePubKey` in `app/update.go`.

## Deploy loop (device) — ssh over Wi-Fi, the default

`dev/kobod` is a pure-Go ssh server (shell/exec/sftp, key auth, answers to
`kobo.local`) started on the device from NickelMenu → **Dev SSH**. `dev/dev`
drives it:

```
./dev/dev run tangle        # build → push → (re)launch. -f follows the log
./dev/dev shot              # framebuffer → dev/.state/shot.png (look at the screen remotely)
./dev/dev log | status | stop | ssh [cmd]
```

The first `run` takes over from Nickel (Wi-Fi blips while the chip
power-cycles); after that Nickel stays dead and each `run` is swap-binary +
relaunch (`dev/device/devrun.sh` supervises; SIGHUP = kit's no-splash quick
exit). The session ends — Nickel restarts — when the app exits on its own or on
`./dev/dev stop`. Assets ship via an optional per-app `deploy.files` manifest,
only when changed. One-time install over USB: `./dev/dev setup`, eject, tap
**Dev SSH**. Wi-Fi drops when Nickel idles: toggle **Dev Wi-Fi stay-on** in
NickelMenu. The takeover block in `devrun.sh` mirrors `kit/scripts/run.sh.tmpl`
— change them together.

## reubenOS — our app as the device's main UI (`os/`)

The tail of `/etc/init.d/rcS` (the two lines that start Nickel) is wrapped by
`os/patch-rcs.sh` to call `/usr/local/reubenos/boot.sh` first. Nickel is never
modified and stays one tap away.

- `boot.sh` — selector. Starts the app unless: default is `nickel`, the binary
  is missing, **a page button is held at boot**, or the app failed to survive
  60s on **2 boots running** (sticky until a healthy session). Anything but a
  clean "started" falls through to the stock Nickel lines.
- `session.sh` — the one supervisor for boot / NickelMenu "reubenOS" /
  `dev run`. App exits 0 → Nickel starts ("switch to Kobo"); crash after a
  healthy run → relaunch; early/repeated crash → Nickel.
- `nickel.sh` — starts Nickel with the environment rcS would have given it
  (saved to `/tmp/reubenos/nickel.env`; without it a Nickel started from ssh
  has no dbus address / NICKEL_HOME).
- `wifi.sh` — brings Wi-Fi up with Nickel dead, including the cold-boot case
  where the MediaTek modules were never loaded.
- The default app is `app/` (deployed as `listenlater`), which now runs on
  `kit.Run` like the experiments — sleep/wake, watchdog, corner-exit for free.
  `REUBENOS=1` in its env disables the dead-man timer.

```
./dev/dev os install            # scripts + rcS hook (default stays nickel)
./dev/dev os trial              # reboot into the app; auto-reverts if unreachable
./dev/dev os default app|nickel
./dev/dev os status | uninstall
```

Ways back to stock, mildest first: exit in the app → Nickel; hold a page
button during boot (**press power, let go, then hold the page button**: a page
button held *while* power is held from off is the Libra Colour's factory-reset
combo); `dev os default nickel`; two failed boots; a firmware
update (rewrites rcS); factory reset (recovery partition, untouched).

## Sync with listen-later (the backend)

The server is the rest of this repository, one directory up (Flask + SQLite,
deployed by pushing `main` when anything outside `kobo/` changed). Its `kobo_sync.py` is the only thing the device talks
to; the device side is `app/sync.go` + `app/library.go`.

- **Pull**: `GET /api/kobo/sync` lists the queue with content hashes; changed
  articles are fetched as paragraph **blocks** (`/api/kobo/articles/<id>`), never
  HTML. Device paragraph N == server block N — annotations address paragraphs
  by index, so `blockPara` must never drop or merge a block.
- **Push**: every file in `data/queue/` (written by `Store`) is one op; the
  server replies with the ids it stored and only those files are deleted.
  Rejected ops are parked in `data/queue-failed/`. The server de-duplicates by
  op id, so a retry after a power cut is safe.
- **When**: 4s after launch, ~12s after a wake, and on **Sync now** in the
  control center (which raises Wi-Fi for the sync if it was off). Never live.
- **Config** (`config.cfg`): `server`, `token`, `device`. The token is shown on
  the server's `/kobo` admin page. Set with `./dev/dev config token <value>`.
- Nothing expires on the server; opens/finishes are pushed as events so pruning
  can be a deliberate act later.
- Test end to end without hardware: run the server locally, then
  `KOBO_TEST_SERVER=... KOBO_TEST_TOKEN=... go test -tags sim -run Sync ./app`;
  `KOBO_LIBRARY=<data dir> ./build/ll-sim simout` renders a synced library.

## Feature parity (Kobo leads, web reader follows in batches)

`FEATURES.md` is the spec the web reader (listen-later `templates/reader.html`)
is built from. **Any change to what the Kobo app does updates `FEATURES.md` and
the screenshots (`docs/screens/update.sh`) in the same commit.** The web reader
follows in batches once a feature has settled, not commit by commit; the
exception is the shared data contract (positions, highlights, notes, ops:
`FEATURES.md` §0 names the tiers), which is brought to the web at once. Never
reuse a feature id.

## Deploy loop (USB fallback)

Plug in the Kobo, tap Connect, then from an experiment dir:

```
./deploy.sh                 # cross-compiles ARM, copies to .adds/<name>, adds NM entry
diskutil eject /Volumes/KOBOeReader
```

Wait ~30s after eject (Nickel is mid content-import), then launch from
NickelMenu. Connect Wi-Fi *before* launch if the app needs network (with Nickel
dead nothing else can raise the radio).

Cross-compile target: `GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0`.

## Off-device verification (do this first, always)

```
go build -tags sim -o build/<name>-sim ./...   # or from the experiment dir
./build/<name>-sim simout                       # writes PNG snapshots
go test ./...
```
