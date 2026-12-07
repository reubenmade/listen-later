"""Turning what an agent sends into the HTML the reader pipeline expects
(kobo_sync.html_to_blocks flattens it into paragraph blocks).

    text / Markdown  -> converted here (no dependency; the device keeps block
                        structure only, so inline emphasis is dropped)
    URL              -> a PDF or EPUB goes through the existing converters;
                        a web page is fetched and its main text extracted
    file             -> PDF (pdf_converter, in the background, like an upload)
                        or EPUB (epub_import)

Outbound fetches refuse private, loopback and link-local addresses so an
agent cannot make the server probe its own network.
"""

import html as htmlmod
import ipaddress
import logging
import re
import socket
from urllib.parse import urlparse

from .store import Invalid

logger = logging.getLogger(__name__)

class NotText(Invalid):
    """The link leads to sound or video, not to something to read."""


MAX_FETCH = 30 * 1024 * 1024
MAX_TEXT = 2_000_000  # characters of text/Markdown in one document


# ------------------------------------------------------------------ markdown

_INLINE = [
    (re.compile(r'!\[([^\]]*)\]\([^)]*\)'), r'\1'),          # images -> alt text
    (re.compile(r'\[([^\]]+)\]\([^)]*\)'), r'\1'),           # links -> their text
    (re.compile(r'`([^`]+)`'), r'\1'),
    (re.compile(r'(\*\*|__)(.+?)\1'), r'\2'),
    (re.compile(r'(?<![\w*])\*(?!\s)(.+?)(?<!\s)\*(?!\w)'), r'\1'),
    (re.compile(r'(?<![\w_])_(?!\s)(.+?)(?<!\s)_(?!\w)'), r'\1'),
]


def _inline(s):
    for rx, rep in _INLINE:
        s = rx.sub(rep, s)
    return htmlmod.escape(s.strip(), quote=False)


def markdown_to_html(md, title=''):
    """CommonMark-ish block structure: ATX/setext headings, paragraphs,
    -/*/+ and 1. lists, > quotes, fenced code, horizontal rules."""
    lines = (md or '').replace('\r\n', '\n').replace('\r', '\n').split('\n')
    out, para, i = [], [], 0

    def flush():
        if para:
            out.append('<p>' + _inline(' '.join(p.strip() for p in para)) + '</p>')
            para.clear()

    while i < len(lines):
        line = lines[i]
        s = line.strip()
        if not s:
            flush()
            i += 1
            continue
        if s.startswith('```') or s.startswith('~~~'):
            flush()
            fence, body = s[:3], []
            i += 1
            while i < len(lines) and not lines[i].strip().startswith(fence):
                body.append(lines[i])
                i += 1
            out.append('<pre>' + htmlmod.escape('\n'.join(body)) + '</pre>')
            i += 1
            continue
        m = re.match(r'^(#{1,6})\s+(.*?)\s*#*\s*$', s)
        if m:
            flush()
            n = len(m.group(1))
            out.append(f'<h{n}>{_inline(m.group(2))}</h{n}>')
            i += 1
            continue
        if re.match(r'^([-*_])(\s*\1){2,}$', s):
            flush()
            i += 1
            continue
        if para and re.match(r'^(=+|-+)$', s):  # setext heading under a paragraph line
            n = 1 if s[0] == '=' else 2
            text = ' '.join(p.strip() for p in para)
            para.clear()
            out.append(f'<h{n}>{_inline(text)}</h{n}>')
            i += 1
            continue
        if re.match(r'^([-*+]|\d+[.)])\s+', s):
            flush()
            ordered = bool(re.match(r'^\d', s))
            items = []
            while i < len(lines) and lines[i].strip():
                t = lines[i].strip()
                mm = re.match(r'^([-*+]|\d+[.)])\s+(.*)$', t)
                if mm:
                    items.append(mm.group(2))
                elif items:
                    items[-1] += ' ' + t  # continuation line
                i += 1
            tag = 'ol' if ordered else 'ul'
            out.append(f'<{tag}>' + ''.join(f'<li>{_inline(t)}</li>' for t in items) + f'</{tag}>')
            continue
        if s.startswith('>'):
            flush()
            body = []
            while i < len(lines) and lines[i].strip().startswith('>'):
                body.append(lines[i].strip()[1:].strip())
                i += 1
            for chunk in re.split(r'\n\s*\n', '\n'.join(body)):
                if chunk.strip():
                    out.append('<blockquote>' + _inline(' '.join(chunk.split())) + '</blockquote>')
            continue
        para.append(line)
        i += 1
    flush()
    head = f'<h1>{htmlmod.escape(title)}</h1>' if title else ''
    return f'<html><body>{head}{"".join(out)}</body></html>'


