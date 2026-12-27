# Listen Later - Claude Code Context

## Project Overview

Listen Later is a self-hosted "listen later" service that downloads audio from various sources (YouTube, podcasts, web audio) and serves it as a personal podcast feed via RSS.

## Architecture

- **web**: Flask REST API and web UI (gunicorn)
- **worker**: Background download processor (yt-dlp + ffmpeg)
- **cleanup**: Periodic cleanup of old files
- **caddy**: Reverse proxy
- **cloudflared**: Cloudflare Tunnel for external access

## Logs Access

**Production logs URL**: `https://listen.iamareuben.xyz/logs/e62f9c10-c8a7-4809-9b60-b951ef11c54d?lines=500`

The logs endpoint serves the last N lines from the combined application log. Set `LOGS_ACCESS_TOKEN` in your `.env` file to enable this feature.

Example: `curl https://listen.iamareuben.xyz/logs/e62f9c10-c8a7-4809-9b60-b951ef11c54d?lines=500`

## Key Files

- `app.py` - Flask application with routes
- `worker.py` - Background download worker
- `feed_generator.py` - RSS podcast feed generation
- `models.py` - SQLite database layer
- `config.py` - Configuration management

## Reading system: the agent-native layer

- `pkm/` is the service layer for the reading system: documents (agent-sent,
  with expiry), annotations (author/parent, quote anchoring), collections,
  suggestions, archive proposals, home-screen cards + feed ranking, the event
  log, agents/scopes, audit + undo. **New reading-system logic goes here**;
  `kobo_sync.py`, `agent_api.py`, `curator.py`, `pkm/rest.py`, `pkm/mcp.py`
  call it. Model, rules, REST/MCP reference, OAuth and the device contract:
  `docs/AGENT-NATIVE.md`.
- Schema changes are additive only (`pkm/schema.py`, run at every start by
  every worker): `CREATE TABLE IF NOT EXISTS`, guarded `ADD COLUMN`. Never
  rename or drop; the device must keep working on old fields.
- Agents never hard-delete, never archive (except their own expiring
  documents), never touch the owner's annotations or auth — enforced in `pkm/`.
- Tests: `pytest tests` (dev deps in `requirements-dev.txt`).
  `tests/test_contract.py` replays `tests/fixture_data.py` against main's
  populated database snapshot: every recorded device/agent field must survive.

## The e-reader app: `kobo/`

`kobo/` is the Kobo Libra Colour reading app (Go), its runtime kit, the dev
loop and the reubenOS boot scripts: the lead client of the reading system.
It was the separate `kobo-pkm` repository until December 2026 and came in
with its history. **Read `kobo/CLAUDE.md` before touching anything under
it**; it has its own rules (the simulator first, the e-ink golden rules, the
feature spec).

- **`kobo/DESIGN.md` is the design north star for every client**, the web
  reader included: a well-loved, well-kept Moleskine, and the principles that
  make marks feel like paper and ink. Read it before changing anything a
  person sees or touches, on the Kobo or in `templates/`.
- It is not part of the server: `.dockerignore` keeps it out of the image and
  the build workflow ignores `kobo/**`, so a commit that only touches `kobo/`
  deploys nothing. A commit that touches both deploys the server as usual.
- `kobo/FEATURES.md` is the spec the web reader (`templates/reader.html`) is
  built from. A change to what the Kobo does and the web's catching up can
  now be one commit; the *Web today* lines there are kept current.
- The device contract is `kobo_sync.py` on this side and `kobo/app/sync.go`
  on that one. Change them together, and run both test suites
  (`pytest tests`; `cd kobo/app && go test -tags sim .`).
- Kobo builds reach the device with `kobo/dev/dev run|publish listenlater`.
  `kobo/dev/.state/` (ssh key, device token, the update signing key) is
  git-ignored and must never be committed.
- **Without the Mac**: a push to `main` that touches `kobo/app/`, `kobo/kit/`
  or `kobo/dev/publish/` runs `.github/workflows/kobo-build.yml`: sim tests,
  the ARM build, and a signed publish the Kobo offers at its next sync. Run it
  by hand (Actions → "Build and publish the Kobo app" → Run workflow, or
  `gh api -X POST repos/reubenmade/listen-later/actions/workflows/kobo-build.yml/dispatches -f ref=main`)
  to republish. It publishes only once `kobo/dev/dev ci-secrets` has put the
  signing key, device token and server into the repo's Actions settings;
  until then it builds and leaves the binary as a run artifact. A commit that
  changes the device contract on both sides can reach the Kobo a few minutes
  before the server image does.

