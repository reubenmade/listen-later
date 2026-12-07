"""The source text around an annotation.

A highlight on its own is a few words; what it means depends on the argument
it sits in. Every annotation an agent reads can carry the text around it:

    short   the rest of its paragraph (trimmed to about 80 words each side)
    page    about a page: neighbouring paragraphs too, some 350 words in all

    {'heading': the nearest heading above, 'before': ..., 'passage': ...,
     'after': ..., 'blocks': [first, last]}

before + passage + after reads as continuous text; paragraphs are separated by
blank lines.
"""

SHORT_SIDE = 80
PAGE_WORDS = 350
SIZES = ('none', 'short', 'page')


def _index(blocks):
    """Per block: (first global word index, its words). Figures hold none."""
    out, g = [], 0
    for b in blocks:
        ws = [] if b.get('t') == 'img' else (b.get('text') or '').split()
        out.append((g, ws))
        g += len(ws)
    return out, g


def _heading(blocks, bi):
    for i in range(min(bi, len(blocks) - 1), -1, -1):
        if blocks[i].get('t') == 'h' and (blocks[i].get('text') or '').strip():
            return blocks[i]['text'].strip()
    return None


def blocks_of_words(blocks, start, end):
    """The first and last block holding words start..end (global indices,
    inclusive), or None when they are not in the document."""
    if not blocks or start is None or end is None:
        return None
    idx, total = _index(blocks)
    try:
        start, end = int(start), int(end)
    except (TypeError, ValueError):
        return None
    if not 0 <= start <= end < total:
        return None
    b0 = max(i for i, (g, ws) in enumerate(idx) if g <= start and ws)
    b1 = max(i for i, (g, ws) in enumerate(idx) if g <= end and ws)
    return b0, b1


def around(blocks, start=None, end=None, block=None, last_block=None, size='short'):
    """Context for words start..end (global indices, inclusive) or for whole
    block(s) block..last_block. None when it cannot be placed."""
    if size == 'none' or not blocks:
        return None
    idx, total = _index(blocks)
    if start is not None and end is not None and 0 <= start <= end < total:
        b0 = max(i for i, (g, ws) in enumerate(idx) if g <= start and ws)
        b1 = max(i for i, (g, ws) in enumerate(idx) if g <= end and ws)
    elif block is not None and 0 <= block < len(blocks):
        b0, b1 = block, min(max(last_block if last_block is not None else block, block), len(blocks) - 1)
        while b0 <= b1 and not idx[b0][1]:
            b0 += 1
        while b1 >= b0 and not idx[b1][1]:
            b1 -= 1
        if b0 > b1:
            return None
        start, end = idx[b0][0], idx[b1][0] + len(idx[b1][1]) - 1
    else:
        return None

    def run(lo, hi):
        """Words lo..hi as text, paragraph breaks kept."""
        parts = []
        for g, ws in idx:
            a, z = max(lo, g), min(hi, g + len(ws) - 1)
            if ws and a <= z:
                parts.append(' '.join(ws[a - g:z - g + 1]))
        return '\n\n'.join(parts)

    p_lo, p_hi = idx[b0][0], idx[b1][0] + len(idx[b1][1]) - 1     # the paragraph(s) it sits in
    if size == 'page':
        side = max(SHORT_SIDE, (PAGE_WORDS - (end - start + 1)) // 2)
        lo, hi = max(0, start - side), min(total - 1, end + side)
        # finish on paragraph edges when they are close, so nothing stops mid-thought
        for g, ws in idx:
            if ws and g < lo <= g + 25:
                lo = g
            if ws and g + len(ws) - 1 > hi >= g + len(ws) - 26:
                hi = g + len(ws) - 1
        first = next(i for i, (g, ws) in enumerate(idx) if ws and g + len(ws) > lo)
        last = max(i for i, (g, ws) in enumerate(idx) if ws and g <= hi)
    else:
        lo, hi, first, last = max(p_lo, start - SHORT_SIDE), min(p_hi, end + SHORT_SIDE), b0, b1
    before, after = run(lo, start - 1), run(end + 1, hi)
    cut_lo = lo > 0 and not any(g == lo for g, ws in idx if ws)
    cut_hi = hi < total - 1 and not any(g + len(ws) - 1 == hi for g, ws in idx if ws)
    return {'heading': _heading(blocks, b0), 'before': ('… ' if cut_lo and before else '') + before,
            'passage': run(start, end), 'after': after + (' …' if cut_hi and after else ''),
            'blocks': [first, last]}
