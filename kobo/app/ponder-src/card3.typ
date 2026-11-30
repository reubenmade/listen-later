// Pondering card 3 — "Field Notes": Tufte-style main column with a live
// sidenote margin. Serif, italic gist, numbered sidenotes.
#set page(width: 4.2133in, height: 5in, margin: (x: 0.24in, top: 0.26in, bottom: 0.22in))
#set text(font: "Libertinus Serif", size: 7.5pt)
#set par(justify: true, leading: 0.54em)

#let side(t) = text(size: 6.2pt, fill: luma(70), style: "italic")[#t]

#text(size: 7pt, tracking: 2pt)[#smallcaps[Pondering № 3 — a field notebook]]
#v(-4pt)
#text(size: 16pt, weight: "bold", style: "italic")[What makes a note worth keeping?]
#v(2pt)
#line(length: 38%, stroke: 1pt)
#v(4pt)

#grid(columns: (1.55fr, 0.85fr), column-gutter: 12pt,
  [
    The commonplace-book contract: nothing gets in without costing
    something, and everything that gets in comes back to visit.#super[1]
    Modern capture broke both clauses at once — free entry, no visits.

    #v(3pt)
    Current working answer: a note earns its keep if it changes what I
    *do* on re-encounter — reroutes a project, restarts an argument,
    or gets copied forward by hand.#super[2] Storage is not the test.
    Re-encounter is the test.

    #v(3pt)
    Corollary for this device: the pen is the tollbooth. If a passage
    is not worth the sixty seconds of transcription, it was decoration.
    The margin scribbles are already outperforming the highlights —
    the effortful trace beats the cheap one.#super[3]

    #v(3pt)
    Still unresolved: whether *deletion* should be a first-class ritual.
    A garden is defined by its compost heap. Nobody composts a database.
  ],
  [
    #side[1 — Locke's 1685 indexing method: the friction was the filing,
    and the filing was the thinking.]
    #v(6pt)
    #side[2 — Castellano: "a record of what survived your own laziness."
    Keep this phrasing.]
    #v(6pt)
    #side[3 — Test after a month of margin ink: which did I actually
    reread, strokes or swatches?]
    #v(10pt)
    #align(center)[#text(size: 9pt, fill: luma(120))[· · ·]]
  ],
)

#v(1fr)
#line(length: 100%, stroke: 0.5pt)
#v(1pt)
#grid(columns: (1fr, auto),
  text(size: 6.5pt, tracking: 1.4pt)[#smallcaps[opened 28 june · last touched 11 july]],
  text(size: 6.5pt, tracking: 1.4pt)[#smallcaps[touches ‖‖‖]],
)
