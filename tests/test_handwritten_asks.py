"""Handwriting that speaks to someone: a pen note starting "@grok" (in the
margin, in a highlight's note, on the scratchpad) reaches that agent as an
"ask", just as a typed one does; a handwritten brief reaches Claude Code."""
import os

from conftest import FOXES, make_agent, push
from pkm import events, ink, store, tools


def _asks():
    with store.read() as cur:
        rows = cur.execute("SELECT subject, audience, data FROM events WHERE kind = 'ask' ORDER BY id").fetchall()
    return [(r['subject'], r['audience'], store.loads(r['data'], {})) for r in rows]


def _reader(transcript):
    return lambda prompt, png, timeout=None: ({'transcript': transcript, 'marks': [], 'meaning': '', 'legible': True,
                                               'confidence': 'high'}, 'test-model')


def test_handwritten_note_to_an_agent_is_an_ask(app_module, client, device_headers, monkeypatch):
    _, grok = make_agent('Zetagrok Helper')
    strokes = [[[10, 10], [80, 40], [120, 12]]]
    note = {'type': 'pen', 'text': '', 'strokes': strokes, 'blocks': [{'t': 'ink', 'strokes': strokes, 'w': 600, 'h': 60}]}
    hl = {'id': 'hl-grok-1', 'article': FOXES, 'start': 2, 'end': 4, 'text': 'x', 'color': 'yellow', 'note': note,
          'created_at': '2026-12-03T09:00:00Z'}
    push(client, device_headers, [{'id': 'op-hl-grok-1', 'op': 'add', 'highlight': hl}])
    assert not [a for a in _asks() if a[0] == 'annotation:hl-grok-1']        # nothing until it is read
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')
    monkeypatch.setattr(ink, '_ask', _reader('@ ZETA what does he mean here?'))
    ink.run_pending(limit=50)
    [(sub, aud, data)] = [a for a in _asks() if a[0] == 'annotation:hl-grok-1']
    assert aud == grok.id and data['question'] == '@ZETA what does he mean here?' and data['handwritten']
    assert data['annotation_id'] == 'hl-grok-1' and data['passage'] == 'x'
    seen = tools.call(grok, 'events_since', {'kinds': ['ask'], 'mine': True})['events']
    assert any(e['subject'] == 'annotation:hl-grok-1' for e in seen)
    ink.run_pending(limit=50)                                                # read once, asked once
    assert len([a for a in _asks() if a[0] == 'annotation:hl-grok-1']) == 1


def test_a_note_that_is_not_an_ask_stays_quiet(app_module, client, device_headers, monkeypatch):
    strokes = [[[10, 10], [90, 30]]]
    note = {'type': 'pen', 'text': '', 'strokes': strokes, 'blocks': [{'t': 'ink', 'strokes': strokes, 'w': 600, 'h': 60}]}
    hl = {'id': 'hl-quiet-1', 'article': FOXES, 'start': 5, 'end': 6, 'text': 'y', 'color': 'yellow', 'note': note,
          'created_at': '2026-12-03T09:01:00Z'}
    push(client, device_headers, [{'id': 'op-hl-quiet-1', 'op': 'add', 'highlight': hl}])
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')
    monkeypatch.setattr(ink, '_ask', _reader('look at grabbing this'))
    ink.run_pending(limit=50)
    assert not [a for a in _asks() if a[0] == 'annotation:hl-quiet-1']


def test_scratchpad_handwriting_is_read_and_can_ask(app_module, client, device_headers, agent, monkeypatch):
    _, p = agent
    strokes = [[[5, 5], [50, 20]], [[60, 5], [90, 25]]]
    push(client, device_headers, [{'id': 'sp-hw', 'op': 'scratchpad', 'data': {
        'text': 'typed first', 'ts': '2099-01-01T10:00:00Z',
        'blocks': [{'t': 'text', 'text': 'typed first'}, {'t': 'ink', 'strokes': strokes, 'w': 900, 'h': 60}]}}])
    monkeypatch.delenv('ANTHROPIC_API_KEY', raising=False)
    got = tools.call(p, 'scratchpad_get', {})
    assert got['handwriting'] == 2 and '[handwriting not read yet]' in got['with_handwriting']
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')
    monkeypatch.setattr(ink, '_ask', _reader('buy milk\n@grok can you sync at 1am\nso you see my evening notes\n? and this'))
    ink.run_pending(limit=50)
    got = tools.call(p, 'scratchpad_get', {})
    assert got['with_handwriting'].startswith('typed first\n\n[handwritten] buy milk')
    assert got['handwriting_status'] == 'read'
    pad = [a for a in _asks() if a[0].startswith('scratchpad:')]
    assert [d['question'] for _, _, d in pad] == ['@grok can you sync at 1am\nso you see my evening notes', '? and this']
    with store.tx() as cur:   # leave the scratchpad as the other tests expect to find it
        cur.execute("DELETE FROM kobo_settings WHERE key = 'scratchpad'")


def test_handwritten_brief_reaches_claude(client, device_headers, monkeypatch, tmp_path):
    import builder
    import builder_runner
    monkeypatch.setattr(builder_runner, 'DIR', tmp_path)
    ink_block = {'t': 'ink', 'strokes': [[[10, 10, 3], [200, 40, 3]]], 'w': 1224, 'h': 80}
    # nothing at all is still refused
    assert client.post('/api/builder/threads', json={'text': '', 'blocks': [], 'source': 'kobo'},
                       headers=device_headers).status_code == 400
    # no model key: sent anyway, with the picture for Claude
    monkeypatch.delenv('ANTHROPIC_API_KEY', raising=False)
    r = client.post('/api/builder/threads', json={'text': '', 'blocks': [ink_block], 'source': 'kobo'},
                    headers=device_headers)
    assert r.status_code == 200, r.data
    m = r.get_json()['thread']['messages'][0]
    assert m['text'].startswith(builder.HANDWRITTEN) and m['ink'] and os.path.exists(m['ink'])
    with open(m['ink'], 'rb') as f:
        assert f.read(4) == b'\x89PNG'
    # read by the server: the transcript is the message, the title is its first line
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')
    monkeypatch.setattr(ink, '_ask', _reader('Can we set up a 1am sync too'))
    t = client.post('/api/builder/threads', json={'text': 'typed bit', 'blocks': [{'t': 'text', 'text': 'typed bit'}, ink_block],
                                                  'source': 'kobo'}, headers=device_headers).get_json()['thread']
    assert t['title'] == 'typed bit'
    m = t['messages'][0]
    assert m['text'] == 'typed bit\n\n[handwritten] Can we set up a 1am sync too'
    said = builder_runner.for_claude(m)
    assert m['ink'] in said and 'by hand' in said
    t2 = client.post('/api/builder/threads', json={'text': '', 'blocks': [ink_block]}, headers=device_headers).get_json()
    assert t2['thread']['title'] == 'Can we set up a 1am sync too'
    # a reply in handwriting
    rp = client.post('/api/builder/threads/%s/messages' % t['id'], json={'text': '', 'blocks': [ink_block]},
                     headers=device_headers).get_json()['thread']
    assert rp['messages'][-1]['ink']
    for x in (t['id'], t2['thread']['id']):
        client.post('/api/builder/threads/%s/stop' % x, headers=device_headers)
    assert events  # (imported for the module's side effects in other tests)
