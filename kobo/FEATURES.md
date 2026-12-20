# Features — the parity specification

This file describes what the Kobo reading app (`app/`, deployed as
`listenlater`) does, feature by feature, precisely enough that someone who has
never held the device could build a matching client. It is the document the
web reader (`templates/reader.html` at the top of this repository, served at
`/read`) is built from. The Kobo is the lead client: features are designed
there first and the web reader follows.

Everything here was read from the code on branch `reubenos` (commit `b276c8d`,
2026-12-01). Where a behaviour has only been seen in the simulator, or is not
finished, the feature says so.

---

## 0. How this file is kept

1. **Any change to what the Kobo app does changes this file in the same
   commit.** That includes a new label, a changed threshold, a new op, a
   removed screen. Add a feature with a new id, or edit the existing one; never
   reuse an id for something else. A retired feature keeps its id with the
   word *Removed* and the date.
2. **Screenshots are regenerated in the same commit** when a screen they show
   changed: run `docs/screens/update.sh` (it builds the simulator, runs it and
   refreshes exactly the curated set in `docs/screens/`). If a new screen
   deserves a picture, add its simulator snapshot name to the list in that
   script and reference the file from the feature.
3. **The web reader follows in batches, not commit by commit.** The Kobo is
   where ideas are tried, and many are reworked before they settle; building
   each one twice is waste. Two tiers decide what the web owes:
   - **Shared tier (the web must match):** the data both clients touch (§1,
     §11, §14: positions, highlights, notes, archive state, ops) and the core
     reading loop (the desk, notes on highlights, position sync, highlight
     behaviour, groupings and lists, agent notes, the document menu, review to
     drop, agent-sent documents). A Kobo change to the data contract is
     brought to the web straight away, because a mismatch there loses data.
   - **Kobo tier (the web follows only when asked):** everything else,
     including the Today feed, the title block, the footer figure and chapter
     list, row details, the picture viewer and pen ink. It is documented here
     so a later batch has something to build from.
   When a batch is done, whoever built it
   reads this file, changes `templates/reader.html`, and the *Web today* line
   of every feature it touched and §13 are updated here.
4. A feature marked **e-ink only** is device plumbing and has no web
   counterpart. A feature marked **touch equivalent needed** depends on the
   pen, the pen's side button, the physical page buttons or handwriting: its
   *intent* is stated so the web client can choose a natural iPad or phone
   equivalent, and one is suggested.

### Reading a feature entry

Each feature has a stable id (`LIST-03`), then:

- **Behaviour** — what the owner sees and does, with exact labels in quotes.
- **Data** — what it reads from the server and what it writes back. Field and
  op names are exactly as they are in the code.
- **Applies to** — *every client*, *e-ink only*, or *touch equivalent needed*.
- **Web today** — *Has*, *Partly* (with what is missing or different), or
  *Missing*. *N/A* for e-ink only features.
- **Screens** — screenshots in `docs/screens/`, where there is one.

Screens on the device are 1264 × 1680 pixels, portrait, black and white with a
colour filter. Pixel sizes quoted below are device pixels; a web client should
keep the proportions and intent, not the numbers.

---

## 1. Shared foundations (every client must get these exactly right)

These are not features the owner sees, but every feature below depends on them.
A client that gets one of these wrong corrupts data for the other client.

### FND-01 Documents are blocks

A document arrives as an ordered list of **blocks** from
`GET /api/kobo/articles/<id>`:
`{"t": "p" | "h" | "li" | "quote" | "img", "text": "...", "level": 1..3 (headings), "src": "<n>" (images)}`,
plus `toc: [{"block": <index>, "title": "..."}]` (headings of level 1 and 2, at
most 200). Block N on every client is block N on the server: nothing may be
dropped, merged, split or reordered when a client builds its view, because
positions, highlights, ink and agent notes all address blocks by index. An
image block keeps its index even when its picture is missing (the server
answers 404 for decorative images; the block then takes no space but still
counts).

### FND-02 Positions are block + word, never pages

A reading position is `{block, word}`: the block at the top of what is on
screen, and optionally a word offset inside it. It means the same thing at any
font size, on any screen, in any orientation. `pct` is carried alongside for
lists and progress bars only. The Kobo always writes `word: 0` (it records the
first block that starts on the page); the web writes a word offset when a page
begins in the middle of a long paragraph. Both must accept either.

### FND-03 Words are numbered globally

A highlight, an agent note and word-anchored ink address words by **global word
index**: the count of whitespace-separated words of every non-image block, in
block order, starting at 0, figures counting for none. "Whitespace" is Go's
`strings.Fields` definition (Unicode white space; U+FEFF is *not* a space). The
web reader already tokenises with that rule (`WORD` in `reader.html`). Ranges
are inclusive: `start..end`.

### FND-04 Every change is an op, pushed later

Clients never edit server state directly; they queue **ops** and push them in
one request: `POST /api/kobo/push` with
`{"device": "<name>", "ops": [{"id": "<unique>", "op": "...", ...}]}`. The
server answers `{"stored": [ids], "failed": [{"id", "error"}]}`; a client
deletes exactly the stored ids from its queue. Op ids must be unique for ever:
the server silently ignores an id it has seen. Op shapes:

| op | body | written by |
|---|---|---|
| `add`, `update`, `delete` | `"highlight": {id, article, start, end, text, color, note?, created_at}` | HL-01, HL-05, NOTE-08 |
| `progress` | `"data": {article, block, word, pct, finished, ts}` | READ-11 |
| `event` | `"data": {type, article, ts, data}` — types `open`, `finish`, `session`, `keep`, `drop` | READ-11, READ-12, LIST-13, LIST-14 |
| `archive` | `"data": {article}` (Kobo) or `{article, archived: true/false}` (web) | LIST-15, LIST-13 |
| `add-margin`, `delete-margin` | `"data": MarginInk` / `{id, article}` | INK-01, INK-02 |
| `para-margin` | `"data": {id, article, para, left, right, created_at}` | INK-03 |
| `reply` | `"data": {id, parent, text, created_at}` | AGENT-02 |
| `card-action` | `"data": {card, action, ts, item?, checked?, choice?, text?}` | FEED-02 … FEED-07 |
| `instant` | `"data": {article, life, ts}` — `life` is `hour`, `day`, `week`, `forever` or `archive` | INST-01 |

Reader layout settings are the one exception: they go up with
`PUT /api/kobo/settings` (READ-07).

### FND-05 What a client pulls

`GET /api/kobo/sync` returns, among other things:

- `articles[]`: `id, title, kind ("article" | "book"), author, source (host name),
  source_url, hash, dek, mins (words / 230, at least 1), words, images,
  created_at, progress {block, word, pct, finished, ts, device}`, and when set:
  `threads [names], topics [tags], doc_type, summary, question (END-01), added_by, added_note,
  expires_at`. Server order is newest `created_at` first; archived and expired
  documents are not listed.
- `suggestions: [{id, reason}]` — what an agent picked to read next, ranked.
- `curator: {threads: [{id, name, summary, ids}], prune: [{id, reason, agent?}], note, updated_at}`.
- `feed: [Card]` — the home screen, already ordered and capped (§8).
- `settings: {reader: {...}, ts}` — shared layout (READ-07).
- `stats` — the reading habit numbers (STAT-01), worked out after the sync's
  push, so they include the sitting just sent.

`GET /api/kobo/annotations` (all, or `?article=<id>`) returns
`{annotations: [{id, kind, article, device, updated_at, data, author, parent_id}]}`
with `kind` one of `highlight`, `margin`, `ponder`, `layout`, `note`. Deleted
rows are not returned. Without `?article=` only the 500 most recently updated
rows come back.

---

## 2. Navigation

### NAV-01 Two home screens: Today and Reading

**Behaviour.** The app opens on **Today**, the home feed (§8). The other
top-level screen is **Reading**, the reading list's desk (LIST-01). The page
buttons move between the two and wrap around (next from Reading goes back to
Today). Today can be several pages (FEED-01): next walks through them first,
then goes on to Reading; back from Reading lands on Today's last page, and
next from Reading on its first. The footer's "<n> / <total>" counts Today's
pages and Reading together. These are the only two top-level screens.

**Applies to.** Every client. **Touch equivalent:** the web reader should have
the same two destinations, for example as two tabs.

**Web today.** *Has.* Tabs "Today", "Reading" and the web-only "Stats"; the app
opens on Today. The Kobo reaches its Stats screen from the reading band on
Today (STAT-01), not from a third home screen.

**Screens.** `home-feed.png`, `queue-desk.png`.

### NAV-02 Going in and coming back out

**Behaviour.** The app is a stack of levels: home screen → grouping → list →
document. A tap on a row goes one level in. Coming back out one level, by any
of these:

- holding either page button for 550 ms: it goes up at that moment, while
  the button is still down (since 2026-12-02; before, on release), and the
  release then does nothing;
- tapping the boxed back chevron at the left of a list's title (on every
  grouping, list and "Review to drop" screen);
- pressing "back" (the previous-page button, or a finger swipe to the right)
  on the first page of a grouping, list or review screen;
- in a document, "Back to the queue" in the document menu (READ-05).

Coming back to a level restores the page you were on at that level (remembered
per level for the session, not across restarts). A list opened from a door or
a group, or whose filter changes, starts again at page 1.

**Applies to.** Touch equivalent needed for the long press: the intent is
"back out without looking for a control". On the web, a visible back button,
the browser's back gesture, and the Escape key.

**Web today.** *Has.* Every level is a URL: the boxed back chevron, the
browser's back gesture and Escape each come out one level, and each level's
scroll position is remembered for the session. Opening from the desk or the
feed passes through "Everything" (finishing it skips that and lands on the
desk, END-01). There is no long press (no page buttons).

### NAV-03 Moving sideways: pages

**Behaviour.** At every level, the next-page button (key 194, or 109) and the
previous-page button (193, or 104) move one page; a finger swipe sideways of at
least 110 pixels that is more than twice as wide as it is tall does the same
(swipe left = next, right = previous). Pen strokes and side-button strokes
never turn pages. Inner levels stop at their first and last page (no
wrap-around). **A tap never turns a page** on the Kobo: taps are for opening
things. The config key `swapbtn` swaps the two buttons; in upside-down and
one landscape orientation they are swapped automatically. An external
keyboard's right arrow, down arrow, Page Down, space and Enter act as "next";
left, up, Page Up and Backspace as "previous".

**Applies to.** Every client, with a touch equivalent for the buttons.

**Web today.** *Has* (paged mode: tap zones at the left and right 22 % of the
screen on a tablet, 30 % on a phone; a quick finger swipe of 45 px; arrow keys,
Page Up/Down and space). The tap zones are a web addition and may stay. A pen
stroke never turns a page.

### NAV-04 Footer: where you are

**Behaviour.** Every screen except an open document has a footer: a hairline,
then at the left a breadcrumb of the levels joined by "  ›  " — "Today" or
"Reading", then the grouping title ("By length", "By type", "Threads", "By
source"), "Review to drop", and the list's name ("Everything" or the group's
name) — and at the right "page / pages" when there is more than one page.

**Applies to.** Every client (as a breadcrumb or title).

