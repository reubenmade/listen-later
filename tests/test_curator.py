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
