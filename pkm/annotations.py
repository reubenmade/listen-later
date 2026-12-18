"""Annotations: what the pen makes on the device (highlights, margin and
pondering ink — stored by kobo_sync exactly as before) plus notes and
replies written by agents.

Every row now has an `author` (NULL / 'user' = the owner) and an optional
`parent_id` (a reply). Agents write rows of kind "note":

    data = {id, article, author, parent, start, end, para, text,
            note: {type: "text", text}, anchor, created_at}

start/end are the device's inclusive global word indices and para the block
index (see pkm.anchoring); text is the passage the note is attached to. A
reply copies its parent's anchor so a client can draw it in the same place.

Agents never edit or delete the owner's annotations; they may edit or
withdraw (soft-delete) their own notes.
"""

import re
import uuid

from . import anchoring, audit, events, store, surface
from .store import Forbidden, Invalid, NotFound

MAX_BODY = 2000


def _out(r):
    d = store.loads(r['data'], {}) or {}
    return {'id': r['id'], 'kind': r['kind'], 'article': r['article_id'], 'author': r['author'] or 'user',
            'parent_id': r['parent_id'], 'created_at': d.get('created_at') or r['created_at'],
            'updated_at': r['updated_at'], 'deleted': bool(r['deleted']),
            'text': d.get('text'), 'note': (d.get('note') or {}).get('text') if isinstance(d.get('note'), dict) else None,
            'color': d.get('color'), 'start': d.get('start'), 'end': d.get('end'),
            'block': d.get('para') if d.get('para') is not None else None, 'anchor': d.get('anchor'),
            'ink': r['kind'] in ('margin', 'ponder')}


def _unit_out(u):
    """All the ink on one stretch of text, as one entry (id = its first stroke)."""
    return {'id': u['id'], 'kind': 'margin', 'article': u['article'], 'author': 'user', 'parent_id': None,
            'created_at': u['created_at'], 'updated_at': u['updated_at'], 'deleted': False, 'text': None, 'note': None,
            'color': None, 'start': None, 'end': None, 'block': u['lo'], 'last_block': u['hi'], 'anchor': None,
            'ink': True, 'strokes': len(u['rows'])}


def _dress(entries, units, notes, stored, size):
    """Add what needs the document's text: the source text around each
    annotation, and for ink what it says. Call outside any transaction."""
    from . import context, documents, ink
    blocks = {}

    def of(aid):
        if aid not in blocks:
            try:
                blocks[aid] = documents.blocks_of(aid)
            except Exception:
                blocks[aid] = None
        return blocks[aid]

    for d in entries:
        b = of(d['article']) if d.get('article') else None
        u = units.get(d['id']) if d['kind'] == 'margin' else None
        if u:
            d['marks'] = ink.marks(u, b) if b and u['readable'] else []
            d['reading'], d['reading_status'] = ink.reading_view(stored.get('ink:' + u['id']), u['hash'], u['readable'])
        note = notes.get(d['id'])
        if note is not None:                   # a highlight whose note has handwriting in it
            d['note_ink'] = True
            d['note_reading'], d['note_reading_status'] = ink.reading_view(stored.get('note:' + d['id']), ink.note_hash(note))
        if b and d.get('block') is None and d.get('start') is not None:
            # a highlight made on the device carries word indices only: say
            # which block (paragraph) it is in, as notes and ink do
            span = context.blocks_of_words(b, d['start'], d.get('end'))
            if span:
                d['block'] = span[0]
                if span[1] != span[0]:
                    d['last_block'] = span[1]
        if size != 'none' and b:
            if d.get('start') is not None and d.get('end') is not None:
                d['context'] = context.around(b, start=d['start'], end=d['end'], size=size)
            elif d.get('block') is not None:
                d['context'] = context.around(b, block=d['block'], last_block=d.get('last_block'), size=size)
    return entries


def _note_ink(rows):
    from . import ink
    out = {}
    for r in rows:
        if r['kind'] == 'highlight':
            note = (store.loads(r['data'], {}) or {}).get('note')
            if ink.note_ink(note):
                out[r['id']] = note
    return out


