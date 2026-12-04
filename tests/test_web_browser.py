"""The Kobo's web browser (LINK-03): a real Chromium renders the page, the
reader's taps and typing go back to it, and a download becomes an offer that
"Add to library" turns into a book. Needs Chromium (the image has it); skipped
where there is none."""
import base64
import http.server
import io
import os
import socket
import subprocess
import sys
import threading
import time

import pytest

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def _chromium():
    try:
        from playwright.sync_api import sync_playwright
    except ImportError:
        return None
    exe = os.environ.get('BROWSER_EXECUTABLE') or ('/opt/pw-browsers/chromium' if os.path.exists('/opt/pw-browsers/chromium') else None)
    try:
        with sync_playwright() as p:
            p.chromium.launch(executable_path=exe).close()
        return exe or ''
    except Exception:
        return None


EXE = _chromium()
pytestmark = pytest.mark.skipif(EXE is None, reason='no Chromium here')


def _free_port():
    s = socket.socket()
    s.bind(('127.0.0.1', 0))
    port = s.getsockname()[1]
    s.close()
    return port


@pytest.fixture(scope='module')
def site():
    from test_ebook_links import make_epub
    epub = make_epub('Emma', 'Jane Austen')
    home = b'''<!doctype html><html><head><meta name="viewport" content="width=device-width">
      <title>Books</title></head><body style="margin:0">
      <form action="/search" method="get"><input id="q" name="query" placeholder="Search"
        style="position:absolute;left:0;top:0;width:300px;height:60px"></form>
      <script>document.title = 'Books (JS ran)'</script></body></html>'''

    class H(http.server.BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def do_GET(self):
            if self.path.startswith('/search'):
                body = (b'<!doctype html><title>Results</title><body style="margin:0"><a href="/emma.epub" '
                        b'style="display:block;position:absolute;left:0;top:0;width:300px;height:60px">Emma EPUB</a>'
                        b'<div style="height:5000px"></div>' + self.path.encode() + b'</body>')
                ctype = 'text/html'
            elif self.path == '/emma.epub':
                body, ctype = epub, 'application/epub+zip'
            else:
                body, ctype = home, 'text/html'
            self.send_response(200)
            self.send_header('Content-Type', ctype)
            if ctype != 'text/html':
                self.send_header('Content-Disposition', 'attachment; filename="emma.epub"')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)
    srv = http.server.ThreadingHTTPServer(('127.0.0.1', 0), H)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    yield 'http://127.0.0.1:%d' % srv.server_address[1]
    srv.shutdown()


@pytest.fixture(scope='module')
def daemon(tmp_path_factory):
    port = _free_port()
    env = dict(os.environ, BROWSER_PORT=str(port), BROWSER_ALLOW_PRIVATE='1',
               BROWSER_PROFILE=str(tmp_path_factory.mktemp('profile')))
    if EXE:
        env['BROWSER_EXECUTABLE'] = EXE
    os.environ['BROWSER_PORT'] = str(port)
    proc = subprocess.Popen([sys.executable, os.path.join(ROOT, 'browser_daemon.py')], cwd=ROOT, env=env)
    import browser
    for _ in range(80):
        try:
            browser._ask('GET', '/ping', timeout=1)
            break
        except Exception:
            time.sleep(0.25)
    yield port
    proc.terminate()
    proc.wait(10)


def call(client, headers, action, **body):
    body.setdefault('w', 1264)
    body.setdefault('h', 1560)
    r = client.post('/api/kobo/browse/' + action, json=body, headers=headers)
    assert r.status_code == 200, r.data[:300]
    return r.get_json()


def test_search_and_add_a_download(app_module, client, device_headers, daemon, site):
    from PIL import Image
    st = call(client, device_headers, 'open', url=site + '/')
    assert st['title'] == 'Books (JS ran)' and not st.get('error') and not st['can_back']
    img = Image.open(io.BytesIO(base64.b64decode(st['png'])))
    assert img.size == (1264, 1560) and img.mode == 'L'

    st = call(client, device_headers, 'tap', x=100, y=60)       # the search box, in device pixels
    assert st['focus'] and st['focus']['label'] == 'Search'
    st = call(client, device_headers, 'type', text='jane austen', submit=True)
    assert st['title'] == 'Results' and 'query=jane+austen' in st['url'] and st['can_back']

    st = call(client, device_headers, 'scroll', pages=1)
    assert st['scroll']['y'] > 500
    st = call(client, device_headers, 'scroll', pages=-1)
    assert st['scroll']['y'] == 0

    st = call(client, device_headers, 'tap', x=100, y=60)       # the EPUB link: a download
    assert st['offer'] and st['offer']['format'] == 'epub' and st['offer']['readable']

    r = client.post('/api/kobo/browse-add', json={}, headers=device_headers)
    j = r.get_json()
    assert r.status_code == 200, j
    assert j['kind'] == 'book' and j['title'] == 'Emma'
    assert not call(client, device_headers, 'state')['offer']

    st = call(client, device_headers, 'back')
    assert st['title'] == 'Books (JS ran)'


def test_private_addresses_are_refused():
    import browser_daemon
    assert browser_daemon.is_public('127.0.0.1') is False
    assert browser_daemon.is_public('10.0.0.1') is False
