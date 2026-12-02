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


def test_curator_is_told_what_was_ignored(app_module, client, device_headers, monkeypatch):
    """A suggestion left alone is reported to the model as a count against it,
    never blocked; opening it, or weeks without being offered, clears it."""
    from datetime import datetime, timedelta
    import curator
    import enrich
    prompts, answer = [], {'next': [{'doc': 2, 'reason': 'a'}, {'doc': 1, 'reason': 'b'}]}

    def fake_ask(prompt):
        prompts.append(prompt)
        return ({'note': 'n', 'next': answer['next'], 'prune': [],
                 'threads': [{'name': 'T', 'summary': 's', 'documents': [1, 2]}]}, 'm', {})
    monkeypatch.setattr(enrich, 'configured', lambda: True)
    monkeypatch.setattr(curator, '_ask', fake_ask)

    def suggested():
        return [s['id'] for s in client.get('/api/kobo/sync', headers=device_headers).get_json()['suggestions']]

    curator._set('offered', {})
    assert curator.run(force=True)['ran'] and FOXES in suggested()
    assert curator._get('offered')[FOXES]['runs'] == 1
    assert 'leaving alone' in prompts[-1] and 'not opened since' not in prompts[-1]    # nothing to report yet
    days_ago = (datetime.utcnow() - timedelta(days=4)).isoformat()
    curator._set('offered', {FOXES: {'first': days_ago, 'last': days_ago, 'runs': 3}})
    assert curator.run(force=True)['ran']
    assert '[1] in "next" 3 times over 4 days, not opened since' in prompts[-1]
    assert FOXES in suggested()                      # the model still chose it: nothing blocks it
    assert curator._get('offered')[FOXES]['runs'] == 4
    answer['next'] = [{'doc': 2, 'reason': 'a'}]     # the model leaves it out: the count against it stays
    assert curator.run(force=True)['ran'] and FOXES not in suggested()
    assert curator._get('offered')[FOXES]['runs'] == 4
    o = curator._get('offered')                      # ...and fades when it has not been offered for weeks
    o[FOXES]['last'] = (datetime.utcnow() - timedelta(days=22)).isoformat()
    curator._set('offered', o)
    assert curator.run(force=True)['ran'] and FOXES not in curator._get('offered')


def test_what_was_said_on_finishing_reaches_the_curator_and_agents(app_module, client, device_headers, monkeypatch):
    """The page after the last page (FEATURES.md END-01): a 'reflect' event
    carries a rating, an answer and what the piece connects to. The newest one
    per document is what the library, the document view and the curator see."""
    import agent_api
    import curator
    from conftest import push
    from pkm import documents

    def reflect(op_id, ts, **data):
        return {'id': op_id, 'op': 'event', 'data': {'type': 'reflect', 'article': FOXES, 'ts': ts, 'data': data}}
    push(client, device_headers, [
        reflect('rf-1', '2026-12-01T08:00:00Z', rating=2, question='Why do foxes den in towns?', answer='',
                connects=[], connect=''),
        reflect('rf-2', '2026-12-01T08:05:00Z', rating=5, question='Why do foxes den in towns?',
                answer='Because the bins are reliable.', connects=['Wild Things'],
                connect='The rewilding piece, from the other side.', connect_ink=3)])
    doc = next(d for d in agent_api.library_data()['documents'] if d['id'] == FOXES)
    r = doc['reflection']
    assert r['rating'] == 5 and r['rating_label'] == 'one to keep' and r['connects'] == ['Wild Things']
    assert r['answer'] == 'Because the bins are reliable.' and r['handwriting'] == 3
    assert documents.get(principals.owner(), FOXES)['reflection']['connect'].startswith('The rewilding piece')
    assert documents.get(principals.owner(), BOOK)['reflection'] is None
    _, prompt = curator._build_input(agent_api.library_data())
    said = prompt.split('## What they said on finishing something')[1].split('## Threads')[0]
    assert 'one to keep' in said and 'connects to: Wild Things' in said and 'The rewilding piece' in said
    assert 'Because the bins are reliable.' in said and 'not for me' not in said


def test_older_catalogue_entries_get_their_question(app_module, client, device_headers, monkeypatch):
    import json
    import enrich
    import kobo_sync
    conn = app_module.db.get_connection() if hasattr(app_module, 'db') else enrich._db.get_connection()
    conn.execute('''INSERT OR REPLACE INTO doc_enrichment (article_id, fp, text_hash, data, model, created_at)
                    VALUES (?, 'x', NULL, ?, 'm', '2026-01-01T00:00:00Z')''',
                 (FOXES, json.dumps({'title': 'Foxes', 'summary': 'Foxes moved into towns.', 'topics': ['foxes'],
                                     'doc_type': 'essay'})))
    conn.commit()
    conn.close()
    asked = []

    def fake(entries):
        asked.append(entries)
        return {i: 'What would you change about your bins?' for i, (_, d) in enumerate(entries)
                if d.get('topics') == ['foxes']}
    monkeypatch.setattr(enrich, 'configured', lambda: True)
    monkeypatch.setattr(enrich, '_questions', fake)
    rows = kobo_sync._queue_rows()
    assert enrich.backfill_questions(rows) == 1
    assert kobo_sync._catalogue_map()[FOXES]['question'] == 'What would you change about your bins?'
    assert enrich.backfill_questions(rows) == 0 and len(asked) == 1     # asked once, not on every sync
    sync = client.get('/api/kobo/sync', headers=device_headers).get_json()
    assert next(a for a in sync['articles'] if a['id'] == FOXES)['question'] == 'What would you change about your bins?'
