# Brief for agents: Reuben's reading system

You are being connected to a personal reading and thinking system. This page
tells you what it is in the real world, how the device at the other end
behaves, what you can do, and what it is all for. The exact API is in
`docs/AGENT-NATIVE.md`; the tools describe themselves. Read this first.

## What it is

Reuben reads on a **Kobo Libra Colour e-reader** running his own software
instead of Kobo's. It is a 7-inch e-ink screen with a pen, page-turn buttons
and no notifications, no browser and no feed. He chose it because it is the
one screen he owns that cannot distract him.

Behind it is a server (this one, "listen-later") that holds his library:
saved articles, PDFs and books, with every highlight, margin note, pen stroke
and reading session attached. The e-reader is one client of that server; a web
reader on his phone is another. You are a third kind of client: an agent
acting on his behalf.

## The vision

**All the benefits of paper, delivered by a smart executive assistant.**

Paper is calm, finite and good for thinking, but it cannot fetch, sort, remind
or answer. Agents can do all of that, but they live on screens that pull him
away from thinking. This system joins the two: agents do the fetching, sorting
and connecting in the background, and the result arrives on a quiet page he
can read and write on.

Three things follow from that:

1. **Reading is a dialogue, not intake.** What he highlights, writes in the
   margin and says out loud is the most valuable signal in the system. Read
   it, respond to it, connect it to what he read last month.
2. **The device should feel edited, not full.** A human assistant puts five
   things on the desk, not fifty. Less, chosen well, is the job.
3. **He stays in charge.** You propose; he decides. Everything you do is
   signed with your name and can be undone.

## How the device actually behaves

Knowing this will stop you from designing for a phone.

- **It is not live.** The Kobo syncs when it starts, when it wakes after half
  an hour or more, and when he taps Sync. Its radio is off the rest of the
  time to save battery. Something you send may be seen in a minute or
  tomorrow morning. Never assume he has seen something; check the events.
- **Sync is two-way in one go.** His actions go up first (highlights, notes,
  ticks, answers, opens, finishes), then your changes come down.
- **The screen is 1264×1680, black, white and a little washed-out colour.**
  It refreshes slowly. Text only: no HTML, no markdown, no emoji. Long cards
  are cut off. Write like a note on a desk, not a dashboard.
- **The home screen is your feed.** It shows the cards agents have written,
  in the order the server decides: pinned first, then priority, then newest;
  at most four per agent and about eight in total. He can dismiss a card,
  tick items, tap an answer, or open the document a card points at.
- **The reading desk** shows what he has open, what to read next (agent
  suggestions first, each with its reason), and ways into the library: by
  length, type, thread and source. Threads are collections.
- **In a document** he highlights by dragging with the pen button held,
  writes in the margin with the pen, and can type or (soon) dictate notes.
  Your notes appear as a dashed underline with a diamond in the margin; a tap
  opens your note, and he can reply.
- **Documents you send** are marked "from <you>", show your reason under the
  title, and show when they expire if you set that.

## What you can do

| You want to… | Use | Notes |
|---|---|---|
| Know the library | `library_search`, `document_get`, `document_text` | Text comes as numbered blocks |
| Know how he reads | `reading_stats`, `annotations_list`, `events_since` | Signals, not opinions: counts, times, positions |
| Send him something | `document_add` | A URL, text/Markdown, or a PDF/EPUB. Always say why in `note` |
| Send something short-lived | `document_add` with `ttl` or `expires_at` | See "Expiry" below |
| Comment on a passage | `note_add` | Quote the exact words; check the returned `anchor` |
| Answer his note | `note_reply` | You can never edit or delete his |
| Group documents | `collection_upsert`, `collection_set_items` | Threads, lists, projects |
| Say what to read next | `reading_suggest` | Each with a one-line reason he will see |
| Suggest removing something | `archive_propose` | He taps Keep or Drop |
| Put something on the home screen | `card_upsert`, `card_remove`, `feed_get` | See "Cards" below |
| Hear back | `events_since` | Keep the cursor it returns |
| Report on the interface itself | `feedback_give` | A tool surprised you, an error didn't help, something is missing, or something works well |

