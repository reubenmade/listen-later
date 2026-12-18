"""What the owner wrote with the pen, made legible to agents.

The device stores ink as strokes tied to words (FEATURES.md INK-01: each point
is [word, kind, u, v, line]). An agent cannot read that, so the server:

  1. groups the strokes on one stretch of text into a UNIT (the ink on a run
     of neighbouring paragraphs of one document);
  2. says what can be said without looking: which words a drawn line runs
     under or through, where the handwriting sits (`marks`);
  3. redraws the lines of text with the strokes over them (`render`), the
     strokes placed by the same rule the device uses;
  4. has a vision model read that picture beside about a page of the source
     text (`read`), once per unit, again only when its strokes change.

The handwriting inside a highlight's note (NOTE-03) is read the same way,
under the key "note:<highlight id>".

Ink from before strokes were tied to words (screen coordinates) cannot be
redrawn and is reported as unreadable.
"""

import base64
import hashlib
import io
import json
import logging
import os
import threading

from . import context, store

logger = logging.getLogger(__name__)

MODEL = 'claude-haiku-5-5'
FALLBACK_MODEL = 'claude-opus-5-5'
PER_TRIGGER = 6                 # units read per client sync
COLUMN = 1040                   # the device's text column at its usual margin, in its pixels
NOTE_LEGACY_W = 1224            # a pre-blocks pen note was drawn across the screen less 40 px
TEXT_GREY, INK = (150, 150, 150), (0, 10, 135)     # print recedes, ink is near-black blue
MODEL_PX = 1560                 # the longest side the reading model sees; renders are scaled toward it
MAX_UPSCALE = 3.0               # never blow a tiny crop up further than this
RETRY_CONFIDENCE = ('low',)     # a reading this unsure (or illegible) gets one second look

TABLE = '''CREATE TABLE IF NOT EXISTS ink_readings (
    key TEXT PRIMARY KEY, article_id TEXT, hash TEXT, data TEXT, model TEXT, error TEXT, created_at TEXT)'''

SCHEMA = {
    'type': 'object',
    'properties': {
        'transcript': {'type': 'string', 'description': 'The handwritten words, as written. Empty if there is no writing '
                                                        '(only lines, circles, arrows). Mark a word you cannot make out as [?]. '
                                                        'A note addressed to someone begins with @ and a name ("@grok"): '
                                                        'write it that way, the @ joined to the name.'},
        'marks': {'type': 'array', 'items': {
            'type': 'object',
            'properties': {
                'kind': {'type': 'string', 'enum': ['underline', 'strike', 'circle', 'bracket', 'arrow', 'star', 'tick',
                                                    'cross', 'question', 'exclamation', 'writing', 'drawing', 'other']},
                'target': {'type': 'string', 'description': 'The printed words it is on or points at, quoted from the text; '
                                                            'empty if it points at nothing in particular.'},
            },
            'required': ['kind', 'target'], 'additionalProperties': False}},
        'meaning': {'type': 'string', 'description': 'One or two plain sentences: what the reader is saying about this '
                                                     'passage, as far as the ink shows. No guessing beyond it.'},
        'legible': {'type': 'boolean', 'description': 'False if the ink could not be made sense of.'},
        'confidence': {'type': 'string', 'enum': ['high', 'medium', 'low']},
    },
    'required': ['transcript', 'marks', 'meaning', 'legible', 'confidence'],
    'additionalProperties': False,
}

PROMPT = '''A reader wrote on a page of "{title}" with a pen on an e-reader. The picture shows the lines of printed \
text (grey) with the reader's pen strokes over them (dark blue), redrawn from the stored strokes; the print may be \
set a little differently from what the reader saw, so a stroke can sit slightly off the word it was made on.

Where the page is in the document{heading}:

<source_text>
{before}
>>> {passage} <<<
{after}
</source_text>

The passage between >>> and <<< is the paragraph(s) the ink is on.

What the stored strokes say for certain:
{facts}{instant}

Read the ink. Transcribe any handwriting exactly; say what each mark is and which printed words it applies to; then \
say in a sentence or two what the reader means by it, using the source text to make sense of it. Be honest about \
anything you cannot read.'''

