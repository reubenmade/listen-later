"""Margin ink must be fully in the picture the server reads, and unreadable ink
on an instant is still a note back to its sender."""
import io
import secrets

from PIL import Image

from pkm import documents, ink, store

from conftest import push
from test_instant_noteback import _asks_on, _instant


def _margin_ink(aid, para, pts):
    return {'id': 'op-mg-' + aid, 'op': 'add-margin', 'data': {
        'id': 'mg-nb-' + aid, 'article': aid, 'para': para, 'page': 0, 'lh': 48, 'anchor_word': pts[0][0],
        'pts': pts, 'created_at': '2026-12-19T09:00:00Z'}}


def _ink_rows(img):
    return [y for y in range(img.height)
            if any(img.getpixel((x, y))[2] > 100 and img.getpixel((x, y))[0] < 40 for x in range(0, img.width, 2))]


def test_margin_ink_running_past_the_text_is_all_in_the_picture():
    """Regression: the crop stopped at the text's edge, so ink written below the last block of a short
    document (or above its first) was cut off and the reader saw only the printed line."""
    blocks = [{'t': 'p', 'text': 'one two three four'} for _ in range(4)]
    pts = [[12, 1, 60 + i, 1500 + i * 40, 300] for i in range(30)] + [[12, 1, 60, -2500 + i * 30, 300] for i in range(10)]
    row = {'id': 'mg-r', 'article_id': 'a', 'created_at': 'x', 'updated_at': 'x',
           'data': {'para': 3, 'pts': pts, 'lh': 48, 'created_at': 't'}}
    u = ink.units_of([row])[0]
    img = Image.open(io.BytesIO(ink.render(u, blocks))).convert('RGB')
    rows = _ink_rows(img)
    span = (1500 + 29 * 40 + 2500) / 1000 * 48                 # lowest minus highest point, in pixels
    assert rows and max(rows) - min(rows) > span * 0.9


def test_unreadable_ink_on_an_instant_is_still_a_note_to_its_sender(app_module, agent, client, device_headers, monkeypatch):
    _, p = agent
    d = _instant(p)
    pts = [[3, 1, 60, 200 + 30 * i, 300] for i in range(20)]
    push(client, device_headers, [_margin_ink(d['id'], 0, pts)])
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')
    monkeypatch.setattr(ink, '_ask', lambda prompt, png, timeout=None: (
        {'transcript': '', 'marks': [], 'meaning': 'no strokes shown', 'legible': False, 'confidence': 'low'}, 'test-model'))
    ink.run_pending(limit=50)
    [(sub, aud, data)] = _asks_on(d['id'])
    assert sub == 'annotation:mg-nb-' + d['id'] and aud == p.id
    assert data['instant'] and data['unreadable'] and data['annotation_id'] == 'mg-nb-' + d['id'] and data['to'] == p.id
    ink.run_pending(limit=50)
    assert len(_asks_on(d['id'])) == 1


def test_unreadable_ink_on_an_ordinary_document_makes_no_ask(app_module, agent, client, device_headers, monkeypatch):
    _, p = agent
    d = documents.add(p, text=f'plain doc {secrets.token_hex(8)}. ' * 20, title='plain')
    push(client, device_headers, [_margin_ink(d['id'], 0, [[3, 1, 60, 200 + 30 * i, 300] for i in range(20)])])
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')
    monkeypatch.setattr(ink, '_ask', lambda prompt, png, timeout=None: (
        {'transcript': '', 'marks': [], 'meaning': '', 'legible': False, 'confidence': 'low'}, 'test-model'))
    ink.run_pending(limit=50)
    assert _asks_on(d['id']) == []
