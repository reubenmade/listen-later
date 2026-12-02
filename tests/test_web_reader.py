"""The server side of the web reader's parity batch: the shared scratchpad
(DEV-10) and the lookup card's connect-src (LOOK-01, LOOK-02)."""
from conftest import login, push


def test_scratchpad_carries_its_blocks_and_the_web_can_write_it(app_module, client, device_headers, agent):
    from pkm import tools
    ink = {'t': 'ink', 'strokes': [[[5, 6], [7, 8]]], 'w': 1152, 'h': 30}
    push(client, device_headers, [{'id': 'wsp-kobo', 'op': 'scratchpad', 'data': {
        'text': 'from the kobo', 'ts': '2026-12-02T08:00:00Z',
        'blocks': [{'t': 'text', 'text': 'from the kobo'}, ink]}}])
    got = client.get('/api/kobo/scratchpad', headers=device_headers).get_json()
    assert got['text'] == 'from the kobo' and got['handwriting'] == 1
    assert got['blocks'] == [{'t': 'text', 'text': 'from the kobo'}, ink]      # additive: the ink comes back whole

    # the web reader rides the login session and sends the whole note, ink kept
    login(client)
    blocks = [{'t': 'text', 'text': 'from the kobo'}, ink, {'t': 'text', 'text': 'and the web'}]
    r = client.post('/api/kobo/push', json={'device': 'web', 'ops': [{'id': 'wsp-web', 'op': 'scratchpad', 'data': {
        'text': 'from the kobo\n\nand the web', 'blocks': blocks, 'ts': '2026-12-02T09:00:00Z'}}]})
    assert r.get_json()['stored'] == ['wsp-web']
    got = client.get('/api/kobo/scratchpad').get_json()
    assert got['blocks'] == blocks and got['updated_at'] == '2026-12-02T09:00:00Z' and got['handwriting'] == 1
    # an older copy (a client that had not seen the web's edit) does not overwrite it
    push(client, device_headers, [{'id': 'wsp-stale', 'op': 'scratchpad', 'data': {
        'text': 'stale', 'ts': '2026-12-02T08:30:00Z', 'blocks': [{'t': 'text', 'text': 'stale'}]}}])
    assert client.get('/api/kobo/scratchpad').get_json()['text'] == 'from the kobo\n\nand the web'
    # agents still read the text only
    _, p = agent
    assert 'blocks' not in tools.call(p, 'scratchpad_get', {})


def test_scratchpad_from_before_blocks_reads_as_one_text_block(app_module, client, device_headers):
    push(client, device_headers, [{'id': 'wsp-plain', 'op': 'scratchpad', 'data': {
        'text': 'just words', 'ts': '2026-12-03T08:00:00Z'}}])
    got = client.get('/api/kobo/scratchpad', headers=device_headers).get_json()
    assert got['blocks'] == [{'t': 'text', 'text': 'just words'}]


def test_reader_may_ask_the_lookup_services(app_module, client):
    login(client)
    r = client.get('/read')
    assert r.status_code == 200
    csp = r.headers['Content-Security-Policy']
    assert "connect-src 'self' https://api.dictionaryapi.dev https://en.wikipedia.org" in csp
    assert "default-src 'self'" in csp and "script-src 'self' 'unsafe-inline'" in csp
    # every other page keeps the app's own policy
    other = client.get('/kobo').headers['Content-Security-Policy']
    assert 'connect-src' not in other and 'wikipedia' not in other
