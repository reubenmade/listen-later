"""Hyperlinks survive into the blocks the clients read: block.links = [{s, n, u}]."""
import kobo_sync


def blocks(html, base='https://site.com/post'):
    return kobo_sync.html_to_blocks(html, '', base)[0]


def spans(b):
    return [(b['text'][l['s']:l['s'] + l['n']], l['u']) for l in b.get('links', [])]


def test_links_are_kept_with_their_text_and_absolute_address():
    b = blocks('<p>Hello <a href="/x">big <b>world</b></a>, and <a href="https://e.com/y"> more </a>.</p>')
    assert b[0]['text'] == 'Hello big world, and more .'
    assert spans(b[0]) == [('big world', 'https://site.com/x'), ('more', 'https://e.com/y')]


def test_list_items_and_plain_blocks():
    b = blocks('<p>None here</p><ul><li><a href="http://z.org">z</a> end</li></ul>')
    assert 'links' not in b[0]
    assert spans(b[1]) == [('z', 'http://z.org')]


def test_only_web_links_count_and_text_is_unchanged():
    plain = blocks('<p>See mail and anchor here.</p>')[0]['text']
    b = blocks('<p>See <a href="mailto:a@b.c">mail</a> and <a href="#top">anchor</a> <a href="javascript:x()">here</a>.</p>')
    assert b[0]['text'] == plain and 'links' not in b[0]


PAGE = b'<html><head><title>Elsewhere</title></head><body><article><p>' + b'Words in a page. ' * 20 + \
    b'<a href="/more">Read more</a></p></article></body></html>'


def test_peek_shows_a_linked_page_and_save_adds_it(app_module, client, device_headers, monkeypatch):
    from pkm import ingest
    monkeypatch.setattr(ingest, 'safe_get', lambda url, **k: ('https://other.example/post', 'text/html', PAGE))
    monkeypatch.setattr(ingest, 'probe', lambda url, **k: {'url': 'https://other.example/post', 'ctype': 'text/html', 'data': PAGE, 'size': None, 'filename': '', 'whole': True})
    r = client.get('/api/kobo/peek?url=https://other.example/post', headers=device_headers)
    j = r.get_json()
    assert r.status_code == 200 and j['kind'] == 'page' and j['title'] == 'Elsewhere' and j['source'] == 'other.example'
    assert j['blocks'][0]['links'][0]['u'] == 'https://other.example/more'
    assert client.get('/api/kobo/peek?url=file:///etc/passwd', headers=device_headers).status_code == 400
    r = client.post('/api/kobo/save-url', json={'url': 'https://other.example/post'}, headers=device_headers)
    assert r.status_code == 200 and r.get_json()['title'] == 'Elsewhere'
    again = client.post('/api/kobo/save-url', json={'url': 'https://other.example/post'}, headers=device_headers)
    assert again.get_json()['duplicate_of']
