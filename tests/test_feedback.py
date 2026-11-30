import json

from conftest import make_agent
from test_surfaces import rpc


def test_feedback_tool_records_and_owner_resolves(client):
    import pkm.feedback as fb
    from pkm import principals
    tok, p = make_agent('Feedbacker', ['read'])
    names = [t['name'] for t in rpc(client, tok, 'tools/list').get_json()['result']['tools']]
    assert 'feedback_give' in names  # needs nothing beyond being connected
    r = rpc(client, tok, 'tools/call', {'name': 'feedback_give', 'arguments': {
        'kind': 'confusing', 'tool': 'note_add', 'message': 'The anchor result was not explained.'}}).get_json()['result']
    assert r['isError'] is False and r['structuredContent']['ok']
    rows = fb.recent(open_only=True)
    mine = [f for f in rows if f['agent'] == p.id]
    assert mine and mine[0]['kind'] == 'confusing' and mine[0]['tool'] == 'note_add' and mine[0]['via'] == 'mcp'
    bad = rpc(client, tok, 'tools/call', {'name': 'feedback_give', 'arguments': {
        'kind': 'rant', 'message': 'x'}}).get_json()['result']
    assert bad['isError'] is True
    fb.resolve(principals.owner(), mine[0]['id'])
    assert not [f for f in fb.recent(open_only=True) if f['id'] == mine[0]['id']]


def test_feedback_over_rest(client):
    tok, p = make_agent('Feedbacker REST', ['read'])
    r = client.post('/api/agent/v1/feedback', data=json.dumps({'kind': 'works_well', 'message': 'Quoting to anchor is great.'}),
                    headers={'Authorization': 'Bearer ' + tok}, content_type='application/json')
    assert r.status_code == 200 and r.get_json()['ok']
