"""REST, MCP and OAuth, end to end through the Flask test client."""

import json
from urllib.parse import parse_qs, urlparse

import pytest

from pkm import principals

from conftest import BOOK, FOXES, login, make_agent, pkce

BASE = 'http://localhost:5000'
FILLER = ('The budget line needs a second look before anyone signs it off, and the hiring plan depends on it. '
          'Roadmap items are listed in order of how much they unblock, not in order of size. ') * 3


def H(tok, **extra):
    return {'Authorization': 'Bearer ' + tok, **extra}


# ------------------------------------------------------------------ REST

def test_rest_auth_scope_and_revocation(client):
    tok, p = make_agent('Rest', ['read'])
    assert client.get('/api/agent/v1/me', headers=H(tok)).get_json()['id'] == p.id
    r = client.get('/api/agent/v1/me', headers=H('pkm_wrong'))
    assert r.status_code == 401 and r.get_json()['error']['code'] == 'unauthorized'
    r = client.post('/api/agent/v1/documents', json={'text': 'hello ' * 30}, headers=H(tok))
    assert r.status_code == 403 and r.get_json()['error'] == {'code': 'insufficient_scope', 'scope': 'documents:write',
                                                               'message': 'this needs the "documents:write" scope'}
    principals.revoke(principals.owner(), p.id)
    assert client.get('/api/agent/v1/me', headers=H(tok)).status_code == 401


def test_rest_flow(client, device_headers):
    tok, p = make_agent('Rest flow')
    r = client.post('/api/agent/v1/documents', headers=H(tok), json={
        'markdown': '# Briefing pack\n\nThe meeting covers **three** things.\n\n- Budget\n- Hiring\n- Roadmap\n\n'
                    '> Decide by Friday.\n\nEverything else can wait until the next quarter begins. ' + FILLER,
        'note': 'For Thursday', 'ttl': '3d'})
    assert r.status_code == 200, r.data
    d = r.get_json()
    assert d['status'] == 'ready' and d['title'] == 'Briefing pack' and d['expires_at']
    text = client.get(f'/api/agent/v1/documents/{d["id"]}/text', headers=H(tok)).get_json()['text']
    assert '[0] The meeting covers three things.' in text and '- Budget' in text and '> Decide by Friday.' in text
    again = client.post('/api/agent/v1/documents', headers=H(tok), json={
        'markdown': '# Briefing pack\n\nThe meeting covers **three** things.\n\n- Budget\n- Hiring\n- Roadmap\n\n'
                    '> Decide by Friday.\n\nEverything else can wait until the next quarter begins. ' + FILLER}).get_json()
    assert again['duplicate_of'] == d['id']
    n = client.post(f'/api/agent/v1/documents/{d["id"]}/notes', headers=H(tok),
                    json={'quote': 'Decide by Friday', 'body': 'Friday is a holiday.'}).get_json()
    assert n['anchor'] == 'exact' and n['block'] == 4
    r = client.put('/api/agent/v1/cards/today', headers=H(tok), json={
        'kind': 'agenda', 'title': 'Thursday', 'body': {'rows': [{'time': '10:00', 'label': 'Briefing'}]}})
    assert r.status_code == 200
    feed = client.get('/api/agent/v1/feed', headers=H(tok)).get_json()
    assert any(c['key'] == 'today' for c in feed['mine'])
    ev = client.get('/api/agent/v1/events?cursor=0&kind=document.&mine=1', headers=H(tok)).get_json()
    assert ev['events'][0]['kind'] == 'document.added'
    r = client.get('/api/agent/v1/documents?q=briefing', headers=H(tok)).get_json()
    assert [x['id'] for x in r['documents']] == [d['id']]
    r = client.get('/api/agent/v1/documents/nope', headers=H(tok))
    assert r.status_code == 404 and r.get_json()['error']['code'] == 'not_found'
    r = client.post('/api/agent/v1/tools/card_upsert', headers=H(tok), json={'key': 'x', 'kind': 'brief', 'title': 't'})
    assert r.status_code == 400


def test_legacy_token_keeps_working_and_can_be_revoked(client):
    import agent_api
    legacy = agent_api.agent_token()
    assert client.get('/api/agent/library', headers=H(legacy)).status_code == 200
    me = client.get('/api/agent/v1/me', headers=H(legacy)).get_json()
    assert me['id'] == 'legacy' and me['scopes'] == ['organise', 'read']
    principals.revoke(principals.owner(), 'legacy')
    try:
        assert client.get('/api/agent/library', headers=H(legacy)).status_code == 401
    finally:
        principals.restore(principals.owner(), 'legacy')
    assert client.get('/api/agent/library', headers=H(legacy)).status_code == 200


# ------------------------------------------------------------------ MCP

