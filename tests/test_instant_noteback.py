"""A note back: whatever the owner writes on an instant (typed or by pen) is an
"ask" to the agent that sent it, with no "@name" needed; its reply comes back
as a quote card, as every reply to the owner does."""

import secrets

from pkm import annotations, documents, ink, store, tools

from conftest import make_agent, push


def _instant(p, **kw):
    body = f'Pre-call card {secrets.token_hex(8)}. ' * 15
    args = dict(text=body, title='Card ' + secrets.token_hex(3), instant=True)
    args.update(kw)
    return tools.call(p, 'document_add', args)


def _asks_on(aid):
    with store.read() as cur:
        rows = cur.execute("SELECT subject, audience, data FROM events WHERE kind = 'ask' AND article_id = ? ORDER BY id",
                           (aid,)).fetchall()
    return [(r['subject'], r['audience'], store.loads(r['data'], {})) for r in rows]


def _note(client, headers, aid, hid, text):
    note = {'type': 'text', 'text': text}
    r = push(client, headers, [{'id': 'op-' + hid, 'op': 'add', 'highlight': {
        'id': hid, 'article': aid, 'start': 0, 'end': 2, 'text': 'Pre-call', 'color': 'yellow', 'note': note,
        'created_at': '2026-12-19T09:00:00Z'}}])
    assert not r.get('failed'), r


def test_a_note_on_an_instant_is_an_ask_to_its_sender(app_module, agent, client, device_headers):
    _, p = agent
    d = _instant(p)
    _note(client, device_headers, d['id'], 'hl-nb-' + d['id'], 'Too long, give me the short version')
    [(sub, aud, data)] = _asks_on(d['id'])
    assert aud == p.id and data['instant'] is True and data['to'] == p.id
    assert data['question'] == 'Too long, give me the short version' and data['passage'] == 'Pre-call'
    heard = tools.call(p, 'events_since', {'kinds': ['ask'], 'mine': True})['events']
    assert any(e['subject'] == sub for e in heard)


def test_a_note_on_an_ordinary_document_is_not_an_ask(app_module, agent, client, device_headers):
    _, p = agent
    d = documents.add(p, text=f'plain doc {secrets.token_hex(8)}. ' * 20, title='plain')
    _note(client, device_headers, d['id'], 'hl-plain-' + d['id'], 'just thinking aloud')
    assert _asks_on(d['id']) == []


def test_an_explicit_name_on_an_instant_still_goes_there(app_module, agent, client, device_headers):
    _, p = agent
    _, other = make_agent('Otherbot Quill')
    d = _instant(p)
    _note(client, device_headers, d['id'], 'hl-nb2-' + d['id'], '@otherbot what do you think?')
    [(sub, aud, data)] = _asks_on(d['id'])
    assert aud == other.id and not data.get('instant')


def test_an_instant_whose_sender_is_gone_makes_no_ask(app_module, agent, client, device_headers):
    _, p = agent
    d = _instant(p)
    with store.tx() as cur:
        cur.execute("UPDATE articles SET added_by = 'ghost-agent' WHERE id = ?", (d['id'],))
    _note(client, device_headers, d['id'], 'hl-nb3-' + d['id'], 'anyone there?')
    assert _asks_on(d['id']) == []


def test_a_pen_note_on_an_instant_is_an_ask_to_its_sender(app_module, agent, client, device_headers, monkeypatch):
    _, p = agent
    d = _instant(p)
    strokes = [[[10, 10], [80, 40], [120, 12]]]
    note = {'type': 'pen', 'text': '', 'strokes': strokes, 'blocks': [{'t': 'ink', 'strokes': strokes, 'w': 600, 'h': 60}]}
    push(client, device_headers, [{'id': 'op-pen-' + d['id'], 'op': 'add', 'highlight': {
        'id': 'hl-pen-' + d['id'], 'article': d['id'], 'start': 0, 'end': 2, 'text': 'Pre-call', 'color': 'yellow',
        'note': note, 'created_at': '2026-12-19T09:00:00Z'}}])
    assert _asks_on(d['id']) == []                         # nothing until the pen is read
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')
    monkeypatch.setattr(ink, '_ask', lambda prompt, png, timeout=None: (
        {'transcript': 'shorter please', 'marks': [], 'meaning': '', 'legible': True, 'confidence': 'high'}, 'test-model'))
    ink.run_pending(limit=50)
    [(sub, aud, data)] = _asks_on(d['id'])
    assert aud == p.id and data['handwritten'] and data['instant'] and data['question'] == 'shorter please'
    ink.run_pending(limit=50)
    assert len(_asks_on(d['id'])) == 1


def test_the_senders_reply_comes_back_as_a_quote_card(app_module, agent, client, device_headers):
    _, p = agent
    d = _instant(p, ttl='2h')
    hid = 'hl-nb4-' + d['id']
    _note(client, device_headers, d['id'], hid, '? shorter')
    annotations.note_reply(p, hid, 'Here is the two-line version: low heat, stir slowly.')
    with store.read() as cur:
        cards = [dict(r) for r in cur.execute("SELECT kind, title, body FROM cards WHERE agent = ? AND state = 'active'",
                                              (p.id,)).fetchall()]
    mine = [c for c in cards if store.loads(c['body'], {}).get('article_id') == d['id']]
    assert len(mine) == 1 and mine[0]['kind'] == 'quote'
    body = store.loads(mine[0]['body'], {})
    assert body['yours'] == '? shorter' and 'two-line' in body['reply']
