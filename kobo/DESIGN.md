# Design: the soul of the thing

Read this before you change anything a person sees or touches: a mark, a
screen, a transition, a word of interface text. `FEATURES.md` says *what* the
device does; this says *how it should feel*, and why. It was written on
2026-12-03 from the design conversations of 2026-12-02 (the organic
highlighter, then the nib).

## The north star

**The digital version of a well-loved, well-kept Moleskine.**

- *Moleskine*: luxurious paper. A surface you want to put a pen to, that never
  glows, flashes or fusses, and where your own marks are the most beautiful
  thing on the page.
- *Well-loved*: it carries the hand of the person who uses it. Marks vary the
  way real marks do. Their writing, their highlights and their margins are
  what give it character, not the chrome.
- *Well-kept*: nothing written is ever lost, nothing changes behind your back,
  and it never claims to know what it doesn't. You can trust it the way you
  trust a notebook in your bag.
- *Digital*: it is smart. But the smart part attaches to the ink, it does not
  replace it.

The ambition Reuben set: the best pen experience there is, *better than an
iPad with an Apple Pencil*, by feeling like luxurious paper while being smart.

## What the highlighter taught us

Highlights used to be flat rectangles, painted a word at a time with tiny
gaps between words until the whole thing was redrawn on release. It was
correct and it felt like a computer. Then, inspired by a Tobias van Schneider
post (a highlighter stroke with a random seed and an organic shape), every
highlight became a marker stroke (`app/marker.go`, `FEATURES.md` HL-04). In
Reuben's words it "added a tonne of soul to the interface. Absolutely night
and day."

Why it worked, as best we can tell, is a recipe. Every later piece of soul
should follow the same one:

1. **It has the properties of the physical tool.** One stroke per line, a
   little off level, edges that wander, ends that overshoot, colour
   *multiplied* so overlaps go darker. These are things a real highlighter
   does that a rectangle doesn't.