def list_(principal, article_id=None, author=None, since=None, limit=100, context='short'):
    """Annotations, newest first. author: 'user', an agent id, or None for all.
    context: how much of the source text comes with each (none, short, page)."""
    from . import context as ctx, ink
    principal.need('read')
    try:
        limit = max(1, min(int(limit or 100), 500))
    except (TypeError, ValueError):
        raise Invalid('limit must be an integer')
    if context not in ctx.SIZES:
        raise Invalid(f'context must be one of {", ".join(ctx.SIZES)}')
    where, args = ["deleted = 0", "kind NOT IN ('layout', 'margin')"], []
    if article_id:
        where.append('article_id = ?')
        args.append(article_id)
    owner_too = author in (None, '', 'user', 'owner', 'me')
    if author in ('user', 'owner', 'me'):
        where.append("(author IS NULL OR author = 'user')")
    elif author:
        where.append('author = ?')
        args.append(author)
    if since:
        where.append('updated_at >= ?')
        args.append(since)
    with store.read() as cur:
        rows = cur.execute(f'''SELECT * FROM kobo_annotations WHERE {' AND '.join(where)}
                               ORDER BY updated_at DESC LIMIT ?''', args + [limit]).fetchall()
        # the pen's strokes are stored one by one; an agent gets the ink on one
        # stretch of text as one entry, with what it says
        us = [u for u in (ink.load_units(cur, article_id) if owner_too else [])
              if not since or (u['updated_at'] or '') >= since]
        stored = ink.readings(cur)
        titles = {r['id']: r['title'] for r in cur.execute('SELECT id, title FROM articles').fetchall()}
    out = [_out(r) for r in rows] + [_unit_out(u) for u in us]
    out.sort(key=lambda d: d['updated_at'] or '', reverse=True)
    out = out[:limit]
    for d in out:
        d['title'] = titles.get(d['article'])
    _dress(out, {u['id']: u for u in us}, _note_ink(rows), stored, context)
    return {'annotations': out}


def get_(principal, annotation_id, context='page', with_image=False):
    """One annotation with about a page of the source text around it. For ink
    (any of its strokes' ids will do) also what it says and, with_image, the
    picture the reading was made from under '_image' (PNG bytes)."""
    from . import context as ctx, documents, ink
    principal.need('read')
    if context not in ctx.SIZES:
        raise Invalid(f'context must be one of {", ".join(ctx.SIZES)}')
    with store.read() as cur:
        r = cur.execute('SELECT * FROM kobo_annotations WHERE id = ? AND deleted = 0', (annotation_id,)).fetchone()
        if not r or r['kind'] == 'layout':
            raise NotFound(f'no annotation {annotation_id!r}')
        u = ink.find_unit(cur, annotation_id) if r['kind'] == 'margin' else None
        stored = ink.readings(cur)
        t = cur.execute('SELECT title FROM articles WHERE id = ?', (r['article_id'],)).fetchone()
        replies = [_out(x) for x in cur.execute(
            'SELECT * FROM kobo_annotations WHERE parent_id = ? AND deleted = 0 ORDER BY created_at',
            (u['id'] if u else annotation_id,)).fetchall()]
    d = _unit_out(u) if u else _out(r)
    d['title'] = t['title'] if t else None
    _dress([d], {u['id']: u} if u else {}, _note_ink([r]), stored, context)
    d['replies'] = replies
    if with_image:
        png = None
        try:
            if u:
                png = ink.render(u, documents.blocks_of(u['article']))
            elif d.get('note_ink'):
                png = ink.render_note((store.loads(r['data'], {}) or {}).get('note'))
        except NotFound:
            pass
        d['_image'] = png
    return d


def _insert(cur, principal, article_id, data, parent_id=None):
    now = store.now()
    nid = 'n-' + uuid.uuid4().hex[:16]
    data = {'id': nid, 'article': article_id, 'author': principal.id, 'parent': parent_id, **data,
            'created_at': now}
    cur.execute('''INSERT INTO kobo_annotations (id, kind, article_id, data, device, deleted, created_at, updated_at,
                                                 author, parent_id)
                   VALUES (?, 'note', ?, ?, ?, 0, ?, ?, ?, ?)''',
                (nid, article_id, store.dumps(data), principal.id, now, now, principal.id, parent_id))
    return nid, data