def rpc(client, tok, method, params=None, id_=1, headers=None, modern=False):
    body = {'jsonrpc': '2.0', 'method': method}
    if id_ is not None:
        body['id'] = id_
    params = dict(params or {})
    h = {'Accept': 'application/json, text/event-stream', **(headers or {})}
    if tok:
        h['Authorization'] = 'Bearer ' + tok
    if modern:
        params['_meta'] = {'io.modelcontextprotocol/protocolVersion': '2026-07-28',
                           'io.modelcontextprotocol/clientInfo': {'name': 'test', 'version': '1'},
                           'io.modelcontextprotocol/clientCapabilities': {}}
        h.setdefault('MCP-Protocol-Version', '2026-07-28')
        h.setdefault('Mcp-Method', method)
        if method == 'tools/call':
            h.setdefault('Mcp-Name', params.get('name'))
    if params:
        body['params'] = params
    return client.post('/mcp', data=json.dumps(body), headers=h, content_type='application/json')


def test_mcp_legacy_handshake_and_tool_call(client):
    tok, p = make_agent('MCP legacy', ['read', 'notes:write'])
    r = rpc(client, tok, 'initialize', {'protocolVersion': '2025-06-18', 'capabilities': {},
                                        'clientInfo': {'name': 't', 'version': '1'}})
    res = r.get_json()['result']
    assert res['protocolVersion'] == '2025-06-18' and 'tools' in res['capabilities']
    assert 'quote' in res['instructions'] and res['serverInfo']['name']
    assert 'Mcp-Session-Id' not in r.headers
    assert rpc(client, tok, 'notifications/initialized', id_=None,
               headers={'MCP-Protocol-Version': '2025-06-18'}).status_code == 202
    assert rpc(client, tok, 'ping', headers={'MCP-Protocol-Version': '2025-06-18'}).get_json()['result'] == {}
    names = [t['name'] for t in rpc(client, tok, 'tools/list').get_json()['result']['tools']]
    assert 'note_add' in names and 'document_add' not in names and 'card_upsert' not in names
    r = rpc(client, tok, 'tools/call', {'name': 'note_add', 'arguments': {
        'article_id': FOXES, 'quote': 'lazy dog', 'body': 'Not so lazy.'}}).get_json()['result']
    assert r['isError'] is False and r['structuredContent']['anchor'] == 'exact'
    assert json.loads(r['content'][0]['text'])['block'] == 0
    r = rpc(client, tok, 'tools/call', {'name': 'document_add', 'arguments': {'text': 'x'}}).get_json()['result']
    assert r['isError'] and 'documents:write' in r['content'][0]['text']
    r = rpc(client, tok, 'tools/call', {'name': 'document_get', 'arguments': {'id': 'nope'}}).get_json()['result']
    assert r['isError'] and r['content'][0]['text'].startswith('not_found')
    assert rpc(client, tok, 'nope/nope').get_json()['error']['code'] == -32601
    assert rpc(client, tok, 'ping', headers={'MCP-Protocol-Version': '1999-01-01'}).status_code == 400


def test_mcp_modern_requests(client):
    tok, p = make_agent('MCP modern')
    r = rpc(client, tok, 'server/discover', modern=True)
    res = r.get_json()['result']
    assert res['resultType'] == 'complete' and '2026-07-28' in res['supportedVersions'] and res['instructions']
    r = rpc(client, tok, 'tools/call', {'name': 'library_search', 'arguments': {'query': 'foxes'}}, modern=True)
    res = r.get_json()['result']
    assert res['resultType'] == 'complete' and res['structuredContent']['documents'][0]['id'] == FOXES
    r = rpc(client, tok, 'tools/call', {'name': 'library_search', 'arguments': {}}, modern=True,
            headers={'Mcp-Name': 'document_get'})
    assert r.status_code == 400 and r.get_json()['error']['code'] == -32020
    r = rpc(client, tok, 'tools/list', modern=True, headers={'MCP-Protocol-Version': '2025-06-18'})
    assert r.status_code == 400 and r.get_json()['error']['code'] == -32020
    body = {'jsonrpc': '2.0', 'id': 1, 'method': 'tools/list',
            'params': {'_meta': {'io.modelcontextprotocol/protocolVersion': '2099-01-01'}}}
    r = client.post('/mcp', json=body, headers=H(tok, **{'MCP-Protocol-Version': '2099-01-01', 'Mcp-Method': 'tools/list'}))
    assert r.status_code == 400 and r.get_json()['error']['code'] == -32022
    assert '2026-07-28' in r.get_json()['error']['data']['supported']
    assert rpc(client, tok, 'nope/nope', modern=True).status_code == 404


