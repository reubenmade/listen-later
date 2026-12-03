# Companion — ideas for a paper-book reading companion

> **Direction after review (2026-12-03).** The owner wants the *interaction
> patterns* nailed, not content made for one book. Everything book-specific
> and themed below (the foreman, the trial, rival replies, quizzes, recaps,
> cast lists) is out. What is built is three generic patterns that work on
> any EPUB with no LLM pass:
>
> 1. **Glance — locate first.** Position is inferred from time; bring the pen
>    and the page you're probably on is there to write beside. (From §3.1.)
> 2. **Clicker — count.** A page-button click per leaf turn gives exact
>    position; flag spreads now, deal with them at the end. (From §3.2.)
> 3. **Pad — write first, locate later.** Scribble on a blank pad while
>    reading; afterwards each scribble is placed on its paragraph, the system
>    narrowing it down from the time it was written (bisection by
>    recognition when unsure). (From §3.3.)
>
> All three share the mirror page, the prediction dial and the keypad (§3.0).
> The rest of this document is the original exploration, kept for reference.

A design document, not code. The owner reads a paper book; the Kobo Libra
Colour sits beside it holding the full text and becomes the book's companion.
First book: *The Management Myth* (Matthew Stewart, Norton 2009).

Contents: (0) facts the designs lean on, (1) 25 concepts, (2) ways to locate
position, (3) the three variants to build, with specs, (4) what to ask the
owner afterwards.

---

## 0. Facts the designs lean on

**The book, measured from the epub.** Body text runs print p.3 to p.274 in 26
chapters and 4 parts, preceded by a 14-page preface (ix–xxii) and followed by
an appendix (274–289), references and notes. About 100k words, so a print
page is about 385 words. Chapters range from 3 pages (ch.18) to 25 (ch.9).
Print page markers are inline anchors, also mid-paragraph. The notes (pp.
302–313, ~3k words) are almost all bare citations, so "endnotes without
flipping to the back" is worth little for this book.

**Three consequences that shape everything.**

1. *One print page fits on one Kobo screen.* 385 words set in a 760-pixel
   column at about 26 px is ~42 lines, ~1430 px tall. So the Kobo can show
   **the same page the owner has open, page for page**, with a 370-pixel
   margin left over for ink. I call this the **mirror page**. Because the
   page is a facsimile in extent (not in line breaks), a paragraph sits at
   roughly the same height on the Kobo as on the paper. Finding "the
   paragraph I'm on" becomes "tap where it is on the page".
2. *A leaf turn is two pages.* A reader turns a leaf roughly every three
   minutes. Anything asked per leaf turn is asked ~13 times in a 40-minute
   session, not 26.
3. *A screen that is correct while the device sleeps.* E-ink holds its image
   for free, but nothing ticks during suspend. An ambient face must be
   designed so that it stays *true* with nothing updating: a start time and a
   timetable, never an elapsed-time counter.

**Hardware used.** Pen contact vs finger contact are distinguishable (tool
type). Pen hover streams as `TouchHover`. The pen side button arrives as
`Touch.Button`. Page buttons are keys 193/194 with down/up, so long-press is
available. Refresh modes: Fast (DU), Auto, Full (GC16 flash), Pen (A2).

**Rules inherited from `kobo/CLAUDE.md`.** Never one refresh per input event;
bounded rects at ≤16 Hz; one settling pass at gesture end; a full flash is a
deliberate event. Build every state in the sim first.

**Assumed, to check on the device.** (a) The session can keep the device
awake for 60–90 minutes with the frontlight as the owner set it; if not, the
ambient faces below are all designed to be correct across suspend. (b) Hover
is reliable enough at ~1 cm to act as "the pen is approaching".

---

## 1. Diverge: 25 concepts

Each: the pitch, **the moment** someone loves it, and *why it might fail*.

### The device as an object on the table

**1. The Second Page.** The Kobo always shows the print page the owner is on,
page for page (the mirror page). Page buttons turn it in step with the paper.
It is the page's writable twin: the paper stays clean, the twin takes the
ink. **Moment:** glancing sideways and seeing the same page, with last week's
handwriting beside a paragraph you are re-reading. *Fails if* keeping it in
step is a chore, or the owner finds duplicated text beside the book pointless
when not writing.

**2. The Timetable.** At session start the Kobo prints a train timetable for
the evening: `20:30 p.150 · 20:45 p.158 (ch.14 begins p.155) · 21:00 p.166`.
It never updates and is never wrong, because it is a schedule, not a clock.
The owner's own watch tells them if they are ahead or behind. **Moment:**
noticing at 20:47 that you are on p.161, three pages ahead of the timetable,
with no device interaction at all. *Fails if* a schedule makes reading feel
like a commute to be on time for.

