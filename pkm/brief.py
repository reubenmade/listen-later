"""The daily reading brief: yesterday's reading, gathered into a document.

Each morning the curator looks at the day before: what was read and for how long, what was finished and what
was said about it on the last page (END-01), every highlight with its note,
the margin ink with what the vision model read in it (pkm.ink), and the notes
written on the previous brief. A model draws out the themes, what is worth
keeping, and a question or two to sit with. The result is an ordinary
document in the library, sent by the curator, so the owner reads it, highlights
it and writes on it like anything else, plus a Today card pointing to it.

It is set to expire: archived at the end of the next day (two days on the
reading list in all). Unlike other agent-sent documents, reading it does not
make it permanent: only writing on it (a highlight, a note, ink) or "Keep this"
does, because a brief worth writing on is a brief worth keeping, and one that
was only read has done its job.

When: at the first device sync from BRIEF_HOUR (05:00) in the owner's time
zone. The Kobo pushes what it recorded only when it syncs, on waking, so last
night's reading reaches the server with the first sync of the morning; that
sync's pushes land before the brief is gathered. Without a sync the worker
makes it from FALLBACK_HOUR (09:00) with whatever has arrived.

Nothing is sent for a day with no reading and no annotations (checked again
every half hour that day, in case the reading arrives late). A day is made
at most once (the `daily_briefs` row is the claim, so two processes cannot
both write it); a failure is retried up to MAX_ATTEMPTS times, an hour apart.
Without a model key the brief is still made, from the facts alone.

    run_due(now, sync)    the scheduler's entry point (a device sync; worker.py every few minutes)
    make(day, force)      make the brief for a local date (YYYY-MM-DD)
"""

import json
import logging
import os
import re
from dataclasses import replace
from datetime import date, datetime, timedelta, timezone

from . import store

logger = logging.getLogger(__name__)

MODEL = 'claude-opus-5-5'
BRIEF_HOUR = int(os.environ.get('BRIEF_HOUR', '5'))      # local hour from which a device sync makes yesterday's brief
FALLBACK_HOUR = int(os.environ.get('BRIEF_FALLBACK_HOUR', '9'))   # ...and from which the worker makes it without one
EMPTY_RECHECK = timedelta(minutes=30)
MAX_ATTEMPTS = 3
RETRY_AFTER = timedelta(hours=1)
STALE_CLAIM = timedelta(minutes=20)
MIN_SECONDS = 60          # a day with less reading than this, and no annotations, gets no brief
CARD_KEY = 'reading-brief'
META_KIND = 'daily-brief'

# A passage quoted in a brief, linked to its place in its own document
# (FEATURES.md FEED-10): served on the brief's blocks as `link`.
LINKS_TABLE = '''CREATE TABLE IF NOT EXISTS doc_links (
    article_id TEXT, block INTEGER, target TEXT, target_block INTEGER, word_lo INTEGER, word_hi INTEGER,
    annotation_id TEXT, PRIMARY KEY (article_id, block))'''

TABLE = '''CREATE TABLE IF NOT EXISTS daily_briefs (
    day TEXT PRIMARY KEY, status TEXT, article_id TEXT, attempts INTEGER DEFAULT 0,
    started_at TEXT, finished_at TEXT, error TEXT, model TEXT, stats TEXT)'''

SCHEMA = {
    'type': 'object',
    'properties': {
        'headline': {'type': 'string', 'description': 'One sentence, at most 25 words: what the day of reading was '
                                                      'about, concretely. Second person.'},
        'themes': {'type': 'array', 'description': 'Two to four themes that run through the day\'s reading.', 'items': {
            'type': 'object',
            'properties': {
                'name': {'type': 'string', 'description': 'Two to five plain words.'},
                'body': {'type': 'string', 'description': 'One paragraph, 40 to 110 words: what the reader\'s '
                                                          'highlights and notes say about this theme, across documents. '
                                                          'Name the documents. Quote the reader\'s own highlights '
                                                          'briefly where they carry the point.'},
            },
            'required': ['name', 'body'], 'additionalProperties': False}},
        'insights': {'type': 'array', 'items': {'type': 'string'},
                     'description': 'Three to five things worth carrying forward, each one or two sentences, '
                                    'stated as claims the reader could agree or disagree with. Not summaries.'},
        'questions': {'type': 'array', 'items': {'type': 'string'},
                      'description': 'One to three open questions the reading raises for this reader. One line each.'},
        'connections': {'type': 'array', 'items': {'type': 'string'},
                        'description': 'Up to three links from this day\'s reading to their earlier reading or threads '
                                       '(named), one sentence each. Empty if nothing real connects.'},
        'next': {'type': 'array', 'description': 'One or two things to do next, best first. Never more than two.',
                 'items': {
                     'type': 'object',
                     'properties': {
                         'kind': {'type': 'string', 'enum': ['read', 'revisit', 'research', 'think'],
                                  'description': 'read: a document from the library list (D number); revisit: an '
                                                 'earlier highlight (H number) or a document they already read (D '
                                                 'number); research: something to look into that is not in the '
                                                 'library; think: a question or idea to work through, in writing.'},
                         'doc': {'type': 'integer', 'description': 'The D number, or 0.'},
                         'highlight': {'type': 'integer', 'description': 'The H number, or 0.'},
                         'what': {'type': 'string', 'description': 'For research or think: what, in at most 15 '
                                                                   'words. Empty for read and revisit.'},
                         'why': {'type': 'string', 'description': 'One sentence, at most 30 words, tied to what they '
                                                                  'marked yesterday.'},
                     },
                     'required': ['kind', 'doc', 'highlight', 'what', 'why'], 'additionalProperties': False}},
    },
    'required': ['headline', 'themes', 'insights', 'questions', 'connections', 'next'],
    'additionalProperties': False,
}

