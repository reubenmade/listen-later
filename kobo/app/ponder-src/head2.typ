// Sticky notebook header, pondering 2 — Receipt style.
#set page(width: 4.2133in, height: 0.6667in, margin: (x: 0.3in, y: 0.08in))
#set text(font: "DejaVu Sans Mono")
#grid(columns: (1fr, auto), align: (left + horizon, right + horizon),
  [
    #text(size: 11pt, weight: "bold")[THE ROOM-TEMPERATURE INBOX]
    #v(-5pt)
    #text(size: 6.5pt, fill: luma(80))[REG 02 · NOTES LEDGER · APPEND ONLY]
  ],
  text(size: 8pt)[█▄█▆█▁██▅█]
)
#v(-2pt)
#line(length: 100%, stroke: (paint: black, thickness: 0.7pt, dash: "densely-dotted"))
