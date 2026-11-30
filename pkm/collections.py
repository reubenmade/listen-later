"""Collections: named, ordered groups of documents. The curator's threads are
collections of kind "thread"; an agent can make reading lists ("list") and
projects ("project"). An agent changes only the collections it owns.

    {id, name, description, kind, owner, pinned, position, updated_at,
     items: [{article_id, position, note}]}

Ids: the curator's threads keep their historic slugs (the device has them);
every other collection is "<owner>/<slug>" so agents never collide.
"""

import re

from . import audit, events, store
from .store import Forbidden, Invalid, NotFound

KINDS = ('thread', 'list', 'project')
MAX_ITEMS = 200
MAX_PER_OWNER = 100


def _slug(s):
    return re.sub(r'[^a-z0-9]+', '-', (s or '').lower()).strip('-')[:40]


def _items(cur, cid):
    return [{'article_id': r['article_id'], 'position': r['position'], 'note': r['note'] or ''}
            for r in cur.execute('SELECT * FROM collection_items WHERE collection_id = ? ORDER BY position, rowid',
                                 (cid,)).fetchall()]


def _view(cur, r, with_items=True):
    d = {k: r[k] for k in ('id', 'name', 'description', 'kind', 'owner', 'position', 'updated_at')}
    d['pinned'] = bool(r['pinned'])
    if with_items:
        d['items'] = _items(cur, r['id'])
    return d


def list_(principal, owner=None, kind=None, include_items=True):
    principal.need('read')
    where, args = ['deleted_at IS NULL'], []
    if owner:
        where.append('owner = ?')
        args.append(owner)
    if kind:
        where.append('kind = ?')
        args.append(kind)
    with store.read() as cur:
        rows = cur.execute(f'''SELECT * FROM collections WHERE {' AND '.join(where)}
                               ORDER BY pinned DESC, owner, position, name''', args).fetchall()
        return {'collections': [_view(cur, r, include_items) for r in rows]}


def get(principal, cid):
    principal.need('read')
    with store.read() as cur:
        r = cur.execute('SELECT * FROM collections WHERE id = ? AND deleted_at IS NULL', (cid,)).fetchone()
        if not r:
            raise NotFound(f'no collection {cid!r}')
        return _view(cur, r)


def _own(cur, principal, cid):
    r = cur.execute('SELECT * FROM collections WHERE id = ?', (cid,)).fetchone()
    if r and r['owner'] != principal.id:
        raise Forbidden(f'collection {cid!r} belongs to {r["owner"]}; agents change only their own collections')
    return r


def _resolve_id(principal, cid=None, name=None):
    if cid:
        if principal.id == 'curator' or cid.startswith(principal.id + '/'):
            return cid
        if '/' in cid:
            raise Forbidden(f'collection {cid!r} belongs to another agent; agents change only their own collections')
        return f'{principal.id}/{_slug(cid) or "collection"}'
    if not name:
        raise Invalid('give an id or a name')
    s = _slug(name) or 'collection'
    return s if principal.id == 'curator' else f'{principal.id}/{s}'


def upsert(principal, id=None, name=None, description=None, kind=None, pinned=None, position=None, cur=None):
    """Create or change a collection this agent owns. Returns it."""
    principal.need('organise')
    name = store.text_arg(name, 'name', 80)
    description = store.text_arg(description, 'description', 500)
    if kind is not None and kind not in KINDS:
        raise Invalid(f'kind must be one of {", ".join(KINDS)}')
    cid = _resolve_id(principal, id, name)
    now = store.now()
    with store.using(cur) as cur:
        r = _own(cur, principal, cid)
        if r is None:
            if not name:
                raise Invalid('a new collection needs a name')
            n = cur.execute('SELECT COUNT(*) FROM collections WHERE owner = ? AND deleted_at IS NULL',
                            (principal.id,)).fetchone()[0]
            if n >= MAX_PER_OWNER:
                raise Invalid(f'an agent can keep at most {MAX_PER_OWNER} collections')
            cur.execute('''INSERT INTO collections (id, name, description, kind, owner, pinned, position, created_at, updated_at)
                           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)''',
                        (cid, name, description or '', kind or 'list', principal.id, 1 if pinned else 0,
                         int(position or 0), now, now))
            before = None
        else:
            before = {k: r[k] for k in ('name', 'description', 'kind', 'pinned', 'position', 'deleted_at')}
            cur.execute('''UPDATE collections SET name = ?, description = ?, kind = ?, pinned = ?, position = ?,
                           updated_at = ?, deleted_at = NULL WHERE id = ?''',
                        (name or r['name'], r['description'] if description is None else description,
                         kind or r['kind'], r['pinned'] if pinned is None else (1 if pinned else 0),
                         r['position'] if position is None else int(position), now, cid))
        r2 = cur.execute('SELECT * FROM collections WHERE id = ?', (cid,)).fetchone()
        after = {k: r2[k] for k in ('name', 'description', 'kind', 'pinned', 'position', 'deleted_at')}
        if before != after:
            ev = events.emit(cur, 'collection.changed', principal.id, subject=f'collection:{cid}',
                             data={'id': cid, 'change': 'created' if before is None else 'updated', 'name': after['name']})
            audit.record(cur, principal, 'collection.upsert', 'collection', cid, before, after, ev)
        return _view(cur, r2)


