"""Bringing agents' notes to the owner's attention (AGENT-04).

A note an agent leaves where the owner will not page past it again is a
note never read: a reply to a highlight they made (they have read past it,
by definition), a note on a passage behind their reading position, or on a
document they have finished or archived. Each of those puts a `quote` card
on Today under the agent's name: the passage, the owner's own note when the
agent is answering one, and what the agent wrote, so it can be read where it
lands, archived document or not. A tap looks at the place (a peek: nothing
counts as reading); dismissing the card, or replying in the thread, is
"seen".

One card per thread (key `note:<root annotation id>`): a second reply in the
same thread rewrites that card and brings it back if it was put away. An
agent's own notes share one card per document (key `notes:<document id>`),
showing the latest and counting the rest ("3 notes on pages you have read"). The
server writes the card on the agent's behalf, so the agent needs no
`feed:write` and its own card limit is not spent. A note on a passage still
ahead of the owner is not surfaced: they will come to it.

Body, beyond FEED-06's `{article_id, text, note, block}` (which is all an
older client reads): `reply` (the agent's words, whole), `yours` (the
owner's note it answers, when there is one), `note_id` (the agent's note, to
open), `peek: true` (look, don't read).
"""

import uuid

from . import events, store

PRIORITY = 65            # above an agent's default 50, below a pinned brief
PASSAGE_MAX = 400
NOTE_MAX = 200
REPLY_MAX = 1200


def _note_text(cur, row):
    """The owner's words on an annotation: the typed note, or the
    handwriting as the server read it."""
    d = store.loads(row['data'], {}) or {}
    n = d.get('note')
    if isinstance(n, dict):
        t = (n.get('text') or '').strip()
        if not t:
            t = ' '.join((b.get('text') or '').strip() for b in n.get('blocks') or []
                         if isinstance(b, dict) and b.get('t') == 'text').strip()
        if t:
            return t
    elif isinstance(n, str) and n.strip():
        return n.strip()
    for key in ('note:' + row['id'], 'ink:' + row['id']):
        r = cur.execute('SELECT data FROM ink_readings WHERE key = ?', (key,)).fetchone()
        rd = store.loads(r['data'], {}) if r and r['data'] else None
        if rd and (rd.get('transcript') or '').strip():
            return rd['transcript'].strip()
    return ''


def _thread(cur, row):
    """The rows from the thread's root down to `row`."""
    chain, seen = [row], {row['id']}
    while chain[0]['parent_id'] and len(chain) < 50:
        p = cur.execute('SELECT * FROM kobo_annotations WHERE id = ?', (chain[0]['parent_id'],)).fetchone()
        if not p or p['id'] in seen:
            break
        seen.add(p['id'])
        chain.insert(0, p)
    return chain


def _behind(cur, article_id, block):
    """Has the owner already gone past this place (or put the document away)?"""
    a = cur.execute('SELECT archived FROM articles WHERE id = ?', (article_id,)).fetchone()
    if a and a['archived']:
        return 'archived'
    pr = cur.execute('SELECT block, finished FROM kobo_progress WHERE article_id = ?', (article_id,)).fetchone()
    if pr and pr['finished']:
        return 'finished'
    if pr and block is not None and pr['block'] is not None and block < pr['block']:
        return 'read'
    return None


def _clip(s, n):
    s = ' '.join((s or '').split())
    return s if len(s) <= n else s[:n - 1].rstrip() + '…'


def _write(cur, agent_id, key, title, body):
    now = store.now()
    actions = ['open', 'done', 'dismiss']
    old = cur.execute('SELECT id FROM cards WHERE agent = ? AND key = ?', (agent_id, key)).fetchone()
    text = body['note']
    if old is None:
        cid = 'c-' + uuid.uuid4().hex[:12]
        cur.execute('''INSERT INTO cards (id, agent, key, kind, title, text, body, priority, pinned, state, actions,
                                          created_at, updated_at)
                       VALUES (?, ?, ?, 'quote', ?, ?, ?, ?, 0, 'active', ?, ?, ?)''',
                    (cid, agent_id, key, title, text, store.dumps(body), PRIORITY, store.dumps(actions), now, now))
    else:
        cid = old['id']
        cur.execute('''UPDATE cards SET kind = 'quote', title = ?, text = ?, body = ?, priority = ?, state = 'active',
                       actions = ?, response = NULL, removed_at = NULL, updated_at = ? WHERE id = ?''',
                    (title, text, store.dumps(body), PRIORITY, store.dumps(actions), now, cid))
    events.emit(cur, 'card.upserted', agent_id, subject=f'card:{cid}', article_id=body['article_id'],
                data={'key': key, 'kind': 'quote', 'created': old is None, 'state': 'active', 'surfaced': True})
    return cid