**Web today.** *Has*, as a breadcrumb line above the tab bar ("Reading  ›  By
length  ›  Under 10 min"). Lists scroll, so there is no "page / pages".

### NAV-05 Status bar and control centre

**Behaviour.** A 56-pixel status bar at the top of every screen (hidden in a
document, READ-04) shows the day and time at the left ("Tue 1 Dec  17:15"),
and at the right the Bluetooth and Wi-Fi icons (struck through when off), the
battery percentage ("+" in front while on the charger, including a
battery the charger has paused: "Full" or "Not charging") and a battery icon; while
Wi-Fi is kept on, the words "wifi kept on". A tap on the bar (or up to 30
pixels below it) opens the **control centre**, from the pages opened from it
too (the Battery page, the scratchpad, Claude), where the tap must come down
on the bar itself and a note is saved on the way: tiles "Rotate", "Auto", "Wi-Fi",
"Bluetooth", "Sleep", "Note" (the scratchpad, DEV-10), "Claude" (briefing
Claude Code, DEV-13), "Kobo" (switch to the stock Kobo software); sliders
"Brightness" and "Warmth"; battery detail (a battery icon, the percentage
and a "›", then "charging", "plugged in, full", "plugged in, not charging"
or "on battery"; a tap anywhere on that row opens the Battery page, DEV-15), with a
line for the pen (when the
screen last sensed it, "charge not readable", and the raw undecoded pen
signals — the pen's low-battery warning is not decoded, so the line never
says the pen is fine); network and storage; "reubenOS
build … · last sync <time | never | failed <time> | not set up>"; "Wakes to sync
<01:00 and HH:MM | off>" with "change" (DEV-11); buttons "Sync
now" (shows "Syncing…" while one runs), "Layout" (READ-07), "Restart" and
"Power off" (each needs a second tap on "Confirm?"). A tap below the panel
closes it.

**Applies to.** E-ink only, except two parts every client needs: a way to open
the reading layout (READ-07) and an indication of when the library was last
refreshed with a way to refresh it (SYNC-01).

**Web today.** *N/A* for the device controls. The web is live (it loads on
open and when the tab becomes visible again), so "Sync now" has no direct
counterpart.

---

## 3. The reading list

The reading list has three layers: the **desk** (what is open, what is next,
and five ways in), **groupings** (the same unfinished library grouped by
length, type, thread or source), and **lists** (documents, one per row, with a
reading-state filter).

### LIST-01 The desk: header and totals

**Behaviour.** The Reading screen opens with the title "Reading" and, at the
right of the title, "<N> to read  ·  <time>", where N counts every document
that is not finished and time is the sum, over those documents, of
`mins × (1 − pct)` rounded to whole minutes. Times are written "<n> min" below
90 minutes and "<n> h" (rounded to the nearest hour) from 90 minutes up; this
formatting is used everywhere in the list.

**Data.** `articles[].mins`, `articles[].progress.{pct, finished}`.

**Applies to.** Every client.

**Web today.** *Has*, from the server's `mins`, written "<n> min" / "<n> h".
The web-only measured pace survives only in Everything's summary line ("… left
at your pace").

**Screens.** `queue-desk.png`.

### LIST-02 The desk: the curator's note

**Behaviour.** If the server's curator left a note, it is shown under the
title in the small face, wrapped, at most four lines.

**Data.** `curator.note`.

**Applies to.** Every client.

**Web today.** *Has.*

### LIST-03 The desk: OPEN

**Behaviour.** A section labelled "OPEN" lists the documents in progress (not
finished, and with a position past the start), most recently read first (by
`progress.ts`), at most two, and fewer if the screen is short. Each is a
document row (LIST-06); a tap opens it at its position (READ-01). With nothing
in progress the section reads "Nothing open. Pick something below."

**Data.** `articles[].progress.{block, pct, finished, ts}`. "In progress" means
`finished` is false and `block > 0` or `pct > 0`.

**Applies to.** Every client.

**Web today.** *Has* (always up to two, not fewer on a short screen).

### LIST-04 The desk: NEXT

**Behaviour.** A section labelled "NEXT" lists unread documents, as many as fit
above the doors. First come the agent's suggestions, in the server's order,
skipping any that are not on the list, are finished, or are already shown
under OPEN; each shows the agent's reason as its second line instead of the
byline. (Changed 2026-12-02: a suggestion used to leave NEXT the moment it was
opened, so the list reshuffled with every document touched.) Then every other
unread document in server order (newest first). When at least one suggestion is
shown the label is "NEXT  ·  SUGGESTED FIRST". With no unread documents the
section reads "Nothing unread." A tap opens the document.

**Data.** `suggestions[{id, reason}]`, `articles[]`.

**Applies to.** Every client.

**Web today.** *Has*, with the older rule: a suggestion leaves NEXT once it
has been opened. NEXT is trimmed to the rows that fit above the doors,
keeping at least three.

### LIST-05 The desk: the doors

**Behaviour.** Along the bottom of the desk, one boxed strip divided into equal
cells: "Length", "Type", "Threads", "Source", "Everything", and, only when the
curator or an agent has proposals that still apply, "Drop? <n>". The first four
open the grouping of that name (LIST-07 to LIST-11), "Everything" opens the
full list (LIST-12) with no group filter, "Drop? n" opens Review to drop
(LIST-13).

**Applies to.** Every client.

**Web today.** *Has* (the strip is pinned above the breadcrumb and tab bar).

**Screens.** `queue-desk.png`.

### LIST-06 A document row

**Behaviour.** One row per document, used on the desk and in every list:

- **Title** on one line (cut with an ellipsis), bold unless the document is
  finished; finished titles are in the regular face and grey.
- **Figure** at the right: "<time>" for unread, "<time> left" for in progress
  (time = `mins × (1 − pct)`), "finished" for finished.
- **Second line**, small and grey: the agent's reason (desk NEXT only), else
  the byline — the author, else the source host name, else "saved article" /
  "saved book". A byline that runs a date into the name ("Samuel HughesFeb 04,
  2026") is split with "  ·  ". When an agent sent the document, the line
  starts "from <Agent>, <expiry>  ·  " (LIST-14).
- **Progress bar** for in-progress documents: a small outlined bar under the
  figure, filled to `pct`.
- **A book** has a thin black spine down the left edge of its row.
- A hairline under each row. The summary (`dek`) is not shown.

**Data.** `title, author, source, kind, mins, progress, added_by, expires_at`.

**Applies to.** Every client.

**Web today.** *Has.* Rows have no archive button: swipe a row left to archive,
with "Undo" (web-only).

### LIST-07 Grouping by length

**Behaviour.** "By length" groups every unfinished document into, in this fixed
order: "Under 10 min" (`mins < 10`), "10 to 30 min" (`10 ≤ mins ≤ 30`), "Over 30
min" (`mins > 30`), and "Books" (every book, whatever its length). Empty groups
are not shown.

**Data.** `mins`, `kind`.

**Applies to.** Every client.

**Web today.** *Has.* The web-only "Short", "Medium", "Long" chips remain on
Everything.

**Screens.** `queue-groups-length.png`.

### LIST-08 Grouping by type

**Behaviour.** "By type" groups unfinished documents by the catalogue's
document type, named: essay → "Essays", news → "News", research_paper →
"Papers", report → "Reports", book → "Books", tutorial → "Tutorials",
reference → "Reference", transcript → "Transcripts", correspondence → "Email
and letters", other → "Other". Every book goes to "Books". A document the
server has not catalogued yet goes to "Not catalogued yet". Groups are ordered
by size, largest first, then alphabetically.

**Data.** `doc_type`, `kind`.

**Applies to.** Every client.

**Web today.** *Has.*

### LIST-09 Threads

**Behaviour.** "Threads" groups unfinished documents by the curator's threads
(ordered reading lists on one subject). Once the curator has run, the groups
are its threads in its own order, then "Not in a thread" last; a document can
be in more than one thread. Each thread row's second line is the thread's
one-line summary. Before the curator has run, threads fall back to the
catalogue's topic tags: only a tag shared by at least two documents makes a
group; a document whose tags are all unique goes to "One-off topics"; one with
no tags to "No topic yet"; those groups are ordered by size, then name. Inside
a thread the list is in the curator's reading order (LIST-12).

**Data.** `curator.threads[{name, summary, ids}]`, `articles[].threads`,
`articles[].topics`.

**Applies to.** Every client.

**Web today.** *Has.*

**Screens.** `queue-threads-uncatalogued.png` (the simulator has no curator
data, so it shows the not-yet-catalogued state).

### LIST-10 Grouping by source

**Behaviour.** "By source" groups unfinished documents by the source host name
(`source`); every book goes to "Books"; a document with no source to "Email and
uploads". Ordered by size, then name.

**Data.** `source`, `kind`.

**Applies to.** Every client.

**Web today.** *Has.*

### LIST-11 A grouping screen

**Behaviour.** Header: back chevron, the grouping's title ("By length", "By
type", "Threads", "By source"), at the right "<n> groups" ("1 group"), and a
heavy rule. One row per group, about eleven to a page in portrait:

- the group name, bold, at the left; the number of documents, large, at the
  right;
- a small grey second line: "<time> to read" (the sum of what is left in its
  documents) then, after "  ·  ", the thread's summary for a curator thread, the
  document's title when the group holds one document, otherwise "newest:
  <title of its newest document>".

Finished documents are never counted. A tap on a group opens its list
(LIST-12) with the reading-state filter reset to "To read". If the grouping is
"By type" or "Threads" and the only group is one whose name begins "No" ("Not
catalogued yet", "No topic yet", "Not in a thread"), the line "The server
hasn't catalogued these yet. Sync again in a while." appears above it. With
nothing unfinished at all: "Nothing to read."

**Applies to.** Every client.

**Web today.** *Has*; the group rows scroll instead of paging.

**Screens.** `queue-groups-length.png`, `queue-threads-uncatalogued.png`.

### LIST-12 A list of documents

**Behaviour.** Header: back chevron; the title "Everything" for the whole
library, or the group's name (first letter capitalised); at the right
"<n> documents" (how many pass the filter). Under it one line of four filter
words: "To read", "Reading", "Finished", "All"; the chosen one is black and
underlined, the others grey. "To read" (the default) is every document not
finished; "Reading" only those in progress; "Finished" only finished; "All"
everything. Changing the filter goes back to page 1.

On the same line, from the right, four order words (added 2026-12-01):
"Newest", "Oldest", "Shortest", "Longest", marked the same way; they are left
out when the screen is too narrow for both sets. Changing the order goes back
to page 1.

Order: under "Newest" (the default), server order: newest saved first (an
Instapaper import carries the time it was saved there, not the time it was
imported). Until 2026-12-03 "Newest" put documents in progress first, which
buried a fresh save under everything half-read; the "Reading" filter word is
the way to see those. With the "Finished" filter word, "Newest" means most recently finished
first (`progress.finished_at`: the server's latest finish event, else the
position's time; a document finished on this device since the last sync goes
by its own position's time). Inside a curator thread, the thread's own order wins
(documents it does not list go last). "Oldest" is server order reversed;
"Shortest" and "Longest" go by reading time (the whole document's, not what
is left), newest first among equals. These three override a thread's order. Rows (LIST-06) are paged, eleven to a
page in portrait and eight in landscape. Empty: "Nothing here in this state."
A tap on a row opens the document (READ-01).

What is remembered: the order is saved on the device (`device.json`, not
synced); the filter lasts until the app restarts (it is not saved); it is the same filter object for "Everything" and for every group's
list. Opening a document from the desk or the feed passes through "Everything"
(so coming back out of the document lands on the full list, not the desk).

*Source note:* the filter (`LibFilter.match` in `app/library.go`) also has kind
and length fields. A length filter returns before the group is checked, so a
length filter combined with a group would ignore the group. No screen sets a
length filter today.

**Data.** `articles[]`, `progress`, `curator.threads[].ids`.

**Applies to.** Every client.

**Web today.** *Has*, scrolling instead of paging. The filter is remembered in
the browser, not just for the session. Everything adds web-only refinements: an
"Unread" filter word, kind and length chips, and a fifth order word,
"Closest" (to finished). A group's list uses the Kobo's filter and orders.

**Screens.** `queue-everything.png`, `queue-group-list.png`.

### LIST-13 Review to drop

**Behaviour.** Opened from the "Drop? <n>" door. Header: back chevron, "Review
to drop", "<n> suggestions". For each proposal that still applies (the
document is still on the list and not finished), about seven to a page: the
document's title in bold, the proposer's reason under it, and three buttons:
"Keep" (outlined), "Drop" (filled black), "Open" (outlined).

- **Keep** sends a `keep` event; the proposal disappears here and the curator
  will not propose it again.
- **Drop** archives the document (`archive` op) and sends a `drop` event with
  `{"reason": "<the proposal's reason>"}`; the document leaves the list.
- **Open** opens the document over this screen; coming back returns here.

Answered proposals are removed from the device's copy immediately (they come
back only if the server proposes them again). Empty: "Nothing left to review."
Nothing is ever archived without a tap.

**Data.** Reads `curator.prune[{id, reason}]`. Writes
`{"op": "event", "data": {"type": "keep", "article", "ts", "data": null}}`;
`{"op": "archive", "data": {"article"}}` plus
`{"op": "event", "data": {"type": "drop", "article", "ts", "data": {"reason"}}}`.

**Applies to.** Every client.

**Web today.** *Has* ("Drop" also shows a toast).

*Simulator note:* the simulator has no proposals, so there is no screenshot
of this screen.

### LIST-14 Documents an agent sent, and expiry

**Behaviour.** A document an agent added carries, in its row, "from <Agent
name>" and, if it has an expiry, ", expires in <n> min" (under 90 minutes),
"expires in <n> h" (under 36 hours), "expires in <n> days", or "expiring" once
due. If the agent left a note, it is shown on the first page under the title
(READ-02). The document menu offers "Keep this" (READ-05), which cancels the
expiry. An expired document simply stops being listed by the server.

The agent's display name comes from the feed (`agent_name` of any card by that
agent); failing that, the agent id with its first letter capitalised. "user"
or an empty id is "You".

**Data.** `added_by`, `added_note`, `expires_at` (RFC 3339). Keep writes an
`event` of type `keep`. Reading a document a quarter through, or for five
minutes, also keeps it, except the daily reading brief (FEED-10), which only
an annotation or a keep does.

**Applies to.** Every client.

**Web today.** *Has* (the row's line, the agent's note in the title block,
"Keep this" in the menu).

### LIST-15 Archiving and the list after a sync

**Behaviour.** "Archive" in the document menu (READ-05) hides the document on
this device at once, returns to the list, and starts a sync. Archived
documents never appear in any list or grouping. When a sync finishes and the
desk or a list is on screen, it is redrawn with the new library, positions and
groupings. There is no way to see or restore archived documents on the Kobo.

**Data.** `{"op": "archive", "data": {"article": "<id>"}}` (no `archived`
field: the server treats that as archiving).

**Applies to.** Every client.

**Web today.** *Has*, and more: "Archive" in the document menu, swipe left on a
row to archive, and "Undo" in the toast, which sends `archived: false`
(CONFLICT-08). The web sends `{article, archived: true}`.

### LIST-16 Paper books — *Removed 2026-12-03*

A paper book handed the device to a separate companion app
(`experiments/companion`, since deleted). Replaced by reading on paper inside the reader
(READ-16): the book is an ordinary book in the library, and shows in OPEN as
one.

---

## 4. Reading a document

### READ-01 Opening and resuming

**Behaviour.** A document opens on the page that holds the position the
device knows for it — the newest position from any client as of the last sync
(SYNC-05), or the place it was left earlier in this session. A finished
document opens at its first page (or where it was left this session). Opening
sends an `open` event. Opening does not move the position: only turning a page
does.

**Data.** `progress.block` (the page shown is the one on which that block
starts, or the nearest earlier page with text). Writes
`{"op": "event", "data": {"type": "open", "article", "ts", "data": {"pages": <n>}}}`.

**Applies to.** Every client.

**Web today.** *Has.* A finished document opens at its start; the `open` event
carries `{"pages": <n>}`, the exact count (READ-08; it is sent once the count is in, or after six seconds with the estimate). When the tab returns with a
document open, the web follows a newer position (CONFLICT-05).

### READ-02 The title block

**Behaviour.** For an article (not a book) whose text does not already begin
with its title, the first page starts with the title in the largest heading
face, then the byline in small grey, then — if an agent sent it with a note —
"<Agent>: <note>" in the small face, at most four lines. Books show no title
block (their text opens with its own). The title block is not a block: it
takes no index and holds no words. "Begins with its title" compares the first
block that is not a figure with the title, ignoring case and spacing: it does
when either is a prefix of the other, never when that block is longer than 200
characters; a document with no title gets no title block.

**Data.** `title`, `author`/`source`, `added_by`, `added_note`.

**Applies to.** Every client.

**Web today.** *Has.*

**Screens.** `reader-page.png`.

### READ-03 How blocks are set

**Behaviour.**

- `p`: body paragraphs, left-aligned (justification is stored but not drawn on
  the Kobo), half a line between paragraphs.
- `h`: three sizes by `level` — 1 at 1.5 × the body size, 2 at 1.25 ×, 3 (and
  any heading without a level) at 1.1 ×, all bold. A short line directly under
  a heading (at most 60 characters and 8 words, not ending in . , ; : ! ? … or a
  quotation mark) is set as part of that heading, one level smaller. A heading
  is never left alone at the foot of a page.
- `li`: indented, with a round bullet before the first word.
- `quote`: indented, with a grey rule down its left side.
- `img`: centred, scaled to the text column and at most one page tall; a
  missing or decorative image takes no space.
- **Books only:** a level 1 or 2 heading starts a new page if the current page
  is at least half full; otherwise it follows with a two-line gap.

Inline bold and italic are not available (the server drops them).

**Applies to.** Every client (a scrolling client ignores the page rules).

**Web today.** *Has* (2026-12-03). Headings, list items, quotes and figures are
rendered; a short line under a heading is set as part of it, a level smaller;
in a book, paged, a level 1 or 2 heading starts a new column when the one it
would fall on is at least half full, and otherwise follows two blank lines (a
two-column iPad page breaks to the next column, not the next page). Figure
captions are shown (the Kobo shows none). Scrolling ignores the page rules.

### READ-04 Immersive page and its chrome

**Behaviour.** While reading, nothing but the text and a one-line footer
(READ-08) is on screen: no status bar, no title bar. A tap in the top 150
pixels brings up the status bar and a running head: the title in small capitals
at the left, "<BYLINE>   ·   MENU" at the right, over a heavy rule. With them up,
a tap on the running head opens the document menu (READ-05) and a tap on the
status bar opens the control centre (NAV-05). The next page turn puts them
away.

**Applies to.** Every client.

**Web today.** *Has*, in the web's form. Paged mode reserves a 32 px header row
above the text (below the top safe area), the mirror of the footer. While
reading it shows the title faintly; a tap in the middle of the page, or on the
row, brings back, contents, "Aa" and "⋯" (the document menu) into that row in
place, and a tap on the title opens the menu. The next page turn puts them
away. Nothing covers the text and nothing reflows. Scroll mode keeps an overlay
bar that hides as you scroll. No status bar.

**Screens.** `reader-doc-menu.png` (shows the chrome with the menu open).

### READ-05 The document menu

**Behaviour.** A sheet from the bottom with the document's title and a "close"
button, then these rows, in this order, each with an optional grey note at the
right:

1. "Back to the queue" — "or hold a page button" — leaves the document.
2. "Reading layout" — "font · size · spacing · margins" — opens READ-07
   (and READ-17's switch).
3. "Contents" — "<n> sections" — only when the document has a table of
   contents; opens READ-06.
   "Read on paper" — "beside your copy, on its side · opens this way from now
   on" — only for a book whose print pages came with it; opens READ-16 and
   makes the book open that way from then on.
4. "Notes from agents" — "<n> note(s)" — only when agents wrote notes on this
   document; opens AGENT-03.
5. "Keep this" — "<expiry> unless kept  ·  sent by <Agent>" — only for a
   document with an expiry; sends `keep`, clears the expiry, closes the menu
   and shows "Kept — it won't expire".
6. "Mark as finished" — only when not already finished; records the current
   position as finished (READ-11), sends a `finish` event with
   `{"manual": true}`, and leaves the document.
7. "Archive" — "remove from the queue" — LIST-15.

A tap outside the sheet closes it. Sheets with more than nine rows page with
"‹ prev" and "next ›".

**Applies to.** Every client.

**Web today.** *Has.* "Back to the queue" has no grey note; "Contents" opens
the web's contents sheet.

**Screens.** `reader-doc-menu.png`.

### READ-06 Contents

**Behaviour.** "Contents" lists the table of contents entries (headings of
level 1 and 2), each with "p. <page>" at the right; a tap jumps to that page.

**Data.** `toc[{block, title}]` from the article.

**Applies to.** Every client.

**Web today.** *Has*, with exact page numbers in paged mode (2026-12-03, READ-08). The web adds a "Beginning" entry when the first entry is not block 0, and marks the current section.

### READ-07 Reading layout (shared between clients)

**Behaviour.** A sheet titled "READING LAYOUT" with "done": three font buttons
"Literata" (serif, default), "Atkinson" (humanist sans), "Go Sans"; three
steppers with "–" and "+" and a row of pips showing the step: "Text size"
1–7 (default 4), "Line spacing" 1–5 (default 3), "Margins" 1–5 (default 3);
"Bionic reading" with "Off" / "On" (READ-17); then a sample sentence set in the chosen face and margins. Every change
re-flows the open document and keeps you at the paragraph you were reading.
The steps, not pixels, are shared: each client maps a step to what reads well
on its own screen.

**Data.** One object, `{"font": "literata" | "atkinson" | "go", "size": 1..7,
"line": 1..5, "margin": 1..5, "justify": bool, "bionic": bool}`, shared through
`PUT /api/kobo/settings` with `{"reader": {...}, "ts": "<RFC 3339>"}` and
arriving in `settings` on every pull. The Kobo sends the whole object at its
next sync after a change, and adopts the server's copy only when it has no
unsent change of its own and the server's `ts` is newer. The server merges
keys, so keys one client does not know survive.

**Applies to.** Every client.

**Web today.** *Has*, plus web-only "Theme" (Auto, Light, Sepia, Dark),
"Reading mode" (Pages, Scroll) and "Alignment" (Left, Justified; shared, but
the Kobo does not draw it yet). The web labels the fonts "Serif", "Humanist",
"Sans".

**Screens.** `reader-layout.png`.

### READ-08 The footer: progress line and one figure

**Behaviour.** At the foot of every page, one grey hairline across the text
column, filled in black from the start up to the current page, with a short
upright tick where the next chapter begins. At the right, one figure in small
capitals that a tap cycles through five modes:

1. "<time> LEFT IN CHAPTER"
2. "<n> PAGES LEFT IN CHAPTER" ("1 PAGE")
3. "<time> LEFT IN ARTICLE" (or "IN BOOK")
4. "<n> PAGES LEFT IN ARTICLE" (or "IN BOOK")
5. "<page> / <pages>"

Time is "<1 MIN", "<n> MIN", or "<h> H <m> MIN", computed from the words left
at the document's own pace (its words divided by the server's `mins`; 230
words a minute when there is none). A document with fewer than two chapters
skips the two chapter modes. The chosen mode is saved on the device and
survives restarts. A tap on the line itself opens the chapter list (READ-09).

**Applies to.** Every client.

**Web today.** *Has.* Page figures are exact (2026-12-03): once a document opens, each section is laid out once more off screen, exactly as shown, and its pages counted; until that finishes (a second or two in a long book) the estimate stands. Scroll mode skips the page modes. The mode is remembered in the browser.

**Screens.** `reader-page.png`.

### READ-09 The chapter list

**Behaviour.** Titled "Chapters" for a book, "Sections" for an article. A
chapter starts at every heading of level 1 or 2 in a book (any heading in an
article) that does not directly follow another heading. One row per chapter:

- a small square at the left: empty (ahead), part filled to how far you are
  through it (the one you are in), or solid (read);
- the chapter's title, bold for the current chapter;
- at the right, from right to left: "p <page>", then counts with small icons
  for pen marks (a zigzag), notes (an asterisk) and highlights (a grey bar), each
  shown only when not zero.

A tap goes to the chapter's first page. The list opens on the page that holds
the current chapter. Nothing happens when the document has no chapters.

**Data.** Highlights and ink of this document (counts by the first word of
each; a highlight or stroke that starts before the first chapter is counted in
none).

**Applies to.** Every client.

**Web today.** *Has*; page numbers are exact (READ-08), and pen marks count only word-anchored ink.

*Simulator note:* the simulator's sample articles have no headings, so there is
no screenshot.

### READ-10 Figures and the picture viewer

**Behaviour.** Figures are drawn in the page, scaled with a good filter and
with their levels stretched so mid-grey web images are not muddy. A tap on a
figure opens it alone on a white screen as large as possible, turned on its
side when that is more than 15 % larger, never enlarged beyond three times its
size. Any tap closes it.

**Data.** `GET /api/kobo/articles/<id>/img/<n>?w=1000` (JPEG; 404 = decorative,
remembered as "no picture").

**Applies to.** Every client (a web client should not rotate; pinch-zoom is the
natural equivalent).

**Web today.** *Has*: alone on the page background, as large as fits (at most
three times its size); pinch or double-tap to zoom, drag to pan, a tap closes.
No rotation. Figure captions stay (web-only).

### READ-11 Recording the position and finishing

**Behaviour.** Every page turn (forward or back) records the block at the top
of the new page and the fraction of the document's words before it, and
queues a `progress` op; only the newest unsent position per document is kept
in the queue. Landing on the last page of a document of more than one page
marks it **finished** (and sends a `finish` event with `{"pages": <n>}` each
time). "Mark as finished" in the document menu does the same with
`{"manual": true}`, and then shows the page after the last page (END-01)
instead of going straight back to the list. Going on from the only page of a
one-page document marks it finished too (END-01). Once finished on the Kobo,
every later position it sends for that document also says finished: there is
no way to un-finish.

**Data.** `{"op": "progress", "data": {"article", "block", "word": 0, "pct",
"finished", "ts"}}` (ts in UTC, RFC 3339, seconds);
`{"op": "event", "data": {"type": "finish", ...}}`.

**Applies to.** Every client.

**Web today.** *Has.* The web pushes the position 3 s after the last move and
when the tab is hidden, with a word offset. It marks finished on reaching the
end (or after 5 s on a document that fits on one screen) and sends `finish`
with `{"pages": <n>}` on each arrival (the one-screen timer only once); "Mark
as finished" sends `{"manual": true}`.

### READ-12 Reading sessions

**Behaviour.** A sitting in one document runs from opening it to leaving it,
the device sleeping, or the app closing. Only reading counts. A page is read
when it stayed up long enough for its words at 600 words a minute (at least 2
seconds), time on it adding up across visits, and a gap longer than 3 minutes
counts as 3 minutes. The sitting's pages and words are the pages read, and its
seconds are the time on those pages: a page passed through on a contents
jump, a note link or a run of quick turns is travel, and neither its words nor
its time count. A sitting with no page read, or under 10 seconds of reading,
is not recorded at all. `block_from` and `block_to` are the first and last
block of the pages read.
The server refuses a session faster than 600 words a minute (it acknowledges
the op and stores nothing), and still caps words at that pace when it reports
stats.
The Kobo also adds each sitting to the reading band's local log at once
(STAT-01).
On 2026-12-03 every stored session faster than 600 words a minute (the
sittings recorded before this rule, when a jump through a book counted every
page between) was deleted on the server, once
(`pkm/reading.py remove_implausible_sessions`). The rows and their event-log
entries are kept in `kobo_events_session_backup`, so it can be undone.

**Data.** `{"op": "event", "data": {"type": "session", "article", "ts", "data":
{"seconds", "pages", "words", "local_day": "YYYY-MM-DD", "started": "<RFC 3339
UTC>", "block_from", "block_to"}}}`.

**Applies to.** Every client.

**Web today.** *Has*, with its own rules (a 1-second ticker counting time while
the tab is visible and the last action was under 90 s ago; a session ends
after 5 idle minutes). It sends the start time as `ts` and no `started` field.
Its pages are screens: a screen counts when it stayed up long enough for its
words at the same 600 words a minute, the words of a sitting are the union of
the screens that counted, its seconds the time on them, and in scroll mode a
screen is the blocks in view. A jump through the contents ends the sitting and
starts a new one. A paper sitting (READ-11) faster than 600 words a minute is
a skip ahead and is not recorded.

### READ-13 Page-turn refresh

**Behaviour.** Plain text pages turn with the quiet waveform; pages with
highlights or ink are cleaned without a flash; a full flash happens for images,
after the chrome was up, or after enough ghosting has built up (a budget of 8;
quiet turns cost 1, clean turns 3). Not tuned on the panel yet.

**Applies to.** E-ink only. **Web today.** *N/A.*

### READ-14 Turning the device

**Behaviour.** The control centre's "Rotate" tile turns the screen a quarter
turn per tap; "Auto" follows the accelerometer (off by default until it is
calibrated). In landscape the text column is at most 1100 pixels wide and the
rest goes to the margins; lists show eight rows. Ink and notes follow their
words through the change (INK-01). The orientation is saved.
A turn applies with the control centre open, and with the sheets it opens
(Wi-Fi, Bluetooth, Layout, a list sheet): the panel and the page beneath are
laid out again for the new shape. A keyboard or pen pad holds the turn until
it closes, so typing or drawing is never torn away.
Reading on paper (READ-16) is always on its side: it turns the device as it
opens, auto-rotate keeps to the two landscape turns while it is up, and the
orientation from before comes back when it closes.

**Applies to.** E-ink only (a web client follows the browser; the web already
lays out two columns per page on a landscape iPad).

**Web today.** *N/A.*

### READ-15 Note references (added 2026-12-02)

**Behaviour.** Many books arrive with their notes as a numbered list in a
"Notes" section at the back and the references to them as bare digits run
onto a word ("fraud.12"), the links lost in conversion. The server pairs them
again and the reader shows each paired number raised and small, as printed. A
tap on a word carrying one opens a sheet (at the other half of the screen from
the word) titled "Note <n>" with the note's text (its number removed; the
paragraphs that follow it, up to the next numbered one, are included), "close",
and "go to notes", which jumps to the page the note is on. A long note pages
with "prev" / "next".