NOTE_PROMPT = '''A reader highlighted a passage of "{title}" and wrote a note about it by hand on an e-reader. The \
picture shows only the handwriting (dark blue), redrawn from the stored strokes.

Where the highlight is in the document{heading}:

<source_text>
{before}
>>> {passage} <<<
{after}
</source_text>

The passage between >>> and <<< is what was highlighted.{typed}{instant}

Transcribe the handwriting exactly, then say in a sentence or two what the reader means by it, using the source text \
to make sense of it. Be honest about anything you cannot read. Use `marks` only for things that are not writing.'''

PAD_PROMPT = '''A reader wrote by hand on the scratchpad of their e-reader: a free-standing note, not about any \
document, where they jot things to fix, to do and to remember. The picture shows one patch of the handwriting \
(dark blue), redrawn from the stored strokes.{typed}

Transcribe the handwriting exactly, a line of the transcript for each line written, then say in a sentence what it \
is about. Be honest about anything you cannot read. Use `marks` only for things that are not writing.'''

BRIEF_PROMPT = '''Reuben wrote this by hand on his e-reader as a brief (or a reply) for a coding agent that works on \
his software: a reading app on the e-reader and the server behind it. The picture shows the handwriting (dark blue), \
redrawn from the stored strokes.{typed}

Transcribe the handwriting exactly, a line of the transcript for each line written, keeping his words; product \
words he is likely to use include sync, Kobo, MCP, highlights, pen, ink, Grok, Claude, brief, feed, card. Then say \
in a sentence what he is asking for. Be honest about anything you cannot read.'''

_lock = threading.Lock()


def configured():
    return bool(os.environ.get('ANTHROPIC_API_KEY'))


# ------------------------------------------------------------------ units

def _data(r):
    d = r['data']
    return d if isinstance(d, dict) else (store.loads(d, {}) or {})


def units_of(rows):
    """Margin-ink rows of ONE document -> units, in reading order. Each:
    {id, article, lo, hi (paragraphs), rows, updated_at, readable, hash}."""
    good, old = {}, []
    for r in rows:
        d = _data(r)
        pts = d.get('pts')
        if isinstance(pts, list) and pts and isinstance(d.get('para'), int):
            good.setdefault(d['para'], []).append((r, d))
        else:
            old.append((r, d))
    out, run = [], []
    for para in sorted(good):
        if run and para - run[-1][0] > 1:
            out.append(_unit(run, True))
            run = []
        run.append((para, good[para]))
    if run:
        out.append(_unit(run, True))
    if old:                                    # one unit for what cannot be redrawn
        out.append(_unit([(d.get('para') if isinstance(d.get('para'), int) else -1, [(r, d)]) for r, d in old], False))
    return out


def _unit(run, readable):
    items = sorted((x for _, lst in run for x in lst), key=lambda x: (x[1].get('created_at') or '', x[0]['id']))
    paras = [p for p, _ in run if p >= 0]
    h = hashlib.sha1(json.dumps([[r['id'], d.get('pts')] for r, d in sorted(items, key=lambda x: x[0]['id'])],
                                sort_keys=True).encode()).hexdigest()[:16]
    return {'id': items[0][0]['id'], 'article': items[0][0]['article_id'], 'lo': min(paras) if paras else None,
            'hi': max(paras) if paras else None, 'rows': [r for r, _ in items], 'strokes': [d for _, d in items],
            'created_at': items[0][1].get('created_at') or items[0][0]['created_at'],
            'updated_at': max(r['updated_at'] or '' for r, _ in items), 'readable': readable, 'hash': h}


def load_units(cur, article_id=None):
    where, args = ["kind = 'margin'", 'deleted = 0', "(author IS NULL OR author = 'user')"], []
    if article_id:
        where.append('article_id = ?')
        args.append(article_id)
    rows = cur.execute(f"SELECT * FROM kobo_annotations WHERE {' AND '.join(where)}", args).fetchall()
    by = {}
    for r in rows:
        by.setdefault(r['article_id'], []).append(r)
    return [u for aid in by for u in units_of(by[aid])]


def find_unit(cur, annotation_id):
    """The unit a margin stroke belongs to (any of its strokes names it)."""
    r = cur.execute("SELECT article_id FROM kobo_annotations WHERE id = ? AND kind = 'margin' AND deleted = 0",
                    (annotation_id,)).fetchone()
    if not r:
        return None
    return next((u for u in load_units(cur, r['article_id']) if any(x['id'] == annotation_id for x in u['rows'])), None)


