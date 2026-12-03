"""AGENT-04: an agent's reply to the owner, or a note behind where they have
read, goes on Today so it is not missed."""

from pkm import annotations, cards, store

from conftest import BOOK, FOXES, make_agent, push


def _card(agent_id, key):
    return next((c for c in cards.feed() if c['agent'] == agent_id and c['key'] == key), None)


def _tidy(agent_id):
    """Other tests count the feed's eight places: leave none taken."""
    with store.tx() as cur:
        cur.execute('UPDATE cards SET removed_at = ? WHERE agent = ?', (store.now(), agent_id))


def _state(agent_id, key):
    with store.read() as cur:
        r = cur.execute('SELECT state, removed_at FROM cards WHERE agent = ? AND key = ?', (agent_id, key)).fetchone()
    return r and (r['state'], r['removed_at'])


def test_a_reply_to_the_owners_highlight_lands_on_today(app_module, client, device_headers):
    _, p = make_agent('Replier', scopes=('read', 'notes:write'))      # no feed:write needed
    push(client, device_headers, [{'id': 'sf-1', 'op': 'add', 'highlight': {
        'id': 'hl-sf-1', 'article': FOXES, 'start': 1, 'end': 3, 'text': 'quick brown fox',
        'note': {'type': 'text', 'text': 'why brown?'}}}])
    r = annotations.note_reply(p, 'hl-sf-1', 'Red foxes often look brown in winter coats.')
    assert r['on_today'] is True
    c = _card(p.id, 'note:hl-sf-1')
    assert c and c['kind'] == 'quote' and c['title'] == 'Replied to your highlight'
    b = c['body']
    assert b['text'] == 'quick brown fox' and b['yours'] == 'why brown?' and b['peek'] is True
    assert b['reply'] == 'Red foxes often look brown in winter coats.' and b['note_id'] == r['id']
    assert b['note'].startswith(p.name + ': Red foxes') and b['word'] == 1 and b['article_id'] == FOXES
    assert 'open' in c['actions'] and 'dismiss' in c['actions']

    # dismissed = seen; a second reply in the thread brings the same card back, rewritten
    with store.tx() as cur:
        cards.act(cur, c['id'], 'dismiss')
    assert _card(p.id, 'note:hl-sf-1') is None
    r2 = annotations.note_reply(p, r['id'], 'And grey in some lights.')
    c2 = _card(p.id, 'note:hl-sf-1')
    assert c2['id'] == c['id'] and c2['body']['reply'] == 'And grey in some lights.'
    assert c2['title'] == 'Replied to your highlight'
    assert c2['body']['yours'] == 'why brown?'

    # the owner answering in the thread is "seen" too
    push(client, device_headers, [{'id': 'sf-2', 'op': 'reply', 'data': {'id': 'r-sf-2', 'parent': r2['id'], 'text': 'ok'}}])
    assert _state(p.id, 'note:hl-sf-1')[0] == 'done'
    # and the agent answering that reply surfaces again, as an answer to the owner
    annotations.note_reply(p, 'r-sf-2', 'Glad it helped.')
    c3 = _card(p.id, 'note:hl-sf-1')
    assert c3 and c3['title'] == 'Answered you' and c3['body']['yours'] == 'ok'
    _tidy(p.id)


def test_notes_ahead_of_the_owner_wait_and_behind_surface(app_module):
    _, p = make_agent('Annotator', scopes=('read', 'notes:write'))
    with store.tx() as cur:
        cur.execute('DELETE FROM kobo_progress WHERE article_id = ?', (BOOK,))
        cur.execute("INSERT INTO kobo_progress (article_id, block, finished) VALUES (?, 5, 0)", (BOOK,))
    ahead = annotations.note_add(p, BOOK, 'Watch the river here.', block=9)
    assert ahead['on_today'] is False and _card(p.id, f'notes:{BOOK}') is None
    behind = annotations.note_add(p, BOOK, 'This stone comes back later.', block=2)
    assert behind['on_today'] is True
    key = f'notes:{BOOK}'
    c = _card(p.id, key)
    assert c['title'] == 'A note on a page you have read' and c['body']['block'] == 2 and 'yours' not in c['body']
    second = annotations.note_add(p, BOOK, 'And here the weather turns.', block=3)
    c2 = _card(p.id, key)
    assert c2['id'] == c['id'] and c2['title'] == '2 notes on pages you have read'
    assert c2['body']['note_id'] == second['id']

    # withdrawing the note shown takes the card with it
    annotations.note_edit(p, second['id'], withdraw=True)
    assert _state(p.id, key)[1] is not None

    # a finished document: anywhere in it
    with store.tx() as cur:
        cur.execute('UPDATE kobo_progress SET finished = 1 WHERE article_id = ?', (BOOK,))
    late = annotations.note_add(p, BOOK, 'A last thought.', block=20)
    assert _card(p.id, key)['title'] == 'A note on a document you finished' and _card(p.id, key)['body']['note_id'] == late['id']
    with store.tx() as cur:
        cur.execute('DELETE FROM kobo_progress WHERE article_id = ?', (BOOK,))
    _tidy(p.id)


def test_agents_replying_to_each_other_stay_off_today(app_module):
    _, a = make_agent('First', scopes=('read', 'notes:write'))
    _, b = make_agent('Second', scopes=('read', 'notes:write'))
    with store.tx() as cur:
        cur.execute('DELETE FROM kobo_progress WHERE article_id = ?', (FOXES,))
    n = annotations.note_add(a, FOXES, 'A thought', quote='lazy dog')
    assert n['on_today'] is False
    r = annotations.note_reply(b, n['id'], 'Agreed')
    assert r['on_today'] is False and _card(b.id, f'note:{n["id"]}') is None and _card(a.id, f'notes:{FOXES}') is None
