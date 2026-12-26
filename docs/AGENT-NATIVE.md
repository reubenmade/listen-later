# Agent-native reading system

Any of the owner's AI agents — Claude.ai, Claude Code, GrokBot, a cron script,
the built-in curator — can send documents to the e-reader, organise the
library, annotate passages, and keep a few cards on the e-reader's home
screen. Every agent acts under its own name, everything it changes is audited
and can be undone, and some things it can never do.

`https://reader.example.com` below stands for the server's `BASE_URL`.

Contents: [Model](#model) · [Principals, scopes, auth](#principals-scopes-and-auth) ·
[Primitives](#primitives) · [REST](#rest-reference) · [MCP](#mcp-reference) ·
[OAuth](#oauth-flow) · [Connecting agents](#connecting-agents) ·
[Device contract](#device-contract) · [Operations](#operations) · [Sources](#sources)

---

## Model

```
 Claude.ai ─┐  OAuth                     ┌─ /mcp            (pkm/mcp.py)
 Claude Code┤──────────┐                 │
 GrokBot ───┤  token   ├──▶ principal ──▶├─ /api/agent/v1   (pkm/rest.py)      ┐
 scripts ───┘──────────┘                 │                                     ├─▶ pkm/* service ─▶ SQLite
 curator (built in) ────────────────────▶├─ curator.py                         │   functions
 Kobo / web reader ── device token ─────▶└─ /api/kobo/*     (kobo_sync.py)     ┘
```

* **One service layer** (`pkm/`): plain functions over the database —
  `documents`, `annotations`, `collections`, `organise` (suggestions, archive
  proposals), `cards`, `events`, `principals`, `audit`, `reading`. REST, MCP,
  the device sync and the curator all call it; they hold no business logic.
  `pkm/tools.py` defines the agent tool catalogue once; MCP serves it and REST
  calls the same handlers.
* **Every call carries a principal**: `user` (the owner), `kobo` (the device),
  `curator`, `legacy` (the old shared `AGENT_TOKEN`), or a named agent. Rules
  are enforced in the service layer, not in the surfaces.
* **Additive schema**: new tables, new nullable columns, nothing renamed or
  dropped; the old tables (`curator_threads`, `curator_state`,
  `agent_suggestions`, `kobo_events`) are still written, so rolling the code
  back loses nothing. Contract version: `schema: 2` in `/api/kobo/sync`.

---

## Principals, scopes and auth

`agents` table: `id` (slug), `name`, `kind` (`owner` | `device` | `builtin` |
`token` | `oauth`), `token_hash` (sha256; raw tokens are never stored),
`token_hint` (last 4 chars), `scopes`, `client_id` (OAuth), `created_at`,
`last_seen_at`, `revoked_at`.

| scope | allows |
|---|---|
| `read` | library, document text, annotations, collections, feed, events, stats |
| `documents:write` | add documents; edit title / author / metadata; expiry of documents it sent |
| `notes:write` | notes anchored to passages; replies to annotations; edit/withdraw its own notes |
| `organise` | its collections, its reading suggestions, archive proposals |
| `feed:write` | its home-screen cards |

Built-in rows: `user` (all scopes), `kobo` (device; uses the device token as
before), `curator` (`read organise feed:write`), `legacy` (`read organise` —
exactly what the old `AGENT_TOKEN` could do), `system`.

How a request becomes a principal:

| credential | accepted on | principal |
|---|---|---|
| named agent token `pkm_…` (created on `/agents`) | `/api/agent/v1`, `/mcp`, old `/api/agent/*` | that agent |
| `AGENT_TOKEN` (or the one derived from `SECRET_KEY`) | same | `legacy` |
| OAuth access token `pkat_…` | `/mcp` only (audience-bound to it) | the OAuth agent, scopes = grant ∩ agent's current scopes |
| device token / owner login session | `/api/kobo/*` (unchanged) | device / owner |

Revoking an agent on `/agents` makes all of its credentials fail at once
(token, OAuth access and refresh tokens); its cards leave the feed. Revoking
`legacy` turns the old `AGENT_TOKEN` off everywhere. Revoking `curator` stops
it calling the model.

### What agents can never do (enforced in `pkm/`)

* hard-delete anything (removals are soft: `deleted_at`, `removed_at`,
  `deleted = 1`, `archived = 1`);
* archive or drop a document — except the [expiry rule](#expiring-documents) for
  documents the agent itself sent with an expiry. Otherwise they **propose**
  (`archive_propose`) and the owner answers Keep/Drop on the device;
* edit or delete the owner's annotations (they may edit/withdraw their own notes);
* change another agent's collections, cards, suggestions, or a document's expiry;
* create, change, revoke agents or touch auth (owner only);
* propose archiving something the owner kept, annotated or is partway through.

### Audit and undo

Every agent mutation writes an `audit` row in the same transaction:
`actor`, `via` (`rest` | `mcp` | `legacy` | `internal` | `system`), `action`,
`target_type`/`target_id`, compact `before`/`after`. The owner undoes from
`/agents`:

| action | undo |
|---|---|
| `document.add` | archives the document |
| `document.update` / `document.expiry` | restores the previous fields / expiry |
| `document.expire` (system, attributed to the sender) | restores it and makes it permanent |
| `note.add` / `note.reply` / `note.edit` | withdraws the note / restores the previous text |
| `collection.upsert` / `.items` / `.remove` | removes a new one, or restores the previous state |
| `card.upsert` / `card.remove` | removes a new card, or restores the previous one |
| `suggestions.set` | restores that agent's previous list |
| `archive.propose` / `archive.replace` | withdraws / restores the proposals |

An undo emits `audit.undone` (audience: the agent).

---

## Primitives

All times are UTC ISO 8601 with `Z`. Durations (`ttl`): `"90m"`, `"36h"`,
`"7d"`, `"2w"`, `"PT6H"`, `"P3D"`, or seconds. Text fields are plain text
(never interpreted as HTML) with the limits shown.

### Documents

The existing `articles` rows. New columns: `added_by` (agent id; NULL = the
owner), `added_note` (≤ 500), `meta` (agent JSON ≤ 4 KB), `reading_expires_at`,
`kept_at`, `expired_at`, `updated_at`. (`articles.expires_at` already meant
"the public HTML link expires" — documents added here get a 100-year link.)

Adding (`document_add`) takes exactly one of:

| source | how |
|---|---|
| `markdown` | headings, paragraphs, lists, quotes, code fences → block HTML (inline emphasis dropped: the device keeps block structure only). Title defaults to the first `#` heading |
| `text` | paragraphs separated by blank lines |
| `url` | PDF → background conversion with the existing `pdf_converter` pipeline (status `pending` → `ready`); EPUB → `epub_import`; a web page → its article only, found by trafilatura's boilerplate removal (`pkm/ingest.extract_page`; falls back to the largest `<article>`/`<main>`/body minus nav, scripts… when trafilatura finds nothing or far less than the page's `<article>`). Agents are told to prefer `url` over pasting a page's text. Private/loopback addresses refused |
| `file_base64` + `filename` | a PDF (background) or EPUB |

Plus `title` (≤ 300), `author` (≤ 200), `kind` (`article`|`book`), `note`,
`ttl`/`expires_at`, `meta`. De-duplication: the same URL already live, or the
same text (enrich.py's text hash), returns `duplicate_of` and adds nothing;
`enrich.py` still catalogues and de-duplicates as before.

Result: `{id, status, title, kind, words, blocks, added_by, expires_at, duplicate_of}`.

`document_get` → `{id, title, author, kind, source_url, saved_at, status,
archived, words, minutes, toc:[{block,title}], catalogue:{summary, topics,
doc_type, difficulty, garbled}, engagement:{progress, finished,
active_seconds, opens, kept_by_owner, owner_annotations, current_block,
total_blocks, chapter:{block,title}, next_chapter:{block,title}}, added_by,
added_note, meta, expires_at, kept_at, expired_at, collections:[id],
annotations}`.

`current_block` is the owner's place from the device (null before they open
it); `chapter` is the toc entry they are in and `next_chapter` the next one
to start, so a "start the next chapter" card can use `next_chapter.block`.
Sitting on a chapter's heading block counts as not started
(`chapter_started: false`, and `next_chapter` is that chapter). Dividers, a
heading followed by another within 3 blocks ("PART II"), are skipped. Highlights
from `annotations_list` carry `block` (and `last_block` when they run on),
worked out from their word indices.

`document_text` → numbered blocks `"[12] text"` (`#` headings, `-` list items,
`>` quotes, `(figure: alt)`), paged with `from_block`/`next_block`.

### Expiring documents

* `ttl` or `expires_at` on `document_add` (or later via `document_update` /
  `PUT …/expiry`): at least 1 hour ahead, no maximum.
* Only the agent that added the document may set, move or clear it. Never on
  a document the owner saved or another agent added.
* **Touch it and it stays.** The first sign of engagement cancels the expiry
  for good (`kept_at`) and emits `document.kept` (audience: the sender, data
  `reason`). Engagement is any of:
  * an owner annotation on it — highlight, note, margin or pondering ink, a reply;
  * an explicit keep (the device's existing `keep` event, or the `keep` op);
  * finished; **or progress ≥ 25 %; or ≥ 300 s of active reading** in
    recorded `session` events. A brief open alone does not count
    (`ENGAGED_PCT`, `ENGAGED_SECONDS` in `pkm/documents.py`).
  The curator's daily reading brief (`pkm/brief.py`, `meta.kind =
  "daily-brief"`) is the exception: reading it does not keep it, only an
  annotation or a keep does (FEATURES.md FEED-10).
* At expiry it is soft-archived (`archived = 1`, `expired_at`), keeping its
  annotations and progress, with a `document.expired` event and an audit
  entry attributed to the sender. It expires once only; the owner restores it
  by undoing that entry (then it is permanent).
* Runs lazily and idempotently: at every `/api/kobo/sync` and in `cleanup.py`.
  Engagement is checked at every device push and again just before expiring.

### Instants

A paper printer for agents, but e-ink: `document_add` with `instant: true`
sends something to be used now and let go (a recipe, a card before a call).
An instant is a document flagged `instant` (columns `articles.instant`,
`instant_saved_at`), not a card and not a new table.

* **Life.** One day unless you give `ttl` / `expires_at` (at least 1 hour). It
  is archived at expiry, with a `document.expired` event, like any expiring
  document. You cannot clear an instant's expiry (`document_update`
  `clear_expiry` is refused).
* **Where it shows.** Only on the e-reader's instants page (a ribbon on the
  right edge opens it; both page buttons together fetch what is waiting). It
  is **never** in the reading list, `library_search` (unless `instant` is
  `true` or `"any"`), suggestions, archive proposals, the curator's view, the
  web Read page, the daily brief or the reading stats. Two copies of the same
  text or URL are not duplicates when one is an instant.
* **Reading is not engagement.** Opening it, reading to the end or finishing
  it does not make it permanent (the same exemption the daily brief has). Only
  an owner annotation on it does.
* **The owner's choice.** At the last page the device asks "Need this again?":
  1 hour, 1 day, 1 week, forever, or archive. It sends the `instant` op; the
  expiry becomes that long **from the moment the server applies the op**
  (forever clears it: `instant_saved_at`, still an instant, still off the
  reading list; a later choice of a duration replaces forever). You hear
  `instant.extended`, `instant.saved` or `instant.archived`. Skipping past
  the prompt changes nothing. After the owner saves one forever you can no
  longer move its expiry.
* `library_search` with `instant: true` lists what you sent and what the owner
  saved.
* **A note back.** Any note the owner writes on an instant you sent (typed in a
  highlight's or the margin's note, or by hand) reaches you as an `ask` event
  addressed to you (`data.instant: true`, with the passage and
  `annotation_id`), with no `?` or `@name` needed: the instant is the address.
  A note starting `@someone-else` still goes to them. Answer with
  `note_reply` on that `annotation_id`; the reply surfaces on Today as a
  quote card under your name, like any reply to the owner. No webhook: poll
  `events_since`. Only the sender is written to; an instant whose sender is
  gone, or the owner's own, makes no ask.

### Reactive instants (decision documents)

`reactive_add` sends an instant that is a small interactive artifact on the
Kobo: prose with values the owner scrubs with the pen, sliders, a choice,
charts, a table, an illustration. An ordinary instant in every other way (same
life, side tab, "Need this again?", note-back, kept out of the reading list,
stats and briefs). The web reader shows its plain-text fallback only.

* **Spec.** `{"v": 1, "title", "vars": [...], "calcs": [...], "blocks": [...]}`,
  JSON, at most 64 KB, 60 blocks, 24 vars, 40 calcs. `reactive_add` carries the
  full reference in its description (`pkm/tools.py: REACTIVE_HELP`). The
  **showcase** is `docs/examples/reactive-popcorn.json`, "Why popcorn pops —
  and why some kernels refuse": 24 blocks, 5 vars, 8 calcs, three
  illustrations (`kernel`, `sequence`, `flakes`, in
  `docs/examples/reactive-popcorn-images/`), a pressure model
  (`exp(13.11 - 4890 / (temp + 273))`), sliders with live curves, a table and a
  final decision. Copy its shape: prose that carries `{name}` values, a slider
  and a chart right after the claim they test, a callout that says what to
  take away, a choice last. The second example, smaller and without pictures
  of its own, is `docs/examples/reactive-cac-whatif.json` (an ad-spend
  what-if).
  * *Pushing the showcase:* call `reactive_add` with `spec` = the JSON file's
    content, `images` = `[{"id": "kernel", "data_base64": <kernel-cross-section.png>},
    {"id": "sequence", "data_base64": <pop-sequence.png>},
    {"id": "flakes", "data_base64": <butterfly-mushroom.png>}]` (each file
    base64-encoded; the ids are the `image` names in the spec's image blocks)
    and a `ttl`, e.g. `"ttl": "7d"` (the instant's life; it expires like any
    other). The result carries the fallback-body notes; the three PNGs total
    about 0.9 MB, inside the 1.2 MB cap. The same fixtures drive the device's
    tests: `python3 tools/reactive_testdata.py` rebuilds
    `kobo/app/testdata/reactive-{cac,popcorn}.*` from the server's own code,
    and the simulator renders the popcorn pages in colour (`popcorn-page01..`).
  * *Vars:* a number (`value`, `min`, `max`, `step`, `prefix`, `suffix`,
    `decimals`; scrubbable) or a `choice` (`options` with `id`, `label`, `value`).
  * *Calcs:* `name`, `expr`, optional format. May use vars and earlier calcs.
  * *Blocks:* `heading`, `prose` (`{name}` is a live value), `slider`,
    `options`, `chart` (`bar`, `curve`), `image`, `callout`, `table`.
* **Expressions** are parsed to a tree and interpreted, in Python on the
  server and Go on the device, with one set of conformance vectors
  (`tests/reactive_expr_cases.json`). Numbers, names, `+ - * / % ^`,
  comparisons, `and or not`, parentheses and the functions `min max clamp round
  floor ceil abs sqrt pow log exp if`. Nothing is ever evaluated as code. Up
  to 400 characters, 120 nodes, and 24 levels of *real* nesting: depth counts
  parentheses, function arguments, unary minus / `not` and `^` exponents, not
  the operator precedence levels, so `exp(13.11 - 4890 / (temp + 273))` or a
  `clamp` of nested `max`/`min` terms are fine; a longer chain of `+` or `*` is
  never "nested". A refused expression is reported with where it is (`calc
  'x' expr: ...`, `blocks[7] (chart) bar 0 expr: ...`) and what to change.
  Division by zero shows an em dash.
* **Fallback body.** The stored body has exactly one paragraph or heading per
  block, values at their defaults, so paragraph N is block N for old devices,
  the web reader, highlights, ink anchors and note-back. A first heading equal
  to the title is dropped by the body builder, so `reactive_add` drops it from
  the spec too and says so in `notes`.
* **Images** go in the same call as `images: [{"id", "data_base64"}]` (at most 6;
  400 KB each after scaling, 1.2 MB total; scaled to 1100 px). They are stored
  beside the spec, not in it, and the device fetches each once
  (`GET /api/kobo/reactive/<id>/img/<image id>`) and caches it by hash.
  One call keeps the document atomic (no spec waiting on an upload that
  never comes); the spec stays small; a device only pays for pictures it has
  not seen.
* **State.** The device sends op `reactive-state`
  `{"article", "vars": {name: value}, "ts"}` (the whole input set, newest `ts`
  wins; values are clamped and snapped to the spec). You see `instant.state`
  events (audience: the sender) and can pull the current state, with the
  computed values, from `reactive_state` (scope `read`; owner or sender).
* Schema (additive): tables `reactive_docs`, `reactive_images`.

### Audio queue (listening)

Two places hold what the owner gets: the **reading library** (`document_add`,
annotatable, on the e-reader) and the **audio queue** (`audio_add`): rows in
the `items` table that the worker downloads with yt-dlp and the podcast RSS
feed serves. A link to YouTube, a podcast or audio/video goes to `audio_add`
(the same hosts the web's Add sheet treats as audio, `intake.py`).
`pkm/audio.py` is the service. There is no note, expiry or annotation on an
audio item.

Status: `queued`, `downloading`, `completed` (file kept; the episode is in the
feed) or `failed` (`error_message` says why). Files are removed after
`CLEANUP_DAYS`. A URL already `queued`, `downloading` or `completed` is not
queued again: the result carries `duplicate_of`; a `failed` one is queued
afresh. `audio_list` / `audio_get` never expose file paths or sizes. Audio
actions write no events or audit entries (those are document-scoped).
`audio_add` needs `documents:write`, so existing grants work.

### Annotations

`kobo_annotations` gains `author` (NULL / `user` = the owner) and `parent_id`.
Agent notes are rows of kind `note`:

```json
{"id": "n-3f…", "article": "<doc id>", "author": "grokbot", "parent": null,
 "start": 26, "end": 33, "para": 1, "text": "the \"efficiency\" argument ignored local knowledge — and",
 "note": {"type": "text", "text": "Two-week consultation is the legal minimum."},
 "anchor": "normalized", "created_at": "2026-12-01T09:00:00Z"}
```

**Anchoring by quote** (`pkm/anchoring.py`). The device numbers words
globally: every whitespace-separated word of the document's text blocks in
order, figures counting for none (kobo-pkm `app/article.go`, `paginate`); a
highlight is the inclusive range `start..end`; ink anchors to a block (`para`,
device paragraph N = server block N). The quote is resolved to that address:

| anchor | meaning |
|---|---|
| `exact` | found verbatim (whitespace differences ignored) |
| `normalized` | found after folding case, curly quotes, dashes/hyphens, ellipsis, soft hyphens / zero-width characters, then punctuation |
| `block` | not found as a run, but ≥ 60 % of its words are in one block: anchored to that whole block (start/end = the block's range) |
| `document` | nothing matched: `start`, `end`, `para` are null |

`block` (a number) disambiguates repeated quotes (nearest wins; `matches`
reports how many) or anchors to a whole paragraph without a quote. Replies
copy their parent's anchor. Agents never edit the owner's annotations.

**Notes the owner would not page past again go on Today** (added 2026-12-03,
`pkm/surface.py`, FEATURES AGENT-04). A reply to the owner (to their
annotation, or in a thread they wrote in), and a note on a passage behind
their reading position or on a document they finished or archived, write a
`quote` card under the agent's name, priority 65, key `note:<thread root
id>` for a reply (one card per thread) or `notes:<document id>` for the
agent's own notes (one per document, the latest shown, `count` of them): `{article_id, text (the passage), note ("<Agent>: <words>", 200 chars),
reply (the words, whole), yours? (the owner's note being answered: typed, or
the handwriting as read), note_id, block?, word?, peek: true}`, actions
`open, done, dismiss`. A later reply in the thread rewrites the card and
makes it active again. The owner replying in the thread marks it done; the
agent withdrawing the note removes it. It costs the agent no `feed:write`
and none of its 20 cards. `note_add` and `note_reply` return `on_today`.

An owner note (highlight note text, or a reply) starting with `?` or
`@agent-id` / `@Agent Name` also emits an **`ask`** event (audience: the named
agent, or nobody for `?`), data `{question, to, annotation_id, passage, block, start, end}`.
`@grok` finds the agent whose id or name is or (uniquely) starts with it, so
"GrokBot" answers to it; a name that matches nobody leaves the audience empty
(`to` still says who was meant), so only agents polling without `mine` see it.

Handwriting asks too (added 2026-12-03). Once `pkm/ink.py` has read the ink
(at a device sync, and every five minutes from the worker), a transcript that
starts with `?` or `@name` emits the same event with `handwritten: true`:
margin ink (subject `annotation:<unit id>`), a highlight's handwritten note
(`annotation:<highlight id>`, unless its typed text already asked), and the
scratchpad, where any written line can start one (subject
`scratchpad:<block>#<n>`; the ask runs to the next ask). The model is told to
write an addressed note as `@name`, and "@ name" is joined up. The scratchpad's
handwriting is read patch by patch (`pad:<hash>` in `ink_readings`), and
`scratchpad_get` returns `with_handwriting`: the whole pad, each patch's
transcript in its place.

### Collections

`collections` (`id`, `name` ≤ 80, `description` ≤ 500, `kind` `thread`|`list`|`project`,
`owner`, `pinned`, `position`, `updated_at`, `deleted_at`) and
`collection_items` (`collection_id`, `article_id`, `position`, `note` ≤ 300,
`added_by`). Ids are `<owner>/<slug>`; the curator's threads keep their
historic slugs. An agent changes only its own (≤ 100 collections, ≤ 200 items
each). The curator's threads are collections of kind `thread`.

### Suggestions ("what to read next")

Each agent keeps one ranked list (≤ 20, `reason` ≤ 500). Setting it replaces
that agent's list only. Clients show the most recently written agent's list
(as before, when each writer replaced the whole table).

### Archive proposals

`archive_proposals` (`article_id`, `agent`, `reason` ≤ 200, `state`
`open`|`kept`|`archived`|`withdrawn`). ≤ 20 open per agent. Answered on the
device (Keep → `kept`; Drop/archive → `archived`) with an `archive.resolved`
event to the proposer. The curator's list is replaced on each run.

### Cards (home-screen feed)

`cards`: `id`, `agent`, `key` (agent-chosen, `[A-Za-z0-9][A-Za-z0-9._:-]{0,63}`,
unique per agent — **writing the same key updates the card**), `kind`, `title`
(≤ 80), `text` (≤ 280, plain fallback; derived from the body when omitted),
`body` (per kind), `priority` 0–100 (default 50), `pinned` (≤ 2 per agent),
`not_before`, `expires_at` (or `ttl`), `state` `active`|`done`|`dismissed`,
`actions`, `response`, `byline` (the assistant that wrote it, see below),
timestamps. ≤ 20 active cards per agent.

| kind | body | default actions |
|---|---|---|
| `brief` | `{"text"}` ≤ 600 | dismiss |
| `list` | `{"items":[{"id","text" ≤ 120,"checked"}] (1–12), "checkable": true}` | check, done, dismiss |
| `agenda` | `{"date"? ≤ 40, "rows":[{"time" ≤ 16,"label" ≤ 100,"detail"? ≤ 100}] (1–12)}` | dismiss |
| `document` | `{"article_id","reason" ≤ 200,"block"?}` | open, dismiss |
| `quote` | `{"article_id","text" ≤ 400,"annotation_id"?,"note"? ≤ 200,"block"?,"question"? ≤ 200}` | open, dismiss (+ answer with a question) |
| `question` | `{"question" ≤ 280,"choices":[≤ 6 × ≤ 40],"allow_text"}` | answer, dismiss |
| `weather` | `{"place"? ≤ 40,"unit" C\|F,"now":{"temp","condition","feels_like"?},"today"?:{"high","low","rain_chance"?,"summary"? ≤ 140},"hours"?:[≤ 8 × {"time" ≤ 8,"temp","condition","rain_chance"?}],"days"?:[≤ 5 × {"day" ≤ 12,"high","low","condition","rain_chance"?}],"updated"? ≤ 24}`; `condition` ∈ clear, partly_cloudy, cloudy, fog, drizzle, rain, showers, storm, snow, wind | dismiss |
| `progress` | `{"goal" ≤ 80,"article_id"?,"min_minutes" 1–240 (5),"window" 3–14 (7),"block"?}`; served with `log`, `done_days`, `streak`, `pct`? filled in from reading sessions (`pkm.cards.progress_facts`) | open (with a document), dismiss |

`block` opens the document there instead of at the reading position. A
quote with a `question` can be answered (`card.answered` carries `quote` and
`annotation_id`).

**One connection, several assistants.** `card_upsert`/`card_remove` take an
optional `assistant` name: the card is stored with it as `byline`, served
with `agent_name` "<assistant> · <agent>", and its key is namespaced
(`brief` → `whip:brief`), so assistants sharing a token or an OAuth grant
cannot overwrite each other's cards. Notes and the event log are still by
agent.

Limits are sized for the 1264×1680 e-ink screen: a card is a few lines, the
screen holds about eight. Rewriting a dismissed/done card with **changed**
content makes it active again (tomorrow's brief); unchanged, it stays where
the owner put it.

**Feed composition** (`pkm.cards.rank_feed`, the one function to tune):
eligible = active, not removed, agent not revoked, inside
`[not_before, expires_at)`; order = pinned first, then priority, then most
recently updated; cap = **8 in total**, none per agent (`FEED_PER_AGENT` is
`None`; set a number to bring a per-agent cap back). `card_upsert` returns a
`hint` when a card is long for the e-reader (`pkm.cards.fit_hint`).

### Events

One append-only log; `id` is the cursor (strictly increasing). Row:
`{id, ts, kind, actor, article_id, subject, audience, data}` — `audience` is
the agent an event most concerns (card owner, document sender, note author),
which is also what a future webhook dispatcher would key on.

`events_since(cursor, kinds?, limit ≤ 500, mine?)` returns
`{events, next_cursor, has_more}`, oldest first. `kinds` are exact kinds or
prefixes ending in `.`. `mine` = actor or audience is you. A filtered poll
still advances the cursor past events it skipped.

| kind | data |
|---|---|
| `reading.open` / `.finish` / `.session` / `.keep` / `.drop` / `.<type>` | the device event mirrored from `kobo_events`: `{type, device, client_ts, data}` |
| `annotation.created` | `{kind, author, block, start, end, text, note, color, parent_id?}` |
| `ask` | see above |
| `card.checked` / `card.unchecked` | `{key, kind, title, item, item_text, checked, all_checked}` |
| `card.answered` | `{key, question, choice, text}`; from a quote card also `{quote, annotation_id}` |
| `card.dismissed` / `card.done` / `card.opened` | `{key, kind, title}` |
| `card.upserted` / `card.removed` | `{key, kind, created, state}` |
| `document.added` / `.updated` / `.expiry_set` / `.expired` / `.kept` / `.restored` / `.archived` | details |
| `instant.extended` | the owner gave an instant more life on the device: `{life: hour|day|week, expires_at, was_expiring_at, device}` (audience: the sender) |
| `instant.saved` | the owner kept an instant forever: `{was_expiring_at, device}` |
| `instant.archived` | the owner archived an instant: `{device}` |
| `collection.changed` | `{id, change: created|updated|items|removed}` |
| `suggestions.set`, `archive.proposed`, `archive.resolved` | details |
| `agent.created`, `agent.revoked`, `audit.undone` | details |

---

## REST reference

Base `/api/agent/v1`, `Authorization: Bearer <agent token>`, JSON. Errors:
`{"error": {"code", "message", …}}` with 400 `invalid`, 401 `unauthorized`,
403 `forbidden` / `insufficient_scope` (`scope` names the missing one), 404
`not_found`, 409 `conflict`. Lists take `cursor` and return `next_cursor`.

| method & path | does | scope |
|---|---|---|
| `GET /me` | who you are, your scopes and tools | — |
| `GET /documents?q&status&kind&archived&added_by&collection&limit&cursor` | search | read |
| `POST /documents` | `document_add` body | documents:write |
| `GET /documents/{id}` · `GET /documents/{id}/text?from_block&max_chars` | read | read |
| `PATCH /documents/{id}` | `document_update` body | documents:write |
| `PUT /documents/{id}/expiry` `{ttl|expires_at}` · `DELETE …/expiry` | expiry (sender only) | documents:write |
| `POST /documents/{id}/notes` `{quote?, block?, body}` | anchored note | notes:write |
| `POST /documents/{id}/archive-proposal` `{reason}` | propose | organise |
| `GET /annotations?article&author&since&limit` | list | read |
| `POST /annotations/{id}/replies` `{body}` | reply | notes:write |
| `PATCH /annotations/{id}` `{body}` · `DELETE /annotations/{id}` | edit / withdraw your own note | notes:write |
| `GET /collections?owner&kind` · `GET /collections/{id}` | list / one | read |
| `POST /collections` · `PUT /collections/{id}` | `collection_upsert` | organise |
| `PUT /collections/{id}/items` `{items, mode}` · `DELETE /collections/{id}` | items / soft delete | organise |
| `GET /suggestions` · `PUT /suggestions` `{items, note}` | every agent's lists / set yours | read / organise |
| `GET /feed` · `GET /cards` | feed + your cards / your cards | read |
| `PUT /cards/{key}` · `DELETE /cards/{key}` | upsert / remove | feed:write |
| `GET /events?cursor&kind=…&kind=…&limit&mine=1` | poll | read |
| `GET /stats?days` | reading stats | read |
| `GET /tools` · `POST /tools/{name}` | the MCP catalogue over REST | per tool |

The three pre-existing routes keep working unchanged: `GET /api/agent/library`,
`GET /api/agent/documents/{id}/text`, `POST /api/agent/suggestions` (now
accepting any agent token with `read`; suggestions need `organise`).

---

## MCP reference

Endpoint `POST https://reader.example.com/mcp`, Streamable HTTP, **stateless**:
one JSON response per request, no SSE, no `Mcp-Session-Id`. Implemented in
Flask (`pkm/mcp.py`), dual-era:

* **2026-07-28** (modern): each request carries
  `params._meta["io.modelcontextprotocol/protocolVersion"]` and the
  `MCP-Protocol-Version`, `Mcp-Method` (and for `tools/call`, `Mcp-Name`)
  headers; mismatches → 400 with JSON-RPC error `-32020` (HeaderMismatch);
  an unsupported version → 400 `-32022` with `data.supported`. `server/discover`
  returns `supportedVersions`, capabilities, serverInfo and `instructions`.
  Results carry `resultType: "complete"`. Unknown method → 404 `-32601`.
* **2025-11-25 / 2025-06-18 / 2025-03-26** (legacy): `initialize` (returns the
  requested version if supported, else 2025-11-25, plus `instructions`), then
  requests with an `MCP-Protocol-Version` header (absent = 2025-03-26).
* Notifications → `202` empty. `GET`/`DELETE /mcp` → `405` (no standalone
  stream, no sessions). Batches → 400. `ping` → `{}`.
* `Origin`, when present, must be this server, `https://claude.ai`,
  `https://claude.com`, or listed in `MCP_ALLOWED_ORIGINS` (else 403).
* No/invalid token → `401` with
  `WWW-Authenticate: Bearer resource_metadata="https://reader.example.com/.well-known/oauth-protected-resource/mcp", scope="read documents:write notes:write organise feed:write"`.
* `tools/list` lists only the tools your scopes allow. Tool results:
  `content: [{type: "text", text: <JSON>}]`, `structuredContent: <object>`,
  `isError`. Service errors (invalid, forbidden, not found, missing scope) are
  tool results with `isError: true` and a message the model can act on.

Server `instructions` (the etiquette) are in `pkm/tools.py` (`INSTRUCTIONS`).

| tool | scope | what |
|---|---|---|
| `library_search` | read | find documents (query, status, kind, archived, added_by, collection, `instant`, paging); instants are left out unless `instant` is `true` or `"any"` |
| `document_get` | read | everything about one document (`instant`, `saved_forever`) |
| `document_text` | read | numbered blocks, paged |
| `document_add` | documents:write | url / markdown / text / file, note, ttl/expires_at, meta, `instant` |
| `audio_add` | documents:write | `url` of a YouTube / podcast / audio / video link: queued for download into the owner's podcast feed (not the reading library) |
| `audio_list` | read | the audio queue, newest first (`limit`, `status`) |
| `audio_get` | read | one audio item by `item_id` |
| `document_update` | documents:write | title, author, meta, note; expiry (sender only) |
| `annotations_list` | read | highlights, notes, ink, agent notes |
| `note_add` | notes:write | margin note anchored by quote / block / document |
| `note_reply` | notes:write | reply to an annotation |
| `collections_list` | read | collections with items |
| `collection_upsert` | organise | create/change your collection (+ items) |
| `collection_set_items` | organise | replace / append / remove items |
| `reading_suggest` | organise | your "read next" list |
| `archive_propose` | organise | propose archiving (owner decides) |
| `feed_get` | read | the composed home screen + your cards |
| `card_upsert` | feed:write | write/update a card by key |
| `card_remove` | feed:write | remove your card |
| `events_since` | read | poll the event log |
| `reading_stats` | read | reading time by day / document |
| `feedback_give` | read | tell the owner how this interface is working (kind, message, tool?, detail?); shown on `/agents/feedback` (short link `/feedback`) |
| `feedback_list` | read | feedback agents have given, oldest first, from `since` (an id; pass `next_since` back); for a scheduled reviewer. REST `GET /api/agent/v1/feedback?since=` |

---

## OAuth flow

`pkm/oauth.py` is the authorization server; the MCP endpoint is the protected
resource. Issuer = `BASE_URL`; resource = `BASE_URL + "/mcp"`.

| endpoint | spec |
|---|---|
| `GET /.well-known/oauth-protected-resource/mcp` (and `/.well-known/oauth-protected-resource`) | RFC 9728: `resource`, `authorization_servers: [issuer]`, `scopes_supported`, `bearer_methods_supported` |
| `GET /.well-known/oauth-authorization-server` | RFC 8414: endpoints, `code_challenge_methods_supported: ["S256"]`, `token_endpoint_auth_methods_supported: ["none"]`, `client_id_metadata_document_supported: true`, `authorization_response_iss_parameter_supported: true` |
| `POST /oauth/register` | RFC 7591 DCR, public clients (`token_endpoint_auth_method: none`); redirect URIs must be https or http loopback. 10/hour per client IP |
| `GET /oauth/authorize` | requires the owner's login session (redirects to `/login`); validates client, redirect URI (exact; loopback any port), PKCE S256, `resource`; shows a consent page naming the client, its redirect host (with a warning for loopback-only clients) and checkboxes per scope |
| `POST /oauth/authorize` | the owner's answer (session CSRF token); redirects with `code`, `state`, `iss` (RFC 9207) or `error=access_denied` |
| `POST /oauth/token` | form-encoded (JSON accepted). `authorization_code`: single-use code (5 min), client, redirect URI, PKCE verifier, resource must match; a replayed code revokes what it produced. `refresh_token`: rotating; reuse of a rotated token revokes the whole chain; may narrow, never widen, scopes. Access 1 h, refresh 60 d. 30/min per IP |
| `POST /oauth/revoke` | RFC 7009; revokes the token's chain |

Clients identify themselves with **DCR** or a **Client ID Metadata Document**
(an https `client_id` URL; fetched with a 5 s timeout, ≤ 64 KB, no private
addresses, `client_id` must equal the URL, cached 24 h). Codes and tokens are
stored as sha256 hashes. Tokens are audience-bound: `/mcp` accepts only tokens
issued for its resource; REST does not accept OAuth tokens.

Each approved client acts as an `agents` row of kind `oauth`. Claude.ai
registers a new DCR client on each fresh connection, so the consent page
offers to **continue as the existing agent of the same name** (default) —
cards, collections and audit stay under one id — or to connect as a separate
new agent.

---

## Connecting agents

### Claude.ai (and Claude Desktop / mobile)

1. Settings → Connectors → **Add custom connector**.
2. URL: `https://reader.example.com/mcp`. Leave client ID/secret empty.
3. Connect: Claude discovers the metadata, registers itself, and opens
   `https://reader.example.com/oauth/authorize`. Sign in as the owner if asked,
   untick any scope you do not want, **Allow**.
4. The agent appears on `/agents` (as "Claude" unless renamed).

Redirect URI used by the hosted apps: `https://claude.ai/api/mcp/auth_callback`.

### Claude Code

```
claude mcp add --transport http reading https://reader.example.com/mcp
```

then `/mcp` in Claude Code → authenticate (a browser opens the consent page;
Claude Code uses its own client metadata document and a loopback redirect on
an ephemeral port, which is accepted on any port). Or, with a token from
`/agents`:

```
claude mcp add --transport http reading https://reader.example.com/mcp \
  --header "Authorization: Bearer pkm_…"
```

### A script / GrokBot

Create a token on `/agents` (choose its scopes; it is shown once). Then:

```bash
T=pkm_…
curl -s https://reader.example.com/api/agent/v1/me -H "Authorization: Bearer $T"
curl -s -X POST https://reader.example.com/api/agent/v1/documents -H "Authorization: Bearer $T" \
  -H 'Content-Type: application/json' \
  -d '{"markdown":"# Today\n\n…","note":"For the train","ttl":"18h"}'
curl -s -X PUT https://reader.example.com/api/agent/v1/cards/brief -H "Authorization: Bearer $T" \
  -H 'Content-Type: application/json' \
  -d '{"kind":"brief","title":"Morning","body":{"text":"Dry until 3pm. Two meetings."}}'
curl -s "https://reader.example.com/api/agent/v1/events?cursor=0&mine=1" -H "Authorization: Bearer $T"
```

GrokBot's existing `AGENT_TOKEN` keeps working on the old routes and on the
new ones as agent `legacy` (`read organise`); widen it on `/agents` if wanted.

---

## Device contract

Everything here is **additive**: every field the device read before is still
present with the same meaning. A client that ignores the new fields behaves
exactly as before. Contract version: `"schema": 2` (absent = 1).

### `GET /api/kobo/sync` — new top-level fields

```json
{
  "schema": 2,
  "feed": [Card, …],
  "collections": [{"id": "grokbot/weekend", "name": "Weekend", "description": "", "kind": "list",
                   "owner": "grokbot", "pinned": false, "ids": ["<doc id>", …]}, …],
  "…": "articles, suggestions, curator, settings, server_time as before"
}
```

`feed` is already ordered and capped (≤ 8). Show it in order.
**Card** (as served):

| field | type | notes |
|---|---|---|
| `id` | string | use in `card-action` ops |
| `agent`, `agent_name` | string | who wrote it (show the name) |
| `key` | string | stable per agent; the same card is updated in place |
| `kind` | string | `brief` `list` `agenda` `document` `quote` `question` `weather` `progress`; **unknown kind → show `title` + `text`** |
| `title` | string ≤ 80 | always present |
| `text` | string ≤ 280 | plain fallback, always present (newlines allowed) |
| `body` | object | per kind, below |
| `priority` | int 0–100 | already applied to the order |
| `pinned` | bool | already applied to the order |
| `actions` | [string] | which controls to offer: `dismiss` `done` `open` `check` `answer` |
| `response` | object\|null | what the owner already did: `{"checks": {"<item id>": true}, "answer": {"choice", "text", "ts"}}` |
| `updated_at`, `expires_at` | string\|null | |

Bodies:

* `brief`: `{"text"}` (≤ 600).
* `list`: `{"items": [{"id", "text", "checked"}], "checkable"}` — draw a
  checkbox per item when `checkable`; a tap sends `check`/`uncheck`.
* `agenda`: `{"date"?, "rows": [{"time", "label", "detail"?}]}`.
* `document`: `{"article_id", "reason", "block"?}` — `open` opens that
  document, at `block` when given, else at the reading position.
* `quote`: `{"article_id", "text", "annotation_id"?, "note"?, "block"?,
  "question"?}` — `open` as for document; with a `question` (and `answer` in
  `actions`), typed text sends `answer` with `text`.
* `progress`: `{"goal", "article_id"?, "min_minutes", "window", "log": [{"date",
  "day", "done", "today", "minutes"}], "done_days", "streak", "pct"?}` — draw
  the days; the server computed them.
* `question`: `{"question", "choices": [string], "allow_text"}` — a tap on a
  choice sends `answer` with `choice`; pen/typed text sends `answer` with `text`.

### `instants` (new, additive)

`GET /api/kobo/sync` also returns `"instants": [Instant, …]`, newest first:
the live instants (see *Instants* under Documents). Each is a document summary
like an `articles[]` entry (`id`, `title`, `hash`, `words`, `mins`, `dek`,
`created_at`, `added_by`, `added_note`, `progress` when set) plus
`instant: true`, `saved` (the owner kept it forever) and, when not saved,
`expires_at`. Bodies are fetched from `/api/kobo/articles/<id>` like any
document. **An instant is never in `articles`** and a client that does not
know the key never sees one. Expired and archived instants are not listed.
Reading one is not engagement: it sends no `keep`, and its sessions are left
out of the reading stats and the daily brief.

### Reactive instants (new, additive)

An `instants[]` entry of a reactive instant has `reactive: {v, hash, rev,
state_ts}`. The device fetches `GET /api/kobo/reactive/<id>` (spec, state and
image list) and `GET /api/kobo/reactive/<id>/img/<image id>`. A device that
does not know `reactive` shows the plain-text body; one that does ignores a
spec whose block count differs from the body's paragraph count, or whose `v`
it does not support.

### Per-document fields in `articles[]` (present only when set)

| field | meaning |
|---|---|
| `added_by` | agent id that sent it (absent = the owner saved it) |
| `added_note` | the agent's "why I'm sending you this" |
| `expires_at` | when it leaves the reading list unless the owner engages; absent once kept/permanent |

A document that expires simply stops being listed (it is archived), exactly
like one archived elsewhere.

### `GET /api/kobo/annotations` — new fields on every item

| field | meaning |
|---|---|
| `author` | `"user"` for the owner's own (every older row), else the agent id |
| `parent_id` | the annotation this one replies to, or null |

Agent notes and replies have `kind: "note"` and `data` =
`{id, article, author, parent, start, end, para, text, note: {type: "text", text}, anchor, created_at}`
(`start`/`end` inclusive global word indices, `para` block index; all three
null when `anchor` is `document`; `anchor` = `exact` | `normalized` | `block` |
`document`). Today's build reads only `kind == "highlight"`, so these are
ignored by it.

### `POST /api/kobo/push` — new ops (idempotent by op `id`, like all ops)

```json
{"id": "<unique>", "op": "card-action",
 "data": {"card": "<card id>", "action": "check|uncheck|dismiss|done|answer|open",
          "item": "<list item id>", "checked": true,
          "choice": "<one of the choices>", "text": "<written answer>", "ts": "<RFC 3339>"}}

{"id": "<unique>", "op": "reply",
 "data": {"id": "<new annotation id>", "parent": "<annotation id>", "text": "<reply>", "created_at": "<RFC 3339>"}}

{"id": "<unique>", "op": "keep", "data": {"article": "<doc id>"}}

{"id": "<unique>", "op": "instant",
 "data": {"article": "<instant id>", "life": "hour|day|week|forever|archive", "ts": "<RFC 3339>"}}

{"id": "<unique>", "op": "reactive-state",
 "data": {"article": "<reactive instant id>", "vars": {"price": 24, "plan": "m"}, "ts": "<RFC 3339>"}}
```

* `answer` marks the card done; `dismiss`/`done` remove it from the feed;
  `check`/`uncheck` need `item`; `open` is informational. An unknown card id
  is a no-op; a bad item or choice fails that op (reported in `failed`).
* The existing `{"op": "event", "data": {"type": "keep", "article"}}` is the
  canonical keep: it answers archive proposals **and** cancels expiry. `keep`
  is an alias for clients that prefer an op.
* An owner highlight note (or `reply` text) starting with `?` or `@agent`
  reaches that agent as an `ask` event; no device change needed. Handwritten
  ones do too, once read (see Annotations above).

### Unchanged but now shared by every agent

* `suggestions`: the most recently written agent's list (was: the last writer's).
* `curator.prune`: the curator's open proposals first (in its order), then
  other agents' open proposals, each with an extra `agent` field. Keep/Drop
  works the same way for all of them.
* `curator.threads` and per-article `threads`: the curator's thread
  collections, exactly as before.

---

## Operations

* **Startup**: `pkm.init_app` runs migrations in every web worker
  (`BEGIN IMMEDIATE`, so concurrent workers serialise) and `cleanup.py` runs
  them too. Idempotent; on an empty change they take milliseconds.
* **Rate limits**: Flask-Limiter's default limit keys on `remote_addr`, which
  behind Caddy + Cloudflare Tunnel is the proxy for everyone; the new
  blueprints are exempt from it and limited per bearer token (600/min for
  REST and MCP) and per `CF-Connecting-IP` for OAuth endpoints.
* **Config**: `BASE_URL` must be the public https URL (it is the OAuth issuer
  and the MCP resource). Optional `MCP_ALLOWED_ORIGINS` (comma-separated).
* **Tests**: `pip install -r requirements-dev.txt && pytest tests`. The
  contract test replays `tests/fixture_data.py` against a copy of main's
  populated database and checks every recorded field.

## Sources

Checked while implementing (December 2026):

* MCP specification 2026-07-28 — Authorization
  (https://modelcontextprotocol.io/specification/latest/basic/authorization),
  Authorization Server Discovery, Client Registration (CIMD preferred, DCR
  deprecated but supported), Transports / Streamable HTTP (request-metadata
  headers, `HeaderMismatch` -32020, 405 for GET/DELETE, `Origin` → 403,
  notifications → 202), Versioning (dual-era servers, `UnsupportedProtocolVersionError`
  -32022), `server/discover`.
* Claude connector documentation — Authentication for connectors
  (https://claude.com/docs/connectors/building/authentication): callback
  `https://claude.ai/api/mcp/auth_callback`; Claude Code's loopback redirect on
  any port for `localhost` and `127.0.0.1`; CIMD used only when the AS
  advertises `client_id_metadata_document_supported` and `none` in
  `token_endpoint_auth_methods_supported`, else DCR; S256 PKCE always; 401 with
  `resource_metadata` required; `resource` must equal the URL entered; first
  `authorization_servers` entry only; form-encoded token requests; rotating
  refresh tokens with `invalid_grant`; 10 s / 30 s endpoint timeouts.