**3. The Bookmark.** The Kobo is where the book is kept closed. Its sleep
screen is the bookmark: page, chapter, the first six words of the paragraph
to resume at, and the owner's own last handwritten line. **Moment:** picking
the book up after four days and re-entering in ten seconds from your own
sentence. *Fails if* the sleep screen is the only thing ever looked at, which
makes the rest of the app unnecessary (a fine failure).

**4. Frontlight as a whisper.** The screen stays still; the frontlight
breathes once (two brightness steps, slow) when the predicted position
crosses a chapter end or the session target. Peripheral, wordless. **Moment:**
the light dips as you turn to a chapter's last page. *Fails if* it is wrong
by two pages, when it becomes a liar, or if it is simply annoying in a dark
room.

**5. The Lectern clock.** No timetable: just the start time, large, and one
line: "at your pace, chapter 15 ends tonight". Minimal to the point of being
furniture. **Moment:** none dramatic; it is liked for never asking anything.
*Fails if* it is so quiet that the owner stops bringing the Kobo to the chair.

### The buttons and the pen as physical controls

**6. The Clicker.** The right page button is clicked once per leaf turn. No
looking, no screen. Position is exact to the spread, and the click intervals
are a per-spread dwell record. **Moment:** end of session, the companion
already knows you are on p.171 and that pp.150–151 took you seven minutes.
*Fails if* the owner forgets clicks; needs self-healing (a gap over twice the
median is flagged and settled at the end).

**7. The Knock.** A finger tap anywhere on the idle face means "something on
this page". Nothing opens. It is a timestamp, resolved to a page and then a
paragraph at the end of the session. **Moment:** marking a passage without
taking your eyes off the book, and having it handed back at review. *Fails
if* the time-to-page interpolation is off by a page and review becomes a
hunt.

**8. Hover wake.** Lifting the pen toward the screen is the whole "I want to
write" gesture: the mirror page for the predicted page is drawn before the
nib lands. **Moment:** the first time it works and the right page is simply
there. *Fails if* hover is flaky, or the prediction is two pages out and the
owner pages around every time.

**9. Side-button pin.** Pen side button + tap on a paragraph in the mirror
page drops a mark with no writing: the equivalent of a pencil tick. Double
pin = "disagree". **Moment:** ticking four paragraphs in a row as fast as on
paper. *Fails if* the owner would rather just use a pencil on the paper,
which is a fair fight to lose.

**10. The bookmark ruler.** Hold the closed book's fore-edge against the
Kobo's long side; a ruler on screen is scaled to the book's thickness; tap
where the bookmark sticks out. A physical locator. **Moment:** it lands
within three pages the first time and feels like a magic trick. *Fails
because* thickness varies with how the book is held; accuracy ±8 pages. A
party trick, good for the first locate only.

### Game mechanics

**11. The Time Study.** The book opens with Taylor timing a labourer loading
pig iron. The companion time-studies the reader in the same deadpan voice: a
shift, a quota, a foreman's report ("Loaded 26 pages. Schmidt loaded 47 tons.
See me."). Underneath the joke, real data: pace, dwell, projected finish.
**Moment:** the first foreman's report, which is both funny and exactly the
thing the book is mocking. *Fails if* the joke is worn out by session four,
or the owner feels measured in earnest.

**12. Terrain.** The book as an elevation profile: one bar per page, height
by density (long sentences, names, numbers), chapters as ridges, parts as
ranges. Read pages are inked in; the rest is outline. **Moment:** seeing that
tonight's 25 pages are the steepest climb in Part II (ch.9, the long one) and
deciding to stop at the pass. *Fails if* the density measure is arbitrary and
the map tells you nothing the table of contents did not.

**13. Ghost pace.** A small mark on the book strip shows where yesterday's
you would be by now. **Moment:** overtaking it. *Fails* by turning a slow,
argumentative book into a race.

**14. Wagers.** At the start of each of the four parts the companion asks for
a one-line prediction ("Will Stewart leave anything of strategy standing?").
It is sealed, and shown back when the part ends. **Moment:** reading your own
confident wrong guess. *Fails if* four moments in a whole book is too thin to
matter. Cheap enough to add to anything.

**15. Inspection.** End of session: three questions drawn only from pages
read, answered by hand, self-graded against the revealed answer and its
source paragraph. Missed ones come back at the next session's start.
**Moment:** getting a returned question right two days later. *Fails if* it
feels like school.

### The reader's argument with the book

