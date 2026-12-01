"""Handwriting for agents: strokes grouped into units, drawn, read once, and
handed over with the source text around them."""
from conftest import FOXES, push
from pkm import annotations, context, documents, ink, tools


def _stroke(sid, para, pts, t='2026-11-01T10:00:00Z'):
    return {'id': 'op-' + sid, 'op': 'add-margin', 'data': {'id': sid, 'article': FOXES, 'para': para, 'page': 0, 'lh': 48,
                                                            'anchor_word': pts[0][0], 'pts': pts, 'created_at': t}}


def test_context_sizes():
    blocks = [{'t': 'h', 'text': 'One', 'level': 1}, {'t': 'p', 'text': ' '.join(f'a{i}' for i in range(200))},
              {'t': 'img', 'text': '', 'src': '0'}, {'t': 'p', 'text': 'b0 b1 b2'}]
    c = context.around(blocks, start=101, end=103)
    assert c['heading'] == 'One' and c['passage'] == 'a100 a101 a102' and c['blocks'] == [1, 1]
    assert c['before'].startswith('… a20 ') and c['before'].endswith(' a99') and c['after'].endswith('a182 …')
    page = context.around(blocks, start=199, end=202, size='page')
    assert page['passage'] == 'a198 a199\n\nb0 b1' and page['after'] == 'b2' and page['blocks'][1] == 3
    assert context.around(blocks, block=3)['passage'] == 'b0 b1 b2'
    assert context.around(blocks, block=2) is None and context.around(blocks, start=5, end=9, size='none') is None


def test_ink_is_one_entry_with_a_reading(app_module, client, device_headers, owner, agent, monkeypatch):
    _, p = agent
    blocks = documents.blocks_of(FOXES)
    first = [i for i, b in enumerate(blocks) if b['t'] == 'p'][0]
    g0 = sum(len(b['text'].split()) for b in blocks[:first] if b['t'] != 'img')
    under = [[g0 + 1, 0, 100, 900, 300], [g0 + 2, 0, 900, 900, 300]]                 # a line under two words
    hand = [[g0, 1, 60, 200, 300], [g0, 1, 20, 700, 300], [g0, 1, 40, 400, 300]]     # something in the left margin
    push(client, device_headers, [_stroke('mg-a', first, under), _stroke('mg-b', first, hand, '2026-11-01T10:00:02Z')])

    def mine():
        return [a for a in annotations.list_(p, article_id=FOXES)['annotations'] if a['id'] == 'mg-a']
    monkeypatch.delenv('ANTHROPIC_API_KEY', raising=False)
    [e] = mine()                                                       # two strokes, one entry
    assert e['kind'] == 'margin' and e['strokes'] == 2 and e['block'] == first and e['reading'] is None
    assert e['reading_status'].startswith('not configured')
    words = ' '.join(blocks[first]['text'].split()[1:3])
    assert {'type': 'underline', 'words': words} in e['marks']
    assert any(m['type'] == 'margin' and m['side'] == 'left' for m in e['marks'])
    assert e['context']['passage'] == ' '.join(blocks[first]['text'].split())

    seen = {}

    def fake(prompt, png):
        seen['prompt'], seen['png'] = prompt, png
        return {'transcript': 'yes!', 'marks': [{'kind': 'underline', 'target': words}], 'meaning': 'Agrees.',
                'legible': True, 'confidence': 'high'}, 'test-model'
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')
    monkeypatch.setattr(ink, '_ask', fake)
    assert mine()[0]['reading_status'] == 'pending'
    assert ink.run_pending() >= 1 and ink.run_pending() == 0           # read once
    assert seen['png'][:4] == b'\x89PNG' and words in seen['prompt'] and 'a line drawn under the words' in seen['prompt']
    [e] = mine()
    assert e['reading']['transcript'] == 'yes!' and e['reading_status'] == 'read'

    one = tools.call(p, 'annotation_get', {'id': 'mg-b'})              # any stroke names its unit
    assert one['id'] == 'mg-a' and one['_image'][:4] == b'\x89PNG' and one['context']['blocks'][0] <= first

    push(client, device_headers, [_stroke('mg-c', first, hand, '2026-11-01T10:05:00Z')])
    assert mine()[0]['reading_status'].startswith('stale') and ink.run_pending() == 1
    push(client, device_headers, [{'id': 'op-del-' + s, 'op': 'delete-margin', 'data': {'id': s}} for s in ('mg-a', 'mg-b', 'mg-c')])