PROMPT = """You write a short daily brief for one person about what they read yesterday, \
so that they glean what was worth it before it fades. They read on an e-ink device and \
highlight and write in the margins with a pen. Everything below is what they actually did \
on {day}; their highlights and notes are the strongest signal of what mattered to them.

## What they read
{reading}

## What they highlighted and wrote (passage, then their note if any)
{marks}

## What they said on finishing something
{reflections}

## Their notes on the previous brief
{brief_notes}

## Their reading threads, for connections (name: documents)
{threads}

## Library documents they could read or go back to (D number | title | progress | summary)
{library}

## Earlier highlights and notes, from before yesterday (H number | document | passage | their note)
{earlier}

## Referring to documents and highlights
Name a document by its title, as given above, and right after the title put its code in square brackets: [R2] for something they read yesterday, [D5] for a library document, [H3] for an earlier highlight. For example: "Moral Mazes [D4] makes the same point." The codes are turned into links and taken out of the text, so a code never stands in for words: "as you marked before [H3]" reads as "as you marked before". Never write a code without brackets, and never in parentheses.

## What to write
Find the themes that actually run through these highlights and notes, across documents \
where they do; one document can be a theme of its own. Write in plain, direct prose, second \
person ("you highlighted ..."), no praise, no motivational tone, no headings inside fields. \
Insights are the ideas worth keeping, as sharp claims, drawn from what they marked rather \
than from the documents' general reputation. Questions are ones this reader would want to \
think about, given what they marked. Do not invent highlights, quotes or documents. If \
there is little to go on, say less: fewer themes, fewer insights.

next: one or two suggestions for what to do with yesterday's reading, the strongest first. The best is usually specific and builds on what they marked: an unread document from the list that takes a highlighted idea further or argues against it; an earlier highlight that yesterday's reading changes the meaning of; something to look up that a highlight left open; a question to think through and write about. Prefer the library over research when something in it fits well. Use only D and H numbers from the lists above; never invent a document. Never suggest the brief itself or something they finished yesterday."""


# ------------------------------------------------------------------ time

def _tz():
    return store.owner_tz()


def _local_date(ts):
    """Any stored timestamp (ISO with Z or offset, naive = UTC, or SQLite's
    'YYYY-MM-DD HH:MM:SS') -> the owner's local date as YYYY-MM-DD, or None."""
    if not ts:
        return None
    try:
        d = datetime.fromisoformat(str(ts).strip().replace('Z', '+00:00').replace(' ', 'T'))
    except ValueError:
        return None
    if d.tzinfo is None:
        d = d.replace(tzinfo=timezone.utc)
    return d.astimezone(_tz()).date().isoformat()


def local_now(now=None):
    return (now or store.now_dt()).astimezone(_tz())


def due_day(now=None, sync=True):
    """The day a brief is due for now: yesterday, from BRIEF_HOUR at a
    device sync, from FALLBACK_HOUR without one."""
    ln = local_now(now)
    if ln.hour < (BRIEF_HOUR if sync else max(BRIEF_HOUR, FALLBACK_HOUR)):
        return None
    return (ln.date() - timedelta(days=1)).isoformat()


# ------------------------------------------------------------------ which documents are briefs

def is_brief(meta):
    if isinstance(meta, str):
        meta = store.loads(meta, {}) or {}
    return isinstance(meta, dict) and meta.get('kind') == META_KIND


def brief_ids(cur):
    return {r['id'] for r in cur.execute("SELECT id, meta FROM articles WHERE meta LIKE '%daily-brief%'").fetchall()
            if is_brief(r['meta'])}


# ------------------------------------------------------------------ the facts

