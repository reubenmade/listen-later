"""A real web browser for the Kobo (LINK-03): Chromium on the server, the page
sent to the reader as a picture, the reader's taps and typing sent back.

Run as its own process (browser.py starts it on first use, shared by every
gunicorn worker) and spoken to over HTTP on 127.0.0.1 only. One page is kept
open; its cookies and logins live in a profile under the data directory, so a
site signed into once stays signed in. Idle for 10 minutes the page is closed;
idle for 30 the process exits and the memory comes back.

Every request the page makes is checked: an address that is not public (the
server's own network, other containers) is refused, as ingest.safe_get does.

A download is not saved: it becomes the "offer" ("Add to library" on the
reader), and only when the reader accepts is the file handed to the library
(GET /offer), so a site's own download link works even when it needs the
site's cookies.

    POST /open     {url, w, h}      w, h: the picture's size in device pixels
    POST /tap      {x, y, w, h}
    POST /type     {text, submit, w, h}
    POST /scroll   {pages, w, h}    +1 a screen down, -1 up
    POST /back, /forward, /reload, /state   {w, h}
    POST /drop     forget the offer
    GET  /offer    the offered file's bytes (X-Filename header)
Each POST answers the state: url, title, can_back, focus, offer, scroll, png.
"""

import base64
import io
import ipaddress
import json
import logging
import os
import socket
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import urlparse

logger = logging.getLogger('browser')

PORT = int(os.environ.get('BROWSER_PORT', '5077'))
SCALE = 2                       # device pixels per CSS pixel: text the size of a phone's
PAGE_IDLE = 10 * 60
EXIT_IDLE = 30 * 60
MAX_FILE = 30 * 1024 * 1024
UA = ('Mozilla/5.0 (Linux; Android 14; Kobo Libra Colour) AppleWebKit/537.36 '
      '(KHTML, like Gecko) Chrome/130.0 Mobile Safari/537.36')


def profile_dir():
    db = os.environ.get('DATABASE_PATH') or 'data/listen_later.db'
    return os.environ.get('BROWSER_PROFILE') or os.path.join(os.path.dirname(os.path.abspath(db)), 'browser')


_public = {}


def is_public(host):
    """True when every address the host resolves to is public (cached)."""
    if host in _public:
        return _public[host]
    ok = False
    try:
        infos = socket.getaddrinfo(host, None)
        ok = bool(infos) and all(
            (lambda ip: ip.is_global and not ip.is_multicast)(ipaddress.ip_address(i[4][0].split('%')[0]))
            for i in infos)
    except (socket.gaierror, ValueError):
        ok = False
    if len(_public) > 2000:
        _public.clear()
    _public[host] = ok
    return ok


def _guard(route):
    u = urlparse(route.request.url)
    if os.environ.get('BROWSER_ALLOW_PRIVATE') == '1':     # tests only: their pages are on localhost
        return route.continue_()
    if u.scheme in ('data', 'blob', 'about'):
        return route.continue_()
    if u.scheme not in ('http', 'https') or not u.hostname or not is_public(u.hostname):
        return route.abort('blockedbyclient')
    return route.continue_()


_FOCUS_JS = '''() => {
  const e = document.activeElement;
  if (!e || e === document.body) return null;
  const tag = e.tagName.toLowerCase(), type = (e.getAttribute('type') || 'text').toLowerCase();
  const text = ['text', 'search', 'email', 'url', 'tel', 'number', 'password', ''].includes(type);
  if (!((tag === 'input' && text) || tag === 'textarea' || e.isContentEditable)) return null;
  return {value: e.isContentEditable ? e.innerText : (e.value || ''), type: tag === 'input' ? type : tag,
          label: e.getAttribute('placeholder') || e.getAttribute('aria-label') || e.getAttribute('name') || ''};
}'''

_SET_JS = '''(text) => {
  const e = document.activeElement; if (!e) return false;
  if (e.isContentEditable) { e.innerText = text; }
  else {
    const proto = e.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, 'value').set.call(e, text);
  }
  e.dispatchEvent(new Event('input', {bubbles: true}));
  e.dispatchEvent(new Event('change', {bubbles: true}));
  return true;
}'''