def test_mcp_transport_rules(client):
    tok, _ = make_agent('MCP rules')
    r = client.post('/mcp', json={'jsonrpc': '2.0', 'id': 1, 'method': 'ping'})
    assert r.status_code == 401
    www = r.headers['WWW-Authenticate']
    assert www.startswith('Bearer ') and f'resource_metadata="{BASE}/.well-known/oauth-protected-resource/mcp"' in www
    assert client.get('/mcp', headers=H(tok)).status_code == 405
    assert client.delete('/mcp', headers=H(tok)).status_code == 405
    assert rpc(client, tok, 'ping', headers={'Origin': 'https://evil.example'}).status_code == 403
    assert rpc(client, tok, 'ping', headers={'Origin': 'https://claude.ai'}).status_code == 200
    assert client.post('/mcp', data='[{}]', headers=H(tok), content_type='application/json').status_code == 400
    assert client.post('/mcp', data='{bad', headers=H(tok), content_type='application/json').status_code == 400


# ------------------------------------------------------------------ OAuth

def test_metadata_documents(client):
    prm = client.get('/.well-known/oauth-protected-resource/mcp').get_json()
    assert prm['resource'] == BASE + '/mcp' and prm['authorization_servers'] == [BASE]
    assert client.get('/.well-known/oauth-protected-resource').get_json() == prm
    asm = client.get('/.well-known/oauth-authorization-server').get_json()
    assert asm['issuer'] == BASE and asm['code_challenge_methods_supported'] == ['S256']
    assert asm['client_id_metadata_document_supported'] is True and 'none' in asm['token_endpoint_auth_methods_supported']
    assert asm['registration_endpoint'] == BASE + '/oauth/register'


def _register(client, redirect='https://claude.ai/api/mcp/auth_callback', name='Claude'):
    r = client.post('/oauth/register', json={'client_name': name, 'redirect_uris': [redirect],
                                             'grant_types': ['authorization_code', 'refresh_token'],
                                             'token_endpoint_auth_method': 'none'})
    assert r.status_code == 201, r.data
    return r.get_json()['client_id']


def _authorize(client, client_id, challenge, redirect='https://claude.ai/api/mcp/auth_callback',
               resource=BASE + '/mcp', scope=None, allow=True, uncheck=()):
    q = {'response_type': 'code', 'client_id': client_id, 'redirect_uri': redirect, 'state': 'st8',
         'code_challenge': challenge, 'code_challenge_method': 'S256', 'resource': resource,
         'scope': scope or 'read documents:write notes:write organise feed:write'}
    r = client.get('/oauth/authorize', query_string=q)
    if r.status_code == 302 and '/login' in r.headers['Location']:
        login(client)
        r = client.get('/oauth/authorize', query_string=q)
    if r.status_code == 302:
        return r                                      # an error sent back to the client
    page = r.get_data(as_text=True)
    assert 'Connect' in page, page
    with client.session_transaction() as s:
        csrf = s['pkm_csrf']
        nonce = list(s['pkm_oauth'])[-1]
    scopes = [s for s in q['scope'].split() if s not in uncheck]
    return client.post('/oauth/authorize', data={'csrf': csrf, 'req': nonce, 'scope': scopes,
                                                 'decision': 'allow' if allow else 'deny', 'agent_name': 'Claude'})


def _code(resp):
    q = parse_qs(urlparse(resp.headers['Location']).query)
    assert q.get('state') == ['st8'] and q.get('iss') == [BASE]
    return q