def note_add(principal, article_id, body, quote=None, block=None):
    """A note on a document, anchored by quoting the passage it is about (or
    by block number, or to the document as a whole)."""
    principal.need('notes:write')
    body = store.text_arg(body, 'body', MAX_BODY, required=True)
    quote = store.text_arg(quote, 'quote', 2000)
    from . import documents
    blocks = documents.blocks_of(article_id)  # before the write transaction (it may fill the parse cache)
    if quote:
        pos = anchoring.resolve(blocks, quote, near_block=block)
    elif block is not None:
        try:
            block = int(block)
        except (TypeError, ValueError):
            raise Invalid('block must be an integer')
        if not 0 <= block < len(blocks):
            raise Invalid(f'block must be between 0 and {len(blocks) - 1}')
        s, e = anchoring.block_range(blocks, block)
        pos = {'anchor': 'block', 'block': block, 'start': s, 'end': e, 'text': blocks[block].get('text'), 'matches': 1}
    else:
        pos = anchoring.resolve(blocks, None)
    with store.tx() as cur:
        nid, data = _insert(cur, principal, article_id, {
            'start': pos['start'], 'end': pos['end'], 'para': pos['block'], 'text': pos['text'],
            'note': {'type': 'text', 'text': body}, 'anchor': pos['anchor']})
        ev = events.emit(cur, 'annotation.created', principal.id, article_id=article_id, subject=f'annotation:{nid}',
                         data={'kind': 'note', 'author': principal.id, 'anchor': pos['anchor'], 'block': pos['block'],
                               'start': pos['start'], 'end': pos['end'], 'text': pos['text'], 'note': body})
        audit.record(cur, principal, 'note.add', 'annotation', nid, None, {'article': article_id, 'note': body}, ev)
        card = surface.note_written(cur, principal, nid)
    return {'id': nid, 'article': article_id, 'anchor': pos['anchor'], 'block': pos['block'], 'start': pos['start'],
            'end': pos['end'], 'text': pos['text'], 'matches': pos.get('matches', 0), 'on_today': bool(card),
            **({'quote_found': pos['anchor'] in ('exact', 'normalized')} if quote else {})}


def note_reply(principal, annotation_id, body):
    """A reply to an annotation (the owner's highlight or note, or another
    note). Anchored where its parent is."""
    principal.need('notes:write')
    body = store.text_arg(body, 'body', MAX_BODY, required=True)
    with store.tx() as cur:
        p = cur.execute('SELECT * FROM kobo_annotations WHERE id = ? AND deleted = 0', (annotation_id,)).fetchone()
        if not p:
            raise NotFound(f'no annotation {annotation_id!r}')
        pd = store.loads(p['data'], {}) or {}
        nid, data = _insert(cur, principal, p['article_id'], {
            'start': pd.get('start'), 'end': pd.get('end'), 'para': pd.get('para'), 'text': pd.get('text'),
            'note': {'type': 'text', 'text': body}, 'anchor': pd.get('anchor') or ('reply' if pd.get('start') is None else 'exact')},
            parent_id=annotation_id)
        parent_author = p['author'] or 'user'
        ev = events.emit(cur, 'annotation.created', principal.id, article_id=p['article_id'],
                         subject=f'annotation:{nid}', audience=parent_author if parent_author != 'user' else None,
                         data={'kind': 'note', 'author': principal.id, 'parent_id': annotation_id, 'note': body})
        audit.record(cur, principal, 'note.reply', 'annotation', nid, None,
                     {'article': p['article_id'], 'parent': annotation_id, 'note': body}, ev)
        card = surface.note_written(cur, principal, nid)
    return {'id': nid, 'parent_id': annotation_id, 'article': p['article_id'], 'on_today': bool(card)}


def note_edit(principal, annotation_id, body=None, withdraw=False):
    """Edit or withdraw one of this agent's own notes. Never the owner's."""
    principal.need('notes:write')
    body = store.text_arg(body, 'body', MAX_BODY)
    with store.tx() as cur:
        r = cur.execute('SELECT * FROM kobo_annotations WHERE id = ?', (annotation_id,)).fetchone()
        if not r:
            raise NotFound(f'no annotation {annotation_id!r}')
        if (r['author'] or 'user') != principal.id:
            raise Forbidden("agents can only change their own notes; the owner's annotations are never altered")
        d = store.loads(r['data'], {}) or {}
        before = {'data': r['data'], 'deleted': r['deleted']}
        if withdraw:
            cur.execute('UPDATE kobo_annotations SET deleted = 1, updated_at = ? WHERE id = ?', (store.now(), annotation_id))
            surface.note_withdrawn(cur, principal.id, annotation_id)
        elif body:
            d['note'] = {'type': 'text', 'text': body}
            cur.execute('UPDATE kobo_annotations SET data = ?, updated_at = ? WHERE id = ?',
                        (store.dumps(d), store.now(), annotation_id))
        else:
            raise Invalid('give a new body, or withdraw: true')
        audit.record(cur, principal, 'note.edit', 'annotation', annotation_id, before,
                     {'withdrawn': bool(withdraw), 'note': body}, None)
    return {'id': annotation_id, 'withdrawn': bool(withdraw)}


@audit.undoable('note.add')
@audit.undoable('note.reply')
def _undo_note(cur, entry):
    cur.execute('UPDATE kobo_annotations SET deleted = 1, updated_at = ? WHERE id = ?', (store.now(), entry['target_id']))
    return {'removed': entry['target_id']}