## The builder: Claude Code inside the server

`builder.py` (threads + API + `/builder` page) and `builder_runner.py` (a
thread in the worker container) let Reuben brief Claude Code from the Kobo's
control centre ("Claude" tile, `kobo/app/builder.go`) or the web. The runner
works on a clone in `/app/data/builder/repo` as the unprivileged `builder`
user, gates on `pytest tests` (+ the Kobo Go tests when `kobo/app|kit`
changed; only failures `main` does not already have count), then commits and
pushes to `main` and deploys it on the server itself when it can
(`live.py`: the processes switch to an unpacked tree of the commit; the
image takes over again once GitHub builds a newer one; `Deployed-on-server:
yes` / `Kobo-published-on-server: yes` trailers make the workflows stand
down). Setup (`CLAUDE_CODE_OAUTH_TOKEN`, `BUILDER_GITHUB_TOKEN` in
`.env`), the security model and settings: `docs/BUILDER.md`. Claude can
ask the Kobo for its log, screen, state or a data file during a run
(`tools/kobo_context.py`, `builder_context.py`, `kobo/app/context.go`):
request by request, with a per-run token, and the device decides what it
sends. If you are
running *as* the builder, your rules arrive in the system prompt: do not
commit or push yourself.

## Common Issues

### "Invalid duration format" in RSS feed
- **Cause**: yt-dlp returns duration as float, but itunes_duration expects int
- **Fix**: Duration is now converted to int before being passed to itunes_duration

### yt-dlp extraction errors (BBC, etc.)
- **Cause**: Site extractors can break when sites change their structure
- **Workaround**: Use the manual URL feature to provide a direct audio link
- **Fix**: Rebuild the Docker image to get latest yt-dlp (pinned to `>=2025.1.7`)

### PDF layout is wrong: interleaved columns, or one paragraph per line
- **Cause**: Calibre's PDF input plugin does not reflow. It emits one `<p>` per
  physical line, and on a multi-column page it reads across the gutter, so
  left- and right-column text is interleaved line by line. Footnotes get spliced
  into the middle of sentences. On a journal article the result is unlistenable.
- **Fix**: `pdf_layout.py` replaces Calibre for the text path. It reads glyph
  geometry with PyMuPDF and rebuilds reading order with a recursive **XY-cut**
  (split on the widest whitespace, vertical cuts before horizontal, so a column
  gutter is never crossed), then rejoins wrapped lines into paragraphs.
- **Three things that matter if you touch it**:
  - Page furniture is stripped *before* layout analysis. A running head that
    spans the gutter blocks every vertical cut and collapses the page back to
    interleaved text.
  - Right margins and indent behaviour are learned **per column region**, not
    per page. Column identity comes from the *left* edge only — a group's right
    edge is ragged in unjustified text.
  - Paragraph marking is detected per region: body text indents the first line,
    reference lists use a hanging indent (the inverse). See `reflow()`.
- **Measured**: journal article 40 -> 100, thesis 28 -> 88 (`pdf_quality.score_html`).