def gather(day):
    """Everything the owner did on a local date, as plain data."""
    from . import annotations, device, principals
    lo = (date.fromisoformat(day) - timedelta(days=2)).isoformat()       # generous string bound; filtered below
    hi = (date.fromisoformat(day) + timedelta(days=2)).isoformat()
    with store.read() as cur:
        briefs = brief_ids(cur)
        have = {r[1] for r in cur.execute('PRAGMA table_info(articles)').fetchall()}
        cols = ', '.join(c for c in ('id', 'title', 'author', 'kind', 'meta') if c in have)
        arts = {r['id']: dict(r) for r in cur.execute(f'SELECT {cols} FROM articles').fetchall()}
        if 'instant' in have:     # instants (a recipe, a card for a call) are not reading: the brief leaves them out
            briefs = set(briefs) | {r['id'] for r in cur.execute('SELECT id FROM articles WHERE instant = 1').fetchall()}
        prog = {r['article_id']: dict(r) for r in cur.execute('SELECT article_id, pct, finished FROM kobo_progress')}
        docs = {}

        def doc(aid):
            if aid not in docs:
                a = arts.get(aid) or {}
                p = prog.get(aid) or {}
                docs[aid] = {'id': aid, 'title': a.get('title') or '(removed)', 'author': a.get('author') or '',
                             'kind': a.get('kind') or 'article', 'seconds': 0, 'words': 0, 'pages': 0, 'sittings': 0,
                             'pct': round(float(p.get('pct') or 0), 3), 'finished_now': bool(p.get('finished')),
                             'finished': False, 'marks': [], 'reflection': None}
            return docs[aid]

        from .reading import session_words
        for r in cur.execute('''SELECT type, article_id, ts, data FROM kobo_events
                                WHERE type IN ('session', 'finish') AND ts >= ? AND ts < ?''', (lo, hi)).fetchall():
            if not r['article_id'] or r['article_id'] in briefs:
                continue
            d = store.loads(r['data'], {}) or {}
            when = (d.get('local_day') if r['type'] == 'session' else None) or _local_date(r['ts'])
            if when != day:
                continue
            if r['type'] == 'finish':
                doc(r['article_id'])['finished'] = True
                continue
            try:
                secs = int(d.get('seconds') or 0)
                pages = int(d.get('pages') or 0)
            except (TypeError, ValueError):
                continue
            if secs <= 0:
                continue
            x = doc(r['article_id'])
            x['seconds'] += secs
            x['words'] += session_words(d)
            x['pages'] += pages
            x['sittings'] += 1
        refl = device.reflections(cur)
        for aid, rf in refl.items():
            if aid not in briefs and _local_date(rf.get('at')) == day:
                doc(aid)['reflection'] = rf

    owner = principals.owner()
    ann = annotations.list_(owner, author='user', since=lo, limit=500, context='short')['annotations']
    brief_notes = []
    for a in sorted(ann, key=lambda a: a.get('created_at') or a.get('updated_at') or ''):
        when = _local_date(a.get('created_at'))
        if a.get('ink'):
            when = _local_date(a.get('updated_at')) if when != day else when
        if when != day or not a.get('article'):
            continue
        m = _mark(a)
        if not m:
            continue
        if a['article'] in briefs:
            m['brief'] = arts.get(a['article'], {}).get('title') or 'the brief'
            brief_notes.append(m)
            continue
        doc(a['article'])['marks'].append(m)

    read = [d for d in docs.values()]
    read.sort(key=lambda d: (-len(d['marks']), -d['seconds']))
    total = sum(d['seconds'] for d in read)
    return {'day': day, 'documents': read, 'seconds': total, 'words': sum(d['words'] for d in read),
            'sittings': sum(d['sittings'] for d in read), 'marks': sum(len(d['marks']) for d in read),
            'brief_notes': brief_notes}


def _clip(s, n):
    s = re.sub(r'\s+', ' ', str(s or '')).strip()
    return s if len(s) <= n else s[:n - 1].rsplit(' ', 1)[0] + '…'


def _target(a):
    """Where an annotation sits in its document, for a link from the brief:
    {article, block, start?, end?, annotation}, or None."""
    if not a.get('article') or a.get('block') is None:
        return None
    t = {'article': a['article'], 'block': int(a['block']), 'annotation': a.get('id')}
    if a.get('start') is not None and a.get('end') is not None:
        t['start'], t['end'] = int(a['start']), int(a['end'])
    return t


def _mark(a):
    """One annotation as {kind, text, note, ink, context}; None when there is nothing to show."""
    ctx = a.get('context') or {}
    if a.get('ink'):
        rd = a.get('reading') or {}
        if not rd and a.get('kind') == 'ponder':
            return None
        passage = ctx.get('passage') or ''
        return {'kind': 'ink', 'id': a['id'], 'text': _clip(passage, 400), 'note': None, 'target': _target(a),
                'ink': _clip(rd.get('transcript'), 600) or None, 'meaning': _clip(rd.get('meaning'), 400) or None,
                'status': a.get('reading_status')}
    note = a.get('note')
    nr = a.get('note_reading') or {}
    hand = _clip(nr.get('transcript'), 600) if nr else None
    if not (a.get('text') or note or hand):
        return None
    return {'kind': a.get('kind') or 'highlight', 'id': a['id'], 'text': _clip(a.get('text'), 600), 'target': _target(a),
            'note': _clip(note, 1200) or None, 'ink': hand or None,
            'meaning': _clip(nr.get('meaning'), 400) if nr else None,
            'heading': ctx.get('heading'),
            'context': _clip(((ctx.get('before') or '')[-300:] + ' [' + (ctx.get('passage') or '') + '] '
                              + (ctx.get('after') or '')[:300]), 900) if ctx else None}


MAX_CANDIDATE_DOCS = 60
MAX_EARLIER = 40


