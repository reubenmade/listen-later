// Pondering card 2 — "The Receipt": thermal-printer docket. Monospace,
// numbered sections, right-margin register codes, dotted rules.
#set page(width: 4.2133in, height: 5in, margin: (x: 0.3in, top: 0.26in, bottom: 0.22in))
#set text(font: "DejaVu Sans Mono", size: 6.6pt)
#set par(leading: 0.5em)

#let dotted = line(length: 100%, stroke: (paint: black, thickness: 0.6pt, dash: "densely-dotted"))
#let sec(n, t, code) = {
  v(4pt)
  dotted
  v(1pt)
  grid(columns: (auto, 1fr, auto),
    text(weight: "bold", size: 7pt)[#n #h(4pt) #upper(t)],
    [],
    text(size: 5.5pt, fill: luma(90))[#code],
  )
  v(3pt)
}

#grid(columns: (1fr, auto),
  [
    #text(size: 15.5pt, weight: "bold", tracking: 1pt)[PONDERING]
    #v(-7pt)
    #text(size: 15.5pt, weight: "bold", tracking: 1pt)[NO. 02]
  ],
  align(right)[
    #text(size: 6pt)[TUESDAY, JULY 14, 2026]\
    #text(size: 6pt)[REG 02 · OPENED JUN 24]\
    #v(2pt)
    #text(size: 9pt)[█▄█▆█▁██▅█▂██▇█]
  ],
)

#sec("01", "subject", "SUB-0B41")
#text(size: 8.5pt, weight: "bold")[THE ROOM-TEMPERATURE INBOX]
#v(-2pt)
Nothing on the device is ever live. Sync is a ritual that happens at wake,
like a paper delivery. The question this thread keeps circling: how much of
"urgency" survives being cooled to room temperature? (So far: none of it.)

#sec("02", "latest touch", "TCH-3F0A")
JUL 13 — the wake sequence works. Watching the queue drain \*after\* the
session instead of during it feels categorically different. The device is
structurally incapable of interrupting. That's the product.

#sec("03", "open questions", "QRY-88C2")
#set list(marker: [·], indent: 0pt, body-indent: 5pt)
- if nothing is live, what deserves to be FIRST at wake?
- is a missed day a failure or a feature?
- does the ritual survive two devices?

#sec("04", "touch register", "LOG-51D9")
#text(size: 6.6pt)[
JUN 24 ██ opened from chat \
JUL 02 ██ article gloss attached \
JUL 13 ██ wake-sequence note
]

#v(1fr)
#dotted
#v(2pt)
#align(center)[#text(size: 6pt, fill: luma(80))[· · · KEPT LOCALLY — SYNCS AT NEXT WAKE · · ·]]