def text_to_html(text, title=''):
    """Plain text: paragraphs are separated by blank lines; nothing else is
    interpreted."""
    paras = [' '.join(p.split()) for p in re.split(r'\n\s*\n', (text or '').replace('\r\n', '\n'))]
    body = ''.join(f'<p>{htmlmod.escape(p, quote=False)}</p>' for p in paras if p)
    head = f'<h1>{htmlmod.escape(title)}</h1>' if title else ''
    return f'<html><body>{head}{body}</body></html>'


def first_heading(md):
    m = re.search(r'^\s*#\s+(.+?)\s*#*\s*$', md or '', re.M)
    return m.group(1).strip() if m else None


# ------------------------------------------------------------------ fetching

def _public_host(host):
    try:
        infos = socket.getaddrinfo(host, None)
    except socket.gaierror:
        raise Invalid(f'cannot resolve {host}')
    for info in infos:
        ip = ipaddress.ip_address(info[4][0].split('%')[0])
        if not ip.is_global or ip.is_multicast:
            raise Invalid(f'{host} is not a public address')


def _open(url, timeout=20, accept=None):
    """Open a public https/http URL for reading, following up to 5 redirects,
    each hop re-checked. Returns (final_url, response), the body unread."""
    import requests
    from urllib.parse import urljoin
    for _ in range(6):
        u = urlparse(url)
        if u.scheme not in ('http', 'https') or not u.hostname:
            raise Invalid('url must be http(s)')
        _public_host(u.hostname)
        r = requests.get(url, timeout=timeout, stream=True, allow_redirects=False,
                         headers={'User-Agent': 'Mozilla/5.0 (listen-later reader)',
                                  **({'Accept': accept} if accept else {})})
        if r.is_redirect or r.status_code in (301, 302, 303, 307, 308):
            loc = r.headers.get('Location')
            r.close()
            if not loc:
                raise Invalid('redirect without a location')
            url = urljoin(url, loc)
            continue
        if r.status_code >= 400:
            r.close()
            raise Invalid(f'fetching {url} failed: HTTP {r.status_code}')
        return url, r
    raise Invalid('too many redirects')


def safe_get(url, max_bytes=MAX_FETCH, timeout=20, accept=None, refuse_media=False):
    """GET a public https/http URL, following up to 5 redirects, each hop
    re-checked. Returns (final_url, content_type, bytes)."""
    url, r = _open(url, timeout, accept)
    if refuse_media and (r.headers.get('Content-Type') or '').lower().startswith(('audio/', 'video/')):
        r.close()
        raise NotText(f'{url} is audio or video')
    data = b''
    for chunk in r.iter_content(65536):
        data += chunk
        if len(data) > max_bytes:
            r.close()
            raise Invalid(f'{url} is larger than {max_bytes // (1024 * 1024)} MB')
    return url, (r.headers.get('Content-Type') or '').lower(), data


def _disposition_name(header):
    """The file name a Content-Disposition header gives, if any."""
    from urllib.parse import unquote
    m = re.search(r"filename\*\s*=\s*[^']*'[^']*'([^;]+)", header or '', re.I)
    if m:
        return unquote(m.group(1).strip().strip('"'))
    m = re.search(r'filename\s*=\s*"?([^";]+)"?', header or '', re.I)
    return m.group(1).strip() if m else ''


def probe(url, sniff=256 * 1024, timeout=20):
    """A look at what a URL is, without fetching a whole file to find out: a
    page (text, HTML, XML) is read in full, up to MAX_FETCH; anything else
    only its first `sniff` bytes. Returns a dict: url (final), ctype, data,
    size (Content-Length or None), filename (Content-Disposition, or ''),
    whole (False when the body was cut short)."""
    url, r = _open(url, timeout)
    ctype = (r.headers.get('Content-Type') or '').lower()
    try:
        size = int(r.headers.get('Content-Length') or 0) or None
    except ValueError:
        size = None
    filename = _disposition_name(r.headers.get('Content-Disposition'))
    data, whole, page = b'', True, None
    for chunk in r.iter_content(65536):
        data += chunk
        if page is None and len(data) >= min(sniff, 4096):
            head = data[:512].lstrip(b'\xef\xbb\xbf \t\r\n').lower()
            page = (('html' in ctype or ctype.startswith('text/') or ctype.endswith('xml'))
                    and 'epub' not in ctype) or head.startswith((b'<!doctype html', b'<html'))
        if page is False and len(data) >= sniff:
            whole = False
            break
        if len(data) > MAX_FETCH:
            r.close()
            raise Invalid(f'{url} is larger than {MAX_FETCH // (1024 * 1024)} MB')
    r.close()
    return {'url': url, 'ctype': ctype, 'data': data, 'size': size, 'filename': filename, 'whole': whole}