def candidates(day, read_ids):
    """What the brief may point to: library documents (the curator's picks
    and those in progress first) and earlier highlights (those with a note
    first, then the newest), each list in the order the model sees it."""
    with store.read() as cur:
        briefs = brief_ids(cur)
        have = {r[1] for r in cur.execute('PRAGMA table_info(articles)').fetchall()}
        rows = cur.execute(f'''SELECT id, title, {'created_at' if 'created_at' in have else "'' AS created_at"}
                               FROM articles WHERE COALESCE(archived, 0) = 0 AND COALESCE(instant, 0) = 0
                               AND (status IS NULL OR status = 'ready')''').fetchall()
        prog = {r['article_id']: dict(r) for r in cur.execute('SELECT article_id, pct, finished FROM kobo_progress')}
        try:
            picks = [r['article_id'] for r in cur.execute('SELECT article_id FROM agent_suggestions ORDER BY rank')]
        except Exception:
            picks = []
        cat = {}
        try:
            for r in cur.execute('SELECT article_id, data FROM doc_enrichment WHERE data IS NOT NULL').fetchall():
                cat[r['article_id']] = store.loads(r['data'], {}) or {}
        except Exception:
            pass
        hl = cur.execute('''SELECT id, article_id, data, created_at FROM kobo_annotations
                            WHERE kind = 'highlight' AND deleted = 0 AND (author IS NULL OR author = 'user')''').fetchall()
    titles = {r['id']: r['title'] for r in rows}
    docs = []
    for r in rows:
        if r['id'] in briefs:
            continue
        p = prog.get(r['id']) or {}
        if p.get('finished') and r['id'] in read_ids:
            continue                                   # finished yesterday: nothing to suggest
        pct = float(p.get('pct') or 0)
        c = cat.get(r['id']) or {}
        progress = 'finished' if p.get('finished') else (f'{round(pct * 100)}% read' if pct else 'unread')
        rank = (0 if r['id'] in picks else 1, 0 if 0 < pct < 1 and not p.get('finished') else 1,
                picks.index(r['id']) if r['id'] in picks else 0)
        docs.append((rank, str(r['created_at'] or ''), {'id': r['id'], 'title': r['title'] or 'Untitled', 'progress': progress,
                            'summary': c.get('summary') or ', '.join((c.get('topics') or [])[:5])}))
    docs.sort(key=lambda t: t[1], reverse=True)                  # newest first, then (stable) by rank
    docs = [d for _, _, d in sorted(docs, key=lambda t: t[0])][:MAX_CANDIDATE_DOCS]
    earlier = []
    for r in hl:
        if r['article_id'] in briefs or r['article_id'] not in titles:
            continue
        d = store.loads(r['data'], {}) or {}
        when = _local_date(d.get('created_at') or r['created_at'])
        if not when or when >= day or not d.get('text'):
            continue
        note = d.get('note')
        note = (note.get('text') if isinstance(note, dict) else note) or ''
        earlier.append({'id': r['id'], 'article_id': r['article_id'], 'title': titles[r['article_id']],
                        'text': d['text'], 'note': note.strip() if isinstance(note, str) else '', 'day': when,
                        'target': _target({'article': r['article_id'], 'block': d.get('para'), 'id': r['id'],
                                           'start': d.get('start'), 'end': d.get('end')})})
    earlier.sort(key=lambda h: h['day'], reverse=True)
    earlier.sort(key=lambda h: not h['note'])                     # those with a note first, newest first
    return {'docs': docs, 'highlights': earlier[:MAX_EARLIER]}


LABELS = {'read': 'Read', 'revisit': 'Revisit', 'research': 'Look into', 'think': 'Think about'}


def suggestions(facts, out):
    """The model's "next", checked against the lists it was given: at most
    two, each {kind, label, title, why, article_id?, quote?}."""
    cand = facts.get('candidates') or {'docs': [], 'highlights': []}
    res = []
    for n in (out or {}).get('next') or []:
        kind = n.get('kind')
        if kind not in LABELS:
            continue
        item = {'kind': kind, 'label': LABELS[kind], 'why': _clip(n.get('why'), 300)}
        h = n.get('highlight') or 0
        d = n.get('doc') or 0
        if kind == 'revisit' and 1 <= h <= len(cand['highlights']):
            hh = cand['highlights'][h - 1]
            item.update(title=hh['title'], quote=_clip(hh['text'], 400), article_id=hh['article_id'],
                        target=hh.get('target'))
        elif kind in ('read', 'revisit') and 1 <= d <= len(cand['docs']):
            dd = cand['docs'][d - 1]
            item.update(title=dd['title'], article_id=dd['id'])
        elif kind in ('research', 'think') and _clip(n.get('what'), 160):
            item['title'] = _clip(resolve(n.get('what'), facts)[0], 160)
        else:
            continue                                 # a number it was never given, or nothing named
        res.append(item)
        if len(res) == 2:
            break
    return res


def worth_a_brief(facts):
    return facts['seconds'] >= MIN_SECONDS or facts['marks'] > 0 or bool(facts['brief_notes'])


# ------------------------------------------------------------------ the model

def _minutes(secs):
    m = round(secs / 60)
    return '<1 min' if m < 1 else f'{m} min'


