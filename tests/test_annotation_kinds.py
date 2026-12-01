"""GET /api/kobo/annotations?kinds=...: every live row of the named kinds,
uncapped, marked complete; the plain listing stays exactly as it was."""

from conftest import BOOK, FOXES, push


def _hl(i, article=FOXES, **extra):
    return {'id': f'hl-kinds-{i}', 'article': article, 'start': i, 'end': i, 'text': 'w', 'color': 'yellow',
            'created_at': '2026-11-01T10:00:00+00:00', **extra}


def test_kinds_is_uncapped_complete_and_filtered(client, device_headers):
    ops = [{'id': f'op-kinds-add-{i}', 'op': 'add', 'highlight': _hl(i)} for i in range(520)]
    ops.append({'id': 'op-kinds-margin', 'op': 'add-margin',
                'data': {'id': 'mg-kinds-1', 'article': FOXES, 'pts': [], 'created_at': '2026-11-01T10:00:00Z'}})
    ops.append({'id': 'op-kinds-del', 'op': 'delete', 'highlight': _hl(3)})
    ops.append({'id': 'op-kinds-book', 'op': 'add', 'highlight': _hl(1000, article=BOOK)})
    push(client, device_headers, ops)

    plain = client.get('/api/kobo/annotations', headers=device_headers).get_json()
    assert 'complete' not in plain and len(plain['annotations']) == 500

    j = client.get('/api/kobo/annotations?kinds=highlight,note', headers=device_headers).get_json()
    assert j['complete'] is True
    ids = {a['id'] for a in j['annotations']}
    assert {f'hl-kinds-{i}' for i in range(520) if i != 3} <= ids
    assert 'hl-kinds-3' not in ids and 'mg-kinds-1' not in ids
    assert {a['kind'] for a in j['annotations']} <= {'highlight', 'note'}
    assert all(a['updated_at'] for a in j['annotations'])

    one = client.get(f'/api/kobo/annotations?kinds=highlight&article={BOOK}', headers=device_headers).get_json()
    assert one['complete'] is True and {a['article'] for a in one['annotations']} == {BOOK}
    assert 'hl-kinds-1000' in {a['id'] for a in one['annotations']}

    doc = client.get(f'/api/kobo/annotations?article={FOXES}', headers=device_headers).get_json()
    assert 'complete' not in doc and 'mg-kinds-1' in {a['id'] for a in doc['annotations']}

    empty = client.get('/api/kobo/annotations?kinds=', headers=device_headers).get_json()
    assert empty == {'annotations': [], 'complete': True}
