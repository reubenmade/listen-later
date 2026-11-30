// Pondering card 4 — "The Ledger": black header band, ruled touch-timeline
// table, boxed status summary. The bureaucratic register aesthetic.
#set page(width: 4.2133in, height: 5in, margin: (x: 0.26in, top: 0.22in, bottom: 0.22in))
#set text(font: "Libertinus Serif", size: 7.4pt)

#rect(width: 100%, fill: black, inset: (x: 10pt, y: 7pt))[
  #grid(columns: (1fr, auto),
    text(fill: white, size: 11pt, weight: "bold", tracking: 1.6pt)[#smallcaps[Pondering Ledger — № 4]],
    text(fill: white, size: 7pt, tracking: 1pt)[#smallcaps[fol. 4 recto]],
  )
]
#v(6pt)
#text(size: 13.5pt, weight: "bold")[The Kobo as Instrument]
#v(-4pt)
#text(size: 7.8pt, style: "italic")[a reading device that measures the reader — dwell, ink, and honest telemetry]
#v(6pt)

#text(size: 7.5pt, tracking: 1.8pt)[#smallcaps[Account of touches]]
#v(2pt)
#table(
  columns: (auto, 1fr, auto),
  stroke: 0.5pt + luma(120),
  inset: (x: 6pt, y: 3.6pt),
  table.header(
    text(size: 6.5pt, tracking: 1.2pt)[#smallcaps[date]],
    text(size: 6.5pt, tracking: 1.2pt)[#smallcaps[entry]],
    text(size: 6.5pt, tracking: 1.2pt)[#smallcaps[kind]],
  ),
  [#text(font: "DejaVu Sans Mono", size: 6.3pt)[JUN 20]], [Opened: what if dwell time is the only honest signal a reader emits?], [chat],
  [#text(font: "DejaVu Sans Mono", size: 6.3pt)[JUN 27]], [Per-paragraph dwell is measurable on a single-purpose device — phone telemetry never is (nothing else competes for the screen).], [note],
  [#text(font: "DejaVu Sans Mono", size: 6.3pt)[JUL 05]], [Margin width as attention signal: a widened paragraph with no note still says "this got noticed."], [gloss],
  [#text(font: "DejaVu Sans Mono", size: 6.3pt)[JUL 10]], [Counterpoint from field notes: dwell is honest but *lazy-eyed* — I dwell on hard prose and on boring prose alike. Needs ink to disambiguate.], [ink],
)
#v(6pt)

#text(size: 7.5pt, tracking: 1.8pt)[#smallcaps[Standing balance]]
#v(2pt)
#rect(width: 100%, stroke: 1pt, inset: 8pt)[
  #text(size: 7.4pt)[
    Dwell proposes, ink confirms. The instrument reading: attention =
    dwell × marks. Neither signal alone survives a week of use.
  ]
]

#v(1fr)
#line(length: 100%, stroke: 0.5pt)
#v(1pt)
#grid(columns: (1fr, auto),
  text(size: 6.5pt, tracking: 1.4pt)[#smallcaps[opened 20 june · last touched 10 july]],
  text(size: 6.5pt, tracking: 1.4pt)[#smallcaps[touches ‖‖‖‖]],
)