### Magazine layouts: interleaved columns despite the layout extractor
- **Cause**: Policy Quarterly (and magazines like it) set three columns only
  8pt apart, under `MIN_GAP_X` (was 10pt), and lay titles and pull quotes
  across two columns while the body flows around them. Either one leaves
  XY-cut with no vertical cut and no horizontal one, so it read the page
  across the gutters (scored 35; Calibre's fallback was no better).
- **Fix** (`pdf_layout.py`): `MIN_GAP_X` is 6pt. `_lift_display` takes
  display type (>= 1.5x body size) that straddles a gutter found from the
  body text out of the page before the cut; `_place_display` drops it when it
  repeats the body (a pull quote, by word-triple overlap) and otherwise puts
  it back as one heading. `_join_drop_caps` puts a drop cap back on its word.
  `_figures_of` renders vector charts to an image and drops their axis-label
  text. `_footnotes` takes as notes only a small-text run at the foot of a
  column that starts with a marker, and joins each note's lines; an unmarked
  short run (an author bio) is one note; "References"/"Notes" stay body.
- **Measured**: Commerce Act 1986 article 35 -> 88, columns in order.

### Paragraph's last line orphaned into its own block ("hanging lines")
- **Cause**: a line's font size was the plain median of its span sizes. A line
  ending in a superscript footnote marker — `safeguard'.13` — has spans at 12pt
  and 8pt, so the median called the whole line 10pt. Against the 12pt line above
  it that reads as a style change, which blocks the join and orphans the
  paragraph's final line. It hit every paragraph ending in a footnote reference:
  48 orphaned fragments in an 86-page thesis.
- **Fix**: `lines_of()` weights size (and bold/italic) by **character count**,
  not by span count, so a two-character superscript no longer outvotes the body
  text. Thesis went 48 orphans -> 0, score 88 -> 100.

### Bulleted lists run together as prose
- **Cause**: Word and Symbol-font bullets sit in the Unicode private use area
  (`\uf0b7` and friends). They render as tofu, carry no semantics, and the list
  items were being joined into a single run-on paragraph.
- **Fix**: PUA bullets are normalised to `\u2022`, a bullet always starts a new
  item, and consecutive items render as `<ul>/<li>`. Regions containing bullets
  skip the indent heuristics entirely — a wrapped continuation line sits flush
  left and would otherwise look like a hanging indent and split off.

### Images missing from converted PDFs
- **Cause**: Calibre's HTMLZ output is a zip of `index.html` *plus* an `images/`
  directory. `convert_pdf_to_html()` read only `index.html` and discarded the
  rest, so every `<img src="images/...">` pointed at a file that was never
  written. Articles are served as a single HTML string from SQLite with no base
  path, so those references could never resolve — the images were always broken,
  not intermittently.
- **Fix**: images are embedded as `data:` URIs. `pdf_layout` does this natively;
  `_inline_htmlz_images()` does it for the Calibre fallback. Oversized images are
  downscaled via Pillow (`_shrink`).

### "PDF conversion failed: ebook-convert failed" (IndexError in find_header_footer)
- **Cause**: Calibre's PDF reflow engine (`ebook-convert`'s legacy input plugin) has a known bug where `find_header_footer()` in `reflow.py` crashes with `IndexError: list index out of range` on certain PDFs — the page-text list ends up shorter than the heuristic expects. Not fixable from app code; it's inside Calibre itself.
- **Fix**: `convert_pdf_to_html()` in `pdf_converter.py` now falls back to `pdftotext -layout` (poppler-utils) when `ebook-convert` fails, producing plain paragraph HTML instead. Requires `poppler-utils` in the Docker image (added alongside `calibre`).

### YouTube downloads fail with "HTTP Error 403: Forbidden"
- **Cause 1 (headers)**: yt-dlp impersonates a specific InnerTube client — the client's User-Agent, the headers it sends and the signed googlevideo URL it gets back all belong together. Passing a global `--user-agent` (or `--referer`) overrode the UA on the media fetch too, so the request no longer matched the client that minted the URL and googlevideo answered 403.
- **Cause 2 (stale yt-dlp)**: the Docker layer that ran `pip install -r requirements.txt` was cached on the content of `requirements.txt`. Since `yt-dlp>=2025.1.7` never changes, every build restored the cached layer and shipped whatever yt-dlp was current the last time `requirements.txt` was edited — months old, while YouTube breaks extraction every few weeks.
- **Fix**: `ytdlp_network_args()` in `worker.py` now applies the browser-spoofing headers to non-YouTube sites only; YouTube gets yt-dlp's own defaults. The Dockerfile installs yt-dlp in a separate `CACHE_BUST` layer that CI invalidates on every build, and `docker-build.yml` rebuilds weekly (Mon 04:00 UTC) so a fresh yt-dlp deploys without a code push.
- **If it breaks again**: check the worker log for the yt-dlp error (warnings are no longer suppressed). Then, without a rebuild, set `YTDLP_EXTRACTOR_ARGS` in `.env` (e.g. `youtube:player_client=tv,web_safari`) and restart, or supply cookies via `YTDLP_COOKIES_FILE`. A failed YouTube download already retries once with `youtube:player_client=tv` automatically.

### Boxes instead of hyphens on the Kobo ("century□old")
- **Cause**: web text (Substack especially) uses U+2011 NON-BREAKING HYPHEN, and
  Literata has no glyph for it; nor for U+202F, the word joiners, and Atkinson
  lacks a few more (ō, →, ‐). Go's font drawer prints a missing glyph as a box.
- **Fix**: every face the Kobo app makes is wrapped by `glyphFace`
  (`kobo/app/glyphs.go`): a missing character is drawn as the nearest one the
  font has, and zero-width characters (and the soft hyphen) as nothing. The
  stored text is untouched, so offsets and anchors do not move. A new missing
  character goes in `glyphFallbacks`.

