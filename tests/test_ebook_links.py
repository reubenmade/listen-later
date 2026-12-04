"""Browsing to a book file (LINK-02): a page's book links are marked, a book
file is recognised from its first bytes without fetching it whole, and saving
the address adds it to the library as a book."""
import io
import zipfile

from bs4 import BeautifulSoup

from pkm import ingest


def make_epub(title='A Small Book', author='Ann Author'):
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, 'w') as z:
        z.writestr(zipfile.ZipInfo('mimetype'), 'application/epub+zip')
        z.writestr('META-INF/container.xml', '<?xml version="1.0"?><container version="1.0" '
                   'xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles>'
                   '<rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>'
                   '</rootfiles></container>')
        z.writestr('OEBPS/content.opf', '<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" '
                   'version="3.0" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/">'
                   f'<dc:title>{title}</dc:title><dc:creator>{author}</dc:creator><dc:identifier id="id">x</dc:identifier>'
                   '</metadata><manifest><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest>'
                   '<spine><itemref idref="c1"/></spine></package>')
        z.writestr('OEBPS/c1.xhtml', '<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><head>'
                   '<title>One</title></head><body><h1>Chapter One</h1>'
                   + f'<p>{title}: it was a quiet morning and the words went on. </p>' * 30 + '</body></html>')
    return buf.getvalue()


def test_book_addresses_are_known_by_their_shape():
    assert ingest.ebook_format('https://www.gutenberg.org/ebooks/1342.epub3.images') == 'epub'
    assert ingest.ebook_format('https://www.gutenberg.org/ebooks/1342.kf8.images') == 'azw3'
    assert ingest.ebook_format('https://www.gutenberg.org/ebooks/1342.kindle.images') == 'mobi'
    assert ingest.ebook_format('https://standardebooks.org/x/downloads/a_b.kepub.epub?source=download') == 'epub'
    assert ingest.ebook_format('https://archive.org/download/item/item.pdf') == 'pdf'
    assert ingest.ebook_format('https://example.org/books.html') is None
    assert ingest.ebook_format('https://example.org/epub') is None


def test_a_page_lists_its_book_files_and_search_boxes():
    html = b'''<html><body><nav><form action="/search" method="get"><input type="search" name="q"
      placeholder="Search books"><input type="hidden" name="lang" value="en"></form></nav>
      <form method="post" action="/login"><input name="user"></form>
      <article><p>Read it <a href="/b/1.epub">EPUB</a> or <a href="/b/1.pdf">PDF</a> or <a href="/about">about</a>.</p></article>
      <aside><a href="https://cdn.example.org/1.azw3">Kindle</a> <a href="/b/1.epub">again</a></aside></body></html>'''
    soup = BeautifulSoup(html, 'lxml')
    files = ingest.page_files(soup, 'https://books.example.org/b/1')
    assert [(f['u'], f['f'], f['text']) for f in files] == [
        ('https://books.example.org/b/1.epub', 'epub', 'EPUB'),
        ('https://books.example.org/b/1.pdf', 'pdf', 'PDF'),
        ('https://cdn.example.org/1.azw3', 'azw3', 'Kindle')]
    assert ingest.page_searches(soup, 'https://books.example.org/b/1') == [
        {'action': 'https://books.example.org/search', 'field': 'q', 'hidden': {'lang': 'en'}, 'label': 'Search books'}]


def test_file_format_from_first_bytes():
    epub = make_epub()
    assert ingest.file_format('https://x.org/dl?id=3', 'application/octet-stream', epub[:4096]) == 'epub'
    assert ingest.file_format('https://x.org/dl', '', b'%PDF-1.7 ...') == 'pdf'
    assert ingest.file_format('https://x.org/a.djvu', 'application/octet-stream', b'AT&TFORM') == 'djvu'


PAGE = b'''<html><head><title>A Small Book</title></head><body><article><p>''' + b'About this book. ' * 20 + \
    b'''<a href="/files/small.epub">EPUB</a> <a href="/more">More</a></p></article>
    <form action="/s"><input name="query"></form></body></html>'''


