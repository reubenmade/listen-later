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

from . import anchoring, audit, events, store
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


def list_(principal, article_id=None, author=None, since=None, limit=100):
    """Annotations, newest first. author: 'user', an agent id, or None for all."""
    principal.need('read')
    try:
        limit = max(1, min(int(limit or 100), 500))
    except (TypeError, ValueError):
        raise Invalid('limit must be an integer')
    where, args = ["deleted = 0", "kind != 'layout'"], []
    if article_id:
        where.append('article_id = ?')
        args.append(article_id)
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
        titles = {}
        ids = {r['article_id'] for r in rows}
        for r in cur.execute('SELECT id, title FROM articles').fetchall():
            if r['id'] in ids:
                titles[r['id']] = r['title']
    out = []
    for r in rows:
        d = _out(r)
        d['title'] = titles.get(r['article_id'])
        out.append(d)
    return {'annotations': out}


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
    return {'id': nid, 'article': article_id, 'anchor': pos['anchor'], 'block': pos['block'], 'start': pos['start'],
            'end': pos['end'], 'text': pos['text'], 'matches': pos.get('matches', 0),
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
    return {'id': nid, 'parent_id': annotation_id, 'article': p['article_id']}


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
    h = handle.lower()
    for r in cur.execute("SELECT id, name FROM agents WHERE kind IN ('builtin', 'token', 'oauth') AND revoked_at IS NULL"):
        if r['id'].lower() == h or re.sub(r'[^a-z0-9]+', '', (r['name'] or '').lower()) == re.sub(r'[^a-z0-9]+', '', h):
            return r['id']
    return None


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
    if note_text:
        m = _ASK.match(note_text)
        if m:
            seen = cur.execute("SELECT data FROM events WHERE kind = 'ask' AND subject = ? ORDER BY id DESC LIMIT 1",
                               (f'annotation:{aid}',)).fetchone()
            if not seen or (store.loads(seen['data'], {}) or {}).get('question') != note_text:
                target = _agent_for(cur, m.group(2)) if m.group(2) else None
                events.emit(cur, 'ask', 'user', article_id=article, subject=f'annotation:{aid}', audience=target,
                            data={'question': note_text, 'to': target or (m.group(2) if m.group(2) else None),
                                  'annotation_id': aid, 'passage': obj.get('text'), 'block': obj.get('para'),
                                  'start': obj.get('start'), 'end': obj.get('end')})