def test_highlight_context_and_handwritten_note(app_module, client, device_headers, agent, monkeypatch):
    _, p = agent
    note = {'type': 'pen', 'text': '', 'strokes': [[[10, 10], [80, 40], [120, 12]]],
            'blocks': [{'t': 'ink', 'strokes': [[[10, 10], [80, 40], [120, 12]]], 'w': 600, 'h': 60}]}
    hl = {'id': 'hl-ink-1', 'article': FOXES, 'start': 2, 'end': 4, 'text': 'x', 'color': 'yellow', 'note': note,
          'created_at': '2026-11-02T09:00:00Z'}
    push(client, device_headers, [{'id': 'op-hl-ink-1', 'op': 'add', 'highlight': hl}])
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')
    monkeypatch.setattr(ink, '_ask', lambda prompt, png: ({'transcript': 'why?', 'marks': [], 'meaning': 'Asks why.',
                                                           'legible': True, 'confidence': 'medium'}, 'test-model'))
    ink.run_pending(limit=20)
    e = next(a for a in annotations.list_(p, article_id=FOXES)['annotations'] if a['id'] == 'hl-ink-1')
    assert e['note_ink'] and e['note_reading']['transcript'] == 'why?' and e['context']['passage']
    assert 'context' not in next(a for a in annotations.list_(p, article_id=FOXES, context='none')['annotations'] if a['id'] == 'hl-ink-1')
    got = annotations.get_(p, 'hl-ink-1', with_image=True)
    assert got['_image'][:4] == b'\x89PNG' and len(got['context']['before'] + got['context']['after']) >= len(e['context']['before'] + e['context']['after'])
    push(client, device_headers, [{'id': 'op-hl-ink-del', 'op': 'delete', 'highlight': {'id': 'hl-ink-1', 'article': FOXES}}])


def test_rest_and_mcp_carry_the_picture(app_module, client, device_headers, monkeypatch):
    from conftest import make_agent
    token, p = make_agent('Ink reader')
    blocks = documents.blocks_of(FOXES)
    first = [i for i, b in enumerate(blocks) if b['t'] == 'p'][0]
    g0 = sum(len(b['text'].split()) for b in blocks[:first] if b['t'] != 'img')
    push(client, device_headers, [_stroke('mg-r', first, [[g0, 3, 5, 200, 300], [g0, 3, 60, 700, 300]])])
    h = {'Authorization': 'Bearer ' + token}
    r = client.get('/api/agent/v1/annotations/mg-r', headers=h)
    assert r.status_code == 200 and r.get_json()['image'].endswith('/annotations/mg-r/image.png') and '_image' not in r.get_json()
    img = client.get('/api/agent/v1/annotations/mg-r/image.png', headers=h)
    assert img.status_code == 200 and img.mimetype == 'image/png' and img.data[:4] == b'\x89PNG'
    assert client.get('/api/agent/v1/annotations/mg-r/image.png').status_code == 401
    assert client.get('/api/kobo/ink/mg-r.png', headers=device_headers).data[:4] == b'\x89PNG'
    assert any(x['id'] == 'mg-r' for x in client.get('/api/kobo/ink', headers=device_headers).get_json()['ink'])
    from pkm import mcp
    out = mcp._call(p, {'name': 'annotation_get', 'arguments': {'id': 'mg-r'}})
    assert [c['type'] for c in out['content']] == ['text', 'image'] and '_image' not in out['structuredContent']
    push(client, device_headers, [{'id': 'op-del-mg-r', 'op': 'delete-margin', 'data': {'id': 'mg-r'}}])
