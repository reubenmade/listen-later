from datetime import timedelta

import pytest

from pkm import audit, documents, events, principals, store
from pkm.store import Forbidden, Invalid

from conftest import FOXES, make_agent, push


def _later(hours):
    return store.iso(store.now_dt() + timedelta(hours=hours))


def _doc(p, ttl='2h', text=None):
    import secrets
    body = text or f'A note on something that goes stale {secrets.token_hex(8)}. ' * 20
    return documents.add(p, text=body, title='Stale soon ' + secrets.token_hex(3), ttl=ttl, note='for today only')


def test_expiry_limits(app_module, agent):
    _, p = agent
    with pytest.raises(Invalid):
        _doc(p, ttl='30m')
    with pytest.raises(Invalid):
        documents.add(p, text='x ' * 50, expires_at=_later(0.5))
    r = documents.add(p, text='long lived ' * 40 + 'zz1', ttl='400d')     # no maximum
    assert r['expires_at'] > _later(24 * 399)


def test_only_the_sender_may_change_expiry(app_module, agent):
    _, p = agent
    _, other = make_agent('Other')
    d = _doc(p)
    with pytest.raises(Forbidden):
        documents.set_expiry(other, d['id'], ttl='5h')
    with pytest.raises(Forbidden):
        documents.set_expiry(p, FOXES, ttl='5h')               # the owner saved it
    assert documents.set_expiry(p, d['id'], ttl='10h')['expires_at'] > _later(9)
    assert documents.set_expiry(p, d['id'], clear=True)['expires_at'] is None


def test_expires_archives_softly_and_tells_the_agent(app_module, agent, client, device_headers):
    _, p = agent
    d = _doc(p)
    ids = [a['id'] for a in client.get('/api/kobo/sync', headers=device_headers).get_json()['articles']]
    listing = {a['id']: a for a in client.get('/api/kobo/sync', headers=device_headers).get_json()['articles']}
    assert listing[d['id']]['added_by'] == p.id and listing[d['id']]['expires_at'] == d['expires_at']
    assert listing[d['id']]['added_note'] == 'for today only'
    assert d['id'] in ids
    res = documents.expire_due(now=_later(3))
    assert d['id'] in res['expired']
    assert documents.expire_due(now=_later(3))['expired'] == []           # idempotent
    got = documents.get(principals.owner(), d['id'])
    assert got['archived'] and got['expired_at']
    ev = events.since(p, 0, ['document.expired'], 500, mine=True)['events']
    assert any(e['article_id'] == d['id'] and e['audience'] == p.id for e in ev)
    entry = next(e for e in audit.recent(p.id) if e['action'] == 'document.expire' and e['target_id'] == d['id'])
    audit.undo(principals.owner(), entry['id'])
    got = documents.get(principals.owner(), d['id'])
    assert not got['archived'] and got['kept_at']                         # restored, and permanent now
    assert documents.expire_due(now=_later(5))['expired'] == []


def test_a_brief_open_does_not_keep_it(app_module, agent, client, device_headers):
    _, p = agent
    d = _doc(p)
    push(client, device_headers, [
        {'id': 'x-open-' + d['id'], 'op': 'event', 'data': {'type': 'open', 'article': d['id'], 'ts': store.now()}},
        {'id': 'x-prog-' + d['id'], 'op': 'progress', 'data': {'article': d['id'], 'block': 1, 'pct': 0.1, 'ts': store.now()}},
        {'id': 'x-sess-' + d['id'], 'op': 'event', 'data': {'type': 'session', 'article': d['id'], 'ts': store.now(),
                                                          'data': {'seconds': 40, 'words': 100}}}])
    assert documents.get(p, d['id'])['expires_at'] is not None
    assert d['id'] in documents.expire_due(now=_later(3))['expired']


@pytest.mark.parametrize('how', ['highlight', 'keep', 'progress', 'session', 'finish', 'ink', 'keep-op'])
def test_engagement_makes_it_permanent(app_module, agent, client, device_headers, how):
    _, p = agent
    d = _doc(p)
    aid = d['id']
    op = {
        'highlight': {'op': 'add', 'highlight': {'id': 'hl-' + aid, 'article': aid, 'start': 0, 'end': 2, 'text': 'A note on'}},
        'keep': {'op': 'event', 'data': {'type': 'keep', 'article': aid, 'ts': store.now()}},
        'keep-op': {'op': 'keep', 'data': {'article': aid}},
        'progress': {'op': 'progress', 'data': {'article': aid, 'block': 3, 'pct': 0.3, 'ts': store.now()}},
        'session': {'op': 'event', 'data': {'type': 'session', 'article': aid, 'ts': store.now(),
                                            'data': {'seconds': 320, 'words': 900}}},
        'finish': {'op': 'event', 'data': {'type': 'finish', 'article': aid, 'ts': store.now()}},
        'ink': {'op': 'add-margin', 'data': {'id': 'm-' + aid, 'article': aid, 'para': 0, 'stroke': [[1, 2]]}},
    }[how]
    push(client, device_headers, [dict(op, id=f'eng-{how}-{aid}')])
    got = documents.get(p, aid)
    assert got['expires_at'] is None and got['kept_at']
    kept = [e for e in events.since(p, 0, ['document.kept'], 500)['events'] if e['article_id'] == aid]
    assert kept and kept[0]['audience'] == p.id
    assert documents.expire_due(now=_later(3))['expired'] == []
    with pytest.raises(Forbidden):
        documents.set_expiry(p, aid, ttl='3h')


def test_cleanup_runs_expiry(app_module, agent, monkeypatch):
    _, p = agent
    d = _doc(p)
    import cleanup
    monkeypatch.setattr(cleanup, 'cleanup_old_files', lambda *a: None)
    monkeypatch.setattr(store, 'now', lambda: _later(3))
    assert cleanup.main() == 0
    monkeypatch.undo()
    assert documents.get(p, d['id'])['archived']