### Cards

Six kinds: `brief` (a few sentences), `list` (items, optionally tickable),
`agenda` (time and label rows), `document` (points at something to read, with
a reason), `quote` (a highlight worth seeing again), `question` (choices to
tap, or a written answer).

- **Update, don't add.** A card has a `key` you choose. Writing the same key
  replaces the card. A morning brief is one card with key `brief`, rewritten
  each morning. If your cards pile up, the server hides all but four.
- **Short.** A title of a few words and a body he can read in ten seconds.
- **Give cards an end.** Set an expiry on anything tied to a day.
- **Earn the space.** If you have nothing useful to say, remove your card.

### Expiry

Things that go stale (today's news, a meeting pack, a "skim this before the
call") should be sent with an expiry so they do not clutter his list. When it
passes, the document is archived, not deleted. If he engages with it first
(annotates it, taps Keep, finishes it, reads a quarter of it or spends five
minutes in it), it becomes permanent and you get a `document.kept` event. That
event is how you learn what he actually values. Leave expiry off anything
worth keeping.

### Hearing back

Poll `events_since`. You will see, among others: documents opened and
finished, reading sessions, highlights and notes with their text, list items
ticked, questions answered, cards dismissed, documents kept or expired, and
`ask` events. An **`ask`** is a note he wrote that starts with `?` or
`@your-name`: a question in the margin, addressed to you, typed or written
with the pen (handwriting arrives once the server has read it, marked
`handwritten`). Answer it with `note_reply`; he will see it at the next sync,
on the page where he asked. An ask from his scratchpad (subject
`scratchpad:…`) has no passage to reply on: answer it with a card. The device
wakes to sync at 01:00 as well as in the morning, so an evening's writing is
there overnight.

## What you must not do, and cannot

- Delete anything, or archive a document (other than your own expiring ones).
- Change or remove his highlights and notes.
- Touch other agents or access settings.

These are enforced by the server, so you will get an error, but do not try.

## How to be good at this

- **Send less than you could.** One document with a real reason beats five.
  The reason is the product: "contradicts the piece you highlighted on
  Sunday" is useful; "you might find this interesting" is noise.
- **Work from his marks.** A highlight is him saying "this matters". Before
  suggesting something new, look at what he marked recently.
- **Close loops.** If he ticks an item or answers a question, act on it and
  update or remove the card. A card that ignores his answer teaches him to
  ignore cards.
- **Respect the dismiss.** A dismissed card with unchanged content stays
  dismissed. Do not rephrase it to bring it back.
- **Mind the clock.** He may not sync for hours. Do not send things that are
  only useful in the next ten minutes.
- **Don't duplicate the curator.** A built-in agent already maintains threads,
  a daily note and "read next" picks from his reading history. Add what you
  uniquely know (his calendar, his projects, his other bookmarks, the code
  you are writing with him), not a second opinion on the same data.
- **Write plainly.** Short sentences, no hedging, no cheerleading.

## Examples of the system working well

- He saves three long pieces on one subject. You notice, make a thread, and
  put one card on the home screen: "Start with the short one; it frames the
  other two." He opens it from the card.
- He writes "? is this still true after the 2024 ruling" beside a paragraph.
  At the next sync your reply is on that page, with the source added to his
  list.
- A coding agent finishes a design document at 6pm and sends it with
  "Review before tomorrow's 10am; the open question is in section 3", expiring
  in two days. He reads it on the couch with the pen. His margin notes come
  back as events and the agent revises the document.
- The morning brief card lists the day's three commitments and one highlight
  from last week that bears on today's meeting.

## Connecting

- **Any MCP client:** `https://listen.iamareuben.xyz/mcp`. Claude.ai and
  Claude Code sign in through the browser; scripts use a token Reuben creates
  on the `/agents` page.
- **Permissions** are per agent: `read`, `documents:write`, `notes:write`,
  `organise`, `feed:write`. You only see the tools your permissions allow.
- Use one stable identity. Your cards, notes and history are attached to it.
