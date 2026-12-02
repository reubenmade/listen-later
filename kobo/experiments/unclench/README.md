# How to Unclench — the interactive essay on the Kobo

[howtounclench.com](https://howtounclench.com/) (Jonny Miller) as a native
Kobo reader: the whole essay plus its library, the two interactive figures
redrawn natively, sidenotes, highlights + pen/typed notes, margin ink, and
reading position that survives sleep, exit and reboot. Built on the kit.

This is also the first cut of a general reader: the essay is not baked into
Go code but into a block document (`assets/doc.json`, see `doc/doc.go`),
and the app only knows how to lay out and drive blocks. The block vocabulary
is the seed of the DSL.

## Layout of the code

```
prep/        HTML → doc.json + pre-scaled JPEGs as .dat (one-off scraper; go run ./prep)
doc/         the block model (Run / Block / Doc) — the proto-DSL
layout.go    blocks → pieces → pages; words carry a per-flow index for highlights
render.go    page painting, running head, folio, image cache, splashes
reader.go    level stack, buttons, persistence (state.json)
annotate.go  drag-select → highlight popover, notes, sidenote popover, margin ink
widgets.go   modal plumbing: Button, Keyboard, PenPad, TextPopover (ported from app/)
store.go     highlights.json / margins.json + queue/ (ported from app/)
figures.go   shared hand-drawn-ish primitives (cubic arrows, pastel boxes)
fig_optionality.go   the clenched→unclenched slider figure
fig_upstream.go      the clench → life-challenge map
main_sim.go / main_device.go
```

## How the web page maps onto blocks

| on the web | on the device |
| --- | --- |
| prose, headings, lists, quotes, pullouts, table, callouts | text blocks (callouts get a side bar) |
| 39 margin notes | superscript numbers; tap → popover |
| images (webp/jpg/png/svg) | pre-scaled JPEGs named `.dat` (Nickel imports anything `.jpg`, even inside `.adds/`); wide figures run into the gutter |
| perceived-optionality slider (iframe) | `widget:optionality` — drag the knob; five routes draw in, colour returns |
| clench-upstream map (iframe) | `widget:upstream` — tap a clench or a challenge; verbatim reveal text |
| 4 collapsible "nerdy detours" | a card in the flow; tap → its own level |
| 5-level character carousel | cover image + tab row; tap a level → its own level |
| 10-card practice deck (+ audio) | card grid; tap → practice page (Why / Tips / Research); audio noted as unavailable |
| history timeline | portrait + text rows |
| videos, YouTube | poster + "not playable" line + caption |
| essay audio, signup forms, Spotify, endnotes section (duplicates the sidenotes) | dropped |

## Controls

- **Page buttons** — previous / next page at the current level.
- **Hold either button (~0.5s)** — go back up a level (detour → essay).
- **Tap** a detour card, practice card, level tab or cover image — open it.
- **Drag across words** — select; pick a colour or add a note (pen first,
  `abc` for the keyboard). Tap a highlight to edit/delete its note.
- **Pen in the right margin** — ink, saved per page.
- **Tap a small number** — its sidenote.
- **3 taps in a top corner** — exit. Power / cover — sleep.

## Persistence (`/mnt/onboard/.adds/unclench/`)

- `state.json` — level stack + last page per level + widget state. Written
  (and fsync'd) on every change; FAT drops unsynced writes on a hard restart.
- `highlights.json`, `margins.json` — annotations, addressed by flow + word
  index (stable across re-pagination). Every mutation also lands in `queue/`
  for a future sync worker.

## Build & verify off-device (do this first)

```
go run ./prep                                  # only when re-scraping; cached in prep/cache
go build -tags sim -o build/unclench-sim . && ./build/unclench-sim simout
```

The sim walks every state — title, images, callout, both figures in
several states, detour/carousel/deck descend + ascend, timeline, table,
highlight popover, pen note, keyboard, sidenote, margin ink, sleep — renders
every page of every flow, then restarts the reader and checks the position
and annotations came back.

## Deploy

```
./deploy.sh && diskutil eject /Volumes/KOBOeReader
```

Wait ~30s, then NickelMenu → "How to Unclench". `swapbtn = 1` in
`config.cfg` if the page buttons feel reversed.

## Kit changes made for this

- `KeyReader` now emits `-code` on key release (long-press = back).
- `kit.BoldIt`, `kit.NewStyledFace`, `kit.DrawTracked/MeasureTracked`.
- `kit.FillRGB`, `InvertRect`, `HLine`, `ThickLine(RGB)`, `Circle`, `DrawImage`.

## Known gaps

- No table of contents / jump-to-section (by design for v1 — the buttons and
  the progress bar are the navigation). Easy next step: a contents level.
- Sidenote and highlight anchoring is per flow + word index; a re-scrape that
  changes the text would shift existing highlights.
- Colour figures rely on the panel's normal waveform tints (as the app's
  highlights do), not a GCC16 flash.
