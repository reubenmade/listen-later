"""The one append-only event log. Agents learn what happened by polling it
with a cursor (the event id, strictly increasing).

A row: {id, ts, kind, actor, article_id, subject, audience, data}. `audience`
names the agent an event most concerns (the owner of a card that was
answered, the agent that sent a document that expired), so an agent can ask
for "what concerns me" without reading everything. Rows are never updated
or deleted, which is also what a webhook sender would need later.

Kinds (dotted; filter by prefix with "card." etc.):

    reading.open | reading.finish | reading.session | reading.keep |
    reading.drop | reading.<other>        device engagement (mirrors kobo_events)
    annotation.created                    highlight / note / ink / reply
    ask                                   a user note starting "?" or "@agent"
    card.checked | card.unchecked | card.dismissed | card.done | card.answered
    card.upserted | card.removed
    document.added | document.updated | document.expiry_set |
    document.expired | document.kept | document.restored | document.archived
    instant.extended | instant.saved | instant.archived
                                          the owner's choice at the end of an instant,
                                          from the device (data: life, expires_at)
    instant.state                         the owner changed a reactive instant's inputs (data: rev,
                                          changed {name: {from, to, label}}, device); read it with reactive_state
    collection.changed | suggestions.set | archive.proposed | archive.resolved
    agent.created | agent.revoked | audit.undone
"""

from . import store
from .store import Invalid

MAX_LIMIT = 500


def emit(cur, kind, actor, article_id=None, subject=None, data=None, audience=None, ts=None):
    cur.execute('''INSERT INTO events (ts, kind, actor, article_id, subject, audience, data)
                   VALUES (?, ?, ?, ?, ?, ?, ?)''',
                (ts or store.now(), kind, actor, article_id, subject, audience, store.dumps(data or {})))
    return cur.lastrowid


def mirror_device(cur):
    """Copy device events (kobo_events, still written by the push endpoint
    exactly as before) into the log. Incremental and idempotent: the
    legacy_id unique index makes a second run a no-op."""
    cur.execute('SELECT COALESCE(MAX(legacy_id), 0) FROM events')
    after = cur.fetchone()[0]
    rows = cur.execute('SELECT id, type, article_id, ts, data, device, received_at FROM kobo_events '
                       'WHERE id > ? ORDER BY id', (after,)).fetchall()
    for r in rows:
        inner = store.loads(r[4], {}) or {}
        data = {'type': r[1], 'device': r[5], 'client_ts': r[3]}
        if inner:
            data['data'] = inner
        try:
            ts = store.parse_time(r[6]) if r[6] else None
        except Invalid:
            ts = None
        audience = None
        if r[1] in ('keep', 'drop', 'finish', 'open', 'reflect') and r[2]:
            a = cur.execute('SELECT added_by FROM articles WHERE id = ?', (r[2],)).fetchone()
            audience = a[0] if a and a[0] and a[0] != 'user' else None
        cur.execute('''INSERT OR IGNORE INTO events (ts, kind, actor, article_id, audience, data, legacy_id)
                       VALUES (?, ?, 'kobo', ?, ?, ?, ?)''',
                    (ts or store.now(), 'reading.' + (r[1] or 'unknown'), r[2], audience, store.dumps(data), r[0]))
    return len(rows)


def _row(r):
    return {'id': r['id'], 'ts': r['ts'], 'kind': r['kind'], 'actor': r['actor'], 'article_id': r['article_id'],
            'subject': r['subject'], 'audience': r['audience'], 'data': store.loads(r['data'], {})}


def since(principal, cursor=0, kinds=None, limit=100, mine=False):
    """Events after `cursor`, oldest first. kinds: list of exact kinds or
    prefixes ending in '.' ("card." matches every card event)."""
    principal.need('read')
    try:
        cursor = int(cursor or 0)
    except (TypeError, ValueError):
        raise Invalid('cursor must be an integer (the next_cursor of a previous call, or 0)')
    try:
        limit = max(1, min(int(limit or 100), MAX_LIMIT))
    except (TypeError, ValueError):
        raise Invalid('limit must be an integer')
    if isinstance(kinds, str):
        kinds = [k for k in kinds.replace(',', ' ').split() if k]
    where, args = ['id > ?'], [cursor]
    if kinds:
        ors = []
        for k in kinds:
            if k.endswith('.'):
                ors.append('kind LIKE ?')
                args.append(k + '%')
            else:
                ors.append('kind = ?')
                args.append(k)
        where.append('(' + ' OR '.join(ors) + ')')
    if mine:
        where.append('(audience = ? OR actor = ?)')
        args += [principal.id, principal.id]
    with store.read() as cur:
        # the head first: everything up to it has been looked at, so a filtered
        # poll can move its cursor past events it did not want
        head = cur.execute('SELECT COALESCE(MAX(id), 0) FROM events').fetchone()[0]
        rows = cur.execute(f'SELECT * FROM events WHERE {" AND ".join(where)} AND id <= ? ORDER BY id LIMIT ?',
                           args + [head, limit + 1]).fetchall()
    more = len(rows) > limit
    out = [_row(r) for r in rows[:limit]]
    nxt = out[-1]['id'] if more else max(cursor, head)
    return {'events': out, 'next_cursor': nxt, 'has_more': more}