# ---------------------------------------------- what the strokes say alone

def _words(blocks):
    """global word index -> (block, word text)."""
    out = []
    for bi, b in enumerate(blocks):
        if b.get('t') != 'img':
            out += [(bi, w) for w in (b.get('text') or '').split()]
    return out


def _clip(words, lo, hi, limit=40):
    lo, hi = max(0, lo), min(len(words) - 1, hi)
    ws = [w for _, w in words[lo:hi + 1]]
    return ' '.join(ws) if len(ws) <= limit else ' '.join(ws[:limit // 2]) + ' … ' + ' '.join(ws[-limit // 2:])


def marks(unit, blocks):
    """Facts read straight off the strokes, no picture needed."""
    words = _words(blocks)
    lines, side, on = [], {}, {}
    for d in unit['strokes']:
        pts = [p for p in d.get('pts') or [] if isinstance(p, list) and len(p) >= 4 and 0 <= p[0] < len(words)]
        if not pts:
            continue
        kinds = {p[1] for p in pts}
        if kinds == {0}:                        # a flat stroke along the words: under them or through them
            v = sum(p[3] for p in pts) / len(pts)
            lines.append({'type': 'underline' if v >= 700 else 'strike',
                          'words': _clip(words, min(p[0] for p in pts), max(p[0] for p in pts))})
        elif kinds <= {1, 2}:
            k = ('left' if 1 in kinds else 'right', pts[0][4] if len(pts[0]) > 4 else 0, pts[0][0])
            side[k] = side.get(k, 0) + 1
        else:
            a = d.get('anchor_word') if isinstance(d.get('anchor_word'), int) else pts[0][0]
            on[a] = on.get(a, 0) + 1
    out = lines
    for (which, _, w), n in side.items():
        out.append({'type': 'margin', 'side': which, 'strokes': n, 'beside': _clip(words, w - 4, w + 6)})
    for a, n in on.items():
        out.append({'type': 'on_text', 'strokes': n, 'near': _clip(words, a - 3, a + 6)})
    return out


# ------------------------------------------------------------------ picture

_PLAIN = str.maketrans({'—': '-', '–': '-', '‑': '-', '…': '...', '‘': "'", '’': "'", '“': '"', '”': '"'})


def _font(px):
    from PIL import ImageFont
    return ImageFont.load_default(size=px)


def render(unit, blocks, tight=False):
    """PNG of the lines the unit's ink is on, strokes over the text. None when
    there is nothing that can be placed. `tight`: the ink alone, cropped to its
    extent, no printed text (the second look at a reading that came back unsure)."""
    from PIL import Image, ImageDraw
    if not unit['readable']:
        return None
    lhs = sorted(d.get('lh') or 48 for d in unit['strokes'])
    L = int(lhs[len(lhs) // 2])                                 # the line height most of it was written at
    font, bold = _font(round(L * 0.68)), _font(round(L * 0.68))
    space = font.getlength(' ')
    geo, y = {}, 0                                              # word -> (x, line top, width, para left, para right)
    drawn = []
    g = 0
    first, last = max(0, unit['lo'] - 1), min(len(blocks) - 1, unit['hi'] + 1)
    for bi, b in enumerate(blocks):
        ws = [] if b.get('t') == 'img' else (b.get('text') or '').split()
        if first <= bi <= last and ws:
            x = 0
            for i, w in enumerate(ws):
                w = w.translate(_PLAIN)                         # the built-in face lacks these
                ww = font.getlength(w)
                if x + ww > COLUMN and x > 0:
                    x, y = 0, y + L
                geo[g + i] = (x, y, ww, 0, COLUMN)
                drawn.append((x, y, w, bold if b.get('t') == 'h' else font))
                x += ww + space
            y += L + L // 2
        g += len(ws)
    segs = []
    for d in unit['strokes']:
        s = L / (d.get('lh') or L)
        seg, prev = [], None
        for p in d.get('pts') or []:
            if not (isinstance(p, list) and len(p) >= 4) or p[0] not in geo:
                if len(seg) > 0:
                    segs.append(seg)
                seg, prev = [], None
                continue
            word, kind, u, v = p[0], p[1], p[2], p[3]
            line = p[4] if len(p) > 4 else 0
            wx, top, ww, pl, pr = geo[word]
            x = wx + u / 1000 * ww if kind == 0 else wx + u * s if kind == 3 else pl - u * s if kind == 1 else pr + u * s
            yy = top + v / 1000 * L
            # a flowing stroke made on one line whose words now sit on two: break it there
            if kind == 0 and prev and prev[0] == line and abs(prev[1] - top) > L / 2 and seg:
                segs.append(seg)
                seg = []
            seg.append((x, yy))
            prev = (line, top)
        if seg:
            segs.append(seg)
    if not segs:
        return None
    xs = [x for seg in segs for x, _ in seg]
    ys = [yy for seg in segs for _, yy in seg]
    pad = L
    if tight:
        pad = L // 2
        x0, x1 = min(xs) - pad, max(xs) + pad
        y0, y1 = min(ys) - pad, max(ys) + pad
    else:
        x0, x1 = min(0, min(xs)) - pad, max(COLUMN, max(xs)) + pad
    # three lines of print either side of the ink, but never less than the ink itself: margin ink on a
    # short document's last block runs past the text, and a crop at the text's edge cut it off
        y0 = min(max(-pad, min(ys) - 3 * L), min(ys) - pad)
        y1 = max(min(y + pad, max(ys) + 3 * L), max(ys) + pad)
    img = Image.new('RGB', (int(x1 - x0), int(y1 - y0)), (255, 255, 255))
    dr = ImageDraw.Draw(img)
    for x, top, w, f in ([] if tight else drawn):
        if y0 - L <= top <= y1:
            dr.text((x - x0, top - y0 + L * 0.12), w, font=f, fill=TEXT_GREY)
    width = max(4, round(L / 10))
    for seg in segs:
        pts = [(x - x0, yy - y0) for x, yy in seg]
        if len(pts) == 1:
            x, yy = pts[0]
            dr.ellipse((x - width, yy - width, x + width, yy + width), fill=INK)
        else:
            dr.line(pts, fill=INK, width=width, joint='curve')
    return _png(img)


def _png(img):
    k = MODEL_PX / max(img.size)                                # the model sees no more than this: shrink to it,
    if k < 1 or k > 1.15:                                       # or grow a small render so its strokes get pixels
        k = min(k, MAX_UPSCALE)
        from PIL import Image
        img = img.resize((max(1, round(img.width * k)), max(1, round(img.height * k))), Image.LANCZOS)
    out = io.BytesIO()
    img.save(out, 'PNG', optimize=True)
    return out.getvalue()


def note_blocks(note):
    """A highlight's note as blocks (the web reader's noteBlocksOf)."""
    if not isinstance(note, dict):
        return []
    if isinstance(note.get('blocks'), list) and note['blocks']:
        return note['blocks']
    out = []
    if note.get('text'):
        out.append({'t': 'text', 'text': note['text']})
    if note.get('strokes'):
        h = max((p[1] + 16 for st in note['strokes'] for p in st), default=20)
        out.append({'t': 'ink', 'strokes': note['strokes'], 'w': NOTE_LEGACY_W, 'h': h})
    return out


def note_ink(note):
    return [b for b in note_blocks(note) if isinstance(b, dict) and b.get('t') == 'ink' and b.get('strokes')]


def note_hash(note):
    return hashlib.sha1(json.dumps(note_ink(note), sort_keys=True).encode()).hexdigest()[:16]


def block_hash(block):
    return hashlib.sha1(json.dumps(block.get('strokes'), sort_keys=True).encode()).hexdigest()[:16]


def pad_blocks(cur):
    """The scratchpad's blocks, as the device last sent them."""
    row = cur.execute("SELECT value FROM kobo_settings WHERE key = 'scratchpad'").fetchone()
    val = store.loads(row['value'], {}) if row else {}
    return [b for b in (val or {}).get('blocks') or [] if isinstance(b, dict)]


def render_note(note, tight=False):
    """PNG of the handwriting in a note, its ink blocks one under another.
    `tight`: cropped to the ink's extent."""
    from PIL import Image, ImageDraw
    inks = note_ink(note)
    if not inks:
        return None
    W, pad, parts, total = 1100, 24, [], 0
    for b in inks:
        k = W / (b.get('w') or NOTE_LEGACY_W)
        h = max(b.get('h') or 0, max((p[1] for st in b['strokes'] for p in st), default=0) + 16, 20) * k
        parts.append((b, k, total))
        total += h + pad
    img = Image.new('RGB', (W + 2 * pad, int(total + pad)), (255, 255, 255))
    dr = ImageDraw.Draw(img)
    for b, k, top in parts:
        for st in b['strokes']:
            pts = [(pad + p[0] * k, pad + top + p[1] * k) for p in st if isinstance(p, list) and len(p) >= 2]
            if len(pts) == 1:
                x, y = pts[0]
                dr.ellipse((x - 3, y - 3, x + 3, y + 3), fill=INK)
            elif pts:
                dr.line(pts, fill=INK, width=5, joint='curve')
    if tight:
        box = img.convert('L').point(lambda v: 255 if v < 250 else 0).getbbox()
        if box:
            m = 16
            img = img.crop((max(0, box[0] - m), max(0, box[1] - m), min(img.width, box[2] + m), min(img.height, box[3] + m)))
    return _png(img)


# ------------------------------------------------------------------ reading

def _ask(prompt, png, timeout=None):
    import anthropic
    client = anthropic.Anthropic(**({'timeout': timeout, 'max_retries': 0} if timeout else {}))
    request = dict(
        max_tokens=1500,
        output_config={'format': {'type': 'json_schema', 'schema': SCHEMA}},
        messages=[{'role': 'user', 'content': [
            {'type': 'image', 'source': {'type': 'base64', 'media_type': 'image/png', 'data': base64.b64encode(png).decode()}},
            {'type': 'text', 'text': prompt}]}],
    )
    try:
        response = client.messages.create(model=MODEL, **request)
    except anthropic.BadRequestError as e:
        logger.warning(f'ink: {MODEL} rejected the request ({str(e)[:200]}); using {FALLBACK_MODEL}')
        response = client.messages.create(model=FALLBACK_MODEL, **request)
    if response.stop_reason == 'refusal':
        raise RuntimeError('declined by the model')
    data = json.loads(next(b.text for b in response.content if b.type == 'text'))
    return data, response.model


def _facts(ms):
    out = []
    for m in ms:
        if m['type'] in ('underline', 'strike'):
            out.append(f"- a line drawn {'under' if m['type'] == 'underline' else 'through'} the words: \"{m['words']}\"")
        elif m['type'] == 'margin':
            out.append(f"- {m['strokes']} pen stroke(s) in the {m['side']} margin beside the line containing: \"{m['beside']}\"")
        else:
            out.append(f"- {m['strokes']} pen stroke(s) made on the text, starting near: \"{m['near']}\"")
    return '\n'.join(out) or '- (nothing beyond the picture)'


def _fill(template, title, ctx, **more):
    ctx = ctx or {}
    more.setdefault('instant', '')
    return template.format(title=title or 'a document', heading=f' (under the heading "{ctx["heading"]}")' if ctx.get('heading') else '',
                           before=ctx.get('before') or '', passage=ctx.get('passage') or '', after=ctx.get('after') or '', **more)


def _save(key, article_id, h, data, model, error):
    with store.tx() as cur:
        cur.execute('''INSERT OR REPLACE INTO ink_readings (key, article_id, hash, data, model, error, created_at)
                       VALUES (?, ?, ?, ?, ?, ?, ?)''',
                    (key, article_id, h, store.dumps(data) if data else None, model, error, store.now()))


_RANK = {'high': 2, 'medium': 1, 'low': 0}


def _score(d):
    """How much to trust a reading: legible, then confident, then it found words."""
    d = d or {}
    return (bool(d.get('legible')), _RANK.get(d.get('confidence'), 0), bool((d.get('transcript') or '').strip()))


def _unsure(d):
    d = d or {}
    return not d.get('legible') or d.get('confidence') in RETRY_CONFIDENCE or not (d.get('transcript') or '').strip()


def _instant_note(article_id):
    """Prompt context for handwriting on an instant: it is a note back to the sender, so it may be a request
    or question, which makes an ambiguous word easier to read. '' for any other document."""
    if not _sender(article_id):
        return ''
    who = ''
    try:
        with store.read() as cur:
            r = cur.execute('SELECT added_by FROM articles WHERE id = ?', (article_id,)).fetchone()
        who = f' ({r["added_by"]})' if r and r['added_by'] else ''
    except Exception:
        pass
    return ('\n\nContext: this document is an "instant" the reader was sent by an agent' + who + '. What the reader '
            'wrote is a note back to that agent, so it is often a short reaction, a question or a request to the '
            'agent (a recipe, a follow-up, more on a point). Prefer the reading that makes sense as that.')


RETRY_NOTE = ('\n\nA first reading of this handwriting was unsure. This picture is the pen strokes alone, enlarged, with '
              'no printed text. Letters may be loosely joined or widely spaced; read letter by letter, then check the '
              'words make sense as a whole.')


def _read_one(key, article_id, h, title, make):
    """`make` returns (prompt, png) or (prompt, png, retry_png): the last is the ink alone, tight, for one more
    try when the first reading comes back unsure. Only that case costs a second call."""
    data, model, error = None, None, None
    try:
        prompt, png, *more = make()
        if png is None:
            error = 'nothing to draw'
        else:
            data, model = _ask(prompt, png)
            if more and more[0] and _unsure(data):
                try:
                    again, m2 = _ask(prompt + RETRY_NOTE, more[0])
                    if _score(again) > _score(data):
                        data, model = again, m2
                except Exception:
                    logger.exception(f'ink: second look at {key} failed; keeping the first reading')
    except Exception as e:
        logger.exception(f'ink: reading {key} failed')
        error = str(e)[:300]
    _save(key, article_id, h, data, model, error)
    return data


def run_pending(limit=PER_TRIGGER):
    """Read the ink that has no reading yet, or whose strokes changed."""
    from . import documents
    if not configured() or not _lock.acquire(blocking=False):
        return 0
    done = 0
    try:
        with store.read() as cur:
            have = {r['key']: r['hash'] for r in cur.execute('SELECT key, hash FROM ink_readings').fetchall()}
            units = [u for u in load_units(cur) if u['readable']]
            notes = cur.execute("""SELECT * FROM kobo_annotations WHERE kind = 'highlight' AND deleted = 0
                                   AND data LIKE '%strokes%'""").fetchall()
            titles = {r['id']: r['title'] for r in cur.execute('SELECT id, title FROM articles').fetchall()}
        todo = [('unit', u) for u in units if have.get('ink:' + u['id']) != u['hash']]
        for r in notes:
            d = _data(r)
            if note_ink(d.get('note')) and have.get('note:' + r['id']) != note_hash(d['note']):
                todo.append(('note', (r, d)))
        with store.read() as cur:
            pad = pad_blocks(cur)
        for i, b in enumerate(pad):
            if b.get('t') == 'ink' and b.get('strokes') and ('pad:' + block_hash(b)) not in have:
                typed = ' '.join((x.get('text') or '').strip() for x in pad[max(0, i - 1):i] if x.get('t') == 'text')
                todo.append(('pad', (i, b, typed[-600:])))
        for what, x in todo[:limit]:
            if what == 'pad':
                i, b, typed = x

                def make(b=b, typed=typed):
                    t = f'\n\nJust above it on the scratchpad the reader typed: "{typed}"' if typed else ''
                    return PAD_PROMPT.format(typed=t), render_note({'blocks': [b]})
                key = 'pad:' + block_hash(b)
                data = _read_one(key, None, block_hash(b), None, make)
                _asks(data, f'scratchpad:{i}', lines=True)
                done += 1
                continue
            aid = x['article'] if what == 'unit' else x[0]['article_id']
            try:
                blocks = documents.blocks_of(aid)
            except Exception:
                continue
            if what == 'unit':
                def make(u=x, blocks=blocks, aid=aid):
                    ctx = context.around(blocks, block=u['lo'], last_block=u['hi'], size='page')
                    return (_fill(PROMPT, titles.get(aid), ctx, facts=_facts(marks(u, blocks)), instant=_instant_note(aid)),
                            render(u, blocks), render(u, blocks, tight=True))
                data = _read_one('ink:' + x['id'], aid, x['hash'], titles.get(aid), make)
                _asks(data, 'annotation:' + x['id'], to=_sender(aid), article=aid, annotation_id=x['id'], block=x['lo'])
            else:
                r, d = x

                def make(d=d, blocks=blocks, aid=aid):
                    ctx = context.around(blocks, start=d.get('start'), end=d.get('end'), size='page')
                    typed = ' '.join(b.get('text') or '' for b in note_blocks(d['note']) if b.get('t') == 'text').strip()
                    typed = f'\n\nThe reader also typed this in the same note: "{typed}"' if typed else ''
                    return (_fill(NOTE_PROMPT, titles.get(aid), ctx, typed=typed, instant=_instant_note(aid)),
                            render_note(d['note']), render_note(d['note'], tight=True))
                data = _read_one('note:' + r['id'], aid, note_hash(d['note']), titles.get(aid), make)
                typed = ' '.join(b.get('text') or '' for b in note_blocks(d['note']) if b.get('t') == 'text').strip()
                from .annotations import ask_in
                if not ask_in(typed) and not (typed and _sender(aid)):   # a typed note ("@name", or on an instant) already made the ask
                    _asks(data, 'annotation:' + r['id'], to=_sender(aid), article=aid, annotation_id=r['id'], passage=d.get('text'),
                          block=d.get('para'), start=d.get('start'), end=d.get('end'))
            done += 1
    except Exception:
        logger.exception('ink: run failed')
    finally:
        _lock.release()
    return done


def _sender(article_id):
    """The agent that sent this instant, to whom any handwriting on it is addressed."""
    from .annotations import instant_sender
    try:
        with store.tx() as cur:
            return instant_sender(cur, article_id)
    except Exception:
        return None


def _asks(data, subject, lines=False, to=None, **more):
    """Handwriting that is a note to an agent ("@grok ...", "? ...") becomes
    an "ask" event, as a typed note does. On the scratchpad any line can be
    one: the ask is that line and the lines after it, up to the next ask."""
    from .annotations import ask_in
    t = ((data or {}).get('transcript') or '').strip()
    if not t and (lines or not to):
        return 0
    found = []
    if not t:                             # ink on an instant we could not read is still a note to its sender
        found.append(['(handwritten note the server could not read: fetch the annotation to see the ink)', to])
        more['instant'] = True
        more['unreadable'] = True
    elif lines:
        for ln in t.splitlines():
            a = ask_in(ln)
            if a:
                found.append([a[0], a[1]])
            elif found and ln.strip():
                found[-1][0] += '\n' + ln.strip()
    else:
        a = ask_in(t)
        if a:
            found.append(list(a))
        elif to:                          # handwriting on an instant: a note back to its sender
            found.append([t, to])
            more['instant'] = True
    n = 0
    try:
        with store.tx() as cur:
            for i, (q, handle) in enumerate(found):
                sub = subject if len(found) == 1 else f'{subject}#{i}'
                n += bool(_emit(cur, sub, q, handle, handwritten=True, **more))
    except Exception:
        logger.exception(f'ink: ask from {subject} failed')
    return n


def _emit(cur, subject, question, handle, **data):
    from .annotations import emit_ask
    return emit_ask(cur, subject, question, handle, **data)


def maybe_run_async():
    """Called on client syncs: read a few pending units in the background."""
    threading.Thread(target=run_pending, daemon=True, name='ink').start()


def readings(cur, keys=None):
    """key -> {reading fields..., 'status'} for the stored readings."""
    out = {}
    for r in cur.execute('SELECT * FROM ink_readings').fetchall():
        if keys is not None and r['key'] not in keys:
            continue
        out[r['key']] = {'hash': r['hash'], 'data': store.loads(r['data'], None), 'error': r['error'], 'model': r['model']}
    return out


def reading_view(stored, current_hash, readable=True):
    """What an agent is shown for one unit: (reading | None, status)."""
    if not readable:
        return None, 'unreadable: ink from before strokes were tied to words'
    if stored and stored['hash'] == current_hash and stored['data']:
        return stored['data'], 'read'
    if stored and stored['hash'] == current_hash and stored['error']:
        return None, 'failed: ' + stored['error']
    if stored and stored['data']:
        return stored['data'], 'stale: the ink changed since this reading; a new one is pending'
    return None, 'pending' if configured() else 'not configured: the server has no model key'
