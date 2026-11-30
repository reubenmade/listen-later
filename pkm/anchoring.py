"""Quote -> position, the way the e-reader addresses text.

The device (kobo-pkm app/article.go, paginate) numbers every word of a
document GLOBALLY: the whitespace-separated words of its text blocks in
order, figures counting for none. A highlight is {start, end}, an inclusive
range of those global word indices; margin ink is anchored to a block
("para", the block index — device paragraph N is server block N). So:

    resolve(blocks, quote) -> {anchor, block, start, end, text, matches}

anchor is how well it went, best first:

    exact        the quote appears verbatim (whitespace differences ignored)
    normalized   it appears once case, curly quotes, dashes and hyphens,
                 ellipses, soft hyphens and finally punctuation are folded away
    block        not found as a run of text, but one block clearly contains
                 most of its words: anchored to that whole block
    document     nothing matched: a note on the document as a whole
"""

import re
import unicodedata

_QUOTES = {'‘': "'", '’': "'", '‚': "'", '‛': "'", '′': "'", '`': "'", '´': "'",
           '“': '"', '”': '"', '„': '"', '‟': '"', '″': '"', '«': '"', '»': '"'}
_DASHES = set('‐‑‒–—―−⸺⸻﹘﹣－')
_INVISIBLE = set('­​‌‍⁠﻿')


def words_of(blocks):
    """[(block, global_index, word)] in reading order — the device's numbering."""
    out, g = [], 0
    for bi, b in enumerate(blocks):
        if b.get('t') == 'img':
            continue
        for w in (b.get('text') or '').split():
            out.append((bi, g, w))
            g += 1
    return out


def _fold(ch, level):
    """One character -> its folded form ('' to drop). level 1: case, quotes,
    dashes, ellipsis, invisibles. level 2: also drop all punctuation."""
    if ch in _INVISIBLE:
        return ''
    if ch.isspace():
        return ' '
    ch = _QUOTES.get(ch, ch)
    if ch in _DASHES:
        ch = '-'
    if ch == '…':
        ch = '...'
    ch = unicodedata.normalize('NFKC', ch).lower()
    if level >= 2:
        ch = ''.join(c for c in ch if c.isalnum() or c == ' ')
        if ch == '':
            return ' '
    return ch


def _build(words, level):
    """Folded text of the whole document with a map: folded char -> word list index."""
    chars, owner = [], []
    for wi, (_, _, w) in enumerate(words):
        if chars:
            chars.append(' ')
            owner.append(wi - 1)
        for ch in w:
            f = _fold(ch, level) if level else ch
            for c in f:
                chars.append(c)
                owner.append(wi)
    text = ''.join(chars)
    # collapse runs of spaces (folding can create them), keeping the map aligned
    out, own, prev_space = [], [], True
    for c, o in zip(text, owner):
        if c == ' ':
            if prev_space:
                continue
            prev_space = True
        else:
            prev_space = False
        out.append(c)
        own.append(o)
    while out and out[-1] == ' ':
        out.pop()
        own.pop()
    return ''.join(out), own


def _fold_quote(q, level):
    s = ''.join(_fold(c, level) if level else c for c in q)
    return ' '.join(s.split())


def _occurrences(hay, needle):
    out, i = [], hay.find(needle)
    while i >= 0:
        out.append(i)
        i = hay.find(needle, i + 1)
    return out


def resolve(blocks, quote, near_block=None):
    quote = ' '.join((quote or '').split())
    words = words_of(blocks)
    base = {'anchor': 'document', 'block': None, 'start': None, 'end': None, 'text': None, 'matches': 0}
    if not quote or not words:
        return base
    for level, name in ((0, 'exact'), (1, 'normalized'), (2, 'normalized')):
        needle = _fold_quote(quote, level)
        if len(needle) < 2:
            continue
        hay, owner = _build(words, level)
        hits = _occurrences(hay, needle)
        if not hits:
            continue
        spans = []
        for h in hits:
            a, b = owner[h], owner[h + len(needle) - 1]
            spans.append((a, b))
        if near_block is not None:
            spans.sort(key=lambda s: abs(words[s[0]][0] - int(near_block)))
        a, b = spans[0]
        return {'anchor': name, 'block': words[a][0], 'start': words[a][1], 'end': words[b][1],
                'text': ' '.join(w for _, _, w in words[a:b + 1]), 'matches': len(spans)}
    # block fallback: the block holding most of the quote's distinct words
    qw = {w for w in _fold_quote(quote, 2).split() if len(w) >= 3}
    if qw:
        best, score = None, 0.0
        per_block = {}
        for bi, _, w in words:
            per_block.setdefault(bi, set()).update(_fold_quote(w, 2).split())
        for bi, ws in per_block.items():
            s = len(qw & ws) / len(qw)
            if s > score or (s == score and best is not None and near_block is not None
                             and abs(bi - int(near_block)) < abs(best - int(near_block))):
                best, score = bi, s
        if best is not None and score >= 0.6:
            ids = [g for bi, g, _ in words if bi == best]
            return {'anchor': 'block', 'block': best, 'start': ids[0], 'end': ids[-1],
                    'text': blocks[best].get('text'), 'matches': 1}
    return base


def block_range(blocks, block):
    """Global word range of one block (for anchoring to a block by number)."""
    ids = [g for bi, g, _ in words_of(blocks) if bi == block]
    return (ids[0], ids[-1]) if ids else (None, None)