@audit.undoable('note.edit')
def _undo_edit(cur, entry):
    b = entry['before'] or {}
    cur.execute('UPDATE kobo_annotations SET data = ?, deleted = ?, updated_at = ? WHERE id = ?',
                (b.get('data'), b.get('deleted') or 0, store.now(), entry['target_id']))
    return {}


# ------------------------------------------------------------------ the owner's annotations, from the device

_ASK = re.compile(r'^\s*(\?|@([A-Za-z0-9][\w.-]*))')


def _agent_for(cur, handle):
    """The agent "@handle" means: its id or name, or failing that the one
    agent whose id or name starts with it ("@grok" for "GrokBot")."""
    def norm(s):
        return re.sub(r'[^a-z0-9]+', '', (s or '').lower())
    h = norm(handle)
    if not h:
        return None
    rows = cur.execute("SELECT id, name FROM agents WHERE kind IN ('builtin', 'token', 'oauth') "
                       "AND revoked_at IS NULL").fetchall()
    for r in rows:
        if r['id'].lower() == handle.lower() or norm(r['id']) == h or norm(r['name']) == h:
            return r['id']
    starts = {r['id'] for r in rows if norm(r['id']).startswith(h) or norm(r['name']).startswith(h)}
    return starts.pop() if len(starts) == 1 else None


def ask_in(text):
    """(question, handle) if text is a note to an agent: it starts with "?" or
    "@name" (handwriting read as "@ name" counts too), else None."""
    t = re.sub(r'^\s*@\s+(?=[A-Za-z0-9])', '@', text or '').strip()
    m = _ASK.match(t)
    return (t, m.group(2)) if m else None


def instant_sender(cur, article_id):
    """The agent that sent this document, when it is an instant and the sender
    can still be written to (else None): a note the owner writes on an instant
    is addressed to it. The ask reaches the sender as any ask does; its reply
    (note_reply) comes back as a quote card, as every reply to the owner does."""
    if not article_id:
        return None
    r = cur.execute('SELECT added_by FROM articles WHERE id = ? AND COALESCE(instant, 0) = 1',
                    (article_id,)).fetchone()
    by = r['added_by'] if r else None
    if not by or by in ('user', 'me', 'owner'):
        return None
    return by if _agent_for(cur, by) else None


def emit_ask(cur, subject, question, handle, article=None, **data):
    """An "ask" event, once per subject and question."""
    seen = cur.execute("SELECT data FROM events WHERE kind = 'ask' AND subject = ? ORDER BY id DESC LIMIT 1",
                       (subject,)).fetchone()
    if seen and (store.loads(seen['data'], {}) or {}).get('question') == question:
        return False
    target = _agent_for(cur, handle) if handle else None
    events.emit(cur, 'ask', 'user', article_id=article, subject=subject, audience=target,
                data={'question': question, 'to': target or handle or None,
                      **{k: v for k, v in data.items() if v is not None}})
    return True


def observe_owner(cur, kind, obj, op_name, parent_id=None):
    """Called inside the device push transaction for every annotation the
    owner creates or changes: emits annotation.created (and ask)."""
    article = obj.get('article')
    note = obj.get('note')
    note_text = note.get('text') if isinstance(note, dict) and note.get('type') == 'text' else None
    aid = obj.get('id')
    if op_name in ('add', 'add-margin', 'add-ponder-ink', 'reply'):
        data = {'kind': kind, 'author': 'user', 'block': obj.get('para'), 'start': obj.get('start'),
                'end': obj.get('end'), 'text': obj.get('text'), 'note': note_text, 'color': obj.get('color')}
        if parent_id:
            data['parent_id'] = parent_id
        audience = None
        if parent_id:
            p = cur.execute('SELECT author FROM kobo_annotations WHERE id = ?', (parent_id,)).fetchone()
            audience = p['author'] if p and p['author'] and p['author'] != 'user' else None
        events.emit(cur, 'annotation.created', 'user', article_id=article, subject=f'annotation:{aid}',
                    audience=audience, data={k: v for k, v in data.items() if v is not None})
    if note_text and _ASK.match(note_text):
        m = _ASK.match(note_text)
        emit_ask(cur, f'annotation:{aid}', note_text, m.group(2), article=article, annotation_id=aid,
                 passage=obj.get('text'), block=obj.get('para'), start=obj.get('start'), end=obj.get('end'))
    elif note_text and note_text.strip():
        # a note back on an instant is for whoever sent it: no "@name" needed
        sender = instant_sender(cur, article)
        if sender:
            emit_ask(cur, f'annotation:{aid}', note_text.strip(), sender, article=article, annotation_id=aid,
                     passage=obj.get('text'), block=obj.get('para'), start=obj.get('start'), end=obj.get('end'),
                     instant=True)