**The way back.** "go to notes" remembers the page that was left. While away
from it: a black "back to p. <n>" button sits at the left of the footer on
every page (the progress line starts after it), and a tap returns there; the
document menu's first item is "Back to p. <n>"; and the reading position is
not moved by anything done at the back (no progress is recorded, nothing is
"finished"). Arriving on the remembered page by any route ends it. The
remembered place is kept on the device (`return.json`), so sleep or a restart
does not lose it. Independently of all that, a tap on a note's own number (the
first word of a paired note) at the back jumps to the page where the text
refers to it — the way back even when nothing was remembered. A number that could not be paired stays as plain text.
Holding a finger on the word still looks the word up (LOOK-01), and a tap on a
highlighted word still opens the highlight's note first.

**Data.** `GET /api/kobo/articles/<id>`: a block may carry `refs: [[word,
start, length, target], …]` — the word (counted within the block, split on
whitespace), the characters of that word that are the number (code points),
and the index of the block holding the note. The text, the word numbering and
the document's `hash` are unchanged by it, so a client that ignores `refs`
loses nothing. Pairing (server, `pkm/footnotes.py`): a heading "Notes",
"Endnotes", "Footnotes" or "References" opens the notes; numbered blocks
after it form runs that restart at 1; each section of the text before it that
has references takes the next run, and its references are the longest rising
sequence of candidate numbers that are notes in that run. Books converted from
print often have no such heading: the footnotes sit in the text itself, each
number alone on its line with the note in the block after it, gathered after
the chapters that cite them. Two or more such notes in a row (1, 2, 3 …,
within a few blocks of each other and no heading between) form a cluster; the
text since the previous cluster takes its run, which may span chapters. A
note's target is then the number's block, and a client shows the block after
it as the note. A number with an em dash straight after it ("film2—is",
OCR's "terminology 4—actually") is a candidate too. EPUB 3 notes in
`<aside epub:type="footnote">` are kept at the end of their chapter (they
were dropped with every other aside).

**Applies to.** Every client.

**Web today.** *Has* (2026-12-02). Page numbers in "back to p. N" are exact (READ-08); in scroll mode it reads "back to where you were".

**Screens.** `reader-footnote.png`.


### READ-17 Bionic reading (added 2026-12-03)

**Behaviour.** "Bionic reading" in the reading layout sheet (READ-07), "Off"
by default. On, the opening letters of every word of body text are set in
the bold of the reading font, as a fixation point for the eye; the rest of
the word stays regular. The sample sentence in the sheet shows it at once.

- **How much.** Each run of letters and digits is a word of its own
  ("century-old" is two); an apostrophe between letters keeps one word
  ("don't") but is not counted. 1–3 letters: 1 in bold; 4: 2; longer: 45 %,
  rounded ("rea·ding", "fixa·tion"). Punctuation stays regular.
- **Where.** Paragraphs, list items and quotes. Not headings (bold already),
  not note numbers (READ-15), not the chrome, cards or notes.
- **Render only.** The stored text, word numbers, highlights, notes and every
  anchor are exactly as with it off. Bold openings make words a little wider,
  so lines re-flow as for any font change, around the paragraph being read.

**Data.** `bionic` in the shared reading layout (READ-07).

**Applies to.** Every client.

**Web today.** *Has* (2026-12-03), in the Aa sheet under "Alignment"; the
bold runs are `<b class="bio">` inside the block, whose text is unchanged.

**Screens.** `reader-layout-bionic.png`, `reader-bionic.png`.


### READ-16 Reading on paper (added 2026-12-03)

**Behaviour.** A book whose print edition's page breaks came with it can be
read beside the owner's paper copy. The document menu's "Read on paper" turns
it on; "Read on screen" on the paper screens turns it off. Whichever was used
last is how the book opens from then on (from the desk, a list, anywhere).
The whole mode is landscape: the device turns on its side as it opens, stays
on its side while auto-rotate is on, and goes back as it was on leaving.

- **The clock** (the mode's home): "You're probably on", the printed page in
  very large type ("p.50"), "of 315 · <chapter>", and that page's opening
  words in light italic, to glance across at the paper. Beside it the sitting:
  "Start reading" / "Carry on" (filled) or, while timing, "Reading", the
  minutes, "since 20:31 · about 1.9 min a page" and "Pause". While timing,
  the page moves on by itself at the owner's pace. Page buttons correct it:
  › "I'm further on" (the page after the one shown), ‹ "not there yet" (the
  page before). A tap on the number or "Find my page" opens the finder; a tap
  on the opening words or "Write a note" opens that page's paragraphs. Until
  the page numbers have been checked a grey "Check page numbers ›" panel
  invites it. Top row: "‹ Done", the title, "Page numbers", "Read on screen".
  Holding a page button leaves.
- **Pace.** 220 words a minute until learned. Each correction while timing,
  three or more minutes into a sitting, takes the words read since the
  sitting began over the minutes it has run (60–800 a minute only) and moves
  the pace 40 % of the way there (the first one sets it). Corrections while
  stopped place without teaching.
- **The finder**: printed pages as rows, number and opening sentence (up to
  three lines), the probable page marked with a bar and "probably", and a
  keypad ("or type the page", digits, "del", "Go"). Typing scrolls the list to
  the page; "Go" or a tap on a row places the owner there and opens that
  page's paragraphs. Page buttons scroll.
- **A page's paragraphs**: "p.50: which paragraph are you in?", each
  paragraph by its first two lines (a paragraph carried over from the page
  before starts "… " at the page's first word), "your notes" beside those
  with ink, "‹ p.49" / "p.51 ›". A tap places the owner at that paragraph and
  opens it.
- **One paragraph**: the paragraph in the reader's font, the last two lines
  of the one before and the first two of the one after in grey, a wide margin
  on the right. The printed page is in the left gutter beside the first line,
  and where the page turns inside the paragraph a short grey bar marks the
  word and the new page's number sits in the gutter beside it. A paragraph
  too long for the screen comes in parts ("Part 2 of 3"). Page buttons: next /
  previous paragraph; hold, or "‹ Clock", goes back (placing the owner at the
  paragraph shown). The pen writes in the margin.
- **Page numbers** ("Page numbers", or the panel): the opening sentence of a
  chapter, "The ebook has it on page 4. What page is it on in yours?", the
  number large with − and + either side (page buttons do the same), "Same as
  the ebook" (once the number differs from the ebook's), and "That's right". The difference is kept for the book and
  every page number in the mode is shown as the owner's copy numbers it (roman
  front matter is left as it is).
- **Staying up.** While the clock runs, the device does not go to sleep on its
  own (it still dozes between minutes); the cover and the power button still
  sleep it, which stops the clock. After 90 minutes without a touch the clock
  stops itself, at the place it had reached then.

**Data.** `GET /api/kobo/articles/<id>` for a book carries `pages:
[{label, block, word}]` — printed page `label` starts at word `word`
(whitespace-split, within the block) of block `block`; `[]` when the book has
none. Found from the EPUB's page-break anchors (`page12`, `pg_xiv`,
`epub:type="pagebreak"`), kept by the importer. The sync listing does not carry
it. A device copy fetched before pages existed is fetched once more.
The place is the ordinary position (`progress`, READ-11), so the screen reader
and other clients open there. Notes are ordinary margin ink (`add-margin`,
INK-01: right margin, tied to the line's first word), so they show beside the
paragraph in the screen reader and reach the server like any other. Events:
`open` with `{"paper": true}`; `session` with `"paper": true` and `"fixes"`;
`paper_pages` with `{"shift"}` (kept for servers from before `paper`). Shared
between clients (2026-12-03): each time the mode, the shift or the pace
changes, the client sends the whole of it, `{"op": "event", "data": {"type":
"paper", "article", "ts", "data": {"mode": "paper" | "screen", "shift",
"checked", "wpm"}}}`; the server gives back the newest per book as `paper`
(`{mode, shift, checked, wpm, ts}`, `wpm` null until learned) on the sync
listing and on the book's download, read from the older `open` and
`paper_pages` events for a book no client has sent `paper` for. A client takes
it when its `ts` is newer than its own. Device-only (`paper.json`): the
running clock.

**Applies to.** Every client. On the web the same mode beside a paper copy
(a phone or iPad propped by the book): the clock, finding a page by its
opening words, one paragraph at a time with a margin for Apple Pencil, and the
page-number check. The web needs nothing new for the notes or the position.

**Web today.** *Has* (2026-12-03). "Read on paper" in the document menu (books with print
pages); the book then opens on paper on every client until "Read on screen".
The clock, the finder (an input with the number keyboard stands in for the
keypad), a page's paragraphs, one paragraph with the margin for Apple Pencil
(or a mouse) and the page-number check, as on the Kobo. On-screen buttons "‹
Not there yet" / "I'm further on ›" and, on the other screens, "‹ Previous" /
"Next ›" stand in for the page buttons, as do the arrow keys; Esc goes back.
Differences: the browser cannot turn the screen on its side, so the layout
follows the window (two columns when wide, stacked on a phone); a paragraph
too long for the screen scrolls instead of coming in parts; the screen is kept
awake with the Wake Lock API while the clock runs, and putting the tab away
(or 90 minutes untouched) stops the clock. The running clock is kept in the
browser, per book.

**Screens.** `paper-clock.png`, `paper-find.png`, `paper-paragraph.png`,
`paper-page-numbers.png`.
---

### END-01 The page after the last page (added 2026-12-02)

**Behaviour.** Going on from the last page of a document (page button or
swipe) does not stop dead: it shows one more page, which is not part of the
document. Going on again from it goes back up to the list the document was
opened from, except that a document opened from the Reading desk or from a
Today card, which only passed through "Everything" on the way in, goes back
to the Reading desk instead (changed 2026-12-03: finishing used to land on
Everything). Leaving a document after "Mark as finished" or "Archive" does
the same. Going back returns to the last page of the text; a held page
button goes up as everywhere (NAV-02). The status bar is shown; the reader's
running head is not. It does not appear while away at the back looking at a
note (READ-15): the end of the notes is not the end of the reading. Arriving
on it marks a one-page document finished (READ-11). "Mark as finished" in the
document menu leads here too.

From the top: "FINISHED" in small grey capitals; the title (two lines at
most); one small grey line of facts joined by "·" (author, "N pages", "N
highlights", "N notes", the last two only when there are any); a rule. Then
three things to leave, all optional, saved as they are changed:

1. **"How was it?"** Five buttons in a row: "not for me", "fine", "good",
   "very good", "one to keep" (ratings 1 to 5). The chosen one is filled;
   tapping it again clears the rating.
2. **A question about this piece**, in bold, up to three lines, over a box.
   The question is the one the server's catalogue wrote for the document
   (`question` in the sync listing). Until it has one: with two or more
   highlights, "You marked N passages. Which one would you still want in a
   year?"; with one, "You marked one passage. Why that one?"; with none,
   "What is the one thing from this you would tell someone else?". Once
   answered, the question stays the one that was answered.
3. **"What does this connect to?"** Up to three rows of the curator's thread
   names as toggle buttons (the ones already picked first, then this
   document's own threads, then the rest), over a second box.

Each box shows what was written in it (the typed text, cut with "…" when it
does not fit, and "+ handwriting" when it holds pen strokes), or, empty, "tap
to write — pen or keyboard" in grey. A tap opens the note editor (NOTE-01's
editor without the highlight's quote, colours or "remove"; the question is its
title), where pen, keyboard and dictation all work; "done" comes back here.
The foot of the page says "‹ back to the text" and "on to the queue ›".

Coming back to this page later shows what was left the last time.

**Data.** Kept on the device in `reflections.json`. Each change sends
`{"op": "event", "data": {"type": "reflect", "article", "ts", "data":
{"rating": 0-5, "question", "answer": "<typed text>", "answer_ink": <pen
strokes>, "answer_blocks": [...NOTE-08 blocks], "connects": ["<thread
name>", ...], "connect": "<typed text>", "connect_ink", "connect_blocks"}}}`;
only the newest unsent one per document is kept in the queue. On the server
the newest `reflect` event per document is that document's **reflection**:
`reflection` on each document of the agent library and of `document_get`
(`rating`, `rating_label`, `question`, `answer`, `connects`, `connect`,
`handwriting`, `at`), and a `reading.reflect` event in the agents' log,
addressed to the agent that sent the document if one did. The curator is given
the last 25 reflections in its own section and told they outrank every count.
Handwriting in a reflection is stored but not yet read into text.

**Applies to.** Every client.

**Web today.** *Has* (2026-12-03). Paged: going on from the last page shows it over the
text (the reader bar hidden, the footer kept); going on again, "on to the queue
›", a swipe or the arrow keys go up; going back returns to the last page.
Leaving it lands where the Kobo's does (a document opened from the desk or
Today goes back to the desk, 2026-12-03). Scroll mode: it sits at the foot of
the text, after "· end ·". "Mark as
finished" in the menu leads to it. The boxes open the note editor (titled with
the question; keyboard, Pencil and "draw"). The web sends the same `reflect`
event, keeping only its newest unsent one, and reads what was left from
`reflection` on the document's download (added 2026-12-03 for the web, with
this tab's unsent change laid over it). "N pages" is the web's estimate and is
left out in scroll mode.

**Screens.** `reader-reflect.png`.

### INST-01 Instants: the page, the ribbon, "Need this again?" and the chord (added 2026-12-19)

**Behaviour.** An *instant* is something an agent pushes to be used now and
let go: a recipe while cooking, a card before a call. It is a document that is
never in the reading list, the groups, "Review to drop", Everything, or any
count made from them. It lives on its own page.

*The ribbon.* A bookmark ribbon with a swallowtail end hangs from the right
edge of the screen (never the left, which is the frontlight's), below the
status bar. In ink with the number of instants in white (9+ above nine) when
any are waiting; a pale ribbon when none are, so the page can always be
reached. A tap on it (with a margin around it) opens the instants page. It is
drawn on the pager's own surfaces (Today, Reading and its lists, the reading
stats) and **not** inside a document, where the page is the reader's and the
right margin is where notes are written, nor on the instants page itself, nor
under a sheet.

*The instants page.* Header "Instants" with a back button and the count; a
rule; then rows, newest first, as many to a page as fit, paged with the page
buttons or a swipe like any list (back from the first page goes up). A row:
the title in bold, the length ("3 min") at the right, "from <agent>  ·
expires in 3 h" below it in grey and the document's one-line summary under
that. One the owner kept forever has a small ribbon before its title and says
"kept" instead of an expiry. A tap opens it in the ordinary reader (READ-01).
Empty: "Nothing here right now." and what instants are ("things your assistants
send you to use now and then let go: a recipe while you cook, a card before a
call. They stay for a day unless you keep them"), then "To fetch any that are
waiting, press both page buttons together."

*Reading one.* The ordinary reader. It records its position, but sends no
`open` or `finish` event and no reading session, so it is not in the reading
stats, the streak, the daily brief or the server's engagement checks. The
document menu offers "Need this again?" and "Archive" in place of "Keep this",
"Mark as finished" and "Archive" (which would act on the reading list).

*The end.* Going on from its last page shows, in place of END-01's page, "THE
END OF AN INSTANT", the title, "Need this again?" with, if it has one, "expires
in … unless you say", and four buttons in a row: "1 hour", "1 day", "1 week",
"Forever" (filled), then "Archive", and a grey line: "Press on without
choosing and it stays as it is. Forever keeps it on the instants page, out of
your reading list." A choice is applied at once on the device (the list is
right before the next sync), queued, and leaves the instant for where it was
opened from. Going on again without choosing leaves it as it was, queues
nothing and goes back up; back returns to the text.

*The chord.* Both page buttons pressed together (the second while the first
is still down and has not yet been held for a long press) syncs now,
ignoring the 30-minute wake guard (`autoSyncEvery`), and shows "Fetching
instants…". When the sync finishes: one instant that was not here before
opens at once; several open the instants page; none shows "Nothing new"; a
failure shows "Couldn't fetch — …"; with a sheet open it only says how many
are waiting. The first press does nothing when it is let go (no page turn, no
long-press "up"), and both releases are swallowed. Awake, nothing about the
buttons changed (single press, long-press ascend and this chord are as
hardware-proven on 2026-12-19).

*The chord from sleep.* One page button wakes the device and the wake
swallows its press, so the awake chord cannot be made. For **4 seconds after
a wake** only (`wakeWindow`, `app/chord.go`): hold the page button that woke
the device and tap the other, and it is the same chord, with the same fetch.
(Either may be let go first; the 550 ms limit of the awake chord does not
apply inside the window.) Waking with power, the cover, or one tap of a page
button is unchanged, as is every press after the 4 seconds.

*A note back.* Anything the owner writes on an instant (a highlight's note,
typed or in pen, or writing in the margin) is for the agent that sent it. The
note sheet says so under the quoted passage, in tracked grey capitals: "THIS
NOTE GOES BACK TO WHIP". No `@name` is needed; one that names someone else
still goes to them. The note travels as any annotation does (LIST-14); the
server makes it an `ask` event addressed to the sender (the handwriting once
it has been read), and the sender's reply comes back as a quote card on Today
like any reply (AGENT-04). Nothing is sent live and there is no webhook.

**Data.** The sync listing has a top-level `"instants": [...]` beside
`articles` (docs/AGENT-NATIVE.md, *Device contract*): entries like an
article's, plus `instant`, `saved` and `expires_at` (absent when saved). The
device keeps them in `library/instants.json` and fetches bodies as for any
document; they are never put in `index.json`, so the queue cannot show them.
Each choice sends `{"op": "instant", "data": {"article", "life": "hour" |
"day" | "week" | "forever" | "archive", "ts"}}`. The server sets the expiry to
that long from when it applies the op, clears it for `forever`, or archives,
and tells the sending agent (`instant.extended`, `instant.saved`,
`instant.archived`). An owner annotation on an instant still keeps it, as on
any agent-sent document (LIST-14); reading never does.

**Screens.** `instants-page.png`, `instants-empty.png`, `instant-prompt.png`, `instant-note-back.png`.

**Applies to.** The ribbon, the page and the end prompt: *touch equivalent
needed* only for the chord, which depends on the physical page buttons (on
the web, a "fetch" button or pull-to-refresh on the instants page). Otherwise
every client.

**Web today.** *Missing.* The server side is complete (nothing of an instant
shows in the web reader's lists); the web has no instants page yet.

**Hardware.** Verified 2026-12-19: instants, and the awake both-buttons chord.
A chord from sleep failed (one button wakes, the wake swallows its press); the
4-second wake window above is the fix and is not yet exercised on the device.

### INST-02 Reactive instants: decision documents on paper (added 2026-12-20)

An instant (INST-01) can be an interactive artifact: a declarative JSON spec
(docs/AGENT-NATIVE.md, *Reactive instants*) the app draws natively, in colour.
Everything about instants stays: life, side tab, "Need this again?", notes
back to the sender, never in the reading list. The list row says
"interactive".

*Reading.* Pages, footer, highlights, margin ink and notes are the reader's
own: the spec has one block per paragraph of a plain-text fallback body, so
paragraph numbers and word counts match the server's. Blocks: heading, prose
with live values, slider, options, bar and curve charts, illustration, callout
(note, warning, decision), table.

*Touch.* Accent blue means touchable and nothing else is that blue. A value in
the prose is dashed: hold the pen's side button over it (or hover) and slide
sideways to scrub it (5 to 48 px a step; a whole range is about 560 px).
Sliders take a finger anywhere, the pen on the knob. Options are a tap. The
page never reflows while scrubbing: each value has a slot as wide as its widest
reading. Finger scrub of in-text values is not in this slice; sliders are the
finger route.

*E-ink.* Only the elements that changed are redrawn, at most every 110 ms in
the fast mode, with one settling pass 350 ms after the gesture ends. A page
with an illustration or chart turns with a colour refresh.

*State.* Inputs are saved on the device first, then sent as op
`reactive-state` `{article, vars, ts}` after 4 s of quiet, on leaving the
document, on the life choice and before a sync; the newest `ts` wins between
device and server. The agent sees `instant.state` and can pull it
(`reactive_state`). An older device shows the fallback text; a spec it cannot
read (newer version, or block count not matching) also falls back.

**Screens.** `reactive-page.png`, `reactive-charts.png`, `reactive-scrubbed.png`, `reactive-slider.png`.

**Applies to.** The Kobo only: native colour artifacts are the point.

**Web today.** *Missing, by design:* the web shows the fallback text.

**Known gaps.** Margin ink on a widget block is anchored to the page, not the
block. Tables are read-only. The agent cannot yet update a spec in place.

**Hardware.** Not yet verified on the device (simulator only).

---

## 5. Highlights, and looking words up

### HL-01 Making a highlight

**Behaviour.** With the pen's side button held, a stroke that **starts on a
word** selects: the words between the first and the current word are drawn
**as the highlight they are about to become** as the pen moves (HL-04; changed
2026-12-02, before that they were shown inverted and redrawn in colour on
lifting), and on lifting the pen they are highlighted in the **last colour
used** — no menu, no confirmation, and nothing on the screen changes at that
moment. (A stroke with the side
button that starts *beside* the text is a margin push instead, INK-03.) A pen
stroke without the button is ink, never a highlight (INK-01).

A **finger** makes the same highlight by holding (added 2026-12-01): rest a
finger on a word for 450 ms without moving more than 28 pixels and the word
takes the highlight's colour; from there dragging extends the selection and lifting highlights it,
exactly as with the pen's button (same colour rule, same merging, no menu). A
finger that moves sooner is a swipe (NAV-03) and one that lifts sooner is a
tap; a hold that turned into a selection never turns the page. A hold-and-lift
on a word inside an existing highlight opens its note (HL-05). The note is then
typed or swiped on the keyboard (NOTE-02), so highlighting and noting need no
pen.

**One exception (changed 2026-12-01):** a finger hold lifted on the **same
single word** it started on — it never dragged onto another word — on a word
that is **not already highlighted** opens the lookup card for that word
(LOOK-01) instead of highlighting it; the card's "Highlight" button then makes
exactly the highlight the hold would have made (same colour rule, same
merging). A finger drag over two or more words still highlights at once, and
the pen's side-button stroke is unchanged in every case (a side-button tap on
one word still highlights that word).

The intent: highlighting is one quick gesture with no decision in it; colour
and notes come later, by tapping the highlight.

**Data.** `{"op": "add", "highlight": {"id": "hl-<nanoseconds>", "article",
"start", "end", "text": "<the words joined by single spaces>", "color":
"<palette name>", "note": <only if merged, HL-02>, "created_at": "<RFC 3339,
local time with offset>"}}`.

**Applies to.** Touch equivalent needed. **Suggested web equivalent:** keep
native text selection, but when the selection settles, highlight it
immediately in the last colour used (remembered in the browser) and show the
colour row only as a way to change it, with "Undo" in a toast; the colour
choice then becomes the new "last used".

**Web today.** *Has*, as a touch equivalent. Finger: the selection stays the
system's own, so iOS's Copy / Look Up / Translate menu works on it; once it has
settled a "Highlight" button appears at the foot of the page, and a tap on it
makes the highlight in the last colour (changed 2026-12-01; before that a still
selection became a highlight by itself). Apple Pencil (pointer type `pen`)
stands in for the side button with a tool switch in the reader bar (added
2026-12-03, shown once a Pencil has been used on that browser): with
"Highlighter" a drag that starts on a word highlights from it to the word under
the nib, shown as it goes; with "Pen" (the default, as the Kobo's plain pen)
the Pencil writes ink (INK-01). A colour row then offers the five colours,
"Note" and "Undo" for 6 s. Ids are `hl-web-<ms>-<random>`; `created_at` is
local time with its offset.

### HL-02 Overlapping highlights become one

**Behaviour.** A new highlight that overlaps or touches (is directly next to,
word for word) any existing highlight in the same document is merged with it:
the new range is extended to cover them all, the old ones are deleted, and the
first note found among them is carried over to the merged highlight. This
repeats until nothing more touches. Result: highlights never overlap. The
merged highlight takes the last-used colour (HL-03), not the colour of any
highlight it absorbed.

**Data.** One `delete` op per absorbed highlight, then one `add` for the
merged one (a new id).

**Applies to.** Every client.

**Web today.** *Has*, worked out against a fresh copy of the server's
highlights (CONFLICT-04).

### HL-03 The palette

**Behaviour.** Five colours, by name (the name is what is stored), with the
Kobo's tints: `yellow` (255, 232, 110), `green` (170, 230, 150), `blue`
(150, 205, 245), `pink` (248, 175, 205), `orange` (250, 195, 130). The default
"last used" colour is yellow; choosing a colour in a note (NOTE-01) makes it
the last used. The last-used colour is not saved across restarts.

**Applies to.** Every client (each may tint for its own screen and theme).

**Web today.** *Has* the same five names (with its own tints). The last-used
colour is remembered in the browser.

### HL-04 How highlights are drawn

**Behaviour.** A highlight looks like a highlighter pen made it (changed
2026-12-02; before that each line was a flat rectangle). There is one stroke
per line of text, behind the words, with no seams between words. Each stroke:

- is a few pixels taller than the line, so the strokes of neighbouring lines
  overlap, and the colour is **multiplied** onto the page, so the overlap (and
  any place two highlights cross) is visibly darker;
- sits slightly off level (a rise or fall of up to about 9 pixels across a
  full line) and a pixel or two above or below centre;
- has top and bottom edges that wander by one to three pixels, slowly along
  the line;
- overshoots the first and last word by 1 to 9 pixels, with ends that are
  slanted a little and have their corners taken off.

The shape is not random at each draw. It comes from a seed made of the
document id and the number of the first word on that **line of the page**, and
the edges are a function of horizontal position on the page. So a given line
always gets the same stroke; a different line gets a different one; and a
stroke that is extended keeps every pixel it had and only grows at the end.
That is what allows the selection in progress (HL-01) to be drawn as the
finished highlight: while selecting, the page shows the saved highlights with
the selection folded in exactly as HL-02 will merge it, and only the stretch
that changed is repainted (at most once every 130 ms, with the grey waveform,
since colour cannot be shown by the fast black-and-white one). Lifting the pen
or finger saves the highlight and repaints nothing.

A highlight with a note gets a small raised asterisk just after its last word
and, when the paragraph's left margin is at least 90 pixels wide, a larger
asterisk in the margin beside its first line. A highlight with a note but no
colour is drawn as a thick underline instead of a stroke.

**Applies to.** Every client (the stroke shape; the repaint rules are e-ink
only).

**Web today.** *Has* (2026-12-03), a port of `marker.go`: one stroke per line behind
the text (an SVG layer), seeded by the document id and the line's first word
(FNV-1a, the same seed), edges a function of the position across the column,
pixel sizes scaled from the Kobo's by the type size. The strokes are
multiplied onto the page in the light themes (so overlaps darken) and laid
over at the theme's opacity in the dark one. A highlight being made with the
Pencil shows as the system selection until the pen lifts. The margin asterisk
appears only when the margin is at least 36 CSS px.

**Screens.** `reader-annotations.png` (the green highlight ending "it." carries
a note); `reader-finger-highlight.png` (two lines, darker where they overlap).

### HL-05 Tapping a highlight

**Behaviour.** A tap anywhere on a highlight — finger or pen, with or without
the side button — opens that highlight's **note view** (NOTE-01), which is also
where its colour is changed and where it is removed. (An agent-note passage,
AGENT-01, opens the agent's note instead, if no highlight of the owner's is
there.)

**Applies to.** Every client.

**Web today.** *Has* (finger, mouse or pen).

### HL-06 Removing a highlight

**Behaviour.** Two ways: "remove highlight" in its note view (NOTE-01), or a
tap with the pen's eraser end on any of its words. Removing a highlight removes
its note.

**Data.** `{"op": "delete", "highlight": {...the whole highlight...}}`.

**Applies to.** Every client (the eraser is a touch equivalent: the web's
"Remove" is enough).

**Web today.** *Has* ("remove highlight" in the note view; the newest server
copy is sent).

### HL-07 Highlights from the other client

**Behaviour.** At each sync, after sending its own changes, the Kobo brings
its highlights in line with the server's: a highlight it does not hold is
added; one whose stored copy differs (a colour, a note changed on the web)
replaces the Kobo's copy; and, when the server says its list is complete, one
the server no longer returns is removed (the removed copies are kept aside in
`highlights-removed.json` on the device). A highlight with a change of this
device's still waiting to be sent, or refused by the server, is left alone.

**Data.** `GET /api/kobo/annotations?kinds=highlight,note`; rows of
`kind: "highlight"`; the response's `complete: true` is what permits
removals. A server from before the `kinds` parameter returns the newest 500
rows of every kind without `complete`, and then nothing is removed.

**Applies to.** Every client.

**Web today.** *Has.* The web fetches a document's annotations when it opens
it, when the tab returns, and before every change to a highlight; a highlight
the server no longer returns leaves the view.

### LOOK-01 Looking a word up: the dictionary card

*Added 2026-12-01.*

**Behaviour.** A finger held on one word and lifted there (HL-01's exception)
opens the **lookup card**: a sheet half the screen tall, at the bottom, or at
the top when the word is in the lower half of the screen, so the word — kept
inverted while the card is open — stays visible. The card shows:

- the headword large (the dictionary's form: "inspect" for "inspecting",
  "run" for "ran"), with "close" at the right;
- under it, small and grey, "Dictionary", or "Dictionary · for “<the word as
  on the page>”" when the headword differs from it;
- the definitions: each part of speech in bold ("noun", "verb", …), its senses
  numbered with the commonest first, each sense's examples in italics under
  it, and "also: <synonyms>" in italics; wrapped lines hang under the number;
- along the bottom "Highlight" (black), "Wikipedia" (LOOK-02) and, only when
  the definitions run past one card, "prev" / "next" with "<page> / <pages>"
  beside them (a page arrow with nowhere to go is greyed). Pages are whole:
  a sense is not split across two unless it is taller than a page. Nothing
  scrolls.

When the dictionaries have nothing the body reads "No entry for “<word>”."
(and "No dictionary on this device yet (it goes in the app’s dict folder)."
when there is none at all); "Wikipedia" is still offered. "Highlight"
highlights the word (HL-01) and closes the card; "close", or a tap outside the
card, closes it and leaves the page as it was.

The lookup strips quotes, brackets, punctuation and a possessive ("’s") from
the word, then tries, in every dictionary, the headword exactly, then
ignoring case, then as a listed variant (irregular forms: "ran", "children",
"geese"), then simple English de-inflections of the last word (plural -s,
-es, -ies; -ed, -ied; -ing; -er, -est; a doubled consonant or dropped e
undone). Phrases the dictionary lists ("black hole") are found whole.

**Dictionaries.** Every unencrypted dictionary in Kobo's "dicthtml" format in
`.adds/listenlater/dict/` on the device. The one that ships is generated from
WordNet 3.1 by `app/tools/mkdict` (147,478 headwords, 8.2 MB; not committed,
pushed by `app/deploy.files`); WordNet's licence is in
`app/tools/mkdict/WORDNET-LICENSE` and inside the zip. The stock Kobo
dictionaries are encrypted and are skipped, never read.

**Data.** None: nothing is sent or stored. The highlight from "Highlight" is
HL-01's `add`.

**Applies to.** Touch equivalent needed. **Suggested web equivalent:** the
system's own Look Up on the selection (iOS and macOS have one).

**Web today.** *Partly*, by the system: a finger selection keeps iOS's Copy /
Look Up / Translate menu (HL-01).

**Screens.** `reader-lookup.png`.

### LOOK-02 Wikipedia from the lookup card

*Added 2026-12-01.*

**Behaviour.** "Wikipedia" on the lookup card switches its body to
Wikipedia's summary of the word or phrase; the button becomes "Dictionary",
which switches back (each view keeps its own page). While it loads the body
reads "Looking on Wikipedia… (Wi-Fi takes a few seconds)" — the radio is
normally off (DEV-02), so it is raised for the fetch and the Wi-Fi policy
drops it again afterwards. Then: the article's title in bold, its one-line
description in italics, and the lead extract, paged with "prev" / "next" like
the definitions. Failures are one plain line: "Wikipedia has no article for
“<word>”." or "Couldn’t reach Wikipedia: <reason>" (tapping "Wikipedia" again
after the latter retries).

**Data.** `GET https://en.wikipedia.org/w/rest.php/v1/search/page?q=<word>&limit=1`
to resolve a title (`pages[0].key`), then
`GET https://en.wikipedia.org/api/rest_v1/page/summary/<key>` (`title`,
`description`, `extract`), with the User-Agent `reubenOS-reader/1.0`. Nothing
is stored or sent to the listen-later server.

**Applies to.** Touch equivalent needed (the web has the system's Look Up,
which includes Wikipedia on iOS).

**Web today.** *Partly*, by the system's Look Up.

**Screens.** `reader-lookup-wikipedia.png`.

### LOOK-03 Looking up a highlight from its note

*Added 2026-12-01.*

**Behaviour.** The note view (NOTE-01) of a highlight of one to five words
has "look up" in its colour row, just after the colour squares. It opens the
lookup card (LOOK-01) for the highlighted words, without "Highlight"; closing
the card goes back to the note, as it was (the note is saved first).

**Applies to.** Touch equivalent needed (as LOOK-01).

**Web today.** *Missing* (the web's system Look Up works on a selection, not
from the note view).

**Screens.** `note-lookup.png`.

---

## 6. Notes on highlights

A highlight has at most one note. The note is a sequence of **blocks** — runs
of text and patches of handwriting, in the order they were made — so typing,
speaking and writing with the pen all add to the same note.

### NOTE-01 The note view

**Behaviour.** Opened by tapping a highlight (HL-05). A sheet covering the
bottom 80 % of the screen, above which the page stays visible:

- top: the highlighted text in quotation marks, small and grey, at most two
  lines, with a black rule at its left; a "done" button at the right;
- a row of five colour squares; the highlight's colour has a heavy border; a
  tap recolours the highlight at once (and makes it the last-used colour,
  HL-03); "remove highlight" at the right of that row (replaced by the
  microphone's status while dictating, NOTE-07); for a highlight of one to
  five words, "look up" just after the squares (LOOK-03);
- a hairline, then the note itself in the reader's body face;
- at the bottom, a bar of buttons: at the left "return", "space", ".", "del"
  (hidden while the keyboard is out, which has the same keys); at the right,
  from the right edge inwards, "redo", "undo", "keys" (filled black while the
  keyboard is out) and, only when dictation is available, "mic";
- the keyboard (KEYS-01) docks under the bar when "keys" is tapped.

An empty note reads "Nothing written yet." and below it "Speak (mic), type
(keys), or just write here with the pen."

The view closes with "done", with a tap above the sheet, or with Escape on an
external keyboard; closing saves (NOTE-08).

**Applies to.** Every client.

**Web today.** *Has*, with the system keyboard (no key bar). On an iPad the
sheet is centred. The empty note's second line reads "Type, or speak with the
keyboard's microphone. With Apple Pencil, Scribble writes into the note."

**Screens.** `note-empty.png`, `note-text-ink-keys.png`.

### NOTE-02 Writing text

**Behaviour.** Text is only ever added at the end of the note (there is no
cursor to place); a caret "_" shows after the last character when text comes
last.

- "return" starts a new paragraph; "space" adds a space; "del" takes back the
  last character — or, if the note ends in handwriting, the last pen stroke.
- "." removes a space just before it and adds ". " (so "word ." becomes
  "word. ").
- Automatic capitals: the first letter of the note, of a paragraph, and after
  ". ", "! " or "? " is capitalised (but not after an abbreviation with no
  space, such as "e.g").
- A swiped or dictated word gets a space before it when the text does not
  already end in a space or new line.
- Text typed after handwriting starts a new text block below it.

**Applies to.** Every client. On the web the system keyboard replaces the
on-screen keys; auto-capitals and spacing can come from the system, but the
end-only editing model and the block order must be kept (see NOTE-08).

**Web today.** *Partly.* The system keyboard writes (capitals and spacing are
the system's). Everything before the last run of text is read-only; that last
run is freely editable anywhere in it, not only at its end. Text typed after
handwriting starts a new text block.

### NOTE-03 Handwriting in a note

**Behaviour.** The pen writes anywhere in the note's body. If the note ends in
handwriting, the stroke joins that patch (which grows upward if needed, without
the view moving under the nib); otherwise a new patch starts below the last
text. A finger does not draw. Strokes are drawn as they are made and the view
never scrolls while the pen is writing.

**Data.** An ink block: `{"t": "ink", "strokes": [[[x, y, w], ...], ...], "w":
<width it was written at>, "h": <height>}`. Points are pixels relative to the
patch's top-left corner, with the line's width `w` (INK-04; older points are
`[x, y]`); `w` is the body width at the time (1152 in portrait on
the Kobo); `h` is the lowest point plus 16. To show a patch at another width,
scale every coordinate (and `h`) by `display width / w`.

**Applies to.** Touch equivalent needed. The intent: think on paper inside the
note, mixed with words. **Suggested web equivalent:** Apple Pencil (and finger
on a phone, behind a "draw" toggle) writes into an ink patch exactly as above.
At the very least, the web **must display ink blocks read-only and preserve
them unchanged** when it edits the note's text.

**Web today.** *Has* (2026-12-03). Ink blocks are drawn at their stored widths and kept
byte for byte through every edit. Apple Pencil writes anywhere in the note's
body except on the text line itself (there iPadOS Scribble turns writing into
words); "draw" lets a finger or a mouse write. A stroke joins the last patch if
the note ends in one, else the words typed so far are set aside as text and a
new patch starts below them; a stroke above a patch's top grows it upward.
Points are whole pixels of the patch, whose `w` is the note's width on the web.
The same pad writes on the scratchpad (DEV-10) and in the reflection's two
boxes (END-01).

### NOTE-04 Undo and redo

**Behaviour.** "undo" goes back one change; "redo" goes forward again. A
change is one stroke, one word, one space or return, one deletion, or one run
of letters typed less than 3 seconds apart. A new change after an undo clears
the redo history. At most 200 steps are kept; the history ends when the view
closes.

**Applies to.** Every client.

**Web today.** *The system's own.* No undo or redo buttons and no history of
its own (removed 2026-12-01): the note field is left as a plain text field so
the system keyboard behaves as it does anywhere else, and undo is the
platform's (shake or three-finger gestures on iOS, Cmd-Z on a Mac).

### NOTE-05 Scrolling a long note

**Behaviour.** When the note is taller than its space, small black bars at the
right edge show that there is more above or below. A finger tap in the top half
of the body scrolls back by almost a screen, in the bottom half forward. Adding
text brings the end into view; writing with the pen never moves the view.
Scrolling can go half a view past the end, which is how to get clear space to
write in.

**Applies to.** Every client (a web client scrolls naturally; keep "clear space
below the end to write in").

**Web today.** *Has* (native scrolling, with clear space below the end).

### NOTE-06 Erasing ink in a note

**Behaviour.** The pen's eraser end removes every stroke that passes within 28
pixels of it; an emptied patch disappears. This is one undoable change.

**Applies to.** Touch equivalent needed (an eraser mode, or Apple Pencil's
double tap).

**Web today.** *Has* (2026-12-03): "erase" in the note (or a stylus eraser end) removes
every stroke within 28 Kobo pixels; an emptied patch goes. It is saved with the
note when the view closes.

### NOTE-07 Dictation

**Behaviour.** "mic" starts listening through a Bluetooth hands-free
microphone; the status line shows, in turn, "Mic: turning Bluetooth on…",
"Mic: looking for the microphone…", "Mic: connected, opening audio…",
"Listening — tap mic to finish" (the button fills black), then "Transcribing…".
While speaking, the server's rough transcript appears in grey under the note.
The final words are added at the end (spaced and capitalised as in NOTE-02)
and the note is saved at once. Errors: "Mic: heard nothing", "Mic: <error>",
"Mic: connection lost, retrying…". A tap on "mic" while it is starting calls
it off.

**Not live on the device yet:** the helper it drives is still being built, so
the button does not appear on the Kobo today (it does in the simulator).

**Data.** `POST /api/kobo/voice/<session>/chunk?seq=<n>` (raw audio) and
`POST /api/kobo/voice/<session>/finish`.

**Applies to.** E-ink only in its Bluetooth form. **Suggested web
equivalent:** the system keyboard's own dictation is enough.

**Web today.** *N/A* (the system keyboard dictates).

### NOTE-08 Saving a note, and its format

**Behaviour.** When the view closes (and right after a dictation), the note is
saved if it changed. A note with no text and no strokes is removed from the
highlight (the highlight stays).

**Data.** The highlight is sent whole with `{"op": "update", "highlight":
{..., "note": Note}}` where

```json
{"type": "text" | "pen",
 "text": "<every non-empty text block, trimmed, joined by a blank line>",
 "strokes": [ ...every stroke of every ink block, concatenated... ],
 "blocks": [ {"t": "text", "text": "Paragraph one\nParagraph two"},
             {"t": "ink", "strokes": [[[x, y], ...]], "w": 1152, "h": 140},
             {"t": "text", "text": "More text"} ]}
```

`type` is `pen` when there is no text at all, otherwise `text`. `blocks` is what
the Kobo draws; `text` and `strokes` are kept for readers that want plain text
(the server, agents). `strokes` loses each patch's position and is not enough
to redraw the note. Notes made before blocks existed have no `blocks`: show
`text` as one text block and `strokes` as one ink patch (the Kobo takes that
patch to have been written at `w` 1224, its screen width less 40, with `h` the
lowest point plus 16).

Rules for any client that writes a note:

1. Always write `blocks`, and derive `text`, `strokes` and `type` from it as
   above. The Kobo draws `blocks` and ignores `text` when `blocks` is present,
   so a client that edits only `text` has its edit silently ignored on the
   Kobo.
2. Never drop or alter an ink block you cannot edit.
3. Send the whole highlight, starting from the newest copy the server has
   (CONFLICT-02).

A note (or a reply, AGENT-02) whose text begins with "?" or "@<agent>" is
passed by the server to that agent as a question; nothing changes on the
client.

**Applies to.** Every client.

**Web today.** *Has.* The web writes `blocks` and derives `text`, `strokes` and
`type`, drops `note` when emptied, and starts from the newest server copy. If
the note changed on another device while it was open, the other device's blocks
are kept and this edit's new words are added at the end (with a toast).

---

## 7. Notes from agents

Agents (the server's curator, and the owner's own assistants) can write notes
on a passage, a paragraph or a whole document. They are kept apart from the
owner's highlights and drawn in a different hand.

### AGENT-01 Marks in the text

**Behaviour.** A passage an agent wrote about has a dashed underline under its
words and a small filled diamond in the left margin beside its first line. A
tap on the passage (where the owner has no highlight) opens the note
(AGENT-02).

**Data.** Annotations of `kind: "note"` whose `author` is not `"user"` and
whose `parent_id` is empty; `data = {id, article, author, parent, start, end,
para, text (the passage), note: {type: "text", text}, anchor: "exact" |
"normalized" | "block" | "document", created_at}`. `start`, `end` and `para`
are null for a note about the whole document.

**Applies to.** Every client.

**Web today.** *Has.*

**Screens.** `reader-page.png` (dashed underline and diamond).

### AGENT-02 An agent's note and replies

**Behaviour.** A sheet over the lower 60 % of the screen: "Note from <Agent>",
buttons "reply" and "close"; the quoted passage (small, grey, two lines, with a
rule at its left; omitted for a whole-document note); the note's text; then each
reply, oldest first, under a hairline, headed by its author in small capitals
("YOU" for the owner). "reply" opens a one-line keyboard titled "Reply to
<Agent>" with sentence capitals; "DONE" sends the reply, which appears at once.
A tap outside closes the sheet.

**Data.** Replies are annotations with `parent_id` (the note's id). Writes
`{"op": "reply", "data": {"id": "r<nanoseconds>", "parent": "<note id>",
"text", "created_at"}}`.

**Applies to.** Every client.

**Web today.** *Has.* "reply" opens an inline box titled "Reply to <Agent>"
with "cancel" and "Done"; Enter sends.

**Screens.** `reader-agent-note.png`.

### AGENT-03 Notes from agents, listed

**Behaviour.** "Notes from agents" in the document menu lists every top-level
agent note on the document, oldest first: the note's text on one line, and
"<Agent>  ·  p. <page>" or "<Agent>  ·  about the whole document". A tap jumps
to the note's page (if it has one) and opens it.

**Applies to.** Every client.

**Web today.** *Has*; page numbers are exact (READ-08).

### AGENT-04 Notes you would not page past again come to Today (added 2026-12-03)

**Behaviour.** An agent's reply to one of the owner's highlights, inks or
notes, and an agent's note on a passage behind the owner's reading position
or on a document they finished or archived, would otherwise never be seen:
the owner has already read past that page, and an archived document is not
on the device. Each comes to Today as a card under the agent's name (FEED-02),
one card per thread: titled "Replied to your highlight" (or "…your
writing", "…your note"), "Answered you" (the agent answering the owner's
reply), "A note on a page you have read", "A note on a document you
finished" or "A note on a document you archived". The card holds everything,
so it reads where it lands: the passage (small, grey, up to three lines, a
rule at its left), "You: <the owner's note>" when the agent is answering one
(small, grey, two lines; a handwritten note as the server read it), then the
agent's words in the card's text (up to eight lines), then "›  <title>".

A tap looks at the place: the document opens at the passage as a peek
(FEED-10: nothing is reading, no position, no session), with the thread open
over it at its top; the footer's way back and the document menu's first item
say "back to Today" / "Back to Today". Looking puts the card away (`open`,
then `done`). So do dismissing it, and the owner replying in the thread. A
later reply in the same thread brings the card back, rewritten. A document no
longer on the device: "That document is not on this device (archived?). The
card has it all."

In the reader, a reply to one of the owner's highlights starts a thread on
the page like an agent's own note (AGENT-01's dashed underline and diamond),
listed by AGENT-03, and its sheet is headed "Reply from <Agent>". A thread's
sheet (AGENT-02) shows every reply under it, however deep, oldest first.

A note on a passage still ahead of the owner is not brought to Today: they
will come to it.

**Data.** Server-made (`pkm/surface.py`): a `quote` card (FEED-06) with key
`note:<thread root id>` (a reply) or `notes:<document id>` (an agent's own
notes on a document share one card, the latest shown, titled "<n> notes on
…" when there are several, `count` in the body), priority 65, actions `open, done, dismiss`, body
`{article_id, text, note, reply, yours?, note_id, block?, word?, peek: true}`.
`note` is "<Agent>: <words>" cut to 200 characters, for a client that only
knows FEED-06. A thread root is an agent note whose `parent_id` is empty or
names an annotation that is not an agent note.

**Applies to.** Every client.

**Web today.** *Has* (2026-12-03), the same; Back in the browser also
returns to Today.

**Screens.** `home-note-card.png`, `reader-agent-reply.png` (from
`app/notecard_test.go` with `SIM_OUT` set; not in `update.sh`'s scenario).

---

## 8. Today: the home feed

The home screen is a feed of **cards** written by the owner's agents and the
server's curator. The server decides which cards, in what order and how many
(at most 8 in all); the client draws them in order and sends
back what the owner does.

Every card's text is set the same way, roomier than the reader's interface
text: 36 px regular with a line height of 1.55 × the size (titles 36 px bold,
1.4; details and notes 28 px, 1.45), with 60 px between rows of cards.

### FEED-01 The feed screen

**Behaviour.** The date as a large title ("Monday 2 January", local time), a
heavy rule, then the cards in rows separated by hairlines. A row holds one
card across the page, or two columns side by side (a hairline between them,
56 px apart), each column one card or a few short ones stacked with short
hairlines between them. The aim is a page that lets the owner take in the day
at a glance without looking crammed; the layout follows these rules, in the
server's order:

- **Packed only when it has to be.** When all the cards left fit on the page
  one to a row at full width, that is how they are set (a quiet day is never
  put in columns).
- **Side by side only when it saves room.** Two cards share a row only when
  both are at most 420 px tall at half width and, side by side, they take
  less height than one above the other. The partner is the nearest card that
  suits among the next three.
- **Holes filled.** When one column of a row ends well above the other, the
  next short cards (among the next three) are stacked under the shorter one,
  as long as it then ends no more than 30 px below the other.
- **Gaps filled.** When the next card does not fit in what is left of a page,
  the first of the next two cards whose row does fit is brought up into the
  gap. A page always starts with the next card in order.
- A card never breaks across pages; one taller than a whole page starts a
  page of its own and is cut at the bottom.

Every page repeats the date title. On every page but the last, a small grey
line at the bottom right names what the next page holds: "Next: <title>  ·
<title> …  ›" (a card without a title by its agent's name; cut with "…" when
too long). The page buttons and a sideways swipe turn Today's pages (NAV-01).
Dismissing a card lays the pages out again; the page shown stays, or becomes
the last if it no longer exists. The sleep screen (DEV-05) shows Today's
first page, without the "Next" line.
With no cards: "Nothing from your agents right now." and "Cards they send
appear here after a sync."

**Data.** `feed[]` from `GET /api/kobo/sync`: `{id, agent, agent_name, key,
kind, title, text, body, actions, response, expires_at}`. The Kobo keeps the
owner's ticks, answers and dismissals locally until the next sync brings the
server's view.

**Applies to.** Every client (a scrolling client shows all the cards on one
page and needs no "more" line).

**Web today.** *Has*; every card is shown (the page scrolls). The roomier
card type (§8) is not there yet (§13).

**Screens.** `home-feed.png`, `home-feed-p2.png`, `home-feed-quiet.png`.

### FEED-02 Every card: who, title, dismiss

**Behaviour.** Each card starts with the agent's name in small grey capitals
and, at the right, a "×" when the card's `actions` include `dismiss` or
`done`; a tap on "×" hides the card. Then the title in bold, at most two lines.

**Data.** Writes `{"op": "card-action", "data": {"card": "<id>", "action":
"dismiss", "ts"}}` (the Kobo sends `dismiss` for the "×" even when the card
offers only `done`).

**Applies to.** Every client.

**Web today.** *Has.*

### FEED-03 Brief, and any kind the client does not know

**Behaviour.** `brief`: the body's `text` (or the card's `text` if that is
empty), up to fourteen lines. Each line break in the text starts a new
paragraph, with a quarter of a line of space above it; blank lines are
ignored. Any kind the client does not recognise is drawn the same way.

**Applies to.** Every client. **Web today.** *Has, shorter.* Four lines, then
"More" (a tap on the text or the word opens the rest in place; "Less" closes
it), because a phone screen is far shorter than the Kobo's page. A card title
that only repeats the date in the page heading is not drawn.

### FEED-04 List

**Behaviour.** `list`: each item up to three lines. When `checkable`, a box at
the left of each item's first line, ticked when checked, the text grey when checked; a tap on the
row (only if `actions` includes `check`) toggles it. When not checkable, a
small square bullet.

**Data.** `body = {items: [{id, text, checked}], checkable}`; the owner's own
ticks are in `response.checks {<item id>: bool}` and win over `checked`.
Writes `card-action` with `"action": "check"` or `"uncheck"`, `"item": "<id>"`,
`"checked": true/false`.

**Applies to.** Every client. **Web today.** *Has.*

### FEED-05 Agenda

**Behaviour.** `agenda`: rows of time (bold, in a column as wide as the widest
time, on the label's baseline), label (up to two lines) and an optional detail
under the label (small, grey, up to two lines).

**Data.** `body = {date?, rows: [{time, label, detail?}]}`.

**Applies to.** Every client. **Web today.** *Has.*

### FEED-06 Document and quote

**Behaviour.** `document`: the agent's reason (up to six lines; line breaks
make paragraphs, as in FEED-03). `quote`: the quoted text in italics inside
quotation marks (up to eight lines) and an optional note under it (small,
grey, up to three lines). Both then show "›  <title of
the document>" when the document is in the library. A tap anywhere on the card
opens the document (from the Reading home screen, so that coming back lands on
"Everything", NAV-02) and sends `open`. If the document is not in the library
yet: "That document isn't on this device yet — sync first". The document
opens at the reading position, or at `block` when the card gives one ("start
the next chapter"; past the end, the last block). A quote's `annotation_id`
alone does not move it.

A quote with a `question`: after the "›  <title>" line, the question in bold
(up to three lines), then "Write…", which opens the keyboard titled with the
question; "DONE" with any text answers the card. Tapping the question or the
button does not open the document. After answering: "You answered: <text>".

**Data.** `body = {article_id, reason, block?}` or `{article_id, text,
annotation_id?, note?, block?, question?}`. Writes `card-action` with
`"action": "open"`, or `"answer"` with `"text"` (as FEED-07).

**Applies to.** Every client. **Web today.** *Has.* A document not in the
library shows "That document isn't in your library yet."

### FEED-07 Question

**Behaviour.** `question`: the question (if it differs from the title, up to
six lines), then one outlined button per choice, wrapping onto new rows, and
"Write…" when `allow_text` is set or there are no choices. A choice answers at
once; "Write…" opens a one-line keyboard titled with the card's title, and
"DONE" with any text answers with that text. After answering, the buttons are
replaced by "You answered: <choice or text>".

**Data.** `body = {question, choices: [..], allow_text}`; the existing answer
is `response.answer {choice, text, ts}`. Writes `card-action` with
`"action": "answer"` and `"choice"` or `"text"`.

**Applies to.** Every client. **Web today.** *Has.* "Write…" opens an inline
box titled with the card's title, with "cancel" and "Done".

### FEED-08 Weather

**Behaviour.** `weather`, kept compact: no title when the card's title is
just "Weather"; "as of <updated>" in small grey type in the label row, left
of the "×". A drawn icon for the current condition (72 px), the temperature
large ("14°", rounded), then "<condition with underscores as spaces>  ·
<place>" and a small grey line "<low> to <high>  ·  rain <n>%  ·  feels <t>"
(feels-like only when it differs by 2° or more); the day's summary in small
type (two lines); then one strip: the next hours (label, small icon,
temperature) and, after a thin vertical rule, the next days (day, icon,
"<low> <high>"), each column the same width. When the columns would be under
100 px wide, the hours and the days take a row each. At half width (FEED-01)
the place stays beside the condition only if it fits there (otherwise it is
left out), feels-like is left out, and the strip shows only the next hours
that fit at 100 px a column, without the next days. Icons are drawn for `clear`,
`partly_cloudy`, `cloudy`, `fog`, `drizzle`, `rain`, `showers`, `storm`,
`snow`, `wind`; anything else is a plain circle.

**Data.** `body = {place?, unit, now: {temp, condition, feels_like?}, today?:
{high, low, rain_chance?, summary?}, hours?: [{time, temp, condition,
rain_chance?}], days?: [{day, high, low, condition, rain_chance?}], updated?}`.

**Applies to.** Every client. **Web today.** *Has.*

**Screens.** `home-feed.png`.

### FEED-09 Progress: a reading habit

**Behaviour.** `progress`: the goal (up to two lines), then a row of dots,
one per day of the window, oldest at the left, each over its weekday ("Mon",
or its first letter when the column is too narrow): filled for a day read
enough, a thin grey ring for a day not, a heavier black ring for today when
it is not done yet (today's label black, the others grey). Under the row,
small grey: "<n> of the last <days> days", and "  ·  <n> in a row" when the
run is two or more. With a document: a thin outlined bar filled to how far
through it is, "<pct>%" at its right, then "›  <title>". A tap on the card
opens the document (FEED-06, `block` included) when `actions` has `open`.

The client draws what the server worked out and computes nothing: a day is
done when the owner's reading sessions that day (in that document, if the
card names one; in their time zone) add up to `min_minutes`. Pushes go before
pulls in a sync, so the dots include the sitting just finished.

**Data.** `body = {goal, article_id?, min_minutes, window, block?, log: [{date,
day, done, today, minutes}], done_days, streak, pct?}`; `log`, `done_days`,
`streak` and `pct` are filled in by the server each time the feed is served.

**Applies to.** Every client. **Web today.** *Has.*

**Screens.** `home-feed-habit.png`.

### FEED-10 The daily reading brief (added 2026-12-03)

**Behaviour.** Each morning the curator makes a document out of the day
before. It is made at the first sync from 05:00 in the owner's time zone
(that sync's pushes carry last night's sittings, which the Kobo only sends
on waking), or by the server alone from 09:00 when nothing has synced; the
model takes about a minute, so the brief arrives with the sync after that.
It holds a line of totals ("45 min
of reading, 3 sittings, 2 documents, 6 passages marked"), a one-sentence
headline, then "Themes" (two to four, each a short paragraph across
documents), "Worth keeping" (three to five claims), "Questions to sit
with", "Next" (one or two suggestions, each "Read: <title>", "Revisit:
<title>" with the earlier highlight quoted, "Look into: <what>" or "Think
about: <what>", then a sentence on why; a document or highlight named here
is always one in the library), "Connections" to earlier threads (when there
are any), "What you
read" (each document with its minutes, pages, how far through or
"finished", and the rating left on its last page, END-01), "What you
highlighted" (per document: each passage as a quote with the owner's typed
note, the handwriting in a note as the vision model read it, and margin ink
as "In the margin: <transcript>"), and "What you wrote on the last brief".

**Every document it names is a link.** The model cites what it mentions
with codes the server gives it ([R2] yesterday's reading, [D5] a library
document, [H3] an earlier highlight); the server takes every code out of
the text (also one written as "(H28)" or bare) and puts, under the
paragraph or list item that named them, a line "›  <title>" for each
document and the quoted passage for each earlier highlight. A document
named by its full title without a code is linked the same way. The titles
in "What you read", the headings over each document's highlights, and
"Read: <title>" under "Next" are links too. A document link opens it to
read (an ordinary open at its reading position, the brief one level below,
so going back up returns to the brief); a passage link peeks (below).

**Peeking at a quoted passage.** Every passage the brief quotes (a
highlight, ink, or an earlier highlight under "Next") is a way to its place
in its own document: a tap opens that document at the page holding it, to
look (at the handwriting, the page around it) and come back. A peek records
nothing: no open event, no reading position, no session, no finish, no page
after the last page, and the document's own remembered page is untouched,
so opening it normally later starts where the reading is. While peeking, a
black "back to the brief" button sits at the left of the footer on every
page (as READ-15's "back to p. N"), the document menu's first item is "Back
to the brief", and holding a page button (going up) does the same; each
lands on the brief's page that was left, and a new sitting in the brief
starts there. The sitting in the brief ends when the peek begins. A
highlight, note or ink made while peeking is kept as usual. A document not
on the device: "That document isn't on this device yet — sync first". The
brief says so under "What you highlighted": "Tap a quoted passage to see it
in its own book; nothing you do there counts as reading or moves your
place." On the web the linked quotes end in "›".
Its title is "Reading brief: <Weekday> <d> <Month>", it is sent by the
curator with the note "Yesterday's reading, gathered. Write on it to keep
it.", and a `document` card titled "Yesterday's reading" (FEED-06, key
`reading-brief`, priority 70) points to it, its reason the headline and
"<minutes>, <n> highlights, <n> themes", and "Next: <first suggestion>"
when it fits in the reason's 200 characters. Each morning's card replaces the
last; the card leaves Today when the brief expires.

The brief expires at midnight at the end of the day after it was made (two
days on the reading list), as any agent-sent document does (LIST-14), with
one difference: reading it, even to the end, does not keep it. A highlight,
a note or ink on it, or "Keep this" does. What the owner writes on one
brief is carried into the next. Nothing is made for a day with under a
minute of reading and no annotations. Without a model the brief still
comes, with the facts and without the themes.

Clients draw it with what they already have: it is an ordinary document
and an ordinary `document` card. The brief is left out of the curator's
own reading suggestions, threads and drop proposals.

**Data.** Server-made (`pkm/brief.py`; made by the worker, and at a sync
as a backstop). The document's `meta` is `{"kind": "daily-brief", "day":
"YYYY-MM-DD"}`; `added_by` is `curator`. `GET /api/kobo/brief` lists the
briefs made; `POST /api/kobo/brief/run?day=YYYY-MM-DD[&force=1]` makes one
now (device auth). On the brief's download (`GET /api/kobo/articles/<id>`) a
linked block carries `link: {article, block, word?, end?, annotation?}`, or
`{article, open: true}` for a document to read
(block and global word numbers in the target; stored server-side in
`doc_links`). Clients that ignore it lose nothing.

**Applies to.** Every client. The peek is built on both (`kobo/app/pager.go`
`peek`, `templates/reader.html` `peekAt`).

**Web today.** *Has* (2026-12-03): the brief through FEED-06 and LIST-14, and
the peek, where the browser's Back also returns to the brief.

### STAT-01 The reading band on Today (added 2026-12-03)

**Behaviour.** The first Today page carries a band between the date's rule and
the first card (214 px, then a hairline). From the left: a **ring** (156 px
across, a 16 px stroke on a pale track) filled clockwise from twelve o'clock
for today's minutes against the daily goal, with the minutes large inside and
"of <goal>" under them; **STREAK** with the run in large figures, "days" (or
"day") and "best <n>" in grey; **YESTERDAY** with "<n> words" and "<time>  ·
<n> sittings" (or "No reading"); **THIS WEEK** with the week's total time at
the right and seven small bars Monday to Sunday (STAT-03's rules, no labels).
Under them, one line in italics, the first of these that applies:

1. no numbers from the server yet (before the first sync that carries them,
   e.g. right after an update installs): "Your numbers arrive with the next
   sync.";
1. no reading ever: "Read for 5 minutes to start a streak.";
2. a personal best set today (longest day, or the streak past its best):
   "New personal best: your longest day of reading." / "…your longest streak.";
3. yesterday was the longest day: "Yesterday was your longest day of reading yet.";
4. today at goal: "Goal done." and, with two or more, "<n> days at goal this week.";
5. a streak running and today not yet counted: "Read <n> minutes today to keep
   your <n>-day streak." (loss framing; this is the hook);
6. within a day's reading of the next milestone: "<n> words to <milestone> read.";
7. today counted, short of the goal: "<n> minutes to today's goal.";
8. otherwise: "5 minutes today starts a new streak."

A tap anywhere on the band opens the Stats screen (STAT-02). The sleep
screen (DEV-05) shows the band too, without the tap.

**The rules.** A day **counts for the streak** at 5 minutes (`streak_minutes`;
the goal, if lower), deliberately a low bar: showing up keeps the streak, the
goal is the stretch. Today not yet counted does not break it. The streak is
sent as the run up to yesterday and each client adds today, so the Kobo moves
it the moment a sitting ends. A sitting that ends on the Kobo (READ-12) is
added at once from a local log (`library/stats-local.json`, entries newer than
the snapshot's `as_of`), so the ring fills before any sync; the log is dropped
once a sync's numbers include it. When the device has not synced since
midnight, it moves the days on itself (yesterday becomes the snapshot's today).

**Data.** `stats` on `GET /api/kobo/sync` (also `habit` on `GET
/api/kobo/stats` and in the agents' `reading_stats`), worked out by
`pkm/reading.py habit()` from every client's sessions, in the owner's days:
`{as_of, goal_minutes, streak_minutes, today, yesterday, streak:
{before_today, today_counts, current, best}, week: [7 days Mon–Sun], week_total,
last_week_same_days, last_week, daily_average_4w, calendar: [35 days], bests:
{day, words_day, session, week, streak}, lifetime: {words, minutes, sessions,
days, since, novels, milestone: {next, prev, to_go}}}`. A day is `{date, day,
minutes, seconds, words, sessions, today?, future?, goal_met?}`; each best has
`new` when set today or yesterday. Words are capped as in READ-12. Kept on the
Kobo as `library/stats.json`.

**Applies to.** Every client. **Web today.** *Has*, at the top of the Today
tab (the week's bars hidden under 600 px wide); the band refetches the numbers
when Today is shown again after a minute.

**Screens.** `home-feed.png`, `stats-band-empty.png`.

### STAT-02 The Stats screen: today, yesterday, this week (added 2026-12-03)

**Behaviour.** A level of its own (back chevron, "Your reading", the date at
the right; breadcrumb "Today  ›  Your reading"), two pages turned like a list
(back on the first page leaves it). Page 1:

- the **ring** large (300 px, a 30 px stroke): today's minutes, "of <goal> min
  today", and "goal done" in bold when it is;
- beside it **STREAK**: the run in 112 px figures and "days in a row", "Best
  <n>.  A day counts at 5 min.", the band's line (STAT-01), and **Daily goal**
  with − and + buttons: 5 minutes a step up to an hour, 15 past it, 5 to 240.
  The goal changes at once and is sent as a `goal` event;
- **YESTERDAY**: words, minutes and sittings in large figures, and at the right
  "<n> min over your usual <avg> a day" or "your usual is <avg> min a day"
  (the daily average of the four weeks before today, empty days included);
- **THIS WEEK** (STAT-03) with at the right "up <n>% on last week so far" or
  "<n>% behind last week so far" (last week to the same weekday), the week's
  time in bold, "<n> words  ·  <n> sittings  ·  <n> of 7 days at goal", and a
  legend; at the bottom right "Five weeks, personal bests, all time  ›".

**Data.** As STAT-01. Writes `{"op": "event", "data": {"type": "goal",
"article": "", "ts", "data": {"minutes"}}}`; the newest goal from any client
is the goal.

**Applies to.** Every client. **Web today.** *Has*, as panels at the top of
the Stats tab, above the existing minutes per day, time per document and
recent sessions.

**Screens.** `stats.png`, `stats-goal-done.png`.

### STAT-03 The week's bars

**Behaviour.** Seven bars Monday to Sunday on a baseline, scaled to the
larger of the week's longest day and 1.25 × the goal, the goal a dashed line
across them ("goal <n>" at its right). A day at goal is a solid black bar; a
day read short of it hatched with an outline; a day with no reading a short
grey stub; days to come a dotted stub; today boxed with a heavier outline
and labelled "Today", its minutes above every bar read.

**Applies to.** Every client. **Web today.** *Has* (SVG).

### STAT-04 The long view: five weeks, personal bests, all time (added 2026-12-03)

**Behaviour.** The Stats screen's page 2, "Your reading: the long view":

- **FIVE WEEKS**: a calendar of the last five weeks, Monday first, ending this
  Sunday, a square a day with its date in the corner and its minutes large:
  black at goal, hatched at 5 minutes or more, outlined for a little, empty
  for none, faint for days to come, today boxed; "read on <n> of the last <n>
  days" at the right and a legend under it;
- **PERSONAL BESTS**, three to a row: longest day, most words in a day,
  longest sitting (with its document), best week (Monday to Sunday), longest
  streak ("going now" while it is the current one). A black **NEW** tag marks
  a best set today or yesterday;
- **ALL TIME**: lifetime words in large figures, time and sittings, "About <n>
  novels' worth." (90,000 words a novel, from 45,000), and a bar to the next
  milestone (10,000, 25,000, 50,000, 100,000, 250,000, 500,000, 750,000, 1
  million, then 1.5, 2, 3, 5, 7.5 and 10 million) with "<n> to go to <n>".

Before any sittings: "Your records appear here after your first sittings."

Turned on its side (READ-14) both pages fit above the footer: page 1's week
chart takes the height that is left, and page 2's squares are shorter, with
all time as the sixth personal-best cell (lifetime words, time and sittings)
instead of its own section.

**Applies to.** Every client. **Web today.** *Has*, as panels.

**Screens.** `stats-long-view.png`, `stats-landscape.png`.

---

## 9. Pen ink beside and on the text

### INK-01 Writing on the page

**Behaviour.** In a document the pen (without its side button) writes
anywhere — in the margins and over the text. A stroke shorter than about 40
pixels across is a tap, not ink. Each stroke is tied to the text so that it
follows its words through any re-layout (font size, margins, rotation):

- a flat, wide stroke over the text (less than 0.7 of a line tall, more than two
  lines' height wide, centred within the text column) is an **underline or
  strike-through**: every point follows the word under it, and the line breaks
  into pieces if those words re-wrap;
- any other stroke on the text (handwriting, a circle, a bracket) stays rigid,
  tied to the word under its first point;
- a stroke in a margin is tied to its line and to the paragraph's edge;
- a stroke made within 2.5 seconds of the previous one and close beside it
  takes the same anchor, so a written note moves as one piece.

**The line** (INK-04) is as wide as the hand makes it.

A note written in a wider margin than the current layout has (landscape to
portrait, or a smaller margin step) pushes its paragraph in to make room
(INK-03), up to six tab stops, never narrowing the text below 520 pixels; if it
still does not fit, it slides onto the text.

**Data.** `{"op": "add-margin", "data": MarginInk}`, with
`MarginInk = {id: "mg-<nanoseconds>", article, page, para, anchor_word, lh,
pts: [[word, kind, u, v, line, w], ...], created_at}`. `w` is the line's width
at that point (INK-04; added 2026-12-02, absent in older ink). In each point: `word` is a
global word index; `kind` 0 = on the text, flowing (`u` = thousandths across
that word), 1 = left margin (`u` = pixels left of the paragraph's left edge),
2 = right margin (`u` = pixels right of its right edge), 3 = rigid on the text
(`u` = pixels right of the word's left edge); `v` = thousandths of the line
height below the top of the word's line; `line` = the y of that line when drawn
(used to spot a re-wrap); pixel values are at line height `lh` and scale with
the line height. Older strokes carry absolute `stroke: [[x, y], ...]` with
`page`, or `anchored: true` and `anchor_word` (points there may also be
`[x, y, w]`).

**Applies to.** Touch equivalent needed. The intent: write in the book's
margins as on paper. **Suggested web equivalent:** with Apple Pencil, the same
gestures; at minimum, the web should *show* the Kobo's margin ink read-only by
implementing the point mapping above.

**Web today.** *Has* (2026-12-03). The web shows word-relative ink (`pts`), flowing
strokes broken where their words now wrap, and a note written in a wider
margin than this layout has slides back onto the page. Older strokes in
screen coordinates are shown too, placed by laying the Kobo's text column (56
to 1208 of 1264 px) over the web's: `anchored` strokes hang off the line of
`anchor_word`; page-absolute ones (`stroke` with `page`) beside the first line
of their `para`, which is approximate. Writing: with the Pen tool (HL-01) an
Apple Pencil stroke at least 40 Kobo pixels across is tied to the text by the
same rules (underline or strike-through, rigid shape, margin; joins the
previous stroke within 2.5 s and beside it) and sent as `add-margin`, stored at
the Kobo's scale (`lh` 60, pixel values and widths in its pixels) so both
clients draw it at their own line height. Ids are `mg-web-<ms>-<random>`. A
finger does not write on the page.

**Screens.** `reader-annotations.png` (margin notes beside the second
paragraph; a cross written over the third).

### INK-04 The line: a nib, not a plotter

**Behaviour** (added 2026-12-02; before that all ink was one width, 3.4
pixels). A pen stroke is as wide as the hand makes it, everywhere the pen
writes (on the page, in a note, on the scratchpad):

- width follows pressure, from 2.0 pixels at the lightest touch to 6.0 when
  leaning on the pen (300 dpi panel), coming on early and easing off
  (exponent 0.8 between raw pressures 150 and 3000 of 4096);
- speed thins it, by up to 30 % at 2.2 pixels per millisecond and beyond;
- the width follows the hand smoothly (each sample moves it 45 % of the way to
  its target), so a stroke starts and ends as the pressure does: it lands
  fine, swells, and trails off;
- the line runs through the midpoints between samples, bending toward each
  one, so it is a curve, not a run of straight pieces.

The width is worked out once, while writing, and **stored with each point**:
the ink is what was written, and a later change to the nib does not rewrite
old notes. A stroke is drawn by the same code while it is written and on
every later redraw, so nothing changes when the pen lifts. These numbers are
first settings, not yet tuned against recorded handwriting (`pen-trace.on`,
`ll-sim inkbench`).

**Data.** Every ink point gains a last element `w`: the width there in tenths
of a pixel, 1 to 255 (`[x, y, w]` in note strokes and old margin strokes,
`[word, kind, u, v, line, w]` in margin ink). Absent or 0 means the old single
width. In an ink block shown at another width (NOTE-03), `w` scales with the
coordinates but the line is never drawn finer than 2.0 pixels. A reader that
takes a point as `[x, y]` keeps working and draws one width.

**Applies to.** Every client that shows ink should draw the stored widths; a
client that makes ink (Apple Pencil) should store them, from its own pressure.

**Web today.** *Has* (2026-12-03). Ink on the page, in notes and on the scratchpad is
drawn at its stored widths with the Kobo's curve through the midpoints (pieces
of one width share a path), never finer than the Kobo's finest nib. Ink made
with Apple Pencil stores `w` from the Pencil's pressure and speed through the
Kobo's nib numbers (3.0 to 7.4 px, 30 % thinner at 2.2 px/ms, easing 45 %);
pressure 0 to 1 is mapped onto the nib from 0.06 to 0.78. A finger stores 0,
the plain width.

### INK-02 The eraser end

**Behaviour.** Turning the pen over and touching the page removes every saved
stroke with a point within 30 pixels; a tap with the eraser on a highlighted
word removes that highlight (HL-06).

**Data.** `{"op": "delete-margin", "data": {"id", "article"}}`.

**Applies to.** Touch equivalent needed (an eraser mode). **Web today.** *Has* (2026-12-03): the "Eraser" tool (HL-01), or a stylus that reports
its eraser end, removes every stroke with a drawn point within 30 Kobo pixels
(`delete-margin`); an eraser tap on a highlighted word removes that highlight.

### INK-03 Making room: pushing a paragraph's margin

**Behaviour.** With the side button held, a sideways stroke that starts
*beside* the text (at least 70 pixels across, more than twice as wide as tall)
moves one edge of the nearest paragraph by one tab stop (84 pixels): a stroke
starting in the left half of the screen works the left edge (rightwards pushes
it in, leftwards pulls it back), in the right half the right edge (leftwards
pushes in). At most six stops a side; a push that would leave less than 380
pixels of text is refused. The freed side is marked with a thin grey line down
the paragraph. The whole document re-flows, keeping the paragraph being read.

**Data.** `{"op": "para-margin", "data": {"id": "shift-<article>-<para>",
"article", "para", "left", "right", "created_at"}}` (left and right in tab
stops; both 0 = back to normal). Not downloaded by any client.

**Applies to.** Touch equivalent needed. The intent: make room beside a
passage for notes. A web client only needs it if it supports writing ink.

**Web today.** *Has* (2026-12-03). Pushed paragraphs are shown (tab stops scaled from
84 of the Kobo's 1152-pixel column, never narrower than 520 of it, with a thin
line on the pushed side). Pushing: with the "Highlighter" tool (the side
button's stand-in), a Pencil stroke that starts beside the text, at least 70
Kobo pixels across and more than twice as wide as tall, moves the paragraph's
edge as on the Kobo (left half: left edge; right half: right edge; six stops;
refused below 380 px of text) and sends `para-margin`.

**Screens.** `reader-annotations.png` (the second paragraph's right margin is
pushed in, with the thin line).

---

## 10. Keyboards and text entry

### KEYS-01 The on-screen keyboard

**Behaviour.** One compact keyboard used everywhere: a strip of suggestions,
three rows of letters (QWERTY), and a bottom row "aA" (shift for one letter),
"123" (symbols; "more" switches to a second symbols page and "abc" returns),
"mic" (when dictation is available), "space", ".", "del", and the enter key
("return" in a note, "DONE" in a one-line entry). Every key answers at once.
One-line entries (a reply, a question's answer, a Wi-Fi password) show a title,
the field, and "cancel".

**Half width** (added 2026-12-01): "small" at the right end of the suggestion
strip narrows the keys to half the screen's width, same height, against the
right edge — a keyboard one thumb can swipe across. The empty half then holds
two controls: "keys to the left" / "keys to the right" (which side) and
"full-width keys". Size and side are saved on the device (`device.json`) and
apply to every place the keyboard appears.

**Applies to.** E-ink only. A web client uses the system keyboard.

**Web today.** *N/A.*

**Screens.** `note-text-ink-keys.png`, `keys-half-width.png`.

### KEYS-02 Swipe typing

**Behaviour.** Dragging across the letters of a word types the word (matched
by path shape against a list of common words); the best guess is inserted with
a space after it, and up to three alternatives appear in the suggestion strip,
where a tap swaps the word. "del" pressed straight after a swipe takes the
whole word back, with its spaces (added 2026-12-02); after anything else it
removes one character. A stroke need not end exactly on the last letter: it
may stop up to 1.8 keys away, and a common word narrowly missed is preferred
to a rare one hit exactly ("to" for a stroke from t that stops on i). Of the
two-letter entries in the word list only real words are used.

**Applies to.** E-ink only (phones and iPads have their own). **Web today.**
*N/A.*

### KEYS-03 External keyboard

**Behaviour.** A Bluetooth keyboard types into an open note or one-line entry
(Enter saves a one-line entry or starts a paragraph in a note, Escape cancels
or closes); otherwise its arrows, Page Up/Down, space and Enter turn pages
(NAV-03). US layout only; not tested with a real keyboard.

**Applies to.** Every client (a web client gets this from the browser).
**Web today.** *Has* (keys turn pages; Escape closes).

---

## 11. Sync

### SYNC-01 When the Kobo syncs

**Behaviour.** 4 seconds after launch; 6 seconds after waking from sleep, if
the last sync was at least 30 minutes ago or failed; after "Archive"; and on
"Sync now" in the control centre, which then shows "Synced: <n> documents (<m>
new), <k> changes sent" or "Sync failed — <reason>". Never continuously. Wi-Fi
is raised for the sync and dropped about 90 seconds later.

**Applies to.** The timing is e-ink only. Every client must push its ops
promptly and fetch fresh state when it is opened or brought back to the front.

**Web today.** *Has.* The web pushes each op as it is made (retrying every 15
s); when the tab becomes visible it refreshes the library and, with a document
open, its position (CONFLICT-05) and annotations.

### SYNC-02 The op queue

**Behaviour.** Every change is written to a file in the device's queue first,
then pushed in batches of 200 at the next sync. Files are deleted only when
the server lists their id as stored; rejected ops are moved aside so one bad
op cannot block the rest. A retry after a power cut is safe because the server
ignores ids it has seen. Op ids are the file name: `<ms>-<op>-<id>`.

**Applies to.** Every client. **Web today.** *Has* (an outbox in browser
storage, the same rules).

### SYNC-03 What the Kobo pulls

**Behaviour.** The library index; the body of every document whose `hash`
changed (and its figures, at 1000 px wide); `suggestions`, `curator`, `feed`,
`settings`; then all annotations: new owner highlights (HL-07) and every agent
note and reply (AGENT-01). Documents no longer listed are deleted from the
device.

**Applies to.** Every client. **Web today.** *Has.* The index, `suggestions`,
`curator`, `feed` and `settings` on load and on return; a document's body and
annotations (highlights, agent notes, replies, ink, layout) when it opens and
on return.

### SYNC-04 Positions from other clients

**Behaviour.** The Kobo adopts a document's position from the index when its
`ts` is newer than the one it holds. It does so only at a sync. If that
document is open when the sync lands (and not finished), the Kobo turns to the
page holding the newer block.

**Applies to.** Every client. **Web today.** *Has* (CONFLICT-05).

---

## 12. Device-only features (no web counterpart)

These are listed so a web agent knows they were considered and deliberately
left out. Each is **e-ink only**; *Web today* is *N/A* for all of them.

- **DEV-01 Control centre** (NAV-05): rotation, Wi-Fi, Bluetooth, sleep,
  switch to the stock Kobo software, brightness and warmth sliders, battery,
  restart, power off.
- **DEV-02 Wi-Fi networks panel and Wi-Fi policy**: scan, join (with a
  password on the keyboard), forget, "keep on" for 4 hours; the radio is off
  except for syncs. When a scan hears no network at all, the panel says the
  radio is probably stuck and points at Restart, rather than calling the
  saved networks "not in range" (2026-12-02).
- **DEV-03 Bluetooth panel**: on/off, scan, pair, connect, forget; a test
  sound. Pairing and audio are untested.
- **DEV-04 Frontlight edge swipe**: dragging up or down within 64 pixels of
  the left edge raises or lowers the light in steps of 5 %. Since 2026-12-01 a
  finger (not the pen) that comes down further in, up to 200 pixels from the
  edge, also works the light once it has travelled 60 pixels vertically and
  at least two and a half times as far as sideways; until then the touch
  belongs to the screen, so a tap, a sideways page swipe and a hold on a word
  (HL-01) there behave as anywhere else, and a hold that has already started a
  selection is never taken over.
- **DEV-05 Sleep screen**: while asleep the screen keeps the Today feed under a
  black band reading "ASLEEP  ·  since <day date time>" and "power button or
  cover to wake" (after a morning sync, DEV-11, the feed is the new one and
  the band adds "synced <time>"). The reading session ends when the device
  sleeps. (`sleep-screen.png`)
- **DEV-06 Light sleep, auto-sleep and waking**: dozes after 4 seconds of quiet
  on any screen with nothing open (a touch, the pen, a button or a tilt ends
  the doze, never while charging); sleeps after 10 idle minutes. **On charge
  the sleep is a pretence** (added 2026-12-02): this kernel hangs if suspended
  while charging, so the cover, the power button, "Sleep" and the idle timer
  put the sleep screen up, turn the light off and ignore touches and tilts,
  while everything underneath keeps running. It ends like a real sleep (power
  button, a page button with the cover open, the cover opening), with the
  light put back as it was; pulling the charger out turns it into a real
  sleep without touching the screen. In the real
  sleep (cover, power button, "Sleep", idle) the power button, the cover, a
  page button and the morning alarm wake the device; a touch on the screen or
  a tilt does bring the processor up for a moment, but the app sees what woke
  it and goes straight back to sleep without drawing anything, so behind a
  closed cover it stays asleep. (The kernel's deeper sleep, which ignores
  touch and tilt by itself, was tried on 2026-12-01 and dropped: after it the
  Wi-Fi chip finds no network until a reboot.) The cover is followed by its position, not only by the event of
  it moving: shut while the device is awake means sleep, even if the closing
  itself was missed; opened again while the device is still on its way down
  calls the sleep off, as does a second press of the power button; and a
  wake with the cover still shut and no press of the power button goes
  straight back to sleep without touching the screen. On waking the
  frontlight comes back first (if it was off it shows low for the moment of
  the repaint, as a sign the press was felt), then the page is redrawn without
  a flash, then Wi-Fi is revived if it had been on.
- **DEV-10 Scratchpad** (added 2026-12-01): one free-standing note, opened from
  the control centre's "Note" tile. It is the note view (NOTE-01 … NOTE-07)
  without a passage, colours or "remove": typed, swiped, dictated and
  handwritten blocks in order, with the keyboard out when it opens. Kept in
  `scratchpad.json` on the device and sent whole whenever it is closed changed:
  `{"op": "scratchpad", "data": {"text": "<the text blocks joined by blank
  lines>", "blocks": [<note blocks, NOTE-08>], "ts": "<UTC, RFC 3339>"}}`; the
  newest `ts` wins on the server. `GET /api/kobo/scratchpad` returns `{"text",
  "updated_at", "handwriting": <pen strokes>}`; agents read the same through
  the `scratchpad_get` tool, which also has `with_handwriting` (each patch of
  handwriting transcribed by the server, in its place; a written line starting
  "@name" or "?" reaches that agent as an ask), and cannot change it. The device does
  not pull it back: it is one-way until another client can edit it.
  (`scratchpad.png`)
- **DEV-11 Morning sync** (added 2026-12-01): at a set time of day (default
  06:10 by the device's clock; "Off", 05:00 … 08:00 from "change" in the
  control centre; any "HH:MM" in `device.json`) a sleeping device wakes on its
  clock's alarm, raises Wi-Fi, syncs, redraws the sleep screen with the new
  feed and sleeps again — the screen never shows anything but the sleep
  screen and the light stays off. The power button during it wakes the device
  normally. Pretending to sleep on charge (DEV-06), the same happens at the
  same time without the clock's alarm. Awake at that time, it simply syncs.
  **The night sync** (added 2026-12-03) is a second such wake, at 01:00
  (`night_at` in `device.json`, on by default; "Night sync" at the top of
  "change" turns it off and on), so what was written in an evening's reading
  reaches the server, and the agents that read it overnight, before morning.
  The device wakes for whichever of the two comes next; the control centre
  says "Wakes to sync 01:00 and 06:10".
- **DEV-07 Rotation** (READ-14) and **DEV-08 page-turn refresh** (READ-13).
- **DEV-09 Switching to the stock Kobo software** ("Kobo" tile).

- **DEV-12 Updates over the air** (added 2026-12-01): after a successful sync
  the device asks the server (`GET /api/kobo/firmware?app=listenlater`) for a
  newer build of itself; if there is one it downloads it, checks its SHA-256
  and its Ed25519 signature (made on the owner's computer by `dev publish`;
  the server only stores the file), refuses anything not newer than the last
  build installed this way, and stages it. The control centre then shows
  "install build <id>" on the build line; a tap restarts into it in under a
  second, and it is also picked up by any other restart. A build that dies
  within 5 seconds of being swapped in is rolled back by the supervisor.
- **DEV-13 Briefing Claude Code** (added 2026-12-03): the control centre's
  "Claude" tile opens the builder's threads. A thread is one piece of work on
  listen-later itself: a brief, Claude's replies, and what the server's runner
  did ("Shipped <sha> to main …", "Not shipped: the tests still fail …",
  "Undone …"). The list shows each thread's title, "waiting its turn" /
  "Claude is working" (with its current step) / "Claude replied" / "shipped" /
  "not shipped" / "undoing" / "undone", the time and the last message; a
  black square marks one the server is still working on. "new" and, in a
  thread, "reply" open the note editor titled "Brief Claude" or "Reply ·
  <title>" with "send". Handwriting is sent too (added 2026-12-03): with any
  ink in it the note's blocks go with its text (`"blocks"` on the POST), the
  header says "Sending… reading the handwriting", and the server transcribes
  the ink into the message ("[handwritten] …") and keeps its picture for
  Claude, who is told where it is and to trust it over the transcript. Only
  an empty note is refused ("Nothing to send yet: write, type or dictate it"). A
  draft survives "done" and a failed send (`builder-draft-<id|new>.json`).
  In a thread: "stop" while it is queued or running; "undo" (a second tap on
  "undo: sure?") once it has shipped, which reverts its commits on main;
  "refresh"; "back". A tap on the top or bottom half of the messages pages
  back or on. Live, not through sync: opening fetches `GET
  /api/builder/threads?full=1&limit=12` (raising the radio), and while any
  thread is queued or running it fetches again every 15 seconds; the answer
  is kept in `builder.json` so the view opens offline with what was last
  seen. Sends are `POST /api/builder/threads {"text", "source": "kobo"}`,
  `POST /api/builder/threads/<id>/messages {"text"}`, `…/stop`, `…/undo`,
  each answering `{"thread", "status"}`. The web counterpart is the server's
  builder page, reached from the web reader's "Claude" tab (served at
  `/read/claude` so an installed reader app stays in its scope; also
  `/builder`); how the server runs Claude Code is
  `docs/BUILDER.md` at the repository root. (`builder-threads.png`,
  `builder-thread.png`)
- **DEV-14 Claude asks the reader for context** (added 2026-12-03): while it
  works on a brief, Claude can ask this reader for one thing at a time, with
  a reason: the last N lines of its log (at most 1000, from the last 256 KB),
  a picture of its screen (grey PNG; by default the screen *under* the
  control centre or the Claude screen, i.e. what Reuben was looking at, drawn
  without refreshing the panel; "top" for what is shown), its state (build,
  screen stack, open panel, size and turn, device settings, last sync and its
  error, queued and parked ops, `update.json`), the list of files in its data
  folder (size, time, path), or one file from it. The reader answers on its
  own, without a prompt: after a sync whose answer has `builder_context` > 0,
  and on every fetch of the Claude screen whose answer has `context_pending`
  > 0 (so within about 15 seconds while a thread runs and the screen is
  open). It never sends anything outside its data folder (so never
  `config.cfg`), names that look like secrets (token, key, secret, password,
  credential, wifi, `.cfg`, `.pem`, `.state`), a symlink leading out, a file
  over 512 KB, or a binary file other than a PNG; the device token is
  scrubbed from any text. The Claude screen's list ends with "Claude may ask
  this Kobo for its log, screen and files: on | off" (`device.json`
  `claude_ask_off`); off, each request is refused at once with that reason.
  Each request and answer appears as the thread's current step ("Asked the
  Kobo for …: <reason>", "The Kobo sent …"). Wire: `GET
  /api/builder/context-pending` → `{"requests": [{"id", "kind", "arg",
  "reason"}]}`; `POST /api/builder/context/<id>/answer` with `{"text" |
  "data_b64", "mime", "note"}` or `{"refused": "<why>"}`. Server side:
  `builder_context.py`. No web counterpart (the web is not where the bugs
  are). (`builder-threads.png`)
- **DEV-15 Battery page** (added 2026-12-06): a tap on the control centre's
  battery row opens a full-screen page, "Battery", built to say at a glance
  whether battery use needs tuning. Three figures ("<n>% now", "<n>% a day",
  "<n> days a charge"; "–" until there are two hours on battery), then a
  verdict in bold, "Nothing needs tuning." or "Worth tuning." ("Not enough on
  battery yet to judge." with less), with its reasons in italics: the pace
  ("At this pace a full charge lasts about N days."), and, when it wants
  tuning, the first of: sleep drawing over 9 mA ("Asleep it drew N mA, N× its
  usual 5…"), 30 minutes or more awake with nothing drawn ("It sat awake and
  untouched for …"), Wi-Fi on for over half the awake time, awake with the
  radio off over 140 mA, waking to sync over 15 % of what was used. Tabs
  "Since charged" (the default: since the device last came off the charger,
  at most a fortnight), "Day", "Week". The burn-down: the charge as one ink
  line (a fine grey line on the charger, dotted across a gap when the app was
  not running), a dotted grid at 25 %, midnights dotted, a vertical "now", and
  dashes from now at the window's pace toward empty, labelled "empty about
  <time | day>". Under it, on the same time axis, highlighter bands: "Screen"
  (yellow, the app awake), "Wi-Fi" (blue, the radio powered, joined or not),
  "Charging" (green, only when there was some). "WHERE IT WENT" ranks what
  used the charge, each as a label, a detail line, an ink bar and the share of
  a full charge: "Asleep" (with its mA), "Waking to sync", "Wi-Fi radio",
  "Frontlight", "Left awake, untouched", and the awake time by what the app
  was doing ("Reading", "Today", "Library and lists", "Web browser", "Claude",
  "Note pad", "Control centre and settings"…); what does not fit is "and N
  things more, X% between them". On its side the list stands right of the
  graph. A foot line compares the measured rates with the device's usual
  ("asleep 5.3 mA (usual 5) · awake 106 mA (usual 96) · Wi-Fi adds 71 mA ·
  full light 37 mA"). The back box returns to the control centre. Data: the
  kit's battery ledger, `/mnt/onboard/.adds/reubenos/battery.log` (and its
  rotated `.1.log`), read when the page opens and never sent anywhere. Asleep
  and syncs are what the coulomb counter fell by over those stretches; awake
  time is split by a least-squares fit (current = base + Wi-Fi + light ×
  level, pulled toward the measured 96 / +74 / +40 mA when the window cannot
  tell them apart), the base going to the activity. The ledger gained, for
  this: an `activity` column (what the app was doing for most of each minute,
  `kit.SetActivity`), `wifi-on`/`wifi-off` rows within 5 s of the radio's
  power changing, the `wifi` column meaning powered rather than joined, and a
  `suspend` row when an alarm wake goes back to sleep. (`battery.png`,
  `battery-landscape.png`)

---

## 13. Parity gap list

What the web reader still lacks or does differently, most important first.

| # | Gap | Features | Server |
|---|---|---|---|
| 1 | *Closed 2026-12-03.* **Writing ink with Apple Pencil**: on the page, in a note and on the scratchpad, the eraser, pushing a paragraph's margin. The side button is a tool switch in the reader bar (Pen, Highlighter, Eraser). | INK-01 … INK-03, NOTE-03, NOTE-06 | Exposes it (`add-margin`, `delete-margin`, `para-margin` ops; ink blocks in the note) |
| 13 | *Closed 2026-12-03.* **Reading on paper**: the clock that guesses your page at your pace, finding a page by its opening words, then the paragraph; one paragraph at a time with a pen margin; the page-number check; the per-book switch between paper and screen. | READ-16 | Exposes the print pages (`pages` on a book from `GET /api/kobo/articles/<id>`), and since 2026-12-03 the shared mode, page shift and pace (`paper`, from the `paper` event) |
| 2 | *Closed 2026-12-03.* **Older Kobo ink** stored in screen coordinates is shown, placed by laying the Kobo's text column over the web's (`anchored` exactly by its line; page-absolute strokes beside their paragraph, approximately). | INK-01 | Exposes it |
| 3 | *Closed 2026-12-03.* **Exact page numbers**: the web estimates whole-document pages (footer figure, chapter list, agent-note list, the `open` event) because it lays out one section at a time; the contents sheet shows none. | READ-06, READ-08, READ-09, AGENT-03 | Not needed |
| 4 | *Closed 2026-12-01.* A finger selection is no longer turned into a highlight by itself; a "Highlight" button does it, and the iOS Copy / Look Up menu works. | HL-01 | Not needed |
| 5 | *Closed 2026-12-03.* Text setting details: subtitle-under-heading rule, book chapter page breaks (a column on a two-column iPad page). | READ-03 | Not needed |
| 6 | *Closed 2026-12-02.* The web has a "Note" tab that shows and edits the scratchpad. Still open on the **Kobo**: it never pulls the note back, so a web edit is overwritten by the Kobo's next save. | DEV-10 | Exposes it read-only (`GET /api/kobo/scratchpad`); no way to write it from another client yet |
| 7 | *Closed 2026-12-02.* The list's "Oldest" and "Longest" orders. | LIST-12 | Not needed |
| 10 | *Closed 2026-12-03.* **The page after the last page**: rating, the question about the piece, what it connects to. | END-01 | Exposes it (`question` in the sync listing; the `reflect` event); `reflection` on a document's download added 2026-12-03 so the web shows what was left |
| 11 | *Closed 2026-12-03.* **Highlights drawn as marker strokes**, darker where lines overlap. | HL-04 | Not needed |
| 14 | *Closed 2026-12-03.* **Ink with a nib**: strokes drawn at their stored widths; ink made on the web stores `w` from the Pencil's pressure. | INK-04 | Not needed (`w` is stored with the stroke) |
| 12 | **Today's card layout**: one roomier face for every card's text (§8), line breaks in card text kept as paragraphs (FEED-03, FEED-06), the packed layout of FEED-01 (columns, stacking, the "Next:" line) and the compact and half-width weather card (FEED-08). Kobo tier: build only if asked. | FEED-01, FEED-03 … FEED-08 | Not needed |
| 9 | *Closed 2026-12-02.* **Note references**: raised numbers, the note on a tap, and the way back. | READ-15 | Exposes it (`refs` on blocks) |
| 8 | *Closed 2026-12-02: the web now has its own card (dictionaryapi.dev and Wikipedia, fetched by the browser), scrolling where the Kobo pages.* **Looking a word up** (dictionary card, Wikipedia, "look up" in a note): the web leaves it to the system's own Look Up on a selection (iOS, macOS), which covers the dictionary and Wikipedia; only the note view's "look up" has no equivalent. Kobo tier: build only if asked. | LOOK-01 … LOOK-03 | Not needed |

### Brought level on 2026-12-03

- Marker-stroke highlights (HL-04), ink at its nib widths (INK-04), older Kobo
  ink in screen coordinates (INK-01), the subtitle and chapter-break rules
  (READ-03).
- Writing with Apple Pencil: on the page (INK-01), the eraser (INK-02),
  pushing a margin (INK-03), handwriting in a note and on the scratchpad
  (NOTE-03, NOTE-06), behind a Pen / Highlighter / Eraser switch (HL-01).
- The page after the last page (END-01), with `reflection` added to a
  document's download.
- Exact page numbers (READ-06, READ-08, READ-09, AGENT-03, READ-15).
- Reading on paper (READ-16), with the mode, page shift and pace now shared
  between clients (the `paper` event; the Kobo sends and takes it too).

### Brought level on 2026-12-01

- The desk and the two home screens: LIST-01 … LIST-05, NAV-01, NAV-02, NAV-04.
- Notes on highlights: NOTE-01, NOTE-02 (system keyboard), NOTE-04, NOTE-05,
  NOTE-08; handwriting shown read-only (NOTE-03).
- Position sync: READ-01, READ-11, SYNC-01, SYNC-03, SYNC-04 (CONFLICT-05,
  CONFLICT-06).
- Highlights: HL-01 … HL-07 (CONFLICT-02 … CONFLICT-04).
- Groupings and lists: LIST-06 … LIST-12; row details.
- Agent notes: AGENT-01 … AGENT-03.
- The document menu and the running head: READ-04, READ-05.
- Review to drop: LIST-13. Agent-sent documents: LIST-14. Archiving: LIST-15.
- Today: FEED-01 … FEED-09.
- The title block (READ-02), the footer figure and chapter list (READ-08,
  READ-09), the picture viewer (READ-10).
- Kobo ink shown read-only, word-anchored strokes and pushed margins (INK-01,
  INK-03, in part).

The Kobo changes that let data flow both ways (CONFLICT-01, -05, -08, -09)
were made on the same day, with one small server addition (the `kinds` filter
on the annotation listing). The web must still not destroy the Kobo's data
(CONFLICT-02 to CONFLICT-04); it follows those rules.

### Web-only features (keep them; the Kobo lacks them)

The web reader has these and the Kobo does not. They are not gaps, and a
parity pass must not remove them: themes (Auto, Light, Sepia, Dark); a scroll
reading mode; justified text with hyphenation; two columns per page on a
landscape iPad; in paged mode, a reserved header row above the text (the title,
and on a tap back, contents, "Aa" and the menu); tap zones at the page's edges;
on Everything, the "Unread" filter word, kind and length chips and an order
word "Closest" (to finished); swipe a row left
to archive, and "Undo" after archiving (rows have no archive button); a colour
row after highlighting with "Note" and "Undo"; figure captions; a "Beginning"
entry in the contents; on the Stats tab, below the habit panels it shares
with the Kobo (STAT-02 … STAT-04), minutes per day over 30 days, time per
document and recent sessions (`GET /api/kobo/stats`);
minutes left at the measured reading pace (Everything's summary line); an
Add sheet from "+" on the desk (`POST /api/add`): paste a link, or choose an
EPUB or PDF. A link to video or a podcast goes to the audio queue, anything to
read goes to the reading list, and a page the server cannot read is passed to
Instapaper; installing to the home screen.

---

## 14. Where the two clients can corrupt or fight over data

### CONFLICT-01 Changes to highlights the Kobo already has (fixed 2026-12-01)

The Kobo used to add new highlights at a sync but never update or remove one
it held, so a colour, note or removal made on the web never reached it and
could be undone by a later edit on the Kobo. It now follows the server (HL-07).
What remains: an edit made on both clients between two syncs is settled by
whichever `update` reaches the server last, whole object (CONFLICT-02).

### CONFLICT-02 A whole-object update overwrites the other client's note

`update` replaces the stored highlight entirely. The web keeps the copy it
loaded when it opened the document; if the Kobo adds or edits that
highlight's note afterwards and the web then recolours it, the web's older
copy (without the note) replaces the Kobo's. **Rule for the web:** before
sending `update`, refetch the document's annotations and change only the
field the owner touched on the newest copy. *Web: follows this rule
(2026-12-01).*

### CONFLICT-03 The note format

The Kobo draws `note.blocks` and ignores `note.text` when blocks exist
(NOTE-08). A client that edits `text` alone is silently ignored on the Kobo; a
client that rebuilds `blocks` from `text` destroys the handwriting. **Rule:**
edit `blocks`, keep every ink block, and derive `text`, `strokes` and `type`
from them. *Web: follows this rule (2026-12-01).*

### CONFLICT-04 Merged, overlapping and deleted highlights

The Kobo merges touching highlights by deleting the old ones and adding a new
one (HL-02). The server's `update` is an upsert that also clears the deleted
flag, so a client that still holds one of the old ids and recolours it
**brings a deleted highlight back**, now overlapping the merged one. And
because the web lets highlights overlap, two web highlights can cover the same
words; on the Kobo a tap then opens whichever is stored first. **Rules for the
web:** merge on creation exactly as HL-02 does; refetch before `update`
(CONFLICT-02), and drop a highlight from view if the server no longer returns
it. *Web: follows these rules (2026-12-01); an undone merge re-adds the absorbed
highlights with their own ids.*

### CONFLICT-05 Positions written by both clients

The server keeps the position with the newest client timestamp. Each client,
though, keeps its own idea of the position while a document is open and
writes it again on the next page turn with a fresh timestamp. Read on the
Kobo, then pick up the iPad with the same document still open in the tab: the
web shows its old page, and the first page turn sends that old place as the
newest, undoing the Kobo's reading. The Kobo does the same to the web's
position while a document stays open on it across a sync (SYNC-04). **Rule for
the web:** when the tab becomes visible with a document open, fetch
`GET /api/kobo/articles/<id>` (or `/api/kobo/sync`) and, if the server's
`progress.ts` is newer than the last position this tab sent or loaded, move to
it before accepting the next turn. *Web: follows this rule (2026-12-01), using
`/api/kobo/sync`; page turns wait for the answer, at most 6 s.* **Kobo (done
2026-12-01):** when a sync
brings a newer position for the document that is open, the Kobo turns to it
(SYNC-04). A page turned on the Kobo before that sync lands still wins.

### CONFLICT-06 "Finished" cannot be undone

Both clients keep `finished` once set and send it with every later position;
neither can un-finish a document. Both open a finished document at its start
(the web since 2026-12-01).

### CONFLICT-07 Reading layout written by both

The Kobo sends its whole settings object (all five keys) at its next sync
after a local change, timestamped when the change was made; the server accepts
it only if that timestamp is at least as new as the stored one. A change made
on the web in between therefore wins, and the Kobo's offline change is quietly
dropped — consistent, but surprising. The web sends only the keys it changed.

### CONFLICT-08 Restoring a document the Kobo archived (fixed 2026-12-01)

The Kobo used to keep a document it had archived hidden whatever the server
said. Now, after a sync, a document the server lists again is shown again,
unless this device's own archive of it has not been sent yet. So "Undo" on the
web (`archive` with `archived: false`) brings it back on both.

### CONFLICT-09 The annotation listing is capped at 500 (fixed 2026-12-01)

`GET /api/kobo/annotations` without a filter returns the 500 most recently
updated rows of every kind, ink strokes included, so older highlights and
agent notes could be missed. The Kobo now asks for `kinds=highlight,note`,
which returns every row of those kinds and marks the response `complete`.

### CONFLICT-10 Word numbering

Both clients and the server must count words the same way (FND-03). The web
does; the server's own `split()` (used to compute `words` and to place agent
notes) treats a few control characters as spaces that Go does not, which can
shift indices in rare documents.

---

### LINK-01 Hyperlinks, and where a document came from (2026-12-04)

Links in a saved document are kept: the server sends each block's `links`
(`[{s, n, u}]`: characters of its text, and the absolute address). A link is
underlined with a thin rule. A tap on one looks at the page it goes to: the
server fetches it (`GET /api/kobo/peek?url=`, nothing stored) and sends its
text, shown as a peek (nothing there is reading, no highlights). That page's
menu has **Save to queue** (`POST /api/kobo/save-url`) and its own links can
be followed in turn. Every document's menu names its **Source** (the
publication, and the whole address on a tap). A highlight over a link wins the
tap. A finger resting on a link is still a tap when it lifts there (the link
opens, where on other words a hold looks the word up); slid onto the next
words, it highlights from the link's word, as anywhere else. The Kobo has no browser; the peek is the page's text.

**Web today.** *Has.* A link in the text is underlined; a tap opens a sheet with the page's text, **Save to reading list** and **Open full page** (a new tab). The menu has **Copy original link** and **Open original**.

### LINK-02 Books from any site (2026-12-04)

The looking of LINK-01 becomes a way to fetch books from any website, with no
knowledge of any one site. The reading desk has a **Web** door: type an address
(`gutenberg.org`), or pick one typed before (the last 8, on this device). A page
looked at this way, or through a link, has in its menu:

- **Book files on this page**: every link on the page (sidebars included) whose
  address names a book file: `.epub`, `.pdf`, `.mobi`, `.azw3`, `.fb2`, and
  Project Gutenberg's `1342.epub3.images` shape. A file offered several ways
  ("send to Dropbox") is listed once. A tap adds it.
- **Search <site>**: the page's own search box (a GET form with one text
  field), typed on the keyboard; the results are looked at like any page.
- **Go to an address**.

A tap on a link to a book file offers **Add to library** at once (format, size,
site). A link that does not look like one is looked at; when the server finds a
file there (`GET /api/kobo/peek` reads only its first 256 KB to tell: `kind:
"other"` with `format`, `size`, `readable`, `why`), the same offer appears, or
the reason it cannot be read (DjVu, KFX…). Adding is `POST /api/kobo/save-url`:
the server fetches the whole file (30 MB cap), converts it like an upload, and
it arrives as a book at the sync. A file that takes longer than 22 s answers
`status: "working"` and arrives at a later sync. A page looked at has no
"Mark as finished" or "Archive": it is not in the library.

Later: per-source adapters (a site's search and download endpoints learned
once, behind one interface) can sit on the same peek/save calls.

**Web today.** *Has.* The link sheet lists a page's book files with **Add**,
shows its search box, and offers a file with **Add to library** / **Download**.
The Add sheet has **Look at it first**, which opens any address in that sheet.

### LINK-03 A real web browser (2026-12-04)

The page is rendered by a real Chromium on the server (`browser_daemon.py`,
started on first use by `browser.py`, one process for every gunicorn worker)
and sent to the Kobo as a picture in the 16 greys the panel shows, so a site's
search box, forms and scripts work as on a phone. The **Web** door, "Go to an
address" and a looked-at page's **Open in the browser** open it.

- A bar under the status bar: **‹ back** (the page's history; on the first
  page it closes), the page's title and site (a tap types another address),
  **Add book** while a download is offered, **close**. A thin rule along the
  bar's foot shows how far down the page you are.
- A tap on the page is a click there. A tap that puts the focus in a field
  opens the keyboard with the field's text; DONE fills it and presses Enter.
- The page buttons and a vertical swipe scroll a screen at a time (a full
  flash after each, for the ghosts); held, a page button goes back.
- A download (EPUB, PDF, Kindle…) is not saved: it is offered (**Add to
  library**, or why it can't be read). Adding hands the browser's own copy of
  the file to the library (so links that need the site's cookies work), and it
  arrives as a book at the sync.
- The browser keeps cookies (a profile in the data directory), refuses
  requests to non-public addresses, closes its page after 10 idle minutes and
  exits after 30.

Calls: `POST /api/kobo/browse/<open|tap|type|scroll|back|forward|reload|state|drop>`
with the picture's size (`w`, `h`, device pixels) answer `{url, title,
can_back, focus, offer, scroll, png}`; `POST /api/kobo/browse-add` adds the
offered file. The server image carries Chromium's headless shell.

**Web today.** *Not needed*: the phone has its own browser; a book link pasted
into **Add** is added as a book.

## 15. Screens

All from the simulator (`-tags sim`), with its sample articles and sample
feed; regenerated by `docs/screens/update.sh`; 632 px wide (half size).

| File | Shows | Features |
|---|---|---|
| `home-feed.png` | Today, page 1, packed: half-width weather beside a brief, agenda beside a to-do list, document beside a question, and the "Next:" line | NAV-01, FEED-01 … FEED-08 |
| `home-feed-p2.png` | Today, last page: a quote, a longer checklist and a brief in paragraphs, one to a row because they fit | FEED-01, FEED-03, FEED-04, FEED-06 |
| `home-feed-quiet.png` | Today on a quiet day: two cards at full width, the weather with its days | FEED-01, FEED-08 |
| `stats.png` | Your reading, page 1: the ring part filled, a 7-day streak, the goal buttons, yesterday, this week's bars | STAT-02, STAT-03 |
| `stats-goal-done.png` | The same after a sitting on the device took today past the goal, before any sync | STAT-01, STAT-02 |
| `stats-long-view.png` | Page 2: five weeks of days, personal bests with a NEW tag, all time with the next milestone | STAT-04 |
| `stats-landscape.png` | The Stats screen turned on its side: the week chart shortened to fit | STAT-04 |
| `stats-band-empty.png` | Today before the first sync with numbers: the band's empty ring and its nudge | STAT-01 |
| `home-feed-habit.png` | A reading habit with its days and progress bar, a quote asking a question, a chapter card from an assistant signed "Whip · GrokBot" | FEED-02, FEED-06, FEED-09 |
| `queue-desk.png` | Reading desk: totals, empty OPEN, NEXT, the doors | LIST-01 … LIST-05 |
| `queue-groups-length.png` | By length, two groups | LIST-07, LIST-11 |
| `queue-threads-uncatalogued.png` | Threads before the curator has run | LIST-09, LIST-11 |
| `queue-group-list.png` | The "Under 10 min" list with its filter line and breadcrumb | LIST-12, NAV-04 |
| `queue-everything.png` | "Everything", To read | LIST-06, LIST-12 |
| `reader-page.png` | First page: title block, agent-note marks, footer figure | READ-02, READ-08, AGENT-01 |
| `reader-doc-menu.png` | Chrome up, document menu open | READ-04, READ-05 |
| `reader-layout.png` | Reading layout sheet | READ-07 |
| `reader-layout-bionic.png` | Reading layout sheet, bionic reading on | READ-07, READ-17 |
| `reader-bionic.png` | A page with bionic reading on | READ-17 |
| `reader-agent-note.png` | An agent's note with reply and close | AGENT-02 |
| `reader-annotations.png` | Noted highlight, side-button highlight, pushed margin, margin and on-text ink | HL-04, INK-01, INK-03 |
| `note-empty.png` | An empty note view | NOTE-01 |
| `note-text-ink-keys.png` | A note mixing text and handwriting, keyboard out after a swiped word | NOTE-01 … NOTE-03, KEYS-01, KEYS-02 |
| `sleep-screen.png` | The sleep screen | DEV-05 |
| `reader-footnote.png` | A note reference raised in the text, and its note open | READ-15 |
| `reader-notes-back.png` | At the notes, with the "back to p. 1" button in the footer | READ-15 |
| `paper-clock.png` | Reading on paper: the probable page, its opening words, the sitting | READ-16 |
| `paper-find.png` | Finding the page by its opening sentence, a page number typed | READ-16 |
| `paper-paragraph.png` | One paragraph on its side, grey context, notes in the margin, a page turning inside it | READ-16 |
| `paper-page-numbers.png` | Checking the owner's copy's page numbers | READ-16 |
| `queue-sorted.png` | "Everything", shortest first | LIST-12 |
| `reader-finger-highlight.png` | A highlight made by holding a finger on a word and dragging | HL-01 |
| `scratchpad.png` | The scratchpad with the keyboard out | DEV-10 |
| `battery.png` | The Battery page: burn-down, bands, where it went | DEV-15 |
| `battery-landscape.png` | The Battery page on its side | DEV-15 |
| `instants-page.png` | The instants page: one that will expire, one kept forever (ribbon) | INST-01 |
| `instants-empty.png` | The instants page with nothing on it | INST-01 |
| `instant-prompt.png` | "Need this again?" after an instant's last page | INST-01 |
| `instant-note-back.png` | A note on an instant: "THIS NOTE GOES BACK TO WHIP" | INST-01 |
| `reactive-page.png` | A reactive instant: prose with accent-coloured values, an illustration | INST-02 |
| `reactive-charts.png` | A curve with its mark, a table, a callout | INST-02 |
| `reactive-scrubbed.png` | After scrubbing a value: prose, calcs, slider and bars moved together | INST-02 |
| `reactive-slider.png` | Options chosen, a slider, bars against a target | INST-02 |
| `keys-half-width.png` | The keyboard at half width, with its side and size controls | KEYS-01 |
| `reader-lookup.png` | A finger hold on one word: the lookup card above it, the word inverted (the simulator's own small dictionary) | LOOK-01, HL-01 |
| `reader-lookup-wikipedia.png` | The same card showing Wikipedia (a canned answer in the simulator) | LOOK-02 |
| `note-lookup.png` | A one-word highlight's note view with "look up" | LOOK-03, NOTE-01 |

Not available from the simulator today: Review to drop (no proposals in the
sample data), the chapter list (the sample articles have no headings), the
desk with documents in progress (the scenario finishes the one it opens), and
the control centre and Wi-Fi panel (left out because they show network
details).