def note_written(cur, principal, nid):
    """Called in the transaction that stored an agent's note or reply `nid`.
    Returns the card id when it put one on Today, else None."""
    row = cur.execute('SELECT * FROM kobo_annotations WHERE id = ?', (nid,)).fetchone()
    if not row:
        return None
    d = store.loads(row['data'], {}) or {}
    chain = _thread(cur, row)
    root = chain[0]
    owners = [r for r in chain[:-1] if (r['author'] or 'user') == 'user']
    if row['parent_id']:
        if not owners:
            return None              # agents talking among themselves
        last = owners[-1]            # what of the owner's is being answered
        title = ('Answered you' if last['kind'] == 'note' else
                 'Replied to your ' + {'highlight': 'highlight', 'margin': 'writing'}.get(last['kind'], 'note'))
        yours = _note_text(cur, owners[-1])
    else:
        why = _behind(cur, row['article_id'], d.get('para'))
        if not why:
            return None              # ahead of the owner: they will come to it
        # one card per document for an agent's own notes, so annotating a
        # finished book is one card saying how many, not one card each
        prev = cur.execute("SELECT state, body FROM cards WHERE agent = ? AND key = ? AND removed_at IS NULL",
                           (principal.id, f'notes:{row["article_id"]}'[:64])).fetchone()
        count = 1
        if prev and prev['state'] == 'active':
            count = int((store.loads(prev['body'], {}) or {}).get('count') or 1) + 1
        where = {'archived': 'a document you archived', 'finished': 'a document you finished',
                 'read': 'a page you have read' if count == 1 else 'pages you have read'}[why]
        title = f'A note on {where}' if count == 1 else f'{count} notes on {where}'
        yours = ''
    words = ((d.get('note') or {}).get('text') or '').strip()
    passage = (d.get('text') or '').strip()
    if not passage:
        rd = store.loads(root['data'], {}) or {}
        passage = (rd.get('text') or '').strip()
    body = {'article_id': row['article_id'], 'text': _clip(passage or words, PASSAGE_MAX),
            'note': _clip(f'{principal.name}: {words}', NOTE_MAX), 'reply': words[:REPLY_MAX],
            'note_id': nid, 'peek': True}
    if yours:
        body['yours'] = _clip(yours, NOTE_MAX)
    if not row['parent_id']:
        body['count'] = count
    if d.get('para') is not None:
        body['block'] = d['para']
    if isinstance(d.get('start'), int):
        body['word'] = d['start']
    key = f'note:{root["id"]}' if row['parent_id'] else f'notes:{row["article_id"]}'
    return _write(cur, principal.id, key[:64], title, body)


def owner_replied(cur, parent_id):
    """The owner answered in a thread: its card has done its job."""
    p = cur.execute('SELECT * FROM kobo_annotations WHERE id = ?', (parent_id,)).fetchone()
    if not p:
        return
    root = _thread(cur, p)[0]
    cur.execute('''UPDATE cards SET state = 'done', acted_at = ? WHERE key = ? AND state = 'active'
                   AND json_extract(body, '$.peek') = 1''', (store.now(), f'note:{root["id"]}'[:64]))


def note_withdrawn(cur, agent_id, nid):
    """An agent took its note back: so goes the card that showed it."""
    cur.execute('''UPDATE cards SET removed_at = ?, updated_at = ? WHERE agent = ? AND removed_at IS NULL
                   AND json_extract(body, '$.note_id') = ?''', (store.now(), store.now(), agent_id, nid))