def _prompt(facts):
    from . import collections
    lines = []
    for d in facts['documents']:
        bits = [f'"{d["title"]}"' + (f' by {d["author"]}' if d['author'] else ''), _minutes(d['seconds'])]
        if d['finished']:
            bits.append('finished')
        elif d['pct']:
            bits.append(f'now {round(d["pct"] * 100)}% through')
        bits.append(f'{len(d["marks"])} highlights/notes')
        lines.append(f'- [R{len(lines) + 1}] ' + ', '.join(bits))
    marks = []
    for d in facts['documents']:
        for m in d['marks']:
            s = f'[{d["title"][:70]}] '
            if m['kind'] == 'ink':
                s += f'margin ink beside "{m["text"][:300]}"'
                s += f': wrote "{m["ink"]}"' if m['ink'] else ''
                s += f' (read as: {m["meaning"]})' if m['meaning'] else ''
            else:
                s += f'"{m["text"]}"' if m['text'] else '(note)'
                if m['note']:
                    s += f'\n    their note: "{m["note"]}"'
                if m['ink']:
                    s += f'\n    their handwritten note: "{m["ink"]}"'
            marks.append(s)
    refl = []
    for d in facts['documents']:
        r = d['reflection']
        if r:
            parts = [r.get('rating_label') or 'no rating']
            if r.get('connects'):
                parts.append('connects to ' + ', '.join(r['connects']))
            if r.get('connect'):
                parts.append(f'"{_clip(r["connect"], 400)}"')
            if r.get('answer'):
                parts.append(f'asked "{_clip(r.get("question"), 160)}", wrote "{_clip(r["answer"], 400)}"')
            refl.append(f'[{d["title"][:70]}] ' + ' | '.join(parts))
    bn = [f'on "{m["text"][:200]}": "{m["note"] or m["ink"] or ""}"' for m in facts['brief_notes']]
    try:
        th = collections.curator_threads()
        with store.read() as cur:
            titles = {r['id']: r['title'] for r in cur.execute('SELECT id, title FROM articles').fetchall()}
        threads = '\n'.join(f"{t['name']}: " + '; '.join(_clip(titles.get(m, ''), 60) for m in t['members'][:8])
                            for t in th[:12])
    except Exception:
        threads = ''
    day = date.fromisoformat(facts['day']).strftime('%A %-d %B %Y')
    cand = facts.get('candidates') or {'docs': [], 'highlights': []}
    library = '\n'.join(f"D{i} | {_clip(c['title'], 90)} | {c['progress']} | {_clip(c['summary'], 220)}"
                        for i, c in enumerate(cand['docs'], 1))
    earlier = '\n'.join(f"H{i} | {_clip(h['title'], 60)} | \"{_clip(h['text'], 260)}\""
                        + (f" | \"{_clip(h['note'], 200)}\"" if h['note'] else '')
                        for i, h in enumerate(cand['highlights'], 1))
    return PROMPT.format(day=day, reading='\n'.join(lines) or 'No reading sessions recorded.',
                         marks='\n'.join(marks) or 'None.', reflections='\n'.join(refl) or 'None.',
                         brief_notes='\n'.join(bn) or 'None.', threads=threads or 'None yet.',
                         library=library or 'None.', earlier=earlier or 'None.')


def configured():
    return bool(os.environ.get('ANTHROPIC_API_KEY'))


def _ask(prompt):
    import anthropic
    client = anthropic.Anthropic()
    response = client.beta.messages.create(
        model=MODEL,
        max_tokens=8000,
        betas=['server-side-fallback-2026-07-01'],
        fallbacks='default',
        output_config={'effort': 'medium', 'format': {'type': 'json_schema', 'schema': SCHEMA}},
        messages=[{'role': 'user', 'content': prompt}],
    )
    if response.stop_reason == 'refusal':
        raise RuntimeError('declined by the model')
    if response.stop_reason == 'max_tokens':
        raise RuntimeError('answer cut off (max_tokens)')
    text = next(b.text for b in response.content if b.type == 'text')
    return json.loads(text), response.model


# ------------------------------------------------------------------ the document

def _md_inline(s):
    return str(s or '').replace('\n', ' ').strip()


CODE_RX = re.compile(r'\s*[\[(]\s*((?:[RDH]\d{1,3})(?:\s*[,;/&]\s*(?:and\s+)?[RDH]?\d{1,3})*)\s*[\])]'
                     r'|(?<![\w-])([RDH]\d{1,3})(?![\w-])')


def _refs(facts):
    """code -> what it names: ('doc', title, article id) or ('hl', title, quote, target)."""
    cand = facts.get('candidates') or {'docs': [], 'highlights': []}
    out = {}
    read = [d for d in facts['documents']]
    for i, d in enumerate(read, 1):
        out[f'R{i}'] = ('doc', d['title'], d['id'])
    for i, c in enumerate(cand['docs'], 1):
        out[f'D{i}'] = ('doc', c['title'], c['id'])
    for i, h in enumerate(cand['highlights'], 1):
        out[f'H{i}'] = ('hl', h['title'], h['text'], h.get('target'))
    return out