def test_oauth_happy_path_refresh_and_revoke(client):
    cid = _register(client)
    verifier, challenge = pkce()
    r = _authorize(client, cid, challenge, uncheck=('feed:write',))
    q = _code(r)
    tok = client.post('/oauth/token', data={'grant_type': 'authorization_code', 'code': q['code'][0], 'client_id': cid,
                                            'redirect_uri': 'https://claude.ai/api/mcp/auth_callback',
                                            'code_verifier': verifier, 'resource': BASE + '/mcp'})
    assert tok.status_code == 200, tok.data
    t = tok.get_json()
    assert t['token_type'] == 'Bearer' and t['expires_in'] == 3600 and tok.headers['Cache-Control'] == 'no-store'
    assert set(t['scope'].split()) == {'read', 'documents:write', 'notes:write', 'organise'}
    names = [x['name'] for x in rpc(client, t['access_token'], 'tools/list').get_json()['result']['tools']]
    assert 'note_add' in names and 'card_upsert' not in names
    r = rpc(client, t['access_token'], 'tools/call', {'name': 'reading_stats', 'arguments': {'days': 3650}})
    assert r.get_json()['result']['isError'] is False
    agent_id = r and [a for a in principals.list_all() if a['kind'] == 'oauth' and a['client_id'] == cid][0]['id']
    # OAuth tokens are for /mcp only
    assert client.get('/api/agent/v1/me', headers=H(t['access_token'])).status_code == 401
    # refresh rotates; replaying the old refresh token kills the chain
    r1 = client.post('/oauth/token', data={'grant_type': 'refresh_token', 'refresh_token': t['refresh_token'],
                                           'client_id': cid}).get_json()
    assert r1['access_token'] != t['access_token']
    assert rpc(client, r1['access_token'], 'ping').status_code == 200
    assert client.post('/oauth/token', data={'grant_type': 'refresh_token', 'refresh_token': t['refresh_token'],
                                             'client_id': cid}).get_json()['error'] == 'invalid_grant'
    assert rpc(client, r1['access_token'], 'ping').status_code == 401
    # the code is single use
    again = client.post('/oauth/token', data={'grant_type': 'authorization_code', 'code': q['code'][0], 'client_id': cid,
                                              'redirect_uri': 'https://claude.ai/api/mcp/auth_callback',
                                              'code_verifier': verifier})
    assert again.status_code == 400 and again.get_json()['error'] == 'invalid_grant'
    # a fresh grant, then revocation from the owner's page disconnects it
    verifier, challenge = pkce()
    t2 = client.post('/oauth/token', data={'grant_type': 'authorization_code', 'code': _code(_authorize(client, cid, challenge))['code'][0],
                                           'client_id': cid, 'redirect_uri': 'https://claude.ai/api/mcp/auth_callback',
                                           'code_verifier': verifier}).get_json()
    assert [a for a in principals.list_all() if a['client_id'] == cid][0]['id'] == agent_id   # same agent again
    assert rpc(client, t2['access_token'], 'ping').status_code == 200
    assert client.post('/oauth/revoke', data={'token': t2['refresh_token']}).status_code == 200
    assert rpc(client, t2['access_token'], 'ping').status_code == 401


def test_oauth_pkce_and_request_failures(client):
    cid = _register(client, name='Bad PKCE')
    verifier, challenge = pkce()
    q = _code(_authorize(client, cid, challenge))
    r = client.post('/oauth/token', data={'grant_type': 'authorization_code', 'code': q['code'][0], 'client_id': cid,
                                          'redirect_uri': 'https://claude.ai/api/mcp/auth_callback',
                                          'code_verifier': 'x' * 50})
    assert r.status_code == 400 and r.get_json() == {'error': 'invalid_grant', 'error_description': 'PKCE verification failed'}
    # no PKCE at all / plain method / wrong resource -> errors sent back to the client
    login(client)
    r = client.get('/oauth/authorize', query_string={'response_type': 'code', 'client_id': cid, 'state': 'st8',
                                                     'redirect_uri': 'https://claude.ai/api/mcp/auth_callback'})
    assert parse_qs(urlparse(r.headers['Location']).query)['error'] == ['invalid_request']
    r = _authorize(client, cid, challenge, resource='https://elsewhere.example/mcp')
    assert parse_qs(urlparse(r.headers['Location']).query)['error'] == ['invalid_target']
    # an unregistered redirect is never redirected to
    r = client.get('/oauth/authorize', query_string={'response_type': 'code', 'client_id': cid,
                                                     'redirect_uri': 'https://evil.example/cb', 'code_challenge': challenge,
                                                     'code_challenge_method': 'S256'})
    assert r.status_code == 400
    # denial
    assert _code(_authorize(client, cid, challenge, allow=False))['error'] == ['access_denied']
    assert client.post('/oauth/token', data={'grant_type': 'password'}).get_json()['error'] == 'unsupported_grant_type'
    assert client.post('/oauth/register', json={'redirect_uris': ['http://evil.example/cb']}).status_code == 400


def test_oauth_loopback_any_port_and_cimd(client, monkeypatch):
    from pkm import oauth
    url = 'https://claude.ai/oauth/claude-code-client-metadata'
    monkeypatch.setattr(oauth, '_fetch_cimd', lambda cid: ('Claude Code', ['http://localhost/callback',
                                                                           'http://127.0.0.1/callback'], {}))
    verifier, challenge = pkce()
    r = _authorize(client, url, challenge, redirect='http://localhost:53117/callback')
    q = _code(r)
    t = client.post('/oauth/token', data={'grant_type': 'authorization_code', 'code': q['code'][0], 'client_id': url,
                                          'redirect_uri': 'http://localhost:53117/callback', 'code_verifier': verifier})
    assert t.status_code == 200
    assert rpc(client, t.get_json()['access_token'], 'ping').status_code == 200
    r = client.get('/oauth/authorize', query_string={'response_type': 'code', 'client_id': url,
                                                     'redirect_uri': 'http://localhost:53117/other'})
    assert r.status_code == 400
