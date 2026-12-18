"""Instants: agent-pushed ephemeral documents for the device's own page.
Never in the reading list, the queue, library search or suggestions; their
life is the owner's to extend (1 hour / 1 day / 1 week) or keep forever."""

import secrets
from datetime import timedelta

import pytest

from pkm import documents, events, organise, store, tools
from pkm.store import Invalid

from conftest import FOXES, make_agent, push


def _later(hours):
    return store.iso(store.now_dt() + timedelta(hours=hours))


def _instant(p, **kw):
    body = f'Pre-call card {secrets.token_hex(8)}. ' * 15
    args = dict(text=body, title='Card ' + secrets.token_hex(3), instant=True)
    args.update(kw)
    return tools.call(p, 'document_add', args)


def _sync(client, headers):
    return client.get('/api/kobo/sync', headers=headers).get_json()


def _op(client, headers, aid, life):
    r = push(client, headers, [{'id': f'inst-{life}-{aid}-{secrets.token_hex(3)}', 'op': 'instant',
                                'data': {'article': aid, 'life': life}}])
    assert not r.get('failed'), r
    return r


def test_document_add_instant_defaults_to_one_day(app_module, agent):
    _, p = agent
    d = _instant(p)
    assert d['instant'] is True
    assert _later(23) < d['expires_at'] < _later(25)
    got = documents.get(p, d['id'])
    assert got['instant'] and not got['saved_forever']
    assert _later(4.5) < _instant(p, ttl='5h')['expires_at'] < _later(5.5)
    with pytest.raises(Invalid):
        _instant(p, ttl='10m')


def test_same_text_as_an_instant_is_not_a_duplicate(app_module, agent):
    _, p = agent
    text = f'one body {secrets.token_hex(8)}. ' * 20
    a = documents.add(p, text=text, title='x')
    i = documents.add(p, text=text, title='x', instant=True)
    assert i['duplicate_of'] is None and i['id'] != a['id']


def test_instants_stay_out_of_the_library(app_module, agent, owner):
    _, p = agent
    d = _instant(p)
    ids = lambda **kw: [x['id'] for x in documents.search(owner, limit=100, **kw)['documents']]
    assert d['id'] not in ids()
    assert d['id'] not in ids(archived='any')
    assert ids(instant=True) == [d['id']] or d['id'] in ids(instant=True)
    assert d['id'] in ids(instant='any') and FOXES in ids(instant='any')
    assert FOXES not in ids(instant=True)
    assert documents.search(owner, instant=True)['documents'][0]['instant'] is True


def test_instants_are_not_suggested_or_proposed(app_module, agent, client, device_headers):
    _, p = agent
    d = _instant(p)
    res = organise.set_suggestions(p, [{'article_id': d['id'], 'reason': 'x'}, {'article_id': FOXES, 'reason': 'y'}])
    assert res == {'stored': 1, 'ignored': 1}
    with pytest.raises(Invalid):
        organise.propose_archive(p, d['id'], 'stale')
    assert d['id'] not in [r['article_id'] for r in organise.open_proposals()]


def test_not_on_the_web_reading_list(app_module, agent):
    _, p = agent
    d = _instant(p)
    assert d['id'] not in [a['id'] for a in app_module.db.get_all_articles()]


def test_sync_has_instants_under_their_own_key(app_module, agent, client, device_headers):
    _, p = agent
    d = _instant(p)
    s = _sync(client, device_headers)
    assert d['id'] not in [a['id'] for a in s['articles']]
    mine = {i['id']: i for i in s['instants']}[d['id']]
    assert mine['instant'] and not mine['saved'] and mine['expires_at'] == d['expires_at']
    assert mine['added_by'] == p.id and mine['words'] > 0 and mine['hash']
    # and the device can fetch its blocks like any document
    assert client.get(f'/api/kobo/articles/{d["id"]}', headers=device_headers).get_json()['blocks']
    assert [a['id'] for a in s['articles']]          # the reading list itself is untouched


@pytest.mark.parametrize('life,hours', [('hour', 1), ('day', 24), ('week', 168)])
def test_owner_extends_an_instant(app_module, agent, client, device_headers, life, hours):
    _, p = agent
    d = _instant(p, ttl='2h')
    _op(client, device_headers, d['id'], life)
    got = documents.get(p, d['id'])
    assert _later(hours - 0.1) < got['expires_at'] < _later(hours + 0.1)
    ev = [e for e in events.since(p, 0, ['instant.extended'], 500, mine=True)['events'] if e['article_id'] == d['id']]
    assert ev and ev[-1]['audience'] == p.id and ev[-1]['data']['life'] == life
    assert ev[-1]['data']['expires_at'] == got['expires_at']
    assert d['id'] in [i['id'] for i in _sync(client, device_headers)['instants']]