def resolve(text, facts):
    """-> (text without codes, [refs named in it, in order]). Codes the model
    was asked to put after a title ("Moral Mazes [D4]") become links; any it
    wrote otherwise ("(H28)", a bare "D4") are taken out too. A document named
    by its full title without a code is linked as well."""
    refs = _refs(facts)
    found = []

    def take(code):
        r = refs.get(code)
        if r and r not in found:
            found.append(r)

    def sub(m):
        if m.group(1):
            prev = None
            for c in re.findall(r'([RDH]?)(\d{1,3})', m.group(1)):
                prefix = c[0] or prev
                prev = prefix
                if prefix:
                    take(prefix + c[1])
            return ''
        if m.group(2) in refs:
            take(m.group(2))
            return ''
        return m.group(0)
    text = CODE_RX.sub(sub, str(text or ''))
    text = re.sub(r'\s+([,.;:!?)])', r'\1', re.sub(r'\s{2,}', ' ', text)).strip()
    low = text.lower()
    for r in refs.values():
        t = (r[1] or '').strip()
        if r[0] == 'doc' and len(t) >= 8 and t.lower() in low and r not in found:
            found.append(r)
    return text, found


def render(facts, out=None, links=None):
    """-> (title, markdown). `out` is the model's answer, or None. Each
    quoted passage is appended to `links` as (its text, its place in its own
    document or None), in the order the quotes appear."""
    links = [] if links is None else links

    def quote(text, target):
        links.append((text, target))
        return [f'> {text}', '']

    def to_doc(text, aid):
        """A line that opens a document at its reading position, to read it."""
        links.append((text, {'article': aid, 'block': -1, 'open': True} if aid else None))

    def refs_after(found):
        """Each document or earlier highlight a paragraph named, as a link under it."""
        md = []
        for r in found:
            if r[0] == 'doc':
                to_doc(f'› {_md_inline(r[1])}', r[2])
                md += [f'› {_md_inline(r[1])}', '']
            else:
                md += quote(_md_inline(_clip(r[2], 300)), r[3])
        return md

    def para(text):
        t, found = resolve(text, facts)
        return [_md_inline(t), ''] + refs_after(found)

    def items(texts):
        md = []
        for x in texts:
            t, found = resolve(x, facts)
            md += [f'- {_md_inline(t)}', ''] + refs_after(found)
        return md

    d0 = date.fromisoformat(facts['day'])
    title = f'Reading brief: {d0.strftime("%A %-d %B")}'
    md = [f'# {title}', '']
    n_docs = sum(1 for d in facts['documents'] if d['seconds'] or d['marks'])
    summary = [f'{_minutes(facts["seconds"])} of reading']
    if facts['sittings']:
        summary.append(f'{facts["sittings"]} sitting' + ('s' if facts['sittings'] != 1 else ''))
    if n_docs:
        summary.append(f'{n_docs} document' + ('s' if n_docs != 1 else ''))
    if facts['marks']:
        summary.append(f'{facts["marks"]} passage' + ('s' if facts['marks'] != 1 else '') + ' marked')
    md += [', '.join(summary) + '.', '']
    if out and out.get('headline'):
        md += [_md_inline(resolve(out['headline'], facts)[0]), '']

    if out:
        if out.get('themes'):
            md += ['## Themes', '']
            for t in out['themes']:
                md += [f'### {_md_inline(resolve(t.get("name"), facts)[0])}', ''] + para(t.get('body'))
        if out.get('insights'):
            md += ['## Worth keeping', ''] + items(out['insights'])
        if out.get('questions'):
            md += ['## Questions to sit with', ''] + items(out['questions'])
        nxt = suggestions(facts, out)
        if nxt:
            md += ['## Next', '']
            for n in nxt:
                line = f'{n["label"]}: {_md_inline(n["title"])}'
                if n.get('article_id') and not n.get('quote'):
                    to_doc(line, n['article_id'])
                md += [f'**{n["label"]}:** {_md_inline(n["title"])}', '']
                if n.get('quote'):
                    md += quote(_md_inline(n['quote']), n.get('target'))
                if n.get('why'):
                    t, _ = resolve(n['why'], facts)
                    md += [_md_inline(t), '']
        if out.get('connections'):
            md += ['## Connections', ''] + items(out['connections'])

    md += ['## What you read', '']
    for d in facts['documents']:
        if not d['seconds'] and not d['finished']:
            continue
        bits = [_minutes(d['seconds'])]
        if d['pages']:
            bits.append(f'{d["pages"]} page' + ('s' if d['pages'] != 1 else ''))
        if d['finished']:
            bits.append('finished')
        elif d['pct']:
            bits.append(f'{round(d["pct"] * 100)}% through')
        if d['reflection'] and d['reflection'].get('rating_label'):
            bits.append(f'you rated it "{d["reflection"]["rating_label"]}"')
        to_doc(_md_inline(d['title']), d['id'])
        md.append(f'- **{_md_inline(d["title"])}**' + (f', {_md_inline(d["author"])}' if d['author'] else '')
                  + ': ' + ', '.join(bits))
    md.append('')

    if facts['marks']:
        md += ['## What you highlighted', '', 'Tap a quoted passage to see it in its own book; nothing you do there '
               'counts as reading or moves your place.', '']
        for d in facts['documents']:
            if not d['marks']:
                continue
            to_doc(_md_inline(d['title']), d['id'])
            md += [f'### {_md_inline(d["title"])}', '']
            for m in d['marks']:
                if m['kind'] == 'ink':
                    md += quote(_md_inline(m['text'])[:300], m.get('target'))
                    if m['ink']:
                        md += [f'In the margin: *{_md_inline(m["ink"])}*', '']
                    elif m['meaning']:
                        md += [f'Pen marks: {_md_inline(m["meaning"])}', '']
                    else:
                        md += ['Pen marks here (not read yet).', '']
                    continue
                if m['text']:
                    md += quote(_md_inline(m['text']), m.get('target'))
                if m['note']:
                    md += [f'Your note: {_md_inline(m["note"])}', '']
                if m['ink']:
                    md += [f'Your note, by hand: *{_md_inline(m["ink"])}*', '']
    if facts['brief_notes']:
        md += ['## What you wrote on the last brief', '']
        for m in facts['brief_notes']:
            if m['text']:
                md += quote(_md_inline(m['text']), None)
            for v in (m['note'], m['ink']):
                if v:
                    md += [_md_inline(v), '']
    if out is None:
        md += ['', '*Themes were not drawn out this time: the server could not reach the model.*', '']
    md += ['---', '', 'Write on this brief to keep it; otherwise it is archived at the end of tomorrow.']
    return title, '\n'.join(md).strip() + '\n'