# ------------------------------------------------------------------ ebook files

# A link straight to a book file, by its address alone. Project Gutenberg's
# "/ebooks/1342.epub3.images" and "/ebooks/1342.kf8.images" are book files
# too, though their names do not end in the extension.
_EBOOK_PATH = re.compile(
    r'\.(epub3?|kepub|pdf|mobi|azw3?|kf8|kindle|prc|fb2)(?:\.(?:images|noimages|zip|epub))?$', re.I)
_EBOOK_LABEL = {'epub3': 'epub', 'kepub': 'epub', 'kf8': 'azw3', 'azw': 'mobi', 'kindle': 'mobi', 'prc': 'mobi'}


def ebook_format(url):
    """'epub', 'pdf', 'mobi', 'azw3' or 'fb2' when the address names a book
    file; None otherwise. Generic: no knowledge of any one site."""
    try:
        path = urlparse(url).path
    except ValueError:
        return None
    m = _EBOOK_PATH.search(path)
    if not m:
        return None
    f = m.group(1).lower()
    return _EBOOK_LABEL.get(f, f)


def file_format(url, ctype, data, filename=''):
    """What a fetched file is ('epub', 'pdf', 'mobi', 'fb2', 'docx', …, or
    formats.py's name for something it does not read), from its first bytes,
    its declared type and its name. None when it cannot tell."""
    import formats
    if data[:5] == b'%PDF-' or 'application/pdf' in ctype:
        return 'pdf'
    if 'epub' in ctype or (data[:2] == b'PK' and b'mimetypeapplication/epub+zip' in data[:100]):
        return 'epub'
    if 'mobipocket' in ctype or 'x-mobi8' in ctype:
        return 'mobi'
    name = filename or urlparse(url).path.rsplit('/', 1)[-1]
    kind = formats.kind_of(data, name)
    if kind and kind not in ('html', 'txt', 'md'):
        return kind
    f = ebook_format(url) or ebook_format('/' + name)
    return {'azw3': 'mobi'}.get(f, f) if f else kind


def unreadable_reason(kind):
    """Why a file of this kind will not be read, or None when it will."""
    import formats
    return formats.NOT_READ.get(kind)


def page_files(soup, base):
    """The book files a page links to (anywhere on it, sidebars included:
    download links often sit outside the main text), in page order:
    [{u, f, text}]. A file named again (a "send to Dropbox" copy of the same
    download) is listed once, under its first link."""
    from urllib.parse import urljoin
    out, seen, names = [], set(), set()
    for a in soup.find_all('a', href=True):
        href = a['href'].strip()
        if not href or href.startswith(('#', 'javascript:', 'mailto:')):
            continue
        u = urljoin(base, href)
        if not u.lower().startswith(('http://', 'https://')) or len(u) > 2000 or u in seen:
            continue
        f = ebook_format(u)
        name = urlparse(u).path.rsplit('/', 1)[-1].lower()
        if not f or name in names:
            continue
        seen.add(u)
        names.add(name)
        text = ' '.join(a.get_text(' ', strip=True).split())[:120] or u.rsplit('/', 1)[-1][:120]
        out.append({'u': u, 'f': f, 'text': text})
        if len(out) >= 60:
            break
    return out


def page_searches(soup, base):
    """A page's search boxes: GET forms with one text field, so a reader
    without a browser can still search the site. [{action, field, hidden,
    label}]: the results are action?field=<words>&<hidden>."""
    from urllib.parse import urljoin
    out, seen = [], set()
    for form in soup.find_all('form'):
        if (form.get('method') or 'get').strip().lower() != 'get':
            continue
        fields = [i for i in form.find_all('input')
                  if (i.get('type') or 'text').strip().lower() in ('text', 'search') and i.get('name')]
        if len(fields) != 1:
            continue
        action = urljoin(base, (form.get('action') or '').strip() or base)
        if not action.lower().startswith(('http://', 'https://')):
            continue
        field = fields[0]['name']
        if (action, field) in seen:
            continue
        seen.add((action, field))
        hidden = {i['name']: i.get('value') or '' for i in form.find_all('input')
                  if (i.get('type') or '').strip().lower() == 'hidden' and i.get('name')}
        label = (fields[0].get('placeholder') or fields[0].get('aria-label') or form.get('aria-label') or '').strip()
        out.append({'action': action, 'field': field, 'hidden': hidden, 'label': label[:80]})
        if len(out) >= 3:
            break
    return out


