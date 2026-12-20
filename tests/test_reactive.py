"""Reactive instants (pkm/reactive.py): the spec and its validation, the safe
expression language (against vectors the Go interpreter shares), pushing one,
the owner's inputs coming back and being read by the sender, events, and an
old device build still getting something sensible."""

import base64
import copy
import io
import json
import math
import os
import secrets

import pytest

from pkm import documents, events, reactive, store, tools
from pkm.store import Forbidden, Invalid

from conftest import ROOT, make_agent, push

HERE = os.path.dirname(os.path.abspath(__file__))
SAMPLE = os.path.join(ROOT, 'docs', 'examples', 'reactive-cac-whatif.json')


def sample():
    with open(SAMPLE) as f:
        return json.load(f)


def png(w=300, h=180, color=(200, 60, 40), noise=False):
    from PIL import Image, ImageDraw
    im = Image.new('RGB', (w, h), (255, 255, 255))
    d = ImageDraw.Draw(im)
    d.rectangle([20, 20, w - 20, h - 20], fill=color)
    if noise:
        import random
        r = random.Random(1)
        for _ in range(w * h // 3):
            im.putpixel((r.randrange(w), r.randrange(h)), (r.randrange(256), r.randrange(256), r.randrange(256)))
    buf = io.BytesIO()
    im.save(buf, 'PNG')
    return base64.b64encode(buf.getvalue()).decode()


def add(p, spec=None, **kw):
    return tools.call(p, 'reactive_add', dict(spec=spec or sample(), **kw))


# ----------------------------------------------------------- expressions

CASES = json.load(open(os.path.join(HERE, 'reactive_expr_cases.json')))['cases']


@pytest.mark.parametrize('src,env,expect', CASES, ids=[c[0] or '(empty)' for c in CASES])
def test_expression_vectors(src, env, expect):
    if expect == 'error':
        with pytest.raises(reactive.SpecError):
            reactive.parse(src, env.keys())
        return
    got = reactive.evaluate(reactive.parse(src, env.keys()), {k: float(v) for k, v in env.items()})
    if expect == 'nan':
        assert math.isnan(got)
    else:
        assert got == pytest.approx(expect, abs=1e-9)


def test_expressions_cannot_do_anything_but_arithmetic():
    for evil in ('__import__("os").system("x")', 'a.__class__', 'open("f")', 'a[0]', 'lambda: 1', 'a if b else c',
                 'exec(1)', 'eval(1)', 'a; b', '1 if 2', '"str"', 'x := 1'):
        with pytest.raises(reactive.SpecError):
            reactive.parse(evil, {'a', 'b', 'c'})


def test_expression_size_and_depth_are_capped():
    with pytest.raises(reactive.SpecError):
        reactive.parse('1+' * 300 + '1', set())
    with pytest.raises(reactive.SpecError):
        reactive.parse('(' * 40 + '1' + ')' * 40, set())
    with pytest.raises(reactive.SpecError):
        reactive.parse(' + '.join(['1'] * 130), set())


def test_formatting_is_one_word():
    assert reactive.fmt_num(8000, prefix='$') == '$8,000'
    assert reactive.fmt_num(6.5, suffix='%', decimals=1) == '6.5%'
    assert reactive.fmt_num(-1234.5, prefix='$') == '-$1,235'
    assert reactive.fmt_num(-0.2, decimals=0) == '0'
    assert reactive.fmt_num(float('nan')) == '—'
    assert reactive.fmt_num(1234567, commas=False) == '1234567'
    for bad in ('a b', '{x}', 'toolongaffix'):
        with pytest.raises(reactive.SpecError):
            s = sample()
            s['vars'][0]['prefix'] = bad
            reactive.validate_spec(s)


# ------------------------------------------------------------- the spec

def test_the_sample_spec_is_valid_and_its_fallback_is_one_paragraph_per_block():
    spec = reactive.validate_spec(sample())
    paras = reactive.fallback_paragraphs(spec)
    assert len(paras) == len(spec['blocks']) == 11
    assert '$8,000' in paras[1] and '$180' in paras[1] and '44' in paras[1]   # 8000 / 180
    assert paras[2].startswith('Monthly ad spend: $8,000')
    assert 'Chosen: Keep today' in paras[3]
    # a value never splits into two words, so the device and server count the same words
    for t in (paras[1], paras[5], paras[10]):
        assert '$ ' not in t and ' %' not in t


def bad(mutate, message):
    s = copy.deepcopy(sample())
    mutate(s)
    with pytest.raises(reactive.SpecError) as e:
        reactive.validate_spec(s)
    assert message.lower() in str(e.value).lower(), str(e.value)


def test_malformed_specs_are_refused_with_the_reason():
    bad(lambda s: s.update(v=2), 'version')
    bad(lambda s: s.pop('title'), 'title is required')
    bad(lambda s: s.update(blocks=[]), 'blocks must be')
    bad(lambda s: s['blocks'].append({'t': 'video'}), 'must be one of')
    bad(lambda s: s['vars'].append(dict(s['vars'][0])), 'used twice')
    bad(lambda s: s['vars'][0].update(name='Spend'), 'lower-case')
    bad(lambda s: s['vars'][0].update(name='min'), 'reserved')
    bad(lambda s: s['vars'][0].update(min=100, max=10), 'min must be below max')
    bad(lambda s: s['vars'][0].update(value=1), 'outside')
    bad(lambda s: s['vars'][0].update(step=0), 'step')
    bad(lambda s: s['vars'][3].update(suffix='per cent'), 'no spaces')
    bad(lambda s: s['calcs'][0].update(expr='cac * nope'), "unknown name 'nope'")
    bad(lambda s: s['calcs'][0].update(expr='cac * later'), "unknown name 'later'")
    bad(lambda s: s['calcs'][0].update(expr='system(1)'), 'unknown function')
    bad(lambda s: s['blocks'][1].update(text='about {nobody}'), 'not a variable')
    bad(lambda s: s['blocks'][1].update(text='where {channel}'), 'is a choice')
    bad(lambda s: s['blocks'][1].update(text='a stray } brace'), 'stray brace')
    bad(lambda s: s['blocks'][2].update(var='channel'), 'number variable')
    bad(lambda s: s['blocks'][3].update(var='spend'), 'choice variable')
    bad(lambda s: s['blocks'][7]['items'][0].update(expr='cac_eff +'), 'expression')
    bad(lambda s: s['blocks'][8].update(xmin=20), 'xmin')
    bad(lambda s: s['blocks'][8]['lines'][0].update(expr='price * y'), "unknown name 'y'")
    bad(lambda s: s['blocks'][9]['rows'][0].pop(), 'cells')
    bad(lambda s: s['blocks'].append({'t': 'image', 'image': 'nope'}), 'alt or caption')
    bad(lambda s: s['vars'][4]['options'][0].update(id='Bad Id'), 'unique id')
    bad(lambda s: s['vars'][4].update(value='zzz'), 'option ids')
    bad(lambda s: s.update(blocks=[{'t': 'heading', 'text': 'only text'}]), 'nothing here is interactive')


def test_expression_errors_say_where_and_what_to_change():
    def msg(mut):
        with pytest.raises(reactive.SpecError) as e:
            s = sample()
            mut(s)
            reactive.validate_spec(s)
        return str(e.value)
    m = msg(lambda s: s['calcs'][0].update(expr='cac * nope'))
    assert m.startswith(f"calc {s_name(sample(), 0)!r} expr:") and "earlier" in m.lower() and 'spend' in m
    m = msg(lambda s: s['blocks'][7]['items'][0].update(expr='cac_eff +'))
    assert 'blocks[7] (chart) bar 0 expr' in m
    m = msg(lambda s: s['calcs'][0].update(expr='(' * 30 + '1' + ')' * 30))
    assert 'levels deep' in m and 'split it' in m and 'calc' in m
    m = msg(lambda s: s['blocks'].append({'t': 'video'}))
    assert "got 'video'" in m
    m = msg(lambda s: s['blocks'][1].update(text='about {nobody}'))
    assert 'defined:' in m and 'spend' in m


def s_name(spec, i):
    return spec['calcs'][i]['name']


def test_caps():
    bad(lambda s: s['blocks'].extend([{'t': 'heading', 'text': 'h'}] * 61), 'more than 60 blocks')
    bad(lambda s: s['blocks'][1].update(text='x' * 1300), 'longer than')
    bad(lambda s: s['vars'].extend({'name': f'v{i}', 'label': 'v', 'value': 1, 'min': 0, 'max': 2} for i in range(30)), 'at most 24')
    bad(lambda s: s.update(pad='y' * 70000), '64 KB')
    bad(lambda s: s['blocks'][9].update(rows=[['a', 'b']] * 15), 'rows must be')


# ------------------------------------------------------------- pushing

def test_push_stores_a_valid_instant_with_a_fallback_body(app_module, agent):
    _, p = agent
    r = add(p, note='Decide before Friday')
    assert r['instant'] and r['reactive'] and r['blocks'] == 11
    got = documents.get(p, r['id'])
    assert got['instant'] and got['added_note'] == 'Decide before Friday'
    blocks = documents.blocks_of(r['id'])
    assert len(blocks) == 11                                  # paragraph N is spec block N
    assert blocks[0]['t'] == 'h' and 'Slider' not in blocks[2]['text']
    assert blocks[2]['text'].startswith('Monthly ad spend: $8,000')


def test_a_bad_push_stores_nothing(app_module, agent):
    _, p = agent
    s = sample()
    s['calcs'][0]['expr'] = 'cac * '
    with store.read() as cur:
        before = cur.execute('SELECT COUNT(*) FROM articles').fetchone()[0]
    with pytest.raises(Invalid):
        add(p, s)
    with store.read() as cur:
        assert cur.execute('SELECT COUNT(*) FROM articles').fetchone()[0] == before


def test_it_is_an_instant_in_every_way_that_matters(app_module, agent, owner):
    _, p = agent
    r = add(p)
    ids = lambda **kw: [x['id'] for x in documents.search(owner, limit=100, **kw)['documents']]
    assert r['id'] not in ids() and r['id'] in ids(instant=True)


def test_scope_documents_write_is_needed(app_module):
    _, p = make_agent('Reader only', scopes=('read',))
    with pytest.raises(Exception):
        add(p)


# ------------------------------------------------------------- images

def test_images_are_stored_scaled_and_matched_to_blocks(app_module, agent, client, device_headers):
    _, p = agent
    s = sample()
    s['blocks'].insert(2, {'t': 'image', 'image': 'funnel', 'alt': 'A funnel', 'caption': 'Where customers go'})
    big = png(2400, 1200)
    r = add(p, s, images=[{'id': 'funnel', 'data_base64': big}])
    assert r['images'] == 1
    pl = client.get(f'/api/kobo/reactive/{r["id"]}', headers=device_headers).get_json()
    assert pl['images'][0]['id'] == 'funnel' and pl['images'][0]['w'] == 1100
    img = client.get(f'/api/kobo/reactive/{r["id"]}/img/funnel', headers=device_headers)
    assert img.status_code == 200 and img.mimetype in ('image/png', 'image/jpeg')
    from PIL import Image
    assert Image.open(io.BytesIO(img.data)).width == 1100
    assert client.get(f'/api/kobo/reactive/{r["id"]}/img/zzz', headers=device_headers).status_code == 404
    assert 'Illustration: Where customers go' in documents.blocks_of(r['id'])[2]['text']


def test_image_rules(app_module, agent):
    _, p = agent
    s = sample()
    s['blocks'].insert(2, {'t': 'image', 'image': 'a', 'alt': 'x'})
    with pytest.raises(Invalid, match='not uploaded'):
        add(p, s)
    with pytest.raises(Invalid, match='no block uses'):
        add(p, sample(), images=[{'id': 'a', 'data_base64': png()}])
    with pytest.raises(Invalid, match='not a readable'):
        add(p, s, images=[{'id': 'a', 'data_base64': base64.b64encode(b'GIF89a nope').decode()}])
    with pytest.raises(Invalid, match='limit|larger'):
        add(p, s, images=[{'id': 'a', 'data_base64': png(1100, 1100, noise=True)}])
    with pytest.raises(Invalid, match='not base64|empty'):
        add(p, s, images=[{'id': 'a', 'data_base64': ''}])


# --------------------------------------------------- state and the sender

def _state_op(aid, vars_, ts='2026-12-20T10:00:00Z'):
    return {'id': 'rx-' + secrets.token_hex(6), 'op': 'reactive-state', 'data': {'article': aid, 'vars': vars_, 'ts': ts}}


def test_state_round_trip_events_and_read_back(app_module, agent, client, device_headers):
    _, p = agent
    r = add(p)
    aid = r['id']
    st = tools.call(p, 'reactive_state', {'id': aid})
    assert st['owner_has_set_inputs'] is False and st['state']['rev'] == 0
    assert st['sender'] == p.id
    assert next(c for c in st['computed'] if c['name'] == 'new')['display'] == '44'
    cursor = events.since(p, 0, None, 500, True)['next_cursor']

    res = push(client, device_headers, [_state_op(aid, {'spend': 12000, 'channel': 'search', 'churn': 4.5, 'cac': 150})])
    assert not res.get('failed'), res
    st = tools.call(p, 'reactive_state', {'id': aid})
    assert st['owner_has_set_inputs'] and st['state']['rev'] == 1 and st['state']['device'] == 'kobo-test'
    by = {i['name']: i for i in st['inputs']}
    assert by['spend']['value'] == 12000 and by['spend']['changed'] and by['spend']['sent_as'] == 8000
    assert by['channel']['value'] == 'search' and by['channel']['display'] == 'Shift to search'
    assert by['price']['changed'] is False
    new = next(c for c in st['computed'] if c['name'] == 'new')
    assert new['value'] == pytest.approx(12000 / (150 * 0.85)) and new['display'] == '94'
    assert 'Monthly ad spend: $12,000 (sent as $8,000)' in st['summary']

    evs = [e for e in events.since(p, cursor, ['instant.'], 100, True)['events']]
    assert [e['kind'] for e in evs] == ['instant.state']
    assert evs[0]['data']['changed']['spend'] == {'from': 8000.0, 'to': 12000.0, 'label': 'Monthly ad spend'}
    assert evs[0]['article_id'] == aid and evs[0]['data']['rev'] == 1


def test_state_is_clamped_ordered_and_idempotent(app_module, agent, client, device_headers):
    _, p = agent
    aid = add(p)['id']
    push(client, device_headers, [_state_op(aid, {'spend': 999999}, ts='2026-12-20T10:00:05Z')])
    assert tools.call(p, 'reactive_state', {'id': aid})['inputs'][0]['value'] == 20000     # clamped to max
    push(client, device_headers, [_state_op(aid, {'spend': 2500.4}, ts='2026-12-20T10:00:09Z')])
    assert tools.call(p, 'reactive_state', {'id': aid})['inputs'][0]['value'] == 2500       # snapped to the step
    # an older write arriving late (a retry after a newer one) changes nothing
    push(client, device_headers, [_state_op(aid, {'spend': 9000}, ts='2026-12-20T10:00:01Z')])
    st = tools.call(p, 'reactive_state', {'id': aid})
    assert st['inputs'][0]['value'] == 2500 and st['state']['rev'] == 2
    # the same op twice (a retry after a power cut) is one change
    op = _state_op(aid, {'price': 40}, ts='2026-12-20T10:01:00Z')
    push(client, device_headers, [op])
    push(client, device_headers, [op])
    assert tools.call(p, 'reactive_state', {'id': aid})['state']['rev'] == 3


def test_bad_state_ops_are_parked_not_applied(app_module, agent, client, device_headers):
    _, p = agent
    aid = add(p)['id']
    for vars_ in ({'nope': 1}, {'channel': 'zzz'}, {'spend': 'lots'}, 'x'):
        res = push(client, device_headers, [_state_op(aid, vars_)])
        assert res.get('failed'), vars_
    res = push(client, device_headers, [_state_op('no-such-doc', {'spend': 3000})])
    assert res.get('failed')
    assert tools.call(p, 'reactive_state', {'id': aid})['state']['rev'] == 0


def test_only_the_sender_reads_the_state(app_module, agent, owner):
    _, p = agent
    _, other = make_agent('Another agent')
    aid = add(p)['id']
    with pytest.raises(Forbidden):
        tools.call(other, 'reactive_state', {'id': aid})
    assert documents.reactive_state(owner, aid)['id'] == aid
    plain = documents.add(p, text='plain words ' * 30, title='plain ' + secrets.token_hex(3), instant=True)
    with pytest.raises(store.NotFound):
        tools.call(p, 'reactive_state', {'id': plain['id']})


def test_reading_it_is_not_an_engagement(app_module, agent, client, device_headers):
    _, p = agent
    aid = add(p)['id']
    push(client, device_headers, [_state_op(aid, {'spend': 3000})])
    d = documents.get(p, aid)
    assert d['kept_at'] is None and d['expires_at']      # still expiring: only its life choice changes that


# ------------------------------------------------- sync, old clients

def test_sync_lists_it_apart_with_its_own_key(app_module, agent, client, device_headers):
    _, p = agent
    aid = add(p)['id']
    sync = client.get('/api/kobo/sync', headers=device_headers).get_json()
    assert aid not in [a['id'] for a in sync['articles']]
    m = next(i for i in sync['instants'] if i['id'] == aid)
    assert m['instant'] and m['reactive']['v'] == 1 and m['reactive']['hash'] and m['reactive']['rev'] == 0
    assert m['words'] > 30                                # an old build lists and opens it like any instant
    plain = documents.add(p, text='plain words ' * 30, title='plain ' + secrets.token_hex(3), instant=True)
    m2 = next(i for i in sync['instants'] if i['id'] == plain['id']) if any(i['id'] == plain['id'] for i in sync['instants']) else None
    assert m2 is None or 'reactive' not in m2


def test_an_old_build_reads_the_plain_body(app_module, agent, client, device_headers):
    _, p = agent
    aid = add(p)['id']
    body = client.get(f'/api/kobo/articles/{aid}', headers=device_headers).get_json()
    texts = [b['text'] for b in body['blocks']]
    assert len(texts) == 11 and texts[0] == 'The question'
    assert all(b['t'] in ('p', 'h') for b in body['blocks'])
    assert 'reactive' not in body                         # the article endpoint is unchanged


def test_reactive_endpoint_payload_and_unknown(app_module, agent, client, device_headers):
    _, p = agent
    aid = add(p)['id']
    push(client, device_headers, [_state_op(aid, {'spend': 6000})])
    pl = client.get(f'/api/kobo/reactive/{aid}', headers=device_headers).get_json()
    assert pl['spec']['v'] == 1 and len(pl['spec']['blocks']) == 11
    assert pl['state']['vars'] == {'spend': 6000.0} and pl['state']['rev'] == 1
    assert client.get('/api/kobo/reactive/nope', headers=device_headers).status_code == 404
    assert client.get(f'/api/kobo/reactive/{aid}').status_code in (401, 403)


def test_rest_and_mcp_round_trip(app_module, agent, client):
    tok, p = agent
    h = {'Authorization': f'Bearer {tok}'}
    r = client.post('/api/agent/v1/tools/reactive_add', json={'spec': sample()}, headers=h)
    assert r.status_code == 200, r.data
    aid = r.get_json()['id']
    r = client.post('/api/agent/v1/tools/reactive_state', json={'id': aid}, headers=h)
    assert r.get_json()['inputs'][0]['name'] == 'spend'
    r = client.post('/api/agent/v1/tools/reactive_add', json={'spec': {'v': 1, 'title': 'x', 'blocks': []}}, headers=h)
    assert r.status_code == 400 and 'blocks' in r.get_data(as_text=True)
    names = [t['name'] for t in client.get('/api/agent/v1/tools', headers=h).get_json()['tools']]
    assert 'reactive_add' in names and 'reactive_state' in names


def test_expiry_and_life_choices_still_apply(app_module, agent, client, device_headers):
    _, p = agent
    aid = add(p, ttl='5h')['id']
    push(client, device_headers, [{'id': 'life-' + aid, 'op': 'instant', 'data': {'article': aid, 'life': 'forever'}}])
    st = tools.call(p, 'reactive_state', {'id': aid})
    assert st['kept_forever'] and st['expires_at'] is None


def test_a_first_heading_that_repeats_the_title_is_left_out_and_numbering_holds(app_module, agent):
    _, p = agent
    s = sample()
    s['blocks'][0]['text'] = s['title'].upper()          # the reader's parser drops it; paragraph N must stay block N
    r = add(p, s)
    assert r['blocks'] == 10 and r['notes'] and 'repeated the title' in r['notes'][0]
    assert len(documents.blocks_of(r['id'])) == 10
    with store.read() as cur:
        pl = reactive.device_payload(cur, r['id'])
    assert len(pl['spec']['blocks']) == 10 and pl['spec']['blocks'][0]['t'] == 'prose'