# ------------------------------------------------------------------ making it

def _claim(day, force, now):
    """Take the day's row. True when this process should make the brief."""
    n = store.iso(now)
    with store.tx() as cur:
        r = cur.execute('SELECT * FROM daily_briefs WHERE day = ?', (day,)).fetchone()
        if r is None:
            cur.execute("INSERT INTO daily_briefs (day, status, attempts, started_at) VALUES (?, 'running', 1, ?)",
                        (day, n))
            return True
        if force:
            cur.execute("UPDATE daily_briefs SET status = 'running', attempts = attempts + 1, started_at = ? "
                        'WHERE day = ?', (n, day))
            return True
        if r['status'] == 'done':
            return False
        if r['status'] == 'empty' and (r['finished_at'] or '') > store.iso(now - EMPTY_RECHECK):
            return False
        last = r['finished_at'] or r['started_at'] or ''
        if r['status'] == 'running' and last > store.iso(now - STALE_CLAIM):
            return False
        if r['status'] == 'failed' and (r['attempts'] >= MAX_ATTEMPTS or last > store.iso(now - RETRY_AFTER)):
            return False
        cur.execute("UPDATE daily_briefs SET status = 'running', attempts = attempts + 1, started_at = ? WHERE day = ?",
                    (n, day))
        return True


def _finish(day, status, article_id=None, error=None, model=None, stats=None):
    with store.tx() as cur:
        cur.execute('''UPDATE daily_briefs SET status = ?, article_id = COALESCE(?, article_id), error = ?, model = ?,
                       stats = ?, finished_at = ? WHERE day = ?''',
                    (status, article_id, error, model, store.dumps(stats) if stats else None, store.now(), day))


def _expiry(day):
    """Archived at the end of the day after the brief's morning: midnight
    local, two days after the day it covers."""
    d = date.fromisoformat(day) + timedelta(days=3)
    return store.iso(datetime(d.year, d.month, d.day, tzinfo=_tz()))


def make(day, force=False, now=None, ask=None):
    """Make the brief for a local date. Returns a status dict; never raises."""
    from . import cards, documents, principals
    now = now or store.now_dt()
    try:
        if not principals.is_active('curator'):
            return {'made': False, 'why': 'the curator is disconnected (see /agents)'}
        if not _claim(day, force, now):
            return {'made': False, 'why': 'already made or in hand'}
    except Exception as e:
        logger.exception('brief: claim failed')
        return {'made': False, 'why': str(e)[:300]}
    try:
        facts = gather(day)
        stats = {'seconds': facts['seconds'], 'documents': len(facts['documents']), 'marks': facts['marks']}
        if not worth_a_brief(facts):
            _finish(day, 'empty', stats=stats)
            return {'made': False, 'why': 'no reading that day', 'day': day}
        out, model, err = None, None, None
        ask = ask or (_ask if configured() else None)
        if ask:
            facts['candidates'] = candidates(day, {d['id'] for d in facts['documents']})
            try:
                out, model = ask(_prompt(facts))
            except Exception as e:
                err = str(e)[:300]
                logger.warning(f'brief: model failed for {day}: {e}')
        links = []
        title, md = render(facts, out, links)
        me = principals.curator()
        me = replace(me, scopes=me.scopes | {'documents:write'})   # the curator sends this one kind of document
        expires = _expiry(day)
        if expires <= store.iso(now + timedelta(hours=2)):
            expires = store.iso(now + timedelta(hours=24))           # a late (forced) brief still gets a day
        with store.read() as cur:
            old = cur.execute('SELECT article_id FROM daily_briefs WHERE day = ?', (day,)).fetchone()
        if old and old['article_id']:                                # forced remake: retire the earlier one
            with store.tx() as cur:
                cur.execute('''UPDATE articles SET archived = 1, expired_at = ?, updated_at = ?
                               WHERE id = ? AND kept_at IS NULL AND COALESCE(archived, 0) = 0''',
                            (store.now(), store.now(), old['article_id']))
        doc = documents.add(me, markdown=md, title=title,
                            expires_at=expires, note='Yesterday\'s reading, gathered. Write on it to keep it.',
                            meta={'kind': META_KIND, 'day': day})
        aid = doc['id']
        try:
            save_links(aid, links)
        except Exception:
            logger.exception('brief: links failed')
        reason = _card_reason(facts, out)
        try:
            cards.upsert(me, CARD_KEY, 'document', 'Yesterday\'s reading', body={'article_id': aid, 'reason': reason},
                         priority=70, expires_at=expires)
        except Exception:
            logger.exception('brief: card failed')
        status = 'done'
        _finish(day, status, article_id=aid, error=err, model=model, stats=stats)
        logger.info(f'brief: {day} -> {aid} ({stats}, model={model or "none"})')
        return {'made': True, 'day': day, 'article_id': aid, 'title': title, 'model': model, 'error': err, **stats}
    except Exception as e:
        logger.exception(f'brief: failed for {day}')
        try:
            _finish(day, 'failed', error=str(e)[:300])
        except Exception:
            pass
        return {'made': False, 'why': str(e)[:300], 'day': day}