def test_keep_forever_survives_expiry_and_stays_off_the_list(app_module, agent, client, device_headers, owner):
    _, p = agent
    d = _instant(p, ttl='2h')
    _op(client, device_headers, d['id'], 'forever')
    got = documents.get(p, d['id'])
    assert got['saved_forever'] and got['expires_at'] is None
    assert d['id'] not in documents.expire_due(now=_later(24 * 400))['expired']
    assert not documents.get(p, d['id'])['archived']
    s = _sync(client, device_headers)
    saved = {i['id']: i for i in s['instants']}[d['id']]
    assert saved['saved'] and 'expires_at' not in saved
    assert d['id'] not in [a['id'] for a in s['articles']]
    assert d['id'] not in [x['id'] for x in documents.search(owner, limit=100)['documents']]
    assert [e for e in events.since(p, 0, ['instant.saved'], 500, mine=True)['events'] if e['article_id'] == d['id']]
    with pytest.raises(Exception):
        documents.set_expiry(p, d['id'], ttl='3h')           # the sender cannot take it back
    # a later extension replaces "forever": the owner changed their mind
    _op(client, device_headers, d['id'], 'day')
    assert not documents.get(p, d['id'])['saved_forever']


def test_owner_archives_an_instant(app_module, agent, client, device_headers):
    _, p = agent
    d = _instant(p)
    _op(client, device_headers, d['id'], 'archive')
    assert d['id'] not in [i['id'] for i in _sync(client, device_headers)['instants']]
    assert [e for e in events.since(p, 0, ['instant.archived'], 500, mine=True)['events'] if e['article_id'] == d['id']]


def test_bad_instant_ops_are_rejected(app_module, agent, client, device_headers):
    _, p = agent
    d = _instant(p)
    r = push(client, device_headers, [
        {'id': 'bad-1-' + d['id'], 'op': 'instant', 'data': {'article': d['id'], 'life': 'fortnight'}},
        {'id': 'bad-2-' + d['id'], 'op': 'instant', 'data': {'article': FOXES, 'life': 'day'}},   # not an instant
    ])
    assert len(r['failed']) == 2


def test_an_expired_instant_disappears_and_does_not_join_the_list(app_module, agent, client, device_headers, owner):
    _, p = agent
    d = _instant(p, ttl='2h')
    assert d['id'] in documents.expire_due(now=_later(3))['expired']
    s = _sync(client, device_headers)
    assert d['id'] not in [i['id'] for i in s['instants']] + [a['id'] for a in s['articles']]
    assert d['id'] not in [x['id'] for x in documents.search(owner, limit=100)['documents']]
    assert [e for e in events.since(p, 0, ['document.expired'], 500, mine=True)['events'] if e['article_id'] == d['id']]


@pytest.mark.parametrize('how', ['progress', 'session', 'finish', 'open'])
def test_reading_an_instant_does_not_keep_it(app_module, agent, client, device_headers, how):
    _, p = agent
    d = _instant(p, ttl='2h')
    aid = d['id']
    op = {
        'progress': {'op': 'progress', 'data': {'article': aid, 'block': 3, 'pct': 1.0, 'finished': True, 'ts': store.now()}},
        'session': {'op': 'event', 'data': {'type': 'session', 'article': aid, 'ts': store.now(),
                                            'data': {'seconds': 400, 'words': 900}}},
        'finish': {'op': 'event', 'data': {'type': 'finish', 'article': aid, 'ts': store.now()}},
        'open': {'op': 'event', 'data': {'type': 'open', 'article': aid, 'ts': store.now()}},
    }[how]
    push(client, device_headers, [dict(op, id=f'rd-{how}-{aid}')])
    got = documents.get(p, aid)
    assert got['expires_at'] and not got['kept_at']
    assert aid in documents.expire_due(now=_later(3))['expired']


def test_writing_on_an_instant_still_keeps_it(app_module, agent, client, device_headers):
    _, p = agent
    d = _instant(p, ttl='2h')
    aid = d['id']
    push(client, device_headers, [{'id': 'hl-inst-' + aid, 'op': 'add',
                                   'highlight': {'id': 'hl-' + aid, 'article': aid, 'start': 0, 'end': 2, 'text': 'Pre-call'}}])
    assert documents.get(p, aid)['kept_at']
    assert documents.expire_due(now=_later(3))['expired'] == []


def test_instant_session_time_is_not_reading_time(app_module, agent, client, device_headers):
    import pkm.reading
    _, p = agent
    d = _instant(p)
    before = pkm.reading.stats(30)['total']
    push(client, device_headers, [{'id': 'sess-inst-' + d['id'], 'op': 'event',
                                   'data': {'type': 'session', 'article': d['id'], 'ts': store.now(),
                                            'data': {'seconds': 600, 'words': 1000}}}])
    assert pkm.reading.stats(30)['total'] == before


def test_agent_cannot_clear_an_instants_expiry(app_module, agent):
    _, p = agent
    d = _instant(p)
    with pytest.raises(Invalid):
        documents.set_expiry(p, d['id'], clear=True)