def test_peek_marks_book_links_and_says_what_a_file_is(app_module, client, device_headers, monkeypatch):
    epub = make_epub()

    def probe(url, **k):
        if url.endswith('.epub'):
            return {'url': url, 'ctype': 'application/epub+zip', 'data': epub[:2048], 'size': len(epub),
                    'filename': '', 'whole': False}
        return {'url': url, 'ctype': 'text/html', 'data': PAGE, 'size': None, 'filename': '', 'whole': True}
    monkeypatch.setattr(ingest, 'probe', probe)
    j = client.get('/api/kobo/peek?url=https://books.example.org/b', headers=device_headers).get_json()
    assert j['kind'] == 'page'
    links = {l['u']: l for b in j['blocks'] for l in b.get('links', [])}
    assert links['https://books.example.org/files/small.epub']['f'] == 'epub'
    assert 'f' not in links['https://books.example.org/more']
    assert j['files'] == [{'u': 'https://books.example.org/files/small.epub', 'f': 'epub', 'text': 'EPUB'}]
    assert j['searches'][0]['field'] == 'query' and j['searches'][0]['action'] == 'https://books.example.org/s'

    j = client.get('/api/kobo/peek?url=https://books.example.org/files/small.epub', headers=device_headers).get_json()
    assert j['kind'] == 'other' and j['format'] == 'epub' and j['readable'] is True
    assert j['size'] == len(epub) and j['title'] == 'small.epub'


def test_peek_says_why_a_file_cannot_be_read(app_module, client, device_headers, monkeypatch):
    monkeypatch.setattr(ingest, 'probe', lambda url, **k: {
        'url': url, 'ctype': 'application/octet-stream', 'data': b'AT&TFORM....', 'size': 10,
        'filename': 'scan.djvu', 'whole': False})
    j = client.get('/api/kobo/peek?url=https://x.org/get?id=9', headers=device_headers).get_json()
    assert j['kind'] == 'other' and j['format'] == 'djvu' and j['readable'] is False and 'DjVu' in j['why']


def test_saving_a_book_address_adds_a_book(app_module, client, device_headers, monkeypatch):
    epub = make_epub()
    monkeypatch.setattr(ingest, 'safe_get', lambda url, **k: (url, 'application/epub+zip', epub))
    url = 'https://www.gutenberg.org/ebooks/99999.epub3.images'
    r = client.post('/api/kobo/save-url', json={'url': url}, headers=device_headers)
    j = r.get_json()
    assert r.status_code == 200, j
    assert j['kind'] == 'book' and j['title'] == 'A Small Book' and not j['duplicate_of']
    again = client.post('/api/kobo/save-url', json={'url': url}, headers=device_headers).get_json()
    assert again['duplicate_of'] == j['id']


def test_a_slow_save_answers_working(app_module, client, device_headers, monkeypatch):
    import threading
    import kobo_sync
    from pkm import documents
    gate = threading.Event()

    def slow(*a, **k):
        gate.wait(5)
        return {'id': 'x', 'duplicate_of': None}
    monkeypatch.setattr(documents, 'add', slow)
    monkeypatch.setattr(kobo_sync, 'SAVE_WAIT', 0.2)
    j = client.post('/api/kobo/save-url', json={'url': 'https://x.org/big.pdf'}, headers=device_headers).get_json()
    gate.set()
    assert j['status'] == 'working'


def test_a_file_offered_several_ways_is_listed_once():
    soup = BeautifulSoup(b'<a href="/ebooks/1342.epub3.images">EPUB3</a>'
                         b'<a href="/ebooks/send/dropbox/1342.epub3.images">Dropbox</a>'
                         b'<a href="/ebooks/1342.kf8.images">Kindle</a>', 'lxml')
    assert [f['text'] for f in ingest.page_files(soup, 'https://www.gutenberg.org/ebooks/1342')] == ['EPUB3', 'Kindle']