_DROP = ('script', 'style', 'nav', 'header', 'footer', 'aside', 'form', 'noscript', 'svg', 'button', 'iframe')


def extract_page(raw, url):
    """(title, html) of a web page's main text, without the site around it.

    Trafilatura finds the article (its boilerplate removal is what keeps a
    blog's sidebar, subscribe nudges, share bars and cookie banner out). When
    it finds nothing, or much less than the page's own <article>/<main>, the
    simple fallback takes the largest of those (or <body>) minus page
    furniture."""
    from bs4 import BeautifulSoup
    from pdf_converter import sanitize_article_html
    from newsletter_cta import strip_ctas
    soup = BeautifulSoup(raw, 'lxml')
    title = ''
    og = soup.find('meta', attrs={'property': 'og:title'})
    if og and og.get('content'):
        title = og['content'].strip()
    elif soup.title and soup.title.string:
        title = soup.title.string.strip()
    for tag in soup(_DROP):
        tag.decompose()
    marked = soup.find_all(['article', 'main']) + soup.select('[role=main]')
    candidates = marked + ([soup.body] if soup.body else [])
    best = max(candidates, key=lambda n: len(n.get_text(' ', strip=True)), default=soup)
    body = str(best)
    main = _main_text(raw, url)
    if main:
        words = len(BeautifulSoup(main, 'lxml').get_text(' ', strip=True).split())
        marked_words = len(best.get_text(' ', strip=True).split()) if best in marked else 0
        if words >= 0.3 * marked_words:
            body = main
    html = strip_ctas(sanitize_article_html(f'<html><body>{body}</body></html>'))
    return title[:300], html


# trafilatura's HTML output keeps its own XML names for some elements
_TRAF_TAGS = {'graphic': 'img', 'row': 'tr'}


def _main_text(raw, url):
    """The article's body as HTML according to trafilatura, or None."""
    try:
        import trafilatura
        out = trafilatura.extract(raw, url=url, output_format='html', include_images=True, include_links=True,
                                  include_tables=True, include_comments=False, include_formatting=True)
    except Exception:
        logger.exception('trafilatura failed on %s', url)
        return None
    if not out:
        return None
    from bs4 import BeautifulSoup
    from urllib.parse import urljoin
    doc = BeautifulSoup(out, 'lxml')
    for el in doc.find_all(list(_TRAF_TAGS) + ['cell']):
        if el.name == 'cell':
            el.name = 'th' if el.get('role') == 'head' else 'td'
            el.attrs.pop('role', None)
        else:
            el.name = _TRAF_TAGS[el.name]
    for t in doc.find_all('table'):
        for tr in t.find_all('tr'):
            tr.attrs = {}
    for pre in doc.find_all('pre'):
        if pre.parent and pre.parent.name in ('p', 'li', 'td', 'th', 'em', 'strong', 'a'):
            pre.name = 'code'                            # inline code comes out as <pre>
    for img in doc.find_all('img'):
        src = img.get('src') or img.get('data-src') or ''
        if not src or src.startswith('data:'):
            if not src:
                img.decompose()
            continue
        img['src'] = urljoin(url, src) if url else src
    body = doc.body
    return ''.join(str(c) for c in body.contents) if body else None


def looks_like_media(raw, html):
    """True for a page that is a player with a caption: it declares sound or
    video and has little to read. Such a link belongs in the audio queue."""
    from bs4 import BeautifulSoup
    soup = BeautifulSoup(raw, 'lxml')
    og = soup.find('meta', attrs={'property': 'og:type'})
    kind = (og.get('content') or '').lower() if og else ''
    declared = (kind.startswith(('video', 'music')) or soup.find('audio') is not None
                or soup.find('meta', attrs={'property': re.compile(r'^og:(video|audio)')}) is not None)
    if not declared:
        return False
    words = len(BeautifulSoup(html, 'lxml').get_text(' ', strip=True).split())
    return words < 400


def guess_kind(url, content_type, data):
    path = urlparse(url).path.lower()
    if 'pdf' in content_type or path.endswith('.pdf') or data[:5] == b'%PDF-':
        return 'pdf'
    if 'epub' in content_type or path.endswith('.epub') or (data[:2] == b'PK' and b'mimetypeapplication/epub+zip' in data[:100]):
        return 'epub'
    return 'html'
