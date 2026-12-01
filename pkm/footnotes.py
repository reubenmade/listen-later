"""Footnote references: pair the note numbers in a document's text with the
notes at its back.

Many books arrive with their notes as a numbered list in a "Notes" section
and the references as bare digits run onto the word before them ("fraud.12"),
the links between the two lost in conversion. This finds the pairs again from
the text alone, conservatively: a number is a reference only if it continues
a run (1, 2, 3 … restarting at 1 for each chapter) AND the matching run of
notes has that number. Anything else is left as ordinary text.

A reference never changes the text or the word numbering. It is recorded on
its block as [word, start, length, target]: the word (counted within the
block), the characters of that word that are the number, and the index of
the block holding the note.
"""
import bisect
import re

NOTES_HEAD = re.compile(r'^\s*(end\s*notes?|notes|foot\s*notes?|notes and references|references)\s*$', re.I)
NOTE_START = re.compile(r'^\s*(\d{1,3})(?:[.\)\]:]|\s)\s*\S')
# A candidate: one to three digits ending a word (closing quotes or brackets
# may follow), with something before them that is not part of a number — so
# "fraud.12", "said.”12" and "in 1893.24" but not "$12", "3.12", "1,200",
# "1929–33", "9:15".
CANDIDATE = re.compile(r'^(.*[^\d\s$£€#/\-\u2013\u2014])(\d{1,3})(["\'\u2019\u201d\)\]\.,;:!?]*)$', re.S)
IN_NUMBER = re.compile(r'(?<!\d{3})\d[.,:]$')   # a year is not part of one: "in 1893.24"


def _candidates(blocks, lo, hi):
    """(block, word, start, length, number) for every possible reference in blocks[lo:hi]."""
    out = []
    for bi in range(lo, hi):
        b = blocks[bi]
        if b['t'] in ('img', 'h'):
            continue
        for wi, word in enumerate((b.get('text') or '').split()):
            m = CANDIDATE.match(word)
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


def find(blocks):
    """Returns {block index: [[word, start, length, target], …]}."""
    head = next((i for i, b in enumerate(blocks) if b['t'] == 'h' and NOTES_HEAD.match(b.get('text') or '')), None)
    if head is None:
        return {}
    end = next((i for i in range(head + 1, len(blocks))
                if blocks[i]['t'] == 'h' and blocks[i].get('level', 3) <= blocks[head].get('level', 3)), len(blocks))
    runs, last = [], 0                      # each run: {number: block index}
    for i in range(head + 1, end):
        if blocks[i]['t'] in ('img', 'h'):
            continue
        m = NOTE_START.match(blocks[i].get('text') or '')
        if not m:
            continue
        n = int(m.group(1))
        if not runs or n <= last:
            if n != 1:
                continue                    # a stray number before a run has begun
            runs.append({})
        runs[-1].setdefault(n, i)
        last = n
    if not runs:
        return {}

    # The text before the notes, a section (chapter) at a time; each section
    # that has references uses up the next run of notes.
    cuts = [i for i in range(head) if blocks[i]['t'] == 'h'] + [head]
    if not cuts or cuts[0] != 0:
        cuts = [0] + cuts
    out, r = {}, 0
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
    return out