### Kobo sync fails: "lookup ... on [::1]:53: cannot assign requested address"
- **Cause**: the radio reports "up" when it associates, ~3 s after power-on;
  dhcpcd writes the address, route and `/etc/resolv.conf` a moment later. Go
  found no name server, fell back to localhost, and cached that for 5 s. Every
  01:00/06:10 alarm sync from 6 to 8 Dec 2026 failed this way and went back
  to sleep.
- **Fix** (`kobo/app`): `wifiRaise` waits for `NetReady()` (route + name
  server, bounded, nudging dhcpcd at 5 s); a sync that never reached the
  server is tried once more 6 s later.
- **Battery page**: the gauge does not count in sleep, so the first read after
  a wake carries the whole night's drop. `unstaleWakes` books it to sleep, not
  to the 5-second sync it used to inflate ("37% waking to sync").

### Kobo plugged in but "Discharging": no "+", no charge light
- **Cause**: the kernel's bd71827 power driver stalls (seen 19 Dec 2026, six
  days up). Every battery reading repeats to the microvolt, `bd71827_ac`
  reads ~5 V with `online=0`, the battery stays "Discharging", the LED (a
  kernel trigger on the same driver) stays dark, and suspend is refused
  ("charge detect work is pending", EPERM). Only a reboot clears it.
- **Trigger** (from the logs): a tilt (kx122) woke it from sleep at 09:39
  and the app sent it straight back down within milliseconds; from that
  resume on the driver's queued work never ran again. Stock Kobo software
  suspends through autosleep, which waits for drivers; reubenOS suspends
  by hand.
- **Prevention** (`kobo/kit/power_linux.go`): every suspend first does the
  kernel's `/sys/power/wakeup_count` handshake (waits for wakeup events in
  flight, fails if one arrives), and a "not a person" wake waits 3 s before
  going back down.
- **Recovery** (`kobo/kit/stall_linux.go`): readings unchanged for 20 minutes of
  awake time mean a stall; the next sleep reboots the Kobo instead (at most
  once in 6 hours, `stall-reboot` in the battery ledger). Separately, a
  charger that has paused ("Not charging") counts as plugged in (`kit.OnPower`).

### Substack "Thanks for reading X! Subscribe…" / "Share" in articles
- `newsletter_cta.strip_ctas()` removes them when an article is saved
  (`Database.add_article`, `pkm.ingest.extract_page`), never from a stored
  article (paragraph numbers address annotations). It removes an element only
  when its whole text is a known prompt, or it is Substack's widget markup.

### X (Twitter) links saved as "JavaScript is not available"
- **Cause**: x.com serves a page with no text in it; the words are loaded by
  script, for posts and for Articles alike.
- **Fix**: `pkm/xposts.py` reads posts, threads and Articles from FxTwitter's
  public API (`api.fxtwitter.com/2/thread/<id>`, no key), wherever a link is
  added, peeked at or reprocessed. Tracking parameters are dropped from the
  stored address. An unreadable post raises `Invalid` (the Add sheet then
  tries Instapaper); the notice is never saved. A clip with hardly any text
  goes to the audio queue.
- **Limit**: `x.com/i/article/<n>` carries the Article's own number, which the
  API does not know: share the post it is attached to.

### Audio file not found (404)
- **Cause**: File may have been cleaned up after CLEANUP_DAYS (default 30)
- **Check**: Look at the `items` table to see if the file was deleted

## PDF conversion pipeline

`pdf_to_article_html()` in `pdf_converter.py` tries, in order:

1. **`pdf_layout.py`** (PyMuPDF) — layout-aware, handles multi-column. Primary.
2. **Calibre** (`ebook-convert` via HTMLZ) — only if the layout path is missing
   or scores below 55. Images are inlined here too.
3. **`pdftotext`** (poppler) — last resort, plain paragraphs.

Every result is scored 0-100 by `pdf_quality.score_html()`, which measures the
*shape* of the extracted paragraphs: words per page (catches scanned PDFs),
median paragraph length (catches line-per-paragraph reflow), share of paragraphs
ending on sentence-final punctuation and share starting mid-sentence (both catch
interleaved columns). The best-scoring attempt wins.

A conversion that produces nothing usable is **not** recorded as `failed`. It
becomes a live article scoring 0 with a placeholder body, so the source PDF,
token and agent brief stay available — a scanned PDF is exactly the case an
agent with OCR should pick up.