2. **It varies, but deterministically.** The shape comes from a seed tied to
   the content (the document and the line's first word), never from a random
   number at draw time. The same line always gets the same stroke, on every
   redraw, on every device. Variation that flickers is noise; variation that
   holds still is character.
3. **It is drawn as the thing it will become.** The selection in progress *is*
   the finished highlight, and lifting the pen repaints nothing. There is no
   "preview, then the real thing" moment, which is the moment that gives the
   machine away.
4. **It removed a seam.** The word-by-word gaps and the release redraw were
   seams where the software showed through. Soul is often just a seam closed.

## Principles

These came out of the highlighter and the ink work. Each was earned, and the
evidence is noted.

### 1. Marks behave like the tool that made them
A mark carries what the hand did: pressure, speed, angle. A pen line lands
fine, swells and trails off; a highlighter wanders. Before the nib, every
stroke was a fixed 3.4 px line while the digitizer was reporting honest
0–4096 pressure that we threw away. Never throw the hand away.

### 2. Vary with a seed, never with chance
Organic means seeded from content (or stored at the time of making), so it
redraws identically forever. If two redraws of the same thing could differ,
it's a bug.

### 3. Lifting changes nothing
One renderer draws a mark while it is made and on every later redraw
(`inkPen` for ink, `markerStroke` for highlights), and a test checks they are
pixel-identical (`TestInkLiveIsFinal`). Don't add a "tidy up on release" pass
that visibly changes the mark; if a settling pass is unavoidable (the soft
ink edge), it waits until the pen has rested (0.7 s), never between the
strokes of a word.

### 4. The ink is what was written
Store the resolved result (each point's width, `[x, y, w]`), not the raw
inputs, so tuning the nib later never rewrites notes already made. Old marks
must keep drawing exactly as they did (`w = 0` means the old width).

### 5. Feel is a number: measure it, tune it to the real hand, protect it
Don't tune by feel on the device, and don't tune to guesses. Record real
strokes (`pen-trace.on`), replay them (`ll-sim inkbench`), and set constants
from the distributions. The first nib guessed a pressure range; Reuben
actually writes at 2500–3500 of 4096, so the width was pinned near its top.
Latency is the ceiling on feel: the lag he called "super laggy" was a full
repaint plus a grey refresh after every stroke (110–180 ms, growing). Found
by measuring (`pen lag:` log lines), fixed to ≤ 6 ms. Once a number is good,
every later change must keep it good.

### 6. Don't spoil the paper
E-ink's gifts are the things an iPad can't have: a static image, no glow, no
glare, real tooth under the nib. The software's first job is not to ruin
that. No flashing, no fake animation, no repaint the reader can see unless it
changes something they care about. Choose what refreshes and when, so a page
settles like a page turning. (The e-ink golden rules in `CLAUDE.md` are the
mechanics of this.)

### 7. One good tool beats a palette
A single excellent pen (a soft fineliner) is worth more than a menu of
mediocre ones. Get the one right before adding a second.

### 8. Paper has no forbidden zones; the hand rests where it likes
You can write into the margin edge to edge, and rest your palm on the page
while you write (palm rejection: a hand landing within 1.5 s of the pen is
ignored). A finger gesture (the brightness strip) doesn't fire under the pen.
Anything that makes the hand work around the software is a seam.

### 9. Never lose what was written
A notebook doesn't lose pages. The scratchpad once lost handwriting to an app
restart because it only saved on "done"; notes now save two seconds after any
change. Small marks are marks too: dots on an i and full stops were being
dropped as too short, and now they're kept.

### 10. A well-kept notebook doesn't lie
Say what you know and no more. The control centre used to say "no low-battery
warning" for a pen whose charge it couldn't read; it now says "charge not
readable". The Wi-Fi panel said "not in range" for a radio that had gone
deaf. Honest wording is part of being trustworthy, which is part of being
well kept.

### 11. Compete where paper is different, not where the iPad is strong
An iPad wins on latency and colour; don't fight it there. Win on the
surface, on the quiet (no notifications, no glow), on the tail eraser the
Pencil doesn't have, on hover the pen already streams, and on ink that
*means* something.

### 12. Smart attaches to the ink, it doesn't replace it
The intelligent part (look-ups, agents, the curator) hangs off the mark. A
circled word stays a circle in your handwriting; its meaning is attached
beside it. The page should still look like your notebook, not a dashboard.

## Before you ship something visible

- Does it have a physical counterpart, and does it behave like it?
- If it varies, is the variation seeded and stable across redraws?
- Does anything change at the moment of release or completion? Remove that.
- Did you measure the latency it adds, on the device?
- Does it add a flash, a repaint or an animation the reader will notice?
- Could it lose or alter something the owner made?
- Does its wording claim more than the code knows?

## Where the ink stands (2026-12-03)

Built and on the device (commit `09f9cb5`; spec `FEATURES.md` INK-04):

- Width from pressure and speed, 3.0–7.4 px across raw pressure 900–4096
  (tuned to a recorded page of Reuben's handwriting), thinned up to 30 % by
  speed, smoothed along the stroke so it lands fine and trails off.
- A curve through the samples, not straight segments; the same renderer live
  and on redraw.
- Hard edge by default (black or nothing), after Reuben said the soft grey
  edge looked "grainy" on the colour panel. `ink_edge = soft` brings back the
  anti-aliased edge and its deferred settling pass.
- A mark the instant the pen lands; screen updates every 30 ms while drawing
  (`ink_flush_ms`).
- Palm rejection, writing edge to edge in notes, dots kept, autosave.

Still open:

- **Hard vs soft edge.** Never confirmed by Reuben side by side; a close-up
  photo of each would settle it.
- **Fast tails and dots.** Tails on g and j and quick dots still trail a
  little; how much of that is the panel and how much is the 30 ms flush isn't
  measured.
- **Latency as a filmed number.** Pen-to-ink delay hasn't been filmed (240 fps)
  to get a true figure to protect.
- **INK-04's numbers in `FEATURES.md` are stale** (2.0–6.0 px, pressures
  150–3000, exponent 0.8); `app/nib.go` has the tuned values.
- **The web reader** draws ink at one width (INK-04) and highlights as flat
  bands (HL-04). It should follow both.

## Backlog: soul not yet built

For the deep design work later. Ideas from the 2026-12-02 discussion unless
marked *new*.

**The pen**
- **A nib with character.** A slight width wobble seeded by the stroke (the
  marker's trick applied to ink), so the line has grain without ever
  flickering.
- **Smoothing on settle.** Fit a curve to the stroke once the pen rests, but
  only if it obeys principle 3: it can't visibly move the line.
- **Erasing as rubbing out.** The tail eraser should look like rubbing a mark
  away (the kit has an ink "dissolve"), not like deleting a record.
- **Hover as a quiet channel.** The pen reports position before it touches.
  Ideas: a word lifting slightly under the nib with the side button held;
  margin-note marks revealing as the pen approaches.

**Smart ink**
- Circle a word to look it up; bracket a passage to highlight it; a "?" in
  the margin becomes a question to an agent. The mark stays ink; the meaning
  attaches to it. Build one end to end first and live with it before adding
  more.

**The page**
- **Typography as luxury.** Hanging punctuation, real small caps, ligatures,
  better line breaking, justification with hyphenation (stored but not drawn
  today).
- **Hand-drawn chrome where it's yours.** Note asterisks, underlines, list
  ticks, the progress line, drawn with the same seeded wobble as the marker.
- **Transitions that respect the medium.** No fake animation; choose what
  refreshes and when, so pages settle cleanly, like a page turn.

**The cover and the desk**
- **The sleep screen as the notebook's cover**, and the Today page as the
  desk. Both could carry your own handwriting, such as the last margin note
  you wrote.
- *New:* **A ribbon.** The place you left off marked the way a Moleskine's
  ribbon marks it: one quiet, physical-looking marker, not a progress badge.
- *New:* **Well-loved wear.** Documents you return to could show it, the way a
  favourite notebook's corners soften: a little more ink, a darker ribbon,
  never a statistic.
- *New:* **Dates in the hand.** When a note or reflection was made, set in a
  hand-lettered style in the margin, like dating a notebook page.

**Measurement**
- A filmed pen-to-ink latency number, kept in `STATUS.md` and re-checked after
  any change to input or drawing.
