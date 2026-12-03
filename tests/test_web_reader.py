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


def test_document_download_carries_what_was_left_after_the_last_page(app_module, client, device_headers):
    """END-01 on a second client: the newest `reflect` event comes back whole on
    the document's download, so the web shows it and carries on from it."""
    from conftest import FOXES
    blocks = [{'t': 'text', 'text': 'They cache food.'}, {'t': 'ink', 'strokes': [[[1, 2, 30], [3, 4, 31]]], 'w': 700, 'h': 20}]
    for op_id, ts, rating in (('wr-1', '2026-12-03T08:00:00Z', 2), ('wr-2', '2026-12-03T09:00:00Z', 4)):
        push(client, device_headers, [{'id': op_id, 'op': 'event', 'data': {'type': 'reflect', 'article': FOXES, 'ts': ts, 'data': {
            'rating': rating, 'question': 'Why that one?', 'answer': 'They cache food.', 'answer_ink': 1, 'answer_blocks': blocks,
            'connects': ['Wild Things'], 'connect': '', 'connect_ink': 0, 'connect_blocks': []}}}], device='web')
    got = client.get(f'/api/kobo/articles/{FOXES}', headers=device_headers).get_json()['reflection']
    assert got['rating'] == 4 and got['answer_blocks'] == blocks and got['connects'] == ['Wild Things']
    assert got['ts'] == '2026-12-03T09:00:00Z' and 'connect_blocks' not in got          # empty values are left out
    listing = client.get('/api/kobo/sync', headers=device_headers).get_json()
    assert all('reflection' not in a for a in listing['articles'])                     # the listing stays light


def test_reading_on_paper_follows_the_book_to_every_client(app_module, client, device_headers):
    """READ-16: how a book opens (paper or screen), the page shift and the pace
    on paper are shared. A Kobo from before the 'paper' event is read from its
    open and paper_pages events; once a client sends 'paper', the newest wins."""
    from conftest import BOOK
    push(client, device_headers, [
        {'id': 'pp-1', 'op': 'event', 'data': {'type': 'open', 'article': BOOK, 'ts': '2026-12-03T07:00:00Z', 'data': {'paper': True}}},
        {'id': 'pp-2', 'op': 'event', 'data': {'type': 'paper_pages', 'article': BOOK, 'ts': '2026-12-03T07:01:00Z', 'data': {'shift': 2}}},
    ])
    got = client.get(f'/api/kobo/articles/{BOOK}', headers=device_headers).get_json()['paper']
    assert got == {'mode': 'paper', 'shift': 2, 'checked': True, 'wpm': None, 'ts': '2026-12-03T07:01:00Z'}
    listed = {a['id']: a for a in client.get('/api/kobo/sync', headers=device_headers).get_json()['articles']}
    assert listed[BOOK]['paper']['mode'] == 'paper'
    # an open on screen elsewhere (old clients): the book opens on screen from then on
    push(client, device_headers, [{'id': 'pp-3', 'op': 'event', 'data': {'type': 'open', 'article': BOOK, 'ts': '2026-12-03T08:00:00Z', 'data': {'pages': 300}}}], device='web')
    got = client.get(f'/api/kobo/articles/{BOOK}', headers=device_headers).get_json()['paper']
    assert got['mode'] == 'screen' and got['shift'] == 2
    # the whole state, sent by a client that knows it; a later plain open no longer counts
    push(client, device_headers, [
        {'id': 'pp-4', 'op': 'event', 'data': {'type': 'paper', 'article': BOOK, 'ts': '2026-12-03T09:00:00Z',
                                               'data': {'mode': 'paper', 'shift': -1, 'checked': True, 'wpm': 241.37}}},
        {'id': 'pp-5', 'op': 'event', 'data': {'type': 'open', 'article': BOOK, 'ts': '2026-12-03T10:00:00Z', 'data': {}}},
    ], device='web')
    got = client.get(f'/api/kobo/articles/{BOOK}', headers=device_headers).get_json()['paper']
    assert got == {'mode': 'paper', 'shift': -1, 'checked': True, 'wpm': 241.4, 'ts': '2026-12-03T09:00:00Z'}
    push(client, device_headers, [{'id': 'pp-6', 'op': 'event', 'data': {'type': 'paper', 'article': BOOK, 'ts': '2026-12-03T11:00:00Z',
                                                                         'data': {'mode': 'screen', 'shift': -1, 'checked': True, 'wpm': 5000}}}])
    got = client.get(f'/api/kobo/articles/{BOOK}', headers=device_headers).get_json()['paper']
    assert got['mode'] == 'screen' and got['wpm'] is None          # an impossible pace is not kept


def test_bionic_reading_is_a_shared_setting(app_module, client, device_headers):
    """READ-17: the Kobo's bionic switch reaches the web (and back) like the
    other layout keys; a client that sends only one key keeps the others."""
    client.put('/api/kobo/settings', headers=device_headers, json={
        'reader': {'font': 'atkinson', 'size': 5, 'bionic': True}, 'ts': '2026-12-03T08:00:00Z'})
    login(client)
    got = client.get('/api/kobo/settings').get_json()['reader']
    assert got['bionic'] is True and got['font'] == 'atkinson'
    client.put('/api/kobo/settings', json={'reader': {'bionic': False}, 'ts': '2026-12-03T09:00:00Z'})
    got = client.get('/api/kobo/settings', headers=device_headers).get_json()['reader']
    assert got == {'font': 'atkinson', 'size': 5, 'bionic': False}