def set_items(principal, cid, items, mode='replace', cur=None):
    """items: [article_id | {article_id, note}]. mode: replace (the new order),
    append (add to the end, skipping ones present) or remove."""
    principal.need('organise')
    if mode not in ('replace', 'append', 'remove'):
        raise Invalid('mode must be replace, append or remove')
    if not isinstance(items, list):
        raise Invalid('items must be a list')
    clean = []
    for it in items:
        if isinstance(it, str):
            it = {'article_id': it}
        if not isinstance(it, dict) or not isinstance(it.get('article_id'), str):
            raise Invalid('each item is an article id or {"article_id": ..., "note": ...}')
        clean.append({'article_id': it['article_id'], 'note': store.text_arg(it.get('note'), 'note', 300) or ''})
    now = store.now()
    with store.using(cur) as cur:
        r = _own(cur, principal, cid)
        if r is None or r['deleted_at']:
            raise NotFound(f'no collection {cid!r} (create it with collection_upsert first)')
        known = {x['id'] for x in cur.execute('SELECT id FROM articles').fetchall()}
        unknown = [c['article_id'] for c in clean if c['article_id'] not in known]
        if unknown:
            raise Invalid(f'unknown document id(s): {", ".join(unknown[:5])}')
        before = _items(cur, cid)
        current = [dict(x) for x in before]
        if mode == 'replace':
            seen, new = set(), []
            for c in clean:
                if c['article_id'] not in seen:
                    seen.add(c['article_id'])
                    new.append(c)
        elif mode == 'append':
            have = {x['article_id'] for x in current}
            new = current + [c for c in clean if c['article_id'] not in have]
        else:
            drop = {c['article_id'] for c in clean}
            new = [x for x in current if x['article_id'] not in drop]
        if len(new) > MAX_ITEMS:
            raise Invalid(f'a collection holds at most {MAX_ITEMS} documents')
        _write_items(cur, cid, new, principal.id, now)
        cur.execute('UPDATE collections SET updated_at = ? WHERE id = ?', (now, cid))
        after = _items(cur, cid)
        if [(x['article_id'], x['note']) for x in before] != [(x['article_id'], x['note']) for x in after]:
            ev = events.emit(cur, 'collection.changed', principal.id, subject=f'collection:{cid}',
                             data={'id': cid, 'change': 'items', 'count': len(after)})
            audit.record(cur, principal, 'collection.items', 'collection', cid, before, after, ev)
        return {'id': cid, 'items': after}


def _write_items(cur, cid, items, by, now):
    old = {r['article_id']: r for r in cur.execute('SELECT * FROM collection_items WHERE collection_id = ?', (cid,))}
    cur.execute('DELETE FROM collection_items WHERE collection_id = ?', (cid,))  # membership rows, not documents
    for i, it in enumerate(items):
        o = old.get(it['article_id'])
        cur.execute('''INSERT INTO collection_items (collection_id, article_id, position, note, added_by, added_at)
                       VALUES (?, ?, ?, ?, ?, ?)''',
                    (cid, it['article_id'], i, it.get('note') or '', o['added_by'] if o else by,
                     o['added_at'] if o else now))


def remove(principal, cid, cur=None):
    """Soft-delete a collection this agent owns (undo brings it back)."""
    principal.need('organise')
    with store.using(cur) as cur:
        r = _own(cur, principal, cid)
        if r is None or r['deleted_at']:
            raise NotFound(f'no collection {cid!r}')
        cur.execute('UPDATE collections SET deleted_at = ?, updated_at = ? WHERE id = ?', (store.now(), store.now(), cid))
        ev = events.emit(cur, 'collection.changed', principal.id, subject=f'collection:{cid}',
                         data={'id': cid, 'change': 'removed'})
        audit.record(cur, principal, 'collection.remove', 'collection', cid, {'deleted_at': None}, {'deleted_at': 'now'}, ev)
    return {'id': cid, 'removed': True}


@audit.undoable('collection.upsert')
def _undo_upsert(cur, e):
    b = e['before']
    if b is None:
        cur.execute('UPDATE collections SET deleted_at = ? WHERE id = ?', (store.now(), e['target_id']))
    else:
        cur.execute('''UPDATE collections SET name = ?, description = ?, kind = ?, pinned = ?, position = ?,
                       deleted_at = ? WHERE id = ?''',
                    (b['name'], b['description'], b['kind'], b['pinned'], b['position'], b['deleted_at'], e['target_id']))
    return {}


@audit.undoable('collection.items')
def _undo_items(cur, e):
    _write_items(cur, e['target_id'], e['before'] or [], 'user', store.now())
    return {}


@audit.undoable('collection.remove')
def _undo_remove(cur, e):
    cur.execute('UPDATE collections SET deleted_at = NULL WHERE id = ?', (e['target_id'],))
    return {}


# ------------------------------------------------------------------ the device's view

def curator_threads():
    """The curator's threads exactly as the device has always had them:
    [{id, name, summary, members}] in order."""
    with store.read() as cur:
        rows = cur.execute('''SELECT * FROM collections WHERE owner = 'curator' AND kind = 'thread'
                              AND deleted_at IS NULL ORDER BY position, name''').fetchall()
        return [{'id': r['id'], 'name': r['name'], 'summary': r['description'] or '',
                 'members': [i['article_id'] for i in _items(cur, r['id'])]} for r in rows]


def for_device():
    """Every live collection, compact (additive `collections` in the sync)."""
    with store.read() as cur:
        rows = cur.execute('''SELECT * FROM collections WHERE deleted_at IS NULL
                              ORDER BY pinned DESC, owner, position, name''').fetchall()
        return [{'id': r['id'], 'name': r['name'], 'description': r['description'] or '', 'kind': r['kind'],
                 'owner': r['owner'], 'pinned': bool(r['pinned']),
                 'ids': [i['article_id'] for i in _items(cur, r['id'])]} for r in rows]