_SCROLL_JS = '''() => { const s = document.scrollingElement || document.documentElement;
  return {y: Math.round(s.scrollTop), max: Math.max(0, Math.round(s.scrollHeight - innerHeight))}; }'''


class Browser:
    def __init__(self):
        self.pw = self.ctx = self.page = None
        self.offer = None          # {'download', 'url', 'filename', 'at'}
        self.used = time.time()

    # ---------------------------------------------------------------- life

    def _start(self):
        from playwright.sync_api import sync_playwright
        self.pw = sync_playwright().start()
        exe = os.environ.get('BROWSER_EXECUTABLE') or None
        os.makedirs(profile_dir(), exist_ok=True)
        self.ctx = self.pw.chromium.launch_persistent_context(
            profile_dir(), headless=True, executable_path=exe, accept_downloads=True,
            viewport={'width': 600, 'height': 780}, device_scale_factor=SCALE, is_mobile=True, has_touch=True,
            user_agent=UA, locale='en-NZ', timezone_id=os.environ.get('OWNER_TZ') or 'Pacific/Auckland',
            args=['--disable-dev-shm-usage', '--disable-gpu'])
        self.ctx.route('**/*', _guard)
        self.ctx.on('page', self._adopt)    # a link that opens a new tab: show that tab instead

    def _adopt(self, page):
        if self.page is not None and page is not self.page:
            old, self.page = self.page, page
            page.on('download', self._download)
            try:
                old.close()
            except Exception:
                pass

    def _page(self):
        if self.ctx is None:
            self._start()
        if self.page is None or self.page.is_closed():
            pages = [p for p in self.ctx.pages if not p.is_closed()]
            self.page = pages[0] if pages else self.ctx.new_page()
            for extra in pages[1:]:
                extra.close()
            self.page.on('download', self._download)
        return self.page

    def _download(self, d):
        self.offer = {'download': d, 'url': d.url, 'filename': d.suggested_filename or '', 'at': time.time()}
        logger.info('browser: download offered: %s', d.url)

    def idle(self):
        quiet = time.time() - self.used
        if self.page is not None and quiet > PAGE_IDLE:
            try:
                self.page.close()
            except Exception:
                pass
            self.page, self.offer = None, None
        return quiet > EXIT_IDLE

    def stop(self):
        try:
            if self.ctx:
                self.ctx.close()
            if self.pw:
                self.pw.stop()
        except Exception:
            pass

    # ---------------------------------------------------------------- actions

    def _size(self, b):
        w, h = int(b.get('w') or 1264), int(b.get('h') or 1500)
        w, h = max(320, min(w, 2000)), max(320, min(h, 2400))
        page = self._page()
        want = {'width': w // SCALE, 'height': h // SCALE}
        if page.viewport_size != want:
            page.set_viewport_size(want)
        return page

    def _settle(self, page, ms=2500):
        try:
            page.wait_for_load_state('domcontentloaded', timeout=ms)
            page.wait_for_load_state('networkidle', timeout=ms)
        except Exception:
            pass
        page.wait_for_timeout(200)

    def act(self, action, b):
        self.used = time.time()
        page = self._size(b)
        if action == 'open':
            url = (b.get('url') or '').strip()
            if not url.startswith(('http://', 'https://')):
                raise ValueError('not a web address')
            try:
                page.goto(url, wait_until='domcontentloaded', timeout=20000)
            except Exception as e:
                if 'Download is starting' not in str(e) and self.offer is None:
                    raise
        elif action == 'tap':
            page.mouse.click(float(b['x']) / SCALE, float(b['y']) / SCALE)
        elif action == 'type':
            text = str(b.get('text') or '')[:2000]
            if not page.evaluate(_SET_JS, text):
                page.keyboard.insert_text(text)
            if b.get('submit'):
                page.keyboard.press('Enter')
        elif action == 'scroll':
            page.mouse.wheel(0, float(b.get('pages') or 1) * (page.viewport_size['height'] - 60))
            page.wait_for_timeout(250)
        elif action == 'back':
            page.go_back(wait_until='domcontentloaded', timeout=15000)
        elif action == 'forward':
            page.go_forward(wait_until='domcontentloaded', timeout=15000)
        elif action == 'reload':
            page.reload(wait_until='domcontentloaded', timeout=20000)
        elif action == 'drop':
            self.offer = None
        if action not in ('scroll', 'state', 'drop'):
            self._settle(page)
        return self.state(page)

    def state(self, page):
        png = page.screenshot(type='png', timeout=15000)
        from PIL import Image
        img = Image.open(io.BytesIO(png)).convert('L')
        img = img.point(lambda v: min(255, (v + 8) // 17 * 17))   # the 16 greys e-ink shows: smaller, and no dithering
        out = io.BytesIO()
        img.save(out, 'PNG', optimize=True)
        try:
            focus = page.evaluate(_FOCUS_JS)
            scroll = page.evaluate(_SCROLL_JS)
        except Exception:
            focus, scroll = None, None
        offer = None
        if self.offer:
            from pkm import ingest
            name = self.offer['filename']
            fmt = ingest.ebook_format('/' + name) or ingest.ebook_format(self.offer['url'])
            if not fmt:
                import formats
                fmt = formats.EXT.get(os.path.splitext(name.lower())[1])
            offer = {'url': self.offer['url'], 'filename': name, 'format': fmt or '',
                     'readable': bool(fmt) and not ingest.unreadable_reason(fmt),
                     'why': ingest.unreadable_reason(fmt) or ('' if fmt else 'not a book file the library knows')}
        can_back = False
        try:
            cdp = self.ctx.new_cdp_session(page)
            h = cdp.send('Page.getNavigationHistory')
            cdp.detach()
            i = h['currentIndex']
            can_back = i > 0 and not h['entries'][i - 1]['url'].startswith('about:')
        except Exception:
            pass
        return {'url': page.url, 'title': page.title()[:200], 'can_back': can_back, 'focus': focus,
                'offer': offer, 'scroll': scroll, 'png': base64.b64encode(out.getvalue()).decode()}

    def offered_file(self):
        """(filename, bytes) of the offered download, waiting for it to finish."""
        if not self.offer:
            raise ValueError('nothing offered')
        d = self.offer['download']
        path = d.path()
        if not path:
            raise ValueError('the download failed: %s' % (d.failure() or 'unknown'))
        if os.path.getsize(path) > MAX_FILE:
            raise ValueError('the file is larger than %d MB' % (MAX_FILE >> 20))
        with open(path, 'rb') as f:
            return self.offer['filename'] or d.url.rsplit('/', 1)[-1], f.read()


B = Browser()


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def _send(self, code, body, ctype='application/json', headers=None):
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
        self.send_response(code)
        self.send_header('Content-Type', ctype)
        self.send_header('Content-Length', str(len(data)))
        for k, v in (headers or {}).items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == '/ping':
            return self._send(200, {'ok': True})
        if self.path == '/offer':
            try:
                B.used = time.time()
                name, data = B.offered_file()
            except Exception as e:
                return self._send(400, {'error': str(e)[:200]})
            from urllib.parse import quote
            return self._send(200, data, 'application/octet-stream', {'X-Filename': quote(name)})
        self._send(404, {'error': 'no such thing'})

    def do_POST(self):
        action = self.path.strip('/')
        if action not in ('open', 'tap', 'type', 'scroll', 'back', 'forward', 'reload', 'state', 'drop'):
            return self._send(404, {'error': 'no such action'})
        try:
            n = int(self.headers.get('Content-Length') or 0)
            body = json.loads(self.rfile.read(n) or b'{}') if n else {}
            self._send(200, B.act(action, body))
        except Exception as e:
            logger.warning('browser: %s failed: %s', action, e)
            msg = str(e).split('\n')[0][:200]
            try:
                st = B.state(B._page())
                st['error'] = msg
                self._send(200, st)
            except Exception:
                self._send(502, {'error': msg})


def main():
    logging.basicConfig(level=logging.INFO, format='%(asctime)s - browser - %(levelname)s - %(message)s')
    srv = HTTPServer(('127.0.0.1', PORT), Handler)
    srv.timeout = 30
    logger.info('browser: listening on 127.0.0.1:%d', PORT)
    try:
        while True:
            srv.handle_request()
            if B.idle():
                logger.info('browser: idle, exiting')
                break
    finally:
        B.stop()
        srv.server_close()


if __name__ == '__main__':
    sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
    main()
