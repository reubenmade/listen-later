"""The curator acts through the service layer; its model call is mocked."""

from pkm import cards, collections, organise, principals

from conftest import BOOK, FOXES, STALE


def test_curator_publishes_as_an_agent(app_module, client, device_headers, monkeypatch):
    import curator
    import enrich
    calls = []

    def fake_ask(prompt):
        calls.append(prompt)
        return ({'note': 'You read about rivers this week.',
                 'next': [{'doc': 2, 'reason': 'Halfway there.'}, {'doc': 1, 'reason': 'Short.'}],
                 'prune': [{'doc': 3, 'reason': 'Stale.'}],
                 'threads': [{'name': 'Wild Things', 'summary': 'Animals.', 'documents': [1, 2]},
                             {'name': 'Water', 'summary': 'Rivers.', 'documents': [2, 1]}]},
                'claude-opus-5-5', {'input': 10, 'output': 5})
    monkeypatch.setattr(enrich, 'configured', lambda: True)
    monkeypatch.setattr(curator, '_ask', fake_ask)
    status = curator.run(force=True)
    assert status['ran'], status
    assert len(calls) == 1 and 'The library' in calls[0]
    threads = collections.curator_threads()
    assert [t['name'] for t in threads] == ['Wild Things', 'Water']
    assert threads[0]['id'] == 'wild-things'                     # a kept name keeps its id
    sync = client.get('/api/kobo/sync', headers=device_headers).get_json()
    assert [t['name'] for t in sync['curator']['threads']] == ['Wild Things', 'Water']
    by_id = {a['id']: a for a in sync['articles']}
    assert by_id[FOXES]['threads'] == ['Wild Things', 'Water']
    assert sync['curator']['note'] == 'You read about rivers this week.'
    assert any(p['id'] == STALE for p in sync['curator']['prune'])
    assert [s['id'] for s in sync['suggestions']] == [BOOK, FOXES]
    note = [c for c in sync['feed'] if c['key'] == 'curator-note']
    assert note and note[0]['text'] == 'You read about rivers this week.'
    # removed threads are soft-deleted, and everything is in the curator's audit trail
    from pkm import audit
    assert {e['action'] for e in audit.recent('curator')} >= {'collection.upsert', 'collection.items',
                                                             'suggestions.set', 'card.upsert'}
    st = client.get('/api/kobo/curator', headers=device_headers).get_json()
    assert st['last']['model'] == 'claude-opus-5-5' and st['threads'][1]['titles']


def test_curator_without_a_key_does_nothing(app_module, monkeypatch):
    import curator
    import enrich
    monkeypatch.setattr(enrich, 'configured', lambda: False)
    monkeypatch.setattr(curator, '_ask', lambda p: (_ for _ in ()).throw(AssertionError('no call without a key')))
    assert curator.run(force=True) == {'ran': False, 'why': 'no ANTHROPIC_API_KEY on the server'}


def test_disconnected_curator_does_not_call_the_model(app_module, monkeypatch):
    import curator
    import enrich
    monkeypatch.setattr(enrich, 'configured', lambda: True)
    monkeypatch.setattr(curator, '_ask', lambda p: (_ for _ in ()).throw(AssertionError('no call when disconnected')))
    principals.revoke(principals.owner(), 'curator')
    try:
        assert curator.run(force=True)['ran'] is False
    finally:
        principals.restore(principals.owner(), 'curator')


def test_curator_takes_the_hint(app_module, client, device_headers, monkeypatch):
    """A suggestion offered for days and never opened drops out of "next"."""
    from datetime import datetime, timedelta
    import curator
    import enrich
    prompts = []

    def fake_ask(prompt):
        prompts.append(prompt)
        return ({'note': 'n', 'next': [{'doc': 2, 'reason': 'a'}, {'doc': 1, 'reason': 'b'}], 'prune': [],
                 'threads': [{'name': 'T', 'summary': 's', 'documents': [1, 2]}]}, 'm', {})
    monkeypatch.setattr(enrich, 'configured', lambda: True)
    monkeypatch.setattr(curator, '_ask', fake_ask)

    def suggested():
        return [s['id'] for s in client.get('/api/kobo/sync', headers=device_headers).get_json()['suggestions']]

    curator._set('offered', {})
    assert curator.run(force=True)['ran'] and FOXES in suggested()
    offered = curator._get('offered')
    assert offered[FOXES]['runs'] == 1 and offered[BOOK]['runs'] == 1
    # the same two, offered again and again since four days ago; neither opened since
    long_ago = (datetime.utcnow() - timedelta(days=4)).isoformat()
    curator._set('offered', {FOXES: {'first': long_ago, 'runs': 3}, BOOK: {'first': long_ago, 'runs': 1}})
    assert curator.run(force=True)['ran']
    assert FOXES not in suggested() and BOOK in suggested()           # three offers and days: out; one offer: stays
    assert 'passed over' in prompts[-1] and curator._get('offered')[FOXES].get('passed')
    # it stays out on the next pass, and comes back into play after the fortnight
    assert curator.run(force=True)['ran'] and FOXES not in suggested()
    o = curator._get('offered')
    o[FOXES]['passed'] = (datetime.utcnow() - timedelta(days=15)).isoformat()
    curator._set('offered', o)
    assert curator.run(force=True)['ran'] and FOXES in suggested()
