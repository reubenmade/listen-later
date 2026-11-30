// Pondering card 1 — "The Dispatch": classic broadsheet front page.
// Centered masthead, double rules, small-caps section heads, justified text.
#set page(width: 4.2133in, height: 5in, margin: (x: 0.26in, top: 0.24in, bottom: 0.22in))
#set text(font: "Libertinus Serif", size: 7.7pt)
#set par(justify: true, leading: 0.55em)

#let sechead(t) = {
  v(5pt)
  text(size: 6.8pt, tracking: 1.8pt)[#smallcaps(t)]
  v(-4pt)
  line(length: 100%, stroke: 0.5pt)
  v(2pt)
}

#align(center)[
  #text(size: 7pt, tracking: 2.2pt)[#smallcaps[Pondering № 1 · opened 2 July · five touches]]
  #v(-2pt)
  #text(size: 19.5pt, weight: "bold")[Attention Is a Practice]
  #v(-6pt)
  #text(size: 9pt, style: "italic")[not a resource — you don't spend it, you train it]
]
#v(4pt)
#line(length: 100%, stroke: 1.4pt)
#v(-5.5pt)
#line(length: 100%, stroke: 0.5pt)

#sechead[The gist]
The resource metaphor keeps failing me. If attention were a budget, a quiet
day would leave me rich by evening — it doesn't. What holds up instead:
attention behaves like a *skill under training*. Every tool is a coach, and
most of my tools are coaching the wrong stroke. The e-ink project is really
an attempt to build a gym for one specific movement: staying with an
argument through its boring middle.

#sechead[Current threads]
#set list(marker: [—], indent: 2pt, body-indent: 6pt)
- The birder in the park hears four species in traffic. Expertise is mostly
  attention with a history. What is my equivalent instrument?
- "What does this device train me to do?" is a better audit question than
  "does this respect my attention?" — apply it to the whole desk.
- Merrick's line about rehearsal: an evening of feeds is not spent
  attention, it is *practice at leaving*. Chilling; probably true.

#sechead[Latest touch]
#text(style: "italic")[12 July —] margin note on the Merrick piece: the
training framing predicts that "digital detox" fails the way one gym visit
fails. What compounds is the daily default, not the retreat.

#v(1fr)
#line(length: 100%, stroke: 0.5pt)
#v(1pt)
#grid(columns: (1fr, auto),
  text(size: 6.5pt, tracking: 1.4pt)[#smallcaps[created 2 jul · last touched 12 jul]],
  text(size: 6.5pt, tracking: 1.4pt)[#smallcaps[touches ‖‖‖‖‖]],
)
