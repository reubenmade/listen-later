"""Footnote references: pair the note numbers in a document's text with the
notes at its back.

Many books arrive with their notes as a numbered list in a "Notes" section
and the references as bare digits run onto the word before them ("fraud.12"),
the links between the two lost in conversion. This finds the pairs again from
the text alone, conservatively: a number is a reference only if it continues
a run (1, 2, 3 … restarting at 1 for each chapter) AND the matching run of
notes has that number. Anything else is left as ordinary text.

Books converted from print often have no Notes section at all: each footnote
is its number alone on a line with the note after it, gathered in the text
after the pages that cite it (see _clusters). Those are paired the same way.

A reference never changes the text or the word numbering. It is recorded on
its block as [word, start, length, target]: the word (counted within the
block), the characters of that word that are the number, and the index of
the block holding the note.
"""
import bisect
import re

NOTES_HEAD = re.compile(r'^\s*(end\s*notes?|notes|foot\s*notes?|notes and references|references)\s*$', re.I)
NOTE_START = re.compile(r'^\s*(\d{1,3})(?:[.\)\]:]|\s)\s*\S')
BARE_NUMBER = re.compile(r'^\s*(\d{1,3})[.\)\]:]?\s*$')
# A candidate: one to three digits ending a word (closing quotes or brackets
# may follow), with something before them that is not part of a number — so
# "fraud.12", "said.”12" and "in 1893.24" but not "$12", "3.12", "1,200",
# "1929–33", "9:15".
CANDIDATE = re.compile(r'^(.*[^\d\s$£€#/\-\u2013\u2014])(\d{1,3})(["\'\u2019\u201d\)\]\.,;:!?]*)$', re.S)
# A number with an em dash straight after it is one too, run on to the next
# word ("a “normal” film2—is"), or set apart by a space as OCR leaves a
# superscript ("the “cut” in American terminology 4—actually").
DASHED = re.compile(r'^(|.*[^\d\s$£€#/\-\u2013\u2014])(\d{1,3})(\u2014\S*)$', re.S)
IN_NUMBER = re.compile(r'(?<!\d{3})\d[.,:]$')   # a year is not part of one: "in 1893.24"


def _candidates(blocks, lo, hi):
    """(block, word, start, length, number) for every possible reference in blocks[lo:hi]."""
    out = []
    for bi in range(lo, hi):
        b = blocks[bi]
        if b['t'] in ('img', 'h'):
            continue
        for wi, word in enumerate((b.get('text') or '').split()):
            m = CANDIDATE.match(word) or DASHED.match(word)
            if m and not IN_NUMBER.search(m.group(1)):
                out.append((bi, wi, len(m.group(1)), len(m.group(2)), int(m.group(2))))
    return out


def _longest_run(cands, notes):
    """The longest strictly rising selection of candidates whose numbers are
    notes in this run: the real references rise 1, 2, 3 … through a chapter,
    and stray numbers that merely look like one do not fit the climb."""
    prev, tails, keys = [], [], []          # patience sorting over the numbers
    for i, c in enumerate(cands):
        n = c[4]
        if n not in notes:
            prev.append(-1)
            continue
        k = bisect.bisect_left(keys, n)
        if k == len(keys):
            keys.append(n)
            tails.append(i)
        else:
            keys[k], tails[k] = n, i
        prev.append(tails[k - 1] if k else -1)
    if not tails:
        return []
    out, i = [], tails[-1]
    while i != -1:
        out.append(cands[i])
        i = prev[i]
    return out[::-1]


def _note_at(blocks, i, bare_only=False):
    """The number of the note that starts at block i, or None. A note starts
    with its number ("12. Source…", "12 Source…"), or the number stands on a
    line of its own with the note in the block after it — as books converted
    from print leave their footnotes."""
    b = blocks[i]
    if b['t'] in ('img', 'h'):
        return None
    text = b.get('text') or ''
    m = BARE_NUMBER.match(text)
    if m:
        nxt = blocks[i + 1] if i + 1 < len(blocks) else None
        if nxt and nxt['t'] not in ('img', 'h') and len((nxt.get('text') or '').split()) >= 3 \
                and not BARE_NUMBER.match(nxt.get('text') or ''):
            return int(m.group(1))
        return None
    if bare_only:
        return None
    m = NOTE_START.match(text)
    return int(m.group(1)) if m else None


