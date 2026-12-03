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


def test_feedback_list_since_over_mcp_and_rest(client):
    tok, p = make_agent('Feedback reviewer', ['read'])
    first = rpc(client, tok, 'tools/call', {'name': 'feedback_list', 'arguments': {}}).get_json()['result']
    start = first['structuredContent']['next_since']
    for msg in ('one', 'two'):
        rpc(client, tok, 'tools/call', {'name': 'feedback_give', 'arguments': {'kind': 'idea', 'message': msg}})
    r = rpc(client, tok, 'tools/call', {'name': 'feedback_list', 'arguments': {'since': start}}).get_json()['result']
    got = r['structuredContent']
    assert [f['message'] for f in got['feedback']] == ['one', 'two']
    assert got['feedback'][0]['agent_name'].startswith('Feedback reviewer') and got['more'] is False
    again = client.get(f'/api/agent/v1/feedback?since={got["next_since"]}', headers={'Authorization': 'Bearer ' + tok}).get_json()
    assert again['feedback'] == [] and again['next_since'] == got['next_since']


def test_feedback_page_needs_login_and_lists_everything(client):
    from conftest import login
    import pkm.feedback as fb
    from pkm import principals
    tok, p = make_agent('Feedback page', ['read'])
    rpc(client, tok, 'tools/call', {'name': 'feedback_give', 'arguments': {'kind': 'problem', 'message': 'Shown on the page'}})
    fid = [f for f in fb.recent() if f['agent'] == p.id][0]['id']
    assert client.get('/agents/feedback').status_code in (302, 401)
    login(client)
    assert client.get('/feedback').status_code == 302
    page = client.get('/agents/feedback').get_data(as_text=True)
    assert 'Shown on the page' in page and 'Feedback page' in page
    fb.resolve(principals.owner(), fid)
    assert 'Shown on the page' not in client.get('/agents/feedback').get_data(as_text=True)
    assert 'Shown on the page' in client.get('/agents/feedback?show=all').get_data(as_text=True)
