# Companion — a Kobo beside a paper book

The book is read on paper; the Kobo holds its full text and keeps company.
Three rival interaction patterns share one record of the book, so they can
be swapped night to night and compared. Nothing here is specific to one
book: any EPUB goes through `prep`, and there is no LLM pass.

| Door | Pattern | During the session | Finding the paragraph |
|---|---|---|---|
| **Glance** | locate first, by inference | a timetable (clock time → probable page) that stays true asleep; finger = knock | pen near → the probable page opens; write beside the paragraph |
| **Clicker** | count | forward button per leaf turned (back = undo, hold = stop); finger = flag | pen → the exact spread opens; flagged/slowest spreads revisited at the end |
| **Pad** | write first, locate later | a blank pad; notes are time-stamped; `! ? +` stamps | at the end each note is put on its likely page by time; "Not sure?" bisects with "had you read this yet?" |

Shared pieces:

- **Mirror page** (`mirror.go`): exactly one print page per screen, fitted
  (30 → 20 px) so paragraphs sit about where they do on paper. Finger:
  select → highlight. Pen anywhere: ink, anchored to the paragraph beside
  it. Pen side button + tap: star. Ink and marks are position fixes.
- **Page picker** (`picker.go`): the guess (a page button accepts), a dial of
  ±6 pages, a keypad holding the guess's leading digits.
- **Calibration**: once, against the opening page of chapter 2; any
  difference becomes a page shift between paper and ebook.
- **Position model** (`store.go`): pace learned from confirmed sessions;
  the guess walks from the last fix; knocks and pad notes are placed
  afterwards by interpolating between fixes.
- `state/state.json` (the record) and `state/events.jsonl` (the same events
  from every door, for comparing them).

## Run

```
go run ./prep ~/Downloads/<book>.epub          # → assets/book.json (git-ignored)
go test .
go build -tags sim -o build/companion-sim . && ./build/companion-sim simout [glance|clicker|pad]
../../dev/dev run companion                    # on the device (ships assets/book.json)
```

The book's text stays out of git: `assets/book.json` is ignored and shipped
by `deploy.files`.

`IDEAS.md` is the design exploration this came from (the themed,
book-specific parts of it were deliberately dropped).