def _assign(blocks, cuts, runs, out):
    """Pair the text between consecutive cuts with the runs of notes, in
    order: each section that has references uses up the next run."""
    r = 0
    for lo, hi in zip(cuts, cuts[1:]):
        if r >= len(runs):
            break
        picked = _longest_run(_candidates(blocks, lo, hi), runs[r])
        # enough of the run found, starting near its beginning, to be sure this is its chapter
        if len(picked) < max(2, len(runs[r]) // 2) or picked[0][4] > 3:
            continue
        for bi, wi, start, length, n in picked:
            out.setdefault(bi, []).append([wi, start, length, runs[r][n]])
        r += 1


def _back_notes(blocks, out):
    """Notes gathered at the back under a heading ("Notes", "Endnotes" …).
    Returns the index of that heading, or None."""
    head = next((i for i, b in enumerate(blocks) if b['t'] == 'h' and NOTES_HEAD.match(b.get('text') or '')), None)
    if head is None:
        return None
    end = next((i for i in range(head + 1, len(blocks))
                if blocks[i]['t'] == 'h' and blocks[i].get('level', 3) <= blocks[head].get('level', 3)), len(blocks))
    runs, last = [], 0                      # each run: {number: block index}
    for i in range(head + 1, end):
        n = _note_at(blocks, i)
        if n is None:
            continue
        if not runs or n <= last:
            if n != 1:
                continue                    # a stray number before a run has begun
            runs.append({})
        runs[-1].setdefault(n, i)
        last = n
    if not runs:
        return head

    # The text before the notes, a section (chapter) at a time.
    cuts = [i for i in range(head) if blocks[i]['t'] == 'h'] + [head]
    if not cuts or cuts[0] != 0:
        cuts = [0] + cuts
    _assign(blocks, cuts, runs, out)
    return head


CLUSTER_GAP = 6     # blocks from one note's number to the next's, at most (a note may run to a few paragraphs)


def _clusters(blocks, hi):
    """Footnotes that a conversion from print has gathered into the text
    itself, with no heading: a number alone on its line, the note after it,
    then the next number — 1, 2, 3 … — a cluster after the pages that refer
    to them. Only bare numbers count here (a list "1) …" in the text is not a
    note), and a cluster needs two notes in a row, so a stray page number is
    never one. Numbering may restart at 1 inside a cluster (one run per
    chapter) or carry on from the cluster before. Returns
    [(first block, last block, [run, …])]."""
    found, cur = [], None             # cur: [first, last block, last number, runs]

    def close():
        if cur:
            runs = [r for r in cur[3] if len(r) >= 2]
            if runs:
                found.append((cur[0], cur[1], runs))

    for i in range(hi):
        n = _note_at(blocks, i, bare_only=True)
        if n is None:
            continue
        near = cur is not None and i - cur[1] <= CLUSTER_GAP and not any(
            blocks[j]['t'] == 'h' for j in range(cur[1] + 1, i))     # a heading ends the notes
        if near and n == cur[2] + 1:
            cur[3][-1][n] = i
            cur[1], cur[2] = i, n
        elif near and n == 1:
            cur[3].append({1: i})
            cur[1], cur[2] = i, 1
        else:
            close()
            carry = found[-1][2][-1] if found else {}
            if n == 1 or (carry and n == max(carry) + 1):
                cur = [i, i, n, [{n: i}]]
            else:
                cur = None
    close()
    return found


def find(blocks):
    """Returns {block index: [[word, start, length, target], …]}."""
    out = {}
    head = _back_notes(blocks, out)
    lo = 0
    for first, last, runs in _clusters(blocks, len(blocks) if head is None else head):
        if len(runs) == 1:
            _assign(blocks, [lo, first], runs, out)          # one run: it may span chapters
        else:
            cuts = [lo] + [i for i in range(lo, first) if blocks[i]['t'] == 'h'] + [first]
            _assign(blocks, sorted(set(cuts)), runs, out)
        lo = last + 1
    for refs in out.values():
        refs.sort()
    return out