**16. The Docket.** The book is a prosecution. The companion keeps the list
of charges (Stewart's claims, precomputed, with page numbers) and the reader
is the judge: sustained, overruled, reserved, plus a line of ink. Ch.24 is
even called "The Trial". **Moment:** at the end of the book, a single page:
your rulings on seventy claims, in your handwriting, a position you actually
hold. *Fails if* the precomputed claims are bland, or ruling feels like a
form.

**17. The Rival's Reply.** When the reader finishes a chapter that demolishes
someone (Taylor, Mayo, the strategy industry, Peters), a one-screen reply in
that person's voice is unsealed: the best defence they could mount. The
reader rules on it. **Moment:** Taylor's indignant reply appearing the moment
you finish ch.4, and finding one of his points awkwardly good. *Fails if* the
voices are pastiche without substance.

**18. Letters to Stewart.** The session ends with a postcard: a few
handwritten lines to the author. Overnight, on the server, an agent reads the
ink and writes back within what the reader has read; the reply is on the
Today feed in the morning. **Moment:** a reply that quotes your handwriting
back and concedes a point. *Fails in v1* because it needs the server and
handwriting recognition; fakeable only as generic replies.

**19. The Seminar.** Three fixed readers (a sceptical engineer, an MBA
defender, a historian) each leave one margin comment per chapter on the
mirror page, visible only after the reader passes that paragraph. The reader
answers in ink beside them. **Moment:** flipping back and finding the
defender's note beside a paragraph you ticked. *Fails if* three voices per
chapter is noise; one may be plenty.

**20. One Sentence.** The only thing the session end asks for: one
handwritten sentence, "for tomorrow's you". The next session opens with that
ink, replayed. Your own handwriting is the recap. **Moment:** the second
session's opening screen. *Fails if* the sentence becomes "more of the same".
Cheapest sticky thing on this list.

### Memory, recap, the agent layer

**21. Previously.** A cold open at session start, bounded by position: three
lines of where the argument stands and one open question the next pages will
answer (without answering it). **Moment:** returning after a week and not
needing to re-read. *Fails if* the recap is a summary of the chapter title.

**22. Cast so far.** A who's-who that grows: each entry is written in
versions, and only the version valid at the reader's page shows. Stewart's
colleagues (the memoir half) and the theorists (the history half) are kept
apart. **Moment:** "who was Roland again?" answered in one tap with nothing
given away. *Fails if* rarely needed: this book's cast is small.

**23. Pencil Echo.** End of session: skim the pages just read on the mirror
page and tap the paragraphs pencil-marked in the paper. Highlights without a
camera, and a second pass over the text. **Moment:** realising the skim made
you remember the pages better than the highlights will. *Fails if* 25 pages
of skimming is too long; needs to be limited to knocked or slow pages.

**24. Morning card.** The next day's Today feed carries one tapped passage
from last night with a key term blanked, and the owner's ink beside it.
**Moment:** filling the blank over coffee. *Fails if* the feed is already
full.

**25. The reader's review.** At the last page, everything accumulated
(rulings, sentences, wagers, ink) is assembled into one document and sent to
the reading library as "My reading of The Management Myth". **Moment:**
having, for once, something to show for a finished book. *Fails if* nothing
much accumulated.

---

## 2. Locating: where am I, which paragraph

Taps and seconds are for an owner who knows the mechanism. Accuracy assumes
calibration is done (see the end of this section).

| # | Mechanism | Taps / time | Accuracy | Notes |
|---|-----------|-------------|----------|-------|
| L1 | **Page keypad.** Big 3x4 keypad; commits itself on the digit that completes a valid page (no OK key). | 2–3 taps, ~3 s | Exact page | Needs eyes on the page number. The baseline. |
| L2 | **Prediction dial.** A row of 13 page tiles centred on the predicted page (p.165 … p.177); tap yours. Page button = accept the middle one. | 0–1 tap, ~1.5 s | Exact page if within ±6 | The default at session end. Falls through to L1 with a "not here" tile. |
| L3 | **Last digit only.** The keypad is pre-filled with the predicted tens ("17_"); one digit completes it. | 1 tap, ~1.5 s | Exact page if within the decade | Same idea as L2, better when predictions are loose. |
| L4 | **Clicker.** A button press per leaf turn during reading. | 0 at locate time; ~13 blind clicks a session | Exact spread; a missed click costs 2 pages | Also yields per-spread dwell. Missed clicks are flagged by interval. |
| L5 | **Timer prediction.** Start page + active minutes x learned pace, over per-page word counts. | 0 | ±3 pages after 40 min once pace is learned; ±6 before | Never asked, always available. Every hard fix (a note, a confirm) re-anchors it. |
| L6 | **Spine scrub.** A vertical strip, 1500 px for 272 pages (5.5 px a page), chapters ticked. Pen hover shows a live "p.151 · ch.13" readout beside the nib; contact lands. A second, zoomed strip (±10 pages, 70 px each) refines. | 2 pen touches, ~4 s | ±1 page | The readout must update at ≤10 Hz in a small DU rect. Best for jumping far. |
| L7 | **Chapter then page.** 26 chapter tiles (title, page range), then that chapter's pages as tiles showing each page's first five words. | 2 taps, ~5 s | Exact page | Slow but needs no page number: works for a different edition. |
| L8 | **First words.** "Your page begins with…" and six candidates (the first five words of the six most likely pages); tap the match. | 1 tap, ~4 s (reading) | Exact page, and it verifies calibration | Recognition, no typing. Also the calibration check. |
| L9 | **Read this yet?** One short sentence at a time from the uncertain range: Yes / Not yet. | 3 answers from a ±6 window, 8 from cold; 3 s each | ±1 paragraph in the end | Slowest, but lands on a paragraph, and is a retrieval exercise. Fallback and game. |
| L10 | **Tap where it is.** On the mirror page, paragraphs sit at about the same height as on paper. Tap the paragraph at the same height. | 1 tap, ~1 s | Right paragraph ~85% of the time, neighbour otherwise | The page-to-paragraph step for everything above. The paragraph's first words are bolded for half a second on tap as confirmation. |
| L11 | **One rare word.** Swipe-type one distinctive word from the line in front of you; matches are ranked by distance from the prediction. | ~5 s | Exact paragraph | Uses the existing keyboard. For when everything else is lost. |
| L12 | **Bookmark ruler.** Concept 10. | 1 tap, ~4 s | ±8 pages | Novelty; first locate only. |

**Recommended chain:** L5 always running; L2 at session end; L10 for the
paragraph; L1 as the escape hatch from every screen; L8 once, for
calibration.

**Calibration.** The first time, show L8 for the first page of chapter 2:
"Open to *The Pig-Iron Tale*. What page number is it on?" with tiles 11–17.
If the answer is 13, offset 0 and the edition matches. Any other answer sets
a constant offset. A second check deep in the book (asked silently, the first
time the owner confirms a page in Part III) catches a different setting where
the offset drifts; then offset becomes linear in page.

---

## 3. Converge: three rival variants

Three philosophies, one book, one shared core.

| | **A. Lectern** | **B. Shift** | **C. The Docket** |
|---|---|---|---|
| Philosophy | Quiet. The device is furniture. Position is inferred, never asked. | Physical and playful. You clock in, click leaves, get a foreman's report. | Argumentative. The book is on trial and you are the judge. |
| During the session | A timetable that needs nothing | A tally that grows a notch per leaf | A question and a blank pad |
| Position | Timer prediction, re-anchored by notes | Clicker | Page keypad at the end |
| Notes | Hover wake → mirror page → ink beside the paragraph | Knock now, write at review (or pen opens the spread) | Scribble on the pad now; attach to a claim at the hearing |
| End | One tap, one sentence | Time study, three questions, pencil echo | A hearing: three claims, your rulings, a rival's reply |
| What accumulates | Your sentences, your margin ink | Your dwell map and recall record | Your rulings: a position on the book |
| Sticky because | It costs nothing and is there when the pen is lifted | The click is a fidget and the report is funny | The brief grows and is yours |

### 3.0 Shared core (build once, about a day, before the variants)

One experiment, one binary, `experiments/companion/`, on the kit. First
screen is three doors (A, B, C); the last-used door is entered directly on
later launches, and a long-press of both page buttons returns to the doors.
Position, calibration, pace and all ink are shared, so the owner can switch
variant nightly without losing their place.

**`book.json`** (made on the Mac from the epub, no LLM):

```
{ "title", "pages": [ { "n": 143, "label": "143", "chapter": 13,
    "words": 391, "first_words": "…five words…",
    "runs": [ { "para": 812, "from_word": 55310, "to_word": 55402,
                "continues": true } ] } ],
  "paras": [ { "id": 812, "chapter": 13, "kind": "p|h|quote", "text": "…" } ],
  "chapters": [ { "n": 13, "part": 3, "title", "first_page": 137,
                  "last_page": 154 } ] }
```

**Mirror page** (shared screen, all variants). Portrait, 1264x1680.

- Header, y 0–96: left `p.143 · 13 How Strategy Became a Business`; right, a
  `123` box (opens the keypad, L1) and a close box.
- Text column, x 72–832, y 120–1580: exactly the words between two page
  markers. Size is fitted per page between 24 and 28 px so one print page is
  one screen; a rare over-long page spills to a second screen labelled
  `143 (cont.)`. A paragraph that began on the previous page starts without
  indent and with a small `‹` in the gutter.
- Margin, x 864–1232: ink. Earlier ink for this page is shown.
- Footer, y 1600–1680: the chapter's pages as a strip of ticks, this page
  filled.
- **Page buttons:** previous / next print page (Auto refresh, no flash; one
  Full flash every 8 turns).
- **Finger tap on a paragraph:** selects it: a 4 px rule down its left edge
  and its first words bolded (Fast refresh of that paragraph's rect). Tap
  again to mark it as a highlight (rule becomes 10 px). Tap a third time to
  clear.
- **Pen contact anywhere:** ink, immediately, no mode. A stroke is anchored
  to the paragraph whose vertical span contains its first point (margin
  strokes included), stored as offsets from that paragraph's top-left, so it
  survives a font change. Pen refresh mode while drawing; one Auto pass on
  the stroke group's rect 800 ms after the last pen-up.
- **Pen side button + tap on a paragraph:** a pin (tick glyph in the gutter).
  Twice: a cross.
- Any ink or mark on a page during a session is a **hard position fix**: the
  owner was on that page at that minute.

**Position model.** `pace` in words per minute, starting at 240, updated as
an exponential average from every pair of hard fixes within a session.
Prediction walks the per-page word counts from the last fix. Confidence is
±(1 + minutes since fix / 12) pages, which sizes the dial in L2.

**Log.** One append-only JSONL file, fsync'd, same events for all variants so
they can be compared: `session_start`, `leaf`, `knock`, `fix`, `ink`, `mark`,
`ruling`, `answer`, `session_end`.

**Shared screens:** keypad (L1), dial (L2), calibration (L8).

---

### 3.1 Variant A — Lectern (quiet, ambient, inferred)

**Core loop.** Press a button to begin. The Kobo prints tonight's timetable
and is then left alone. Bring the pen near and the page you are on is there
to write beside. Press a button to end; accept the page it guesses; write one
sentence. Next time, that sentence opens the session.

**A1. Opening (session start).** Reached from the door or from wake.
- y 0–120: title, `Session 8`, the date.
- y 160–700: **your sentence from last time**: the stored ink strokes,
  redrawn at full size in the same position they were written. Under it in
  small type, `after p.146 · Tuesday`.
- y 740–1100: **Previously**: three precomputed lines for the checkpoint at
  or before the current page, then one line in italics, the open question.
- y 1180–1420: `Resume at p.147` in large type, with the first six words of
  the paragraph to resume at.
- Footer: `▶ begin · 123 different page`.
- Either page button begins the session at the stated page. `123` opens the
  keypad first.
- One Full flash on entry.

**A2. The lectern face (the whole session).**
- y 0–110: `began 20:14` (a fact, not a counter).
- y 150–820: **the timetable.** Five rows, 130 px each: a clock time in large
  type at x 80, the predicted page at x 420, and at x 640 a landmark only
  when a chapter starts in that interval (`ch.14 begins p.155`). Rows are
  every 15 minutes from the start time. Chapter titles are not shown beyond
  the current chapter; numbers only.
- y 880–1240: **Cast so far**: the four people most recently met, one line
  each, in the version valid at the start page.
- y 1300–1520: the book as a horizontal strip, 1120 px wide: parts as four
  boxes, chapters as ticks, read pages solid, tonight's predicted span
  hatched, knocks as small dots above it.
- Footer: `pen: write · finger: mark this spot · ▶ done`.
- **Nothing on this screen updates on its own.** It is correct asleep.
- **Finger tap anywhere:** a knock. Logged with the time; a dot is added
  above the strip at the predicted position (Fast refresh of a 40x40 rect).
  That is the only feedback.
- **Pen hover held 300 ms, or pen contact:** go to A3 at the predicted page
  (Auto refresh, no flash).
- **Either page button:** go to A4.

**A3. Mirror page (writing).** The shared mirror page, opened at the
predicted page. The header also shows the page's first five words in bold so
it can be checked against the paper at a glance. If the prediction is off,
the page buttons step; the page finally written on becomes a fix and the
timetable is *not* reprinted (it stays a plan; the model quietly improves).
Returns to A2 on the close box, or by itself 25 seconds after the pen was
last in range (Auto refresh).

**A4. Close (session end).**
- y 200–760: `I think you're on` and the predicted page number at about
  360 px tall.
- y 840–980: the dial (L2): 13 tiles, 88 px wide, the middle one inverted.
- Footer: `▶ yes · tap another · 123`.
- A page button accepts; a tile corrects. Either is a fix. The knocks are now
  re-placed by interpolating between the session's fixes, which is more
  accurate than the live prediction was.
- One Full flash on entry.

**A5. Knocks (only if there were any).** For each knock, the mirror page at
its interpolated page with the banner `20:31: something here?`. Tap the
paragraph (L10) to make it a highlight; page buttons look at neighbours;
close box skips this knock. At most six knocks are offered; the rest are kept
as page-level marks.

**A6. One sentence.** A blank ruled strip, y 300–1100, headed `One sentence
for next time`. Pen writes. A page button finishes, with or without ink.

**A7. Bookmark (sleep screen).** `p.171` large; chapter; `9 pages to the end
of the chapter`; tonight's sentence, small. Full flash. This is what the
device shows on the table until next time.

**How it locates.** L5 throughout; hard fixes from any ink; L2 once at the
end; L10 for paragraphs. The owner types a page number only if the dial is
wrong by more than six.

**Margin notes.** Hover wake, then ink directly beside the paragraph on the
mirror page. No selection step.

**Progress.** One accept at the end. Nothing else.

**Faked or precomputed in v1.**
- `recap.json`: one entry per checkpoint (every chapter end, plus mid-chapter
  for chapters over 12 pages: about 40 checkpoints): `{upto_page, lines[3],
  open_question}`. Written by an LLM given only the text up to that page.
- `cast.json`: `{name, group: "firm|theorist", versions: [{from_page,
  line}]}`, about 40 people.
- No device intelligence at all. The timetable is arithmetic.
- Not in v1: frontlight whisper, morning card.

**Day plan.** Morning: A2 timetable + strip + knock, A4 dial. Afternoon: A1
with ink replay, A6, A7, hover wake into the shared mirror page. Evening: A5.

---

### 3.2 Variant B — Shift (physical, playful, measured)

**Core loop.** Clock in. Each time you turn a leaf, click the right button
without looking. The tally grows. Finger-knock a spread worth returning to.
Hold the button to clock out: a foreman's time study, three questions on what
you read, then a quick return to the spreads you knocked or laboured over.
The voice is Taylor's, played straight; the data underneath is real.

**B1. Clock in (session start).**
- y 0–140: `SHIFT 8` in a heavy face; under it the foreman's line for the
  day (one of ~40 precomputed deadpan lines keyed to yesterday's result:
  `Yesterday: 22 pages. A first-class man does 30.`).
- y 200–900: **Carried over**: up to two questions missed at earlier
  inspections, one per half. Each: the question, a 250 px ink strip to answer
  in, and a `show` box that reveals the answer in place (Fast refresh of that
  half), then `had it / no`.
- y 980–1300: `Start at pp.146–147`, with the first five words of p.147.
- Footer: `▶ clock in · 123`.
- Full flash on entry.

**B2. The floor (the whole session).**
- y 0–110: `SHIFT 8 · clocked in 20:14`.
- y 150–760: **the tally.** Each leaf turned adds one pig: a 96x36 px bar
  with rounded ends. Ten to a row, rows stack upward from y 760 like a pile.
  A knocked spread's bar has a notch cut in it. A flagged (suspiciously long)
  gap draws its bar in outline.
- y 820–1160: **the spread**: two page numbers, `150 | 151`, each about
  280 px tall, with a centre rule like a gutter.
- y 1220–1500: **terrain** for the current chapter: one bar per page, 20–200
  px tall by density, pages done filled, the current spread boxed. Chapter
  number and `7 leaves to the end of the chapter` beneath.
- Footer: `▶ leaf · ◀ undo · hold ▶ clock out · finger: notch · pen: open`.
- **▶ (short press):** +2 pages. Logs `leaf` with the time. Draws the new
  bar (Fast, its 96x36 rect), the two numerals (Fast on that block, followed
  by one Auto pass 400 ms later), the terrain box (Fast, two bars). Three
  small rects, issued as one batch, never more than one batch per click. A
  second click inside 1.5 s is treated as a bounce and ignored.
- **◀ (short press):** undo the last leaf (the bar is erased).
- **Finger tap:** notch the current spread's bar.
- **Pen contact:** open the mirror page on the left page of the current
  spread. There, the page buttons flip only between the spread's two pages
  and do not count leaves; the close box returns.
- **Hold ▶ 700 ms:** clock out.
- A chapter's last leaf adds a thin rule across the pile and nothing else.
- If no click arrives for 2.2x the median interval, the *next* bar is drawn
  in outline: probably a missed leaf. No prompt.

**B3. Time study (session end).** Full flash.
- y 0–160: `TIME STUDY · SHIFT 8`.
- y 200–900: a table in a typewriter face: pages loaded; minutes on the
  floor; words per minute; fastest spread; slowest spread (`pp.150–151,
  6 min 40`); quota comparison; projected completion date at this week's
  average.
- y 940–1180: the session's dwell as a bar chart, one bar per spread, the
  slowest inverted, notched ones marked.
- y 1240–1400: only if there were outline bars: `The count may be short.
  You are on:` with the dial (L2) centred on the counted page.
- y 1440–1560: the foreman's verdict, one line from the precomputed set,
  chosen by pace band and whether the count needed correcting.
- Footer: `▶ inspection`.

**B4. Inspection (three screens).** One question per screen, drawn from
`quiz.json` for the pages read tonight.
- y 120–420: the question, large.
- y 480–1100: ink strip. Write the answer by hand; nothing reads it.
- y 1160–1500: hidden until `show` (a box at y 1160) is tapped: the model
  answer in two lines and `p.151, second paragraph`. Tapping the reference
  opens that mirror page with the paragraph ruled.
- Footer after reveal: `had it · half · no`. Tapping one advances. `no` and
  `half` are carried to a later B1.
- ▶ skips the question unanswered.

**B5. Pencil echo.** The mirror page for each notched spread, then the
slowest un-notched one, at most five spreads. Banner: `Anything pencilled
here?`. Tap paragraphs to highlight (L10); write beside them if wanted; ▶
moves on.

**B6. Clock out (sleep screen).** A punch card: a grid of the book's 136
leaves as small boxes, those turned punched solid, tonight's with a heavier
border; `p.171` and the date. Full flash.

**How it locates.** L4, the clicker. Exact to the spread with nothing asked.
L2 appears only when the count looks short. L10 inside a spread.

**Margin notes.** Two routes: knock now and write at B5, or put the pen down
on the floor screen to open the current spread at once. The second is exact
because the clicker knows the spread.

**Progress.** The clicks are the progress.

**Faked or precomputed in v1.**
- `quiz.json`: about three questions per five pages (~160): `{page, para,
  q, a}`. Generated per page range; each must be answerable from the cited
  paragraph alone and must not depend on later pages.
- `terrain.json`: per-page density, computed without an LLM (mean sentence
  length, proper nouns, digits), scaled 0–1.
- `foreman.json`: ~40 opening lines and ~40 verdicts keyed by `{pace_band,
  streak, corrected}`. Written once by an LLM in Taylor's managerial
  register; no book content, so no spoilers.
- Self-grading replaces any reading of the handwriting.

**Day plan.** Morning: B2 with click batching, undo, bounce guard, outline
bars. Afternoon: B3 table and chart, B6. Evening: B4, B5 and the carried-over
questions in B1.

---

### 3.3 Variant C — The Docket (argumentative, writing-centred)

**Core loop.** Each session opens with the question before the court. While
reading, the Kobo is a blank pad with that question at the top: scribble an
objection whenever one occurs, no locating. At the end, say where you got to,
and a hearing follows: three of Stewart's claims from the pages you read,
each ruled on with a tap and a line of ink, your pad scribbles filed against
them. Finish a chapter that attacks someone and their reply is unsealed for
you to rule on. The rulings accumulate into your brief.

**C1. The question (session start).**
- y 0–120: `THE DOCKET · day 8`.
- y 180–620: **the question before the court**, for the current chapter,
  large: a real question the chapter raises, phrased so it does not give the
  answer away.
- y 700–1100: **standing rulings**: your last three, each one line (`p.141
  Strategy was invented by consultants, for consultants: SUSTAINED`) with a
  thumbnail of your ink.
- y 1180–1400: `Resume at p.147`.
- Footer: `▶ open the session · 123`.
- Full flash.

**C2. The bench (the whole session).**
- y 0–200: the question, in two lines of medium type, and `began 20:14`.
- y 220–1560: **the pad**: blank, faintly ruled every 96 px. The pen writes.
  Each stroke group (strokes within 2.5 s of each other) is stamped with the
  time in the log, not on screen.
- A thin column at x 1180–1264, y 220–1560: three boxes stacked: `!` (object),
  `?` (query), `✓` (granted). Finger-tapping one stamps the glyph beside the
  most recent stroke group, or on a fresh line if there is none in the last
  minute. This is the knock, with a flavour.
- Footer: `◀ fresh page · ▶ adjourn · pen on the question: open the text`.
- **◀:** a fresh pad page (Auto refresh; earlier pages are kept).
- **Pen tap on the question area (y 0–200):** open the mirror page at the
  predicted page, for when a note must sit beside its paragraph.
- **▶:** adjourn → C3.
- Refresh: pen mode while writing, one Auto pass per stroke group. Nothing
  else ever changes on this screen.

**C3. Where did you get to.** The keypad (L3: pre-filled with the predicted
tens digit, so usually one tap), with one alternative under it: `or: the last
claim you remember`, which lists four claims from the predicted neighbourhood
in page order, each a single line, with `not got there` as the fifth choice;
tapping a claim sets the position to its page (a recognition locator, ±3
pages, and a recap in passing). Full flash on entry.

**C4. The hearing (three claims, one per screen).** Chosen from `claims.json`
within tonight's pages: the highest-weight three, at most one per chapter
unless only one chapter was read.
- y 0–110: `Claim 2 of 3 · p.151`.
- y 150–560: the claim, as a one-sentence paraphrase, large. Under it, small:
  `against: Bruce Henderson and the experience curve`. Tapping the page
  reference opens the mirror page at the source paragraph.
- y 620–760: three ruling boxes, each 360 px wide: `SUSTAINED`, `OVERRULED`,
  `RESERVED`. Tap inverts the box (Fast refresh).
- y 820–1280: ink strip headed `because`. 
- y 1320–1560: **from your pad**: thumbnails of tonight's stroke groups whose
  times interpolate to within two pages of this claim. Tap one to file it
  under this claim (it gains a border).
- Page buttons: previous / next claim. A claim may be left unruled.

**C5. The reply (only when tonight's reading completed a chapter with one).**
Full flash. A letterhead (`F. W. Taylor, Philadelphia`), then up to 180 words
in that person's voice: their strongest defence against what the chapter just
argued. Under it the same three ruling boxes and a short ink strip. Replies
exist for about eight targets: Taylor (after ch.4), the efficiency experts
and the business school (after ch.6), Mayo (after ch.9), the humanists
(after ch.12), the strategy founders (after ch.13), planning (after ch.16),
the strategy professors (after ch.19), Peters (after ch.23), the gurus
(after ch.25).

**C6. The docket (session end and sleep screen).**
- y 0–140: `THE DOCKET · p.171 of 274`.
- y 180–1300: one row per part: a line of small squares, one per claim in
  that part: solid for sustained, crossed for overruled, half for reserved,
  empty outline for claims passed but not heard, nothing at all for claims
  ahead (no count of what is to come within the current part).
- y 1360–1560: the tally in words: `Sustained 19 · overruled 6 · reserved 4`
  and one computed line: `You have overruled Stewart most on strategy.`
- Tapping a square opens that claim with your ruling and ink.
- Full flash; this stays on the table.

**C7. The brief (end of book, or on demand from C6).** A generated document:
part by part, each claim with your ruling and your ink beside it. In v1 it is
rendered on the device only. Later: sent to the reading library as a
document.

**How it locates.** L3 once at the end (one or two taps), or the claim list.
L5 in the background to pre-fill the keypad and to place pad scribbles by
time. No locating at all in order to write during the session.

**Margin notes.** Three kinds: free pad scribbles (placed by time, filed
under claims at the hearing), `because` ink under a ruling, and ordinary
paragraph-anchored ink on the mirror page when the owner asks for the text.

**Progress.** One or two taps at adjournment.

**Faked or precomputed in v1.**
- `claims.json`: about 70 claims, 2–4 a chapter: `{id, page, para, chapter,
  paraphrase (≤25 words, our words, not the book's), against, weight 1–3}`.
- `questions.json`: one question per chapter, checked not to presuppose the
  chapter's conclusion.
- `replies.json`: about nine: `{after_chapter, letterhead, text ≤180 words}`.
  Written by an LLM instructed to argue from the historical figure's own
  published positions; labelled on screen as an imagined reply.
- The "you have overruled most on…" line is a count, not a model.
- Not in v1: any reply that responds to what the owner wrote. That is the
  server follow-up (concept 18): ink goes up at sync, a reply comes back as a
  card on Today.

**Day plan.** Morning: C2 pad with time-stamped stroke groups and glyph
stamps, C3. Afternoon: C4 with pad thumbnails. Evening: C1, C5, C6.

---

### 3.4 Content pipeline (Mac, ahead of time)

`prep/` in the experiment: one script per file, all reading `book.json`.

1. `epub → book.json` (no LLM): split on the page anchors, keep paragraph
   ids, count words, take first words.
2. `terrain.json` (no LLM).
3. LLM passes, each given **only the text up to the page it writes for**, so
   spoiler safety is a property of the prompt rather than of a filter:
   `recap.json`, `cast.json`, `quiz.json`, `claims.json`, `questions.json`.
4. `replies.json`, `foreman.json`: small, hand-reviewable; read all of them
   before shipping.
5. A check script: every `page`/`para` reference resolves; no recap line
   contains a name whose first mention is after `upto_page`.

Everything ships through the experiment's `deploy.files`.

---

## 4. What to ask the owner after trying all three

Suggested protocol: three sessions with each (nine evenings), in rotation
A, B, C, A, B, C…, not in blocks, so novelty wears off evenly. The shared log
answers the measurable questions; ask the rest the morning after.

**From the log, no questions needed.**
- Position error at session end, per variant (prediction or click count
  against the confirmed page).
- Notes per session and how many were anchored to a paragraph.
- Touches during the reading itself (excluding clicks), and seconds from
  "pen in range" to first ink.
- How much of the end-of-session sequence was completed before the device
  was put down.

**To ask.**
1. Which evening did you reach for the Kobo before the book? Which did you
   leave it in the other room?
2. Did anything during the 40 minutes pull your eyes off the page when you
   did not choose to look? Which screen?
3. The click (B): by the third session, a fidget or a duty? Did you catch
   yourself forgetting?
4. When you wanted to write, where did the words want to go: beside the
   paragraph (A), on a blank pad (C), or later at review (B)? Did the mirror
   page land on the right page often enough to trust?
5. "Tap where it is on the page" to pick a paragraph: did it hit?
6. Which ending did you finish, and which did you skip? Was any of it
   something you would do on a tired night?
7. Next morning: from which variant did you remember more of what you read?
   Which left you with something you would show someone?
8. The voice: was the foreman still funny at shift three? Did the claims in
   the Docket say what Stewart says, and did the rivals' replies have a
   point?
9. Did the timetable (A) make you feel accompanied or scheduled?
10. If only one piece from each could be kept, which three? (The guess to
    test: hover wake + mirror page from A, the clicker's dwell record from B,
    the rulings and the brief from C, with One Sentence opening every
    session.)
11. What did you want to ask the companion that none of them could answer?
    (This sizes the case for a live model behind it.)