def _card_reason(facts, out):
    head = _clip(resolve(out.get('headline'), facts)[0], 140) if out and out.get('headline') else None
    bits = [_minutes(facts['seconds'])]
    if facts['marks']:
        bits.append(f'{facts["marks"]} highlight' + ('s' if facts['marks'] != 1 else ''))
    if out and out.get('themes'):
        bits.append(f'{len(out["themes"])} theme' + ('s' if len(out['themes']) != 1 else ''))
    line = ', '.join(bits)
    text = f'{head}\n{line}' if head else line
    nxt = suggestions(facts, out)
    if nxt:
        more = f'\nNext: {nxt[0]["label"].lower()} {_clip(nxt[0]["title"], 80)}'
        if len(text) + len(more) <= 200:
            text += more
    return text[:200]


def run_due(now=None, sync=False):
    """Make yesterday's brief if it is due and not made. Cheap when not due."""
    day = due_day(now, sync)
    if not day:
        return None
    with store.read() as cur:
        r = cur.execute('SELECT status, finished_at FROM daily_briefs WHERE day = ?', (day,)).fetchone()
    if r and (r['status'] == 'done' or (r['status'] == 'empty' and (r['finished_at'] or '') >
                                         store.iso((now or store.now_dt()) - EMPTY_RECHECK))):
        return None
    return make(day, now=now)


def _words(s):
    return re.findall(r'\w+', (s or '').lower())


def save_links(article_id, links):
    """Pair the brief's blocks, in order, with the (text, target) pairs
    render() recorded: each is matched to the next block that starts with the
    same words. One that matches nothing is left out rather than linked to
    the wrong block. A target with `open` opens the document to read it; any
    other is a peek (FEATURES.md FEED-10)."""
    from . import documents
    blocks = documents.blocks_of(article_id)
    rows, at = [], 0
    for text, target in links:
        want = _words(text)[:6]
        if not want:
            continue
        for bi in range(at, len(blocks)):
            if _words(blocks[bi].get('text'))[:len(want)] == want:
                at = bi + 1
                if target:
                    rows.append((article_id, bi, target['article'], target['block'], target.get('start'),
                                 target.get('end'), target.get('annotation'), 'open' if target.get('open') else None))
                break
    with store.tx() as cur:
        cur.executemany('''INSERT OR REPLACE INTO doc_links (article_id, block, target, target_block, word_lo,
                           word_hi, annotation_id, mode) VALUES (?, ?, ?, ?, ?, ?, ?, ?)''', rows)
    return len(rows)


def links_of(article_id):
    """block index -> {article, block, word?, end?, annotation?} for a
    document's linked blocks; {} for most documents."""
    with store.read() as cur:
        rows = cur.execute('SELECT * FROM doc_links WHERE article_id = ?', (article_id,)).fetchall()
    out = {}
    for r in rows:
        link = {'article': r['target'], 'block': r['target_block']}
        if r['word_lo'] is not None:
            link['word'], link['end'] = r['word_lo'], r['word_hi']
        if r['annotation_id']:
            link['annotation'] = r['annotation_id']
        if 'mode' in r.keys() and r['mode'] == 'open':
            link['open'] = True            # read it: open normally, at its reading position
            del link['block']
        out[r['block']] = link
    return out


def maybe_run_async():
    """From a device sync: a backstop for the worker's schedule."""
    import threading
    if not configured() or due_day(sync=True) is None:
        return
    threading.Thread(target=run_due, kwargs={'sync': True}, daemon=True, name='brief').start()


def status(limit=10):
    with store.read() as cur:
        return [dict(r) for r in cur.execute('SELECT * FROM daily_briefs ORDER BY day DESC LIMIT ?', (limit,)).fetchall()]