## Reprocessing existing articles

Every article with a retained source PDF, or a `source_url` (a PDF, or a web page: re-fetched and
re-extracted with `pkm.ingest.extract_page`, refused once it has highlights),
shows a **Reprocess** button on the Read page
(`POST /api/articles/<id>/reprocess`, admin session required). It re-runs
conversion with the current extractor and reports the score change.

This is how documents converted by an older version get brought forward — an
article converted before the layout extractor existed goes from an unscored
Calibre dump to a scored, reflowed one in place, without re-uploading. If the
PDF was never retained it is re-downloaded from `source_url`, and retained from
then on.

It runs synchronously and swaps the HTML only once the new conversion is in
hand, so the article stays readable at its URL throughout. The existing agent
token is preserved, so a brief already handed to an agent keeps working.

## Agent handoff for bad conversions

When a conversion scores below `PDF_QUALITY_THRESHOLD` (default 70), the Read
page shows a **"Copy agent brief"** button. It copies one URL. Paste that URL to
an agent and it has everything it needs:

    GET  /agent/<article_id>/<token>              # plain-text work order
    GET  /agent/<article_id>/<token>/source.pdf   # the original PDF
    GET  /agent/<article_id>/<token>/current.html # the current bad conversion
    POST /agent/<article_id>/<token>/html         # {"html": "...", "title": "...", "notes": "..."}

The brief (`agent_brief.py`) is plain text and self-contained: it names the
document, lists the specific detected problems, gives conversion guidance aimed
at text-to-speech reading, and embeds the exact curl commands with the token
already in the URLs.

Submitting replaces the article's HTML **at its existing URL**, so anything
already saved to Instapaper picks up the improved version. The response returns
the new score so the agent can check its own work, and the article is re-sent to
Instapaper unless `resend_instapaper: false` is passed.

The token is per-article (`secrets.token_urlsafe(24)`, compared with
`secrets.compare_digest`). It can read and replace that one article and nothing
else — it is deliberately **not** the global `API_KEY`. Submitted HTML is run
through `sanitize_article_html()`, which strips scripts, embeds and
`javascript:` URLs. The admin list API never returns the raw token, only the
assembled brief URL, and only to a logged-in session.

## Environment Variables

Required:
- `SECRET_KEY` - Flask session encryption
- `ADMIN_PASSWORD` - Web UI login
- `API_KEY` - Bookmarklet API authentication
- `BASE_URL` - Public URL for RSS feed

Optional:
- `LOGS_ACCESS_TOKEN` - UUID for accessing /logs endpoint
- `CLEANUP_DAYS` - Days before files are deleted (default: 30)
- `PDF_DIR` - Where source PDFs are retained for agent rework (default: `pdfs`)
- `PDF_QUALITY_THRESHOLD` - Score below which an agent brief is offered (default: 70)
- `BRIEF_HOUR` - Local hour (owner's zone, `OWNER_TZ`) from which the first device sync makes yesterday's reading brief (default: 5); `BRIEF_FALLBACK_HOUR` - when the worker makes it without a sync (default: 9)
- `LOG_LEVEL` - Logging verbosity (default: INFO)
- `CLOUDFLARE_TUNNEL_TOKEN` - For cloudflared service
- `YTDLP_COOKIES_FILE` - Netscape cookies.txt path, for YouTube bot checks
- `YTDLP_EXTRACTOR_ARGS` - Passed to yt-dlp `--extractor-args` (first attempt)
- `CLAUDE_CODE_OAUTH_TOKEN`, `BUILDER_GITHUB_TOKEN` - The builder (docs/BUILDER.md)
- `YTDLP_FALLBACK_EXTRACTOR_ARGS` - Client for the retry after a 403 (default: `youtube:player_client=tv`)

## Deployment

1. A push to `main` that touches anything outside `kobo/` builds the Docker
   image and pushes it to the registry (`.github/workflows/docker-build.yml`).
2. The server watches the registry and pulls and restarts on a new image by
   itself. Nothing in this repository deploys: there is no deploy workflow
   (the old one, on a self-hosted runner, was removed in December 2026).

So production follows the push by a few minutes, and a green build is not
proof the new version is serving: probe the site. `docker-compose.yml`,
`Caddyfile` and `Dockerfile.caddy` are no longer copied to the server by a
workflow; a change to them has to be put there by hand.
Project directory on server: `~/listen-later`
