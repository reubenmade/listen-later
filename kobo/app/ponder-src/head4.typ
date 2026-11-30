// Sticky notebook header, pondering 4 — Ledger style.
#set page(width: 4.2133in, height: 0.6667in, margin: 0pt)
#set text(font: "Libertinus Serif")
#rect(width: 100%, height: 100%, fill: white, inset: 0pt)[
  #rect(width: 100%, fill: black, inset: (x: 0.26in, y: 5pt))[
    #grid(columns: (1fr, auto), align: (left + horizon, right + horizon),
      text(fill: white, size: 10pt, weight: "bold", tracking: 1.4pt)[#smallcaps[The Kobo as Instrument]],
      text(fill: white, size: 6.5pt, tracking: 1pt)[#smallcaps[ledger № 4 — notes]],
    )
  ]
  #v(-4pt)
  #pad(x: 0.26in)[
    #text(size: 7pt, style: "italic", fill: luma(70))[dwell proposes, ink confirms — entries below the line]
  ]
]
