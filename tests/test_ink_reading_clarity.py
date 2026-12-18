"""Handwriting reading clarity: renders are scaled toward the model's limit, an
instant's ink is read as a note back to its sender, and an unsure reading gets
one second look at the bare ink."""
import io

from PIL import Image

from pkm import documents, ink

from conftest import push
from test_ink_margin_render import _margin_ink
from test_instant_noteback import _instant

BLOCKS = [{'t': 'p', 'text': 'one two three four'} for _ in range(4)]


def _unit(npts=12):
    pts = [[12, 1, 60 + 10 * i, 100 + i * 15, 300] for i in range(npts)]
    row = {'id': 'mg-c', 'article_id': 'a', 'created_at': 'x', 'updated_at': 'x',
           'data': {'para': 3, 'pts': pts, 'lh': 48, 'created_at': 't'}}
    return ink.units_of([row])[0]


def _size(png):
    return Image.open(io.BytesIO(png)).size


def test_small_render_is_scaled_up_toward_the_model_limit():
    png = ink._png(Image.new('RGB', (300, 200), (255, 255, 255)))
    assert max(_size(png)) == 900                              # capped at MAX_UPSCALE
    png = ink._png(Image.new('RGB', (800, 600), (255, 255, 255)))
    assert max(_size(png)) == ink.MODEL_PX


def test_big_render_is_still_shrunk_and_a_near_limit_one_untouched():
    assert max(_size(ink._png(Image.new('RGB', (4000, 1000), (255, 255, 255))))) == ink.MODEL_PX
    assert _size(ink._png(Image.new('RGB', (1500, 700), (255, 255, 255)))) == (1500, 700)


def test_renders_stay_within_model_size_and_a_sane_file_size():
    u = _unit()
    full, tight = ink.render(u, BLOCKS), ink.render(u, BLOCKS, tight=True)
    for png in (full, tight):
        assert max(_size(png)) <= ink.MODEL_PX and len(png) < 400_000
    assert max(_size(full)) >= 1400                            # the old render left this ~1.2k
    assert _size(tight)[0] * _size(tight)[1] < _size(full)[0] * _size(full)[1] * 1.01


def test_tight_render_is_the_ink_alone():
    img = Image.open(io.BytesIO(ink.render(_unit(), BLOCKS, tight=True))).convert('RGB')
    colours = {c for _, c in img.getcolors(1 << 20)}
    assert not any(abs(r - ink.TEXT_GREY[0]) < 6 and abs(g - r) < 4 and abs(b - r) < 4 for r, g, b in colours)
    assert any(b > 100 and r < 40 for r, g, b in colours)


def _read(make, answers):
    calls = []

    def fake(prompt, png, timeout=None):
        calls.append((prompt, png))
        return answers[len(calls) - 1], 'm%d' % len(calls)
    ink._ask, old = fake, ink._ask
    try:
        return ink._read_one('ink:t', None, 'h', 't', make), calls
    finally:
        ink._ask = old


def _db_ok(monkeypatch):
    monkeypatch.setattr(ink, '_save', lambda *a: None)


LOW = {'transcript': 'mint julep', 'marks': [], 'meaning': '', 'legible': True, 'confidence': 'low'}
GOOD = {'transcript': 'a mojito?', 'marks': [], 'meaning': '', 'legible': True, 'confidence': 'high'}


def test_low_confidence_retries_once_with_the_tight_picture_and_keeps_the_better(monkeypatch):
    _db_ok(monkeypatch)
    data, calls = _read(lambda: ('P', b'full', b'tight'), [LOW, GOOD])
    assert data == GOOD and [c[1] for c in calls] == [b'full', b'tight']
    assert calls[1][0].startswith('P') and 'strokes alone' in calls[1][0]


def test_retry_that_is_worse_keeps_the_first_reading(monkeypatch):
    _db_ok(monkeypatch)
    bad = {'transcript': '', 'marks': [], 'meaning': '', 'legible': False, 'confidence': 'low'}
    data, calls = _read(lambda: ('P', b'full', b'tight'), [LOW, bad])
    assert data == LOW and len(calls) == 2


def test_confident_reading_costs_one_call_only(monkeypatch):
    _db_ok(monkeypatch)
    for first in (GOOD, dict(GOOD, confidence='medium')):
        data, calls = _read(lambda: ('P', b'full', b'tight'), [first, GOOD])
        assert data == first and len(calls) == 1


def test_illegible_with_strokes_retries_and_no_retry_picture_means_no_retry(monkeypatch):
    _db_ok(monkeypatch)
    ill = dict(LOW, legible=False, confidence='medium')
    data, calls = _read(lambda: ('P', b'full', b'tight'), [ill, GOOD])
    assert data == GOOD and len(calls) == 2
    data, calls = _read(lambda: ('P', b'full'), [LOW, GOOD])           # old two-tuple makers still work
    assert data == LOW and len(calls) == 1


def test_failed_second_look_keeps_the_first_reading(monkeypatch):
    _db_ok(monkeypatch)
    n = []

    def fake(prompt, png, timeout=None):
        n.append(1)
        if len(n) == 2:
            raise RuntimeError('boom')
        return LOW, 'm'
    monkeypatch.setattr(ink, '_ask', fake)
    assert ink._read_one('ink:t', None, 'h', 't', lambda: ('P', b'a', b'b')) == LOW


def test_instant_ink_prompt_says_it_is_a_note_to_the_sender(app_module, agent, client, device_headers, monkeypatch):
    _, p = agent
    d = _instant(p)
    plain = documents.add(p, text='plain doc. ' * 40, title='plain')
    seen = {}
    for doc in (d, plain):
        push(client, device_headers, [_margin_ink(doc['id'], 0, [[3, 1, 60, 200 + 30 * i, 300] for i in range(20)])])
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'x')

    def fake(prompt, png, timeout=None):
        seen[('instant' if 'instant' in prompt else 'plain', len(seen))] = prompt
        return GOOD, 'm'
    monkeypatch.setattr(ink, '_ask', fake)
    ink.run_pending(limit=50)
    hits = [k for k in seen if k[0] == 'instant']
    assert len(hits) == 1 and 'note back to that agent' in seen[hits[0]]
    assert p.id in seen[hits[0]] or 'sent by an agent' in seen[hits[0]]
    assert ink._instant_note(plain['id']) == ''
