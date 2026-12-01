"""One way in: a link is routed to the audio queue or the reading list."""
import io

import intake
from conftest import login
from pkm import ingest

ARTICLE = b'<html><head><title>On Tides Again</title></head><body><article><h1>On Tides Again</h1>' + \
    b''.join(b'<p>The harbour empties and fills on a clock older than the town, number %d.</p>' % i for i in range(12)) + \
    b'</article></body></html>'
PLAYER = b'''<html><head><meta property="og:type" content="video.other"><title>Episode 12</title></head>
<body><main><h1>Episode 12</h1><p>Listen to the episode.</p><audio src="e12.mp3"></audio></main></body></html>'''


class FakeDb:
    def __init__(self):
        self.urls = []

    def add_item(self, url):
        self.urls.append(url)
        return len(self.urls)


def test_known_audio():
    assert intake.known_audio('https://www.youtube.com/watch?v=abc') and intake.known_audio('https://youtu.be/abc')
    assert intake.known_audio('https://cdn.example.org/shows/ep1.mp3?x=1')
    assert not intake.known_audio('https://notyoutube.com.example.org/essay')


def test_link_routing(app_module, monkeypatch):
    db = FakeDb()
    monkeypatch.setattr(intake, '_to_instapaper', lambda url: False)
    assert intake.add_link(db, 'https://youtu.be/abc')['went'] == 'audio'
    monkeypatch.setattr(ingest, 'safe_get', lambda url, **k: (url, 'text/html', ARTICLE))
    d = intake.add_link(db, 'https://tides.example/again')
    assert d['went'] == 'reading' and d['title'] == 'On Tides Again' and d['added_by'] == 'user'
    assert intake.add_link(db, 'https://tides.example/again')['duplicate_of'] == d['id']
    monkeypatch.setattr(ingest, 'safe_get', lambda url, **k: (url, 'text/html', PLAYER))
    assert intake.add_link(db, 'https://show.example/e12')['went'] == 'audio'          # a player with a caption
    assert intake.add_link(db, 'https://tides.example/other', 'audio')['went'] == 'audio'  # told to

    def media(url, **k):
        assert k.get('refuse_media')
        raise ingest.NotText('audio')
    monkeypatch.setattr(ingest, 'safe_get', media)
    assert intake.add_link(db, 'https://files.example/talk')['went'] == 'audio'         # served as audio/*
    assert db.urls == ['https://youtu.be/abc', 'https://show.example/e12', 'https://tides.example/other', 'https://files.example/talk']


def test_unreadable_link_falls_back_to_instapaper(app_module, monkeypatch):
    def blocked(url, **k):
        raise ingest.Invalid('HTTP 403')
    monkeypatch.setattr(ingest, 'safe_get', blocked)
    monkeypatch.setattr(intake, '_to_instapaper', lambda url: True)
    assert intake.add_link(FakeDb(), 'https://walled.example/piece')['went'] == 'instapaper'


def test_add_endpoint(app_module, client, monkeypatch):
    assert client.post('/api/add', json={'url': 'https://x.example/a'}).status_code in (302, 401)   # needs the login
    login(client)
    monkeypatch.setattr(intake, '_to_instapaper', lambda url: False)
    monkeypatch.setattr(ingest, 'safe_get', lambda url, **k: (url, 'text/html', ARTICLE.replace(b'Again', b'Thrice')))
    r = client.post('/api/add', json={'url': 'https://tides.example/thrice'})
    assert r.status_code == 200 and r.get_json()['went'] == 'reading'
    assert client.post('/api/add', json={'url': 'ftp://x'}).status_code == 400
    r = client.post('/api/add', data={'file': (io.BytesIO(b'\x00\x01\x02'), 'thing.bin')}, content_type='multipart/form-data')
    assert r.status_code == 400
    r = client.post('/api/add', data={'file': (io.BytesIO(b'A note to self, long enough to keep.\n\nSecond paragraph.'), 'notes.txt')},
                    content_type='multipart/form-data')
    assert r.status_code == 200 and r.get_json()['went'] == 'reading'      # plain text is a document too


def test_scratchpad_from_the_device(app_module, client, device_headers, agent):
    from conftest import push
    from pkm import tools
    _, p = agent
    assert tools.call(p, 'scratchpad_get', {})['text'] == ''
    push(client, device_headers, [{'id': 'sp1', 'op': 'scratchpad', 'data': {
        'text': 'fix the wake', 'ts': '2026-12-01T10:00:00Z',
        'blocks': [{'t': 'text', 'text': 'fix the wake'}, {'t': 'ink', 'strokes': [[[1, 2], [3, 4]]], 'w': 900, 'h': 40}]}}])
    push(client, device_headers, [{'id': 'sp0', 'op': 'scratchpad', 'data': {'text': 'older', 'ts': '2026-11-30T10:00:00Z'}}])
    got = tools.call(p, 'scratchpad_get', {})
    assert got['text'] == 'fix the wake' and got['handwriting'] == 1 and got['updated_at'] == '2026-12-01T10:00:00Z'
    assert client.get('/api/kobo/scratchpad', headers=device_headers).get_json()['text'] == 'fix the wake'


def test_firmware_is_stored_and_served(client, device_headers):
    import io
    assert client.get('/api/kobo/firmware?app=listenlater', headers=device_headers).get_json()['build'] is None
    form = {'app': 'listenlater', 'build': 'abc1234', 'seq': '100', 'sha256': 'a' * 64, 'sig': 'b' * 128,
            'file': (io.BytesIO(b'gzbytes'), 'listenlater.gz')}
    r = client.post('/api/kobo/firmware', data=form, headers=device_headers, content_type='multipart/form-data')
    assert r.status_code == 200 and r.get_json()['build'] == 'abc1234' and r.get_json()['seq'] == 100
    assert client.get('/api/kobo/firmware/listenlater.gz', headers=device_headers).data == b'gzbytes'
    assert client.get('/api/kobo/firmware?app=listenlater').status_code in (401, 403)
    bad = dict(form, sig='zz', file=(io.BytesIO(b'x'), 'x.gz'))
    assert client.post('/api/kobo/firmware', data=bad, headers=device_headers,
                       content_type='multipart/form-data').status_code == 400
