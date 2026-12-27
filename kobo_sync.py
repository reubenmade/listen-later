"""Kobo sync API — the device-facing side of the knowledge system.

The Kobo (reubenOS, github.com/reubenmade/kobo-pkm) talks ONLY to these
endpoints. The model is "room-temperature inbox": the device syncs on wake or
on a manual tap, never live.

    GET  /api/kobo/sync            the article queue (metadata + content hash)
    GET  /api/kobo/articles/<id>   one article as paragraph blocks (no HTML —
                                   the device has no HTML engine and addresses
                                   annotations by paragraph/word index)
    GET  /api/kobo/articles/<id>/img/<n>   one figure, resized JPEG
    POST /api/kobo/push            the device's queued mutations, idempotent
    POST /api/kobo/upload          add an EPUB (raw body) as a book
    GET  /api/kobo/annotations     highlights / ink for one document
    GET|PUT /api/kobo/settings     reader layout shared by every client
    GET  /api/kobo/stats           reading sessions rolled up
    GET  /kobo                     admin page: device token + what has synced

Every client (the Kobo, the web reader at /read) uses the same endpoints, so
progress, highlights and layout follow you between them. A position is a
BLOCK INDEX (+ word offset), never a page or a scroll offset: it means the
same thing at any font size on any screen.

Auth: `Authorization: Bearer <token>`. The token is KOBO_TOKEN if set,
otherwise derived from SECRET_KEY, so no new production config is required;
the logged-in admin reads it from /kobo.

Nothing here expires anything. Articles are kept; the device records saves,
opens, reads and highlights as events so pruning can be a deliberate (AI
assisted) act later rather than a timer.
"""

import base64
import hashlib
import hmac
import io
import json
import logging
import os
import re
from collections import defaultdict
from datetime import datetime
from functools import wraps
from urllib.parse import urljoin, urlparse

from bs4 import BeautifulSoup, NavigableString
from flask import Blueprint, Response, jsonify, request, render_template_string
from flask_login import current_user, login_required

from config import Config

logger = logging.getLogger(__name__)

bp = Blueprint('kobo', __name__)
_db = None  # set by init_app


# ---------------------------------------------------------------- storage

def init_app(app, db):
    """Create the tables and register the blueprint."""
    global _db
    _db = db
    conn = db.get_connection()
    cur = conn.cursor()
    # Annotations: highlights, margin ink, pondering ink — anything the pen
    # makes. `data` is the device's own JSON, kept verbatim: raw stroke series
    # are the source material for handwriting-to-text and must not be lossy.
    cur.execute('''
        CREATE TABLE IF NOT EXISTS kobo_annotations (
            id TEXT PRIMARY KEY,
            kind TEXT NOT NULL,
            article_id TEXT,
            data TEXT NOT NULL,
            device TEXT,
            deleted INTEGER DEFAULT 0,
            created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
            updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
        )
    ''')
    cur.execute('CREATE INDEX IF NOT EXISTS idx_kobo_ann_article ON kobo_annotations(article_id)')
    # Events: the engagement trail (open, progress, sync…).
    cur.execute('''
        CREATE TABLE IF NOT EXISTS kobo_events (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            type TEXT NOT NULL,
            article_id TEXT,
            ts TEXT,
            data TEXT,
            device TEXT,
            received_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
        )
    ''')
    cur.execute('CREATE INDEX IF NOT EXISTS idx_kobo_events_article ON kobo_events(article_id)')
    # Every op the device ever pushed, by its id: a retried push (the device
    # deletes its queue file only after a 200) must not apply twice.
    cur.execute('''
        CREATE TABLE IF NOT EXISTS kobo_ops (
            op_id TEXT PRIMARY KEY,
            received_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
        )
    ''')
    # Parsed form of each document, keyed by a fingerprint of its HTML:
    # parsing a book on every sync would be seconds of CPU.
    cur.execute('''
        CREATE TABLE IF NOT EXISTS kobo_cache (
            article_id TEXT PRIMARY KEY,
            fp TEXT NOT NULL,
            meta TEXT NOT NULL,
            blocks TEXT NOT NULL,
            images TEXT NOT NULL
        )
    ''')
    # Where you are in each document. Last writer (by the client's own
    # timestamp) wins; a position is block + word, medium-independent.
    cur.execute('''
        CREATE TABLE IF NOT EXISTS kobo_progress (
            article_id TEXT PRIMARY KEY,
            block INTEGER DEFAULT 0,
            word INTEGER DEFAULT 0,
            pct REAL DEFAULT 0,
            finished INTEGER DEFAULT 0,
            ts TEXT,
            device TEXT
        )
    ''')
    # App builds for the device to pull (see firmware() below). One row per
    # app: publishing replaces it.
    cur.execute('''
        CREATE TABLE IF NOT EXISTS kobo_firmware (
            app TEXT PRIMARY KEY, build TEXT, seq INTEGER, sha256 TEXT, sig TEXT,
            size INTEGER, notes TEXT, ts TEXT, data BLOB
        )
    ''')
    cur.execute('''
        CREATE TABLE IF NOT EXISTS kobo_settings (
            key TEXT PRIMARY KEY,
            value TEXT NOT NULL,
            ts TEXT
        )
    ''')
    # Books share the articles table (same pipeline end to end).
    for column in ("kind TEXT DEFAULT 'article'", 'author TEXT'):
        try:
            cur.execute(f'ALTER TABLE articles ADD COLUMN {column}')
        except Exception:
            pass  # already there
    conn.commit()
    conn.close()
    app.register_blueprint(bp)


# ---------------------------------------------------------------- helpers

def _int_arg(name, default, lo, hi):
    """A clamped integer query parameter; junk falls back to the default."""
    try:
        return max(lo, min(int(request.args.get(name, default)), hi))
    except (TypeError, ValueError):
        return default


def _utc(ts):
    """Normalise a client timestamp to UTC 'YYYY-MM-DDTHH:MM:SSZ'. Positions
    and settings are last-writer-wins by comparing these as strings, which is
    only correct if every client's time is in one zone and one format."""
    if not ts:
        return datetime.utcnow().strftime('%Y-%m-%dT%H:%M:%SZ')
    try:
        from datetime import timezone
        d = datetime.fromisoformat(str(ts).replace('Z', '+00:00'))
        if d.tzinfo is not None:
            d = d.astimezone(timezone.utc).replace(tzinfo=None)
        return d.strftime('%Y-%m-%dT%H:%M:%SZ')
    except ValueError:
        return datetime.utcnow().strftime('%Y-%m-%dT%H:%M:%SZ')


# ------------------------------------------------------------------- auth

def device_token():
    """The bearer token the device must present (None = sync disabled)."""
    explicit = os.environ.get('KOBO_TOKEN')
    if explicit:
        return explicit
    if not Config.SECRET_KEY:
        return None
    return hmac.new(Config.SECRET_KEY.encode(), b'kobo-device-token-v1', hashlib.sha256).hexdigest()[:40]


def require_device(f):
    @wraps(f)
    def wrapped(*args, **kwargs):
        # The web reader rides the admin login session; devices use the token.
        if current_user.is_authenticated:
            return f(*args, **kwargs)
        expected = device_token()
        if not expected:
            return jsonify({'error': 'kobo sync not configured (no SECRET_KEY / KOBO_TOKEN)'}), 503
        header = request.headers.get('Authorization', '')
        given = header[7:] if header.startswith('Bearer ') else ''
        if not hmac.compare_digest(given, expected):
            logger.warning('kobo: rejected request with bad token')
            return jsonify({'error': 'bad token'}), 401
        return f(*args, **kwargs)
    return wrapped


# ------------------------------------------------------- html -> blocks

_WS = re.compile(r'\s+')
_SKIP = {'script', 'style', 'nav', 'header', 'footer', 'aside', 'form', 'noscript', 'svg', 'button', 'iframe'}
_HEAD = {'h1': 1, 'h2': 2, 'h3': 3, 'h4': 3, 'h5': 3, 'h6': 3}
_CONTAINERS = {'div', 'section', 'article', 'main', 'body', 'html', 'figure', 'span', 'center', 'td', 'tr', 'tbody', 'table'}


_PARA_BREAK = re.compile(r'\n[ \t\r\f\v]*\n\s*')


_NOTE_NUM = re.compile(r'\s*\d{1,3}\s*')
_NOTE_LEAD = re.compile(r'^\s*(\d{1,3})(?:[.\)\]:]|\s|$)')
_ANCHOR_MARK = re.compile('\ue003(\\d+)\ue004')
_LINK_MARK = re.compile('\ue000(\\d+)\ue001(.*?)\ue002', re.S)
# Print page breaks (a book's "page 50 starts here"), carried through the walk
# like the anchors above and taken out as each block is emitted.
_PAGE_MARK = re.compile('\ue005(\\d+)\ue006')
_ANY_MARK = re.compile('\ue000\\d+\ue001|\ue002|\ue003\\d+\ue004|\ue005\\d+\ue006|\ue007\\d+\ue008|\ue009')
# A hyperlink's text: \ue007<n>\ue008 ... \ue009, n indexing the link list.
_HREF_MARK = re.compile('\ue007(\\d+)\ue008|\ue009')
# The id publishers give a page break: page12, page_xiv, pg-7. Not "p12",
# which is as often a paragraph's id.
_PAGE_ID = re.compile(r'(?:^|[_-])(?:page|pg)[_-]?(\d+|[ivxlcdm]+)$', re.I)


def _page_label(el):
    """The printed page number a page-break element marks, or None."""
    frag = (el.get('data-anchor') or el.get('id') or '').rsplit('#', 1)[-1]
    m = _PAGE_ID.search(frag)
    if m:
        return m.group(1).lower() if not m.group(1).isdigit() else str(int(m.group(1)))
    kind = (el.get('epub:type') or el.get('role') or '').lower()
    if 'pagebreak' in kind:
        label = (el.get('title') or el.get('aria-label') or el.get_text() or '').strip()
        if re.fullmatch(r'\d{1,4}|[ivxlcdm]{1,8}', label, re.I):
            return label.lower()
    return None


def _parts(node):
    """The paragraphs inside one element. Usually one — but hand-written HTML
    (and some extractors) separate paragraphs with <br><br> inside a single
    element, and that must not become one 900-word block: positions and
    margin notes address blocks. A lone <br> is just a line break (a space).

    No separator between inline elements: they carry their own spacing, and
    joining them with ' ' produces "a link , then" artefacts."""
    for text in node.find_all(string=True):
        if '\n' in text:
            text.replace_with(text.replace('\n', ' '))  # source newlines mean nothing
    for br in node.find_all('br'):
        br.replace_with('\n')
    out = []
    for piece in _PARA_BREAK.split(node.get_text()):
        piece = _WS.sub(' ', piece).strip()
        if piece:
            out.append(piece)
    return out


def _text(node):
    return ' '.join(_parts(node))


def html_to_blocks(html, title='', base_url=None, pages=None):
    """Flatten document HTML into reading-order blocks:
        {"t": "p"|"h"|"li"|"quote"|"img", "text": ..., "level": n, "src": "<n>"}
    plus the list of image sources (data: URIs or absolute URLs) that the img
    blocks index into. Inline markup is dropped for now; block structure is
    what annotations and reading positions address.

    `pages`, if given a list, receives the print edition's page breaks in
    reading order: {"label": "50", "block": b, "word": w} = printed page 50
    starts at word w of block b. The blocks are the same with or without it."""
    soup = BeautifulSoup(html or '', 'lxml')
    blocks, images = [], []

    # Links kept by the book importer (epub_import): a note's number in the
    # text and the place it points to. They are carried through the walk as
    # private-use characters round the link's text and at each landing place,
    # taken out again as each block is emitted — the block's text is exactly
    # what it would be without them — and resolved to block.refs at the end.
    links, anchor_ids, anchor_block, placed = [], {}, {}, []
    for a in soup.find_all('a', attrs={'data-ref': True}):
        if _NOTE_NUM.fullmatch(a.get_text()):
            a.insert(0, '\ue000%d\ue001' % len(links))
            a.append('\ue002')
            links.append(a['data-ref'])
    if links:
        wanted = set(links)
        for el in soup.find_all(attrs={'data-anchor': True}):
            if el['data-anchor'] in wanted:
                mark = '\ue003%d\ue004' % anchor_ids.setdefault(el['data-anchor'], len(anchor_ids))
                if el.name in ('img', 'br', 'hr'):
                    el.insert_before(mark)
                else:
                    el.insert(0, mark)

    # Hyperlinks (http/https, not a note's number): marked round their text the
    # same way, and resolved to block.links = [{s, n, u}] (characters of the
    # block's text, and the absolute address) as each block is emitted.
    hrefs = []
    for a in soup.find_all('a', href=True):
        if a.has_attr('data-ref') or a['href'].strip().startswith('#'):
            continue
        u = urljoin(base_url, a['href'].strip()) if base_url else a['href'].strip()
        if not u.lower().startswith(('http://', 'https://')) or len(u) > 2000:
            continue
        a.insert(0, '\ue007%d\ue008' % len(hrefs))
        a.append('\ue009')
        hrefs.append(u)

    page_labels, pending = [], []
    if pages is not None:
        seen = set()
        for el in soup.find_all(True):
            label = _page_label(el)
            if label and label not in seen:
                seen.add(label)
                el.insert_before('\ue005%d\ue006' % len(page_labels))
                page_labels.append(label)

    def take_pages(text):
        """Note where page breaks fall in this text (as words before them)
        and take the marks out."""
        found = []
        for m in _PAGE_MARK.finditer(text):
            before = _ANY_MARK.sub('', text[:m.start()])
            w = len(before.split())
            after = _ANY_MARK.sub('', text[m.end():])
            if before and not before[-1].isspace() and after and not after[0].isspace():
                w -= 1  # mid-word (a hyphenated word split by the page): the page starts on it
            found.append((int(m.group(1)), max(w, 0)))
        return found, _WS.sub(' ', _PAGE_MARK.sub('', text))

    def emit(kind, text, **extra):
        here = []
        if page_labels and '\ue005' in text:
            found, text = take_pages(text)
            pending.extend(found)
        if links:
            for m in _ANCHOR_MARK.finditer(text):
                anchor_block.setdefault(int(m.group(1)), len(blocks))  # this block, or the next if this is empty
            text = _WS.sub(' ', _ANCHOR_MARK.sub('', text)).strip()
            out, pos = [], 0
            for m in _LINK_MARK.finditer(text):
                out.append(text[pos:m.start()])
                start = len(_HREF_MARK.sub('', ''.join(out)))
                out.append(m.group(2))
                here.append((int(m.group(1)), start, len(m.group(2).strip()), m.group(2).strip()))
                pos = m.end()
            out.append(text[pos:])
            text = ''.join(out)
        found_links = []
        if hrefs and '\ue007' in text:
            out, pos, open_at = [], 0, []
            for m in _HREF_MARK.finditer(text):
                out.append(text[pos:m.start()])
                at = len(''.join(out))
                pos = m.end()
                if m.group(1) is not None:
                    open_at.append((at, int(m.group(1))))
                elif open_at:
                    start, k = open_at.pop()
                    found_links.append([start, at, hrefs[k]])
            out.append(text[pos:])
            text = ''.join(out)
            # a mark can split a run of spaces: close it up, keeping the offsets
            keep, new = [], []
            for i, ch in enumerate(text):
                keep.append(len(new))
                if not (ch == ' ' and new and new[-1] == ' '):
                    new.append(ch)
            keep.append(len(new))
            found_links = [[keep[a], keep[b], u] for a, b, u in found_links]
            text = ''.join(new)
            lead = len(text) - len(text.lstrip())
            body = text.strip()
            fixed = []
            for start, end, u in found_links:
                seg = text[start:end]
                start += len(seg) - len(seg.lstrip())
                end = start + len(seg.strip())
                start, end = max(0, start - lead), min(len(body), end - lead)
                if end > start:
                    fixed.append({'s': start, 'n': end - start, 'u': u})
            found_links = sorted(fixed, key=lambda x: x['s'])
        text = text.strip()
        if text:
            if found_links:
                extra = dict(extra, links=found_links)
            for link, start, length, num in here:
                placed.append((len(blocks), start, length, num, link))
            for idx, w in pending:
                pages.append({'label': page_labels[idx], 'block': len(blocks), 'word': w})
            pending.clear()
            blocks.append({'t': kind, 'text': text, **extra})
        else:
            pending[:] = [(idx, 0) for idx, _ in pending]  # nothing here: the page starts with the next block

    def emit_img(node):
        src = (node.get('src') or node.get('data-src') or '').strip()
        if not src:
            return
        if not src.startswith('data:'):
            if base_url:
                src = urljoin(base_url, src)
            if not src.startswith(('http://', 'https://')):
                return
        blocks.append({'t': 'img', 'text': (node.get('alt') or '').strip(), 'src': str(len(images))})
        images.append(src)

    def walk(node):
        loose = []  # stray text directly inside a container

        def flush():
            if loose:
                emit('p', _WS.sub(' ', ' '.join(loose)))
                loose.clear()

        for child in node.children:
            if isinstance(child, NavigableString):
                st = str(child).strip()
                if st:
                    loose.append(st)
                continue
            name = (child.name or '').lower()
            if name in _SKIP:
                continue
            if name in _HEAD:
                flush()
                emit('h', _text(child), level=_HEAD[name])
            elif name == 'p':
                flush()
                for img in child.find_all('img'):
                    emit_img(img)
                for part in _parts(child):
                    emit('p', part)
            elif name in ('ul', 'ol'):
                flush()
                for item in child.children:
                    if getattr(item, 'name', None) == 'li':
                        emit('li', _text(item))
                    elif links:
                        # anything else in a list is not text we keep, but a
                        # link may land there (converters put empty landing
                        # places between the items)
                        for m in _ANCHOR_MARK.finditer(item if isinstance(item, str) else item.get_text()):
                            anchor_block.setdefault(int(m.group(1)), len(blocks))
            elif name == 'blockquote':
                flush()
                emit('quote', _text(child))
            elif name == 'pre':
                flush()
                emit('p', child.get_text().strip())
            elif name == 'img':
                flush()
                emit_img(child)
            elif name == 'figcaption':
                flush()
                emit('p', _text(child))
            elif name in _CONTAINERS:
                flush()
                walk(child)
            elif name == 'br':
                flush()
            else:  # inline element at block level (a, em, strong, font…)
                for img in child.find_all('img'):
                    emit_img(img)
                parts = _parts(child)
                if len(parts) > 1:  # it was holding whole paragraphs
                    flush()
                    for part in parts:
                        emit('p', part)
                elif parts:
                    loose.append(parts[0])
        flush()

    walk(soup.body or soup)
    # The stored HTML usually repeats the title as its first heading.
    shift = 0
    if blocks and blocks[0]['t'] == 'h' and title and blocks[0]['text'].strip().lower() == title.strip().lower():
        blocks, shift = blocks[1:], 1
    if pages is not None:
        for idx, _ in pending:  # breaks after the last text
            pages.append({'label': page_labels[idx], 'block': len(blocks) + shift, 'word': 0})
        for p in pages:
            if p['block'] - shift < 0:
                p['word'] = 0
            p['block'] = max(0, min(p['block'] - shift, len(blocks) - 1))
    for bi, start, length, num, link in placed:
        bi -= shift
        at = anchor_block.get(anchor_ids.get(links[link]))
        if bi < 0 or at is None or not length:
            continue
        text = blocks[bi]['text']
        if text[start:start + length] != num:
            continue
        # Where the link lands is not always the note itself: converters put
        # the landing place a block early or late. The note is the block there
        # or beside it that begins with this number.
        target = next((c for c in (at - shift, at - shift - 1, at - shift + 1, at - shift + 2)
                       if 0 <= c < len(blocks) and c != bi and blocks[c]['t'] != 'img'
                       and (_NOTE_LEAD.match(blocks[c]['text']) or [None, None])[1] == num), None)
        if target is None:
            continue
        word_start = text.rfind(' ', 0, start) + 1
        blocks[bi].setdefault('refs', []).append([text.count(' ', 0, start), start - word_start, length, target])
    return blocks, images


_LIST_COLS = ("id, title, source_url, created_at, kind, author, length(html) AS n, "
              "substr(html, 1, 256) AS head, substr(html, -256) AS tail")


def _fingerprint(row):
    """Cheap change detector for a document without hashing megabytes: title,
    length and both ends of the HTML. Doubles as the hash clients compare."""
    raw = '\0'.join([row.get('title') or '', str(row.get('n')), row.get('head') or '', row.get('tail') or '', 'v3'])
    return hashlib.sha1(raw.encode('utf-8', 'replace')).hexdigest()[:16]


def _doc(row, need_blocks=False):
    """(meta, blocks, images) for a list row, parsing only on a cache miss."""
    fp = _fingerprint(row)
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT fp, meta, blocks, images FROM kobo_cache WHERE article_id = ?', (row['id'],))
    hit = cur.fetchone()
    meta = json.loads(hit['meta']) if hit and hit['fp'] == fp else None
    if meta is not None and row.get('kind') == 'book' and 'pages' not in meta:
        meta = None  # cached before books carried their print pages
    if meta is not None and meta.get('lv') != 1:
        meta = None  # cached before blocks carried their hyperlinks
    if meta is not None:
        conn.close()
        if not need_blocks:
            return meta, None, None
        return meta, json.loads(hit['blocks']), json.loads(hit['images'])

    cur.execute('SELECT html FROM articles WHERE id = ?', (row['id'],))
    html = (cur.fetchone() or {'html': ''})['html'] or ''
    pages = [] if row.get('kind') == 'book' else None
    blocks, images = html_to_blocks(html, row.get('title') or '', row.get('source_url'), pages=pages)
    words = sum(len(b['text'].split()) for b in blocks if b['t'] != 'img')
    dek = next((b['text'] for b in blocks if b['t'] == 'p' and len(b['text']) > 60), '')
    if len(dek) > 220:
        dek = dek[:217].rsplit(' ', 1)[0] + '…'
    host = ''
    if row.get('source_url'):
        host = urlparse(row['source_url']).netloc.replace('www.', '')
    meta = {
        'id': row['id'],
        'title': row.get('title') or 'Untitled',
        'kind': row.get('kind') or 'article',
        'author': row.get('author') or '',
        'source': host,
        'source_url': row.get('source_url'),
        'created_at': row.get('created_at'),
        'hash': fp,
        'words': words,
        'mins': max(1, round(words / 230)),
        'dek': dek,
        'images': len(images),
        'lv': 1,  # parsed with hyperlinks kept (block.links)
        # chapter starts, for navigation in long documents
        'toc': [{'block': i, 'title': b['text'][:80]} for i, b in enumerate(blocks)
                if b['t'] == 'h' and b.get('level', 3) <= 2][:200],
    }
    if pages is not None:
        # the print edition's page breaks, for reading beside a paper copy
        # ([] when the book has none: the device asks only once)
        meta['pages'] = pages
    cur.execute('INSERT OR REPLACE INTO kobo_cache (article_id, fp, meta, blocks, images) VALUES (?, ?, ?, ?, ?)',
                (row['id'], fp, json.dumps(meta), json.dumps(blocks), json.dumps(images)))
    conn.commit()
    conn.close()
    return meta, blocks, images


def _queue_rows(include_archived=False):
    conn = _db.get_connection()
    cur = conn.cursor()
    # instants (pkm.documents) are not in the reading list, the queue or any
    # surface built from it: they have their own listing, _instant_rows()
    where = "(status IS NULL OR status = 'ready') AND COALESCE(instant, 0) = 0"
    if not include_archived:
        where += ' AND (archived = 0 OR archived IS NULL)'
    cur.execute(f'SELECT {_LIST_COLS} FROM articles WHERE {where} ORDER BY created_at DESC')
    rows = [dict(r) for r in cur.fetchall()]
    conn.close()
    return rows


def _instant_rows():
    """The live instants, newest first: not archived, and either saved forever
    or not past their expiry (the sweep in pkm.device.sync_extras archives the
    ones that are, but a push can land between sweeps)."""
    from pkm import store
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute(f'''SELECT {_LIST_COLS}, reading_expires_at, instant_saved_at FROM articles
                    WHERE COALESCE(instant, 0) = 1 AND (status IS NULL OR status = 'ready')
                    AND (archived = 0 OR archived IS NULL)
                    AND (instant_saved_at IS NOT NULL OR reading_expires_at IS NULL OR reading_expires_at > ?)
                    ORDER BY created_at DESC''', (store.now(),))
    rows = [dict(r) for r in cur.fetchall()]
    conn.close()
    return rows


def _instants(extras, progress):
    """What /api/kobo/sync returns under "instants" (additive: a device that
    predates them never reads the key). Each is a document summary like an
    article's, plus saved (kept forever) and, if not, expires_at."""
    out = []
    for row in _instant_rows():
        meta, _, _ = _doc(row)
        if meta['words'] == 0:
            continue
        meta = dict(meta)
        meta['created_at'] = row.get('created_at')
        meta.pop('toc', None)
        meta.pop('pages', None)
        if row['id'] in progress:
            meta['progress'] = progress[row['id']]
        meta.update(extras['per_doc'].get(row['id'], {}))   # added_by, added_note, expires_at
        meta['instant'] = True
        try:   # additive: a reactive instant says so, under its own key (pkm/reactive.py)
            from pkm import reactive, store as _store
            with _store.read() as _cur:
                rx = reactive.meta_for(_cur, row['id'])
            if rx:
                meta['reactive'] = rx
        except Exception:
            logger.exception('kobo: reactive meta failed for %s', row['id'])
        meta['saved'] = bool(row.get('instant_saved_at'))
        if meta['saved']:
            meta.pop('expires_at', None)
        out.append(meta)
    return out


def _row(article_id):
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute(f'SELECT {_LIST_COLS} FROM articles WHERE id = ?', (article_id,))
    r = cur.fetchone()
    conn.close()
    return dict(r) if r else None


def block_for_pct(article_id, pct):
    """The block at which a fraction `pct` of a document's words have gone by:
    how a position recorded as a percentage by another reader (Nickel,
    Instapaper) becomes one of ours."""
    row = _row(article_id)
    if not row:
        return 0
    _, blocks, _ = _doc(row, need_blocks=True)
    total = sum(len(b['text'].split()) for b in blocks if b['t'] != 'img')
    target, seen = max(0.0, min(float(pct), 1.0)) * total, 0
    for i, b in enumerate(blocks):
        if b['t'] == 'img':
            continue
        n = len(b['text'].split())
        if seen + n > target:
            return i
        seen += n
    return max(0, len(blocks) - 1)


def set_progress(cur, article_id, pct, ts, device, block=None, word=0, finished=False):
    """Record a reading position if it is newer than the one on file."""
    ts = _utc(ts)
    cur.execute('SELECT ts FROM kobo_progress WHERE article_id = ?', (article_id,))
    row = cur.fetchone()
    if row and row['ts'] and ts < row['ts']:
        return False
    if block is None:
        block = 0  # callers resolve percentages before opening their transaction
    cur.execute('''INSERT OR REPLACE INTO kobo_progress (article_id, block, word, pct, finished, ts, device)
                   VALUES (?, ?, ?, ?, ?, ?, ?)''',
                (article_id, int(block), int(word or 0), float(pct or 0), 1 if finished else 0, ts, device))
    return True


def _progress_map():
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT * FROM kobo_progress')
    out = {r['article_id']: {'block': r['block'], 'word': r['word'], 'pct': r['pct'],
                             'finished': bool(r['finished']), 'ts': r['ts'], 'device': r['device']}
           for r in cur.fetchall()}
    # additive: when a finished document was finished (its latest finish
    # event; the position's time for one finished before events existed),
    # so the Finished list can be in the order things were read
    cur.execute("SELECT article_id, MAX(ts) AS ts FROM kobo_events WHERE type = 'finish' GROUP BY article_id")
    finishes = {}
    for r in cur.fetchall():
        try:
            finishes[r['article_id']] = _utc(r['ts'])
        except Exception:
            pass
    conn.close()
    for aid, p in out.items():
        if p['finished']:
            p['finished_at'] = finishes.get(aid) or p['ts']
    return out


def _catalogue_map():
    """The catalogue entry per document (enrich.py), cut down to what a reading
    device can group by: topics, document type, a two-sentence summary. Empty
    for documents not catalogued yet."""
    out = {}
    try:
        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute('SELECT article_id, data FROM doc_enrichment WHERE data IS NOT NULL')
        for r in cur.fetchall():
            try:
                d = json.loads(r['data'])
            except (TypeError, ValueError):
                continue
            out[r['article_id']] = {'topics': d.get('topics') or [], 'doc_type': d.get('doc_type') or '',
                                    'summary': d.get('summary') or '', 'question': d.get('question') or ''}
        conn.close()
    except Exception:  # the table appears on the first enrichment run
        logger.debug('no catalogue yet', exc_info=True)
    return out


def _suggestions():
    """What the agent last suggested reading, in rank order (the most recently
    written agent's set — see pkm.organise)."""
    try:
        import pkm.organise
        return [{'id': r['article_id'], 'reason': r['reason'] or ''} for r in pkm.organise.current_suggestions()]
    except Exception:
        logger.debug('no suggestions', exc_info=True)
        return []


# ------------------------------------------------------------------ routes

@bp.route('/api/kobo/sync', methods=['GET'])
@require_device
def sync():
    import instapaper_sync
    instapaper_sync.maybe_sync_async()  # background, at most every 20 min, only once enabled
    import enrich
    enrich.maybe_run_async()  # background: catalogue a few new documents per sync
    from pkm import ink
    ink.maybe_run_async()  # background: read handwriting that has no reading yet
    import curator
    curator.maybe_run_async()  # background: threads, what to read next, what to drop
    from pkm import brief
    brief.maybe_run_async()  # background: yesterday's reading brief, if due (the worker makes it too)
    threads_of, curation = curator.for_sync()
    import pkm.device
    extras = pkm.device.sync_extras()  # runs document expiry first, so the listing is current
    progress = _progress_map()
    catalogue = _catalogue_map()
    articles = []
    for row in _queue_rows():
        meta, _, _ = _doc(row)
        if meta['words'] == 0:  # nothing readable (image-only conversion)
            continue
        meta = dict(meta)
        meta['created_at'] = row.get('created_at')  # the cache keeps the first one it saw
        meta.pop('toc', None)  # the full document carries it
        meta.pop('pages', None)  # and the print pages
        if row['id'] in progress:
            meta['progress'] = progress[row['id']]
        meta.update(catalogue.get(row['id'], {}))
        if row['id'] in threads_of:
            meta['threads'] = threads_of[row['id']]
        meta.update(extras['per_doc'].get(row['id'], {}))  # added_by, added_note, expires_at (when set)
        articles.append(meta)
    return jsonify({'server_time': datetime.utcnow().isoformat() + 'Z', 'articles': articles,
                    'suggestions': _suggestions(), 'curator': curation, 'settings': _get_settings(),
                    # additive (schema 2): the home-screen feed, every collection, the contract version
                    'feed': extras['feed'], 'collections': extras['collections'], 'schema': extras['schema'],
                    # additive: the reading habit numbers (STAT-01), computed after this sync's push
                    'stats': _habit(),
                    # additive: the builder's Claude is waiting on this many context requests
                    # (builder_context.py); the device answers them after the sync
                    'builder_context': _builder_context(),
                    # additive: instants (agent-pushed, ephemeral), never inside "articles"
                    'instants': _instants(extras, progress)})


def _builder_context():
    try:
        import builder_context
        return builder_context.pending_count()
    except Exception:
        return 0


def _habit():
    import pkm.reading
    try:
        return pkm.reading.habit()
    except Exception:  # never let the numbers break a sync
        logger.exception('kobo: habit stats failed')
        return None


@bp.route('/api/kobo/articles/<article_id>', methods=['GET'])
@require_device
def article(article_id):
    row = _row(article_id)
    if not row:
        return jsonify({'error': 'not found'}), 404
    meta, blocks, _ = _doc(row, need_blocks=True)
    meta = dict(meta)
    # Note numbers in the text, paired with the notes at the back: added as
    # the document is served (it never changes the text, the word numbering
    # or the hash). block.refs = [[word in block, start, length, target block]].
    try:
        from pkm import footnotes
        # the book's own links first (kept at import, already on the blocks);
        # the pairing from the text fills in whatever those do not cover
        linked = {r[3] for b in blocks for r in b.get('refs') or []}
        for bi, refs in footnotes.find(blocks).items():
            mine = list(blocks[bi].get('refs') or [])
            used = {r[0] for r in mine}
            mine += [r for r in refs if r[3] not in linked and r[0] not in used]
            if mine:
                blocks[bi] = dict(blocks[bi], refs=sorted(mine))
    except Exception:
        logger.exception('kobo: footnote pairing failed for %s', article_id)
    # A passage quoted in a daily brief carries where it sits in its own
    # document (FEATURES.md FEED-10): block.link = {article, block, word?, end?}.
    try:
        from pkm import brief
        for bi, link in brief.links_of(article_id).items():
            if 0 <= bi < len(blocks):
                blocks[bi] = dict(blocks[bi], link=link)
    except Exception:
        logger.exception('kobo: brief links failed for %s', article_id)
    meta['blocks'] = blocks
    prog = _progress_map().get(article_id)
    if prog:
        meta['progress'] = prog
    # additive: what was left on the page after the last page (END-01), so a
    # second client shows it and carries on from it
    try:
        import pkm.device
        from pkm import store
        with store.read() as cur:
            refl = pkm.device.reflection_left(cur, article_id)
            paper = pkm.device.paper_states(cur, article_id).get(article_id)
        if refl:
            meta['reflection'] = refl
        if paper:
            meta['paper'] = paper
    except Exception:
        logger.exception('kobo: reflection lookup failed for %s', article_id)
    return jsonify(meta)


@bp.route('/api/kobo/articles/<article_id>/img/<int:n>', methods=['GET'])
@require_device
def article_image(article_id, n):
    """Figure n of a document as a JPEG no wider than ?w= (default 1100, the
    Kobo's text column). Decorative scraps (icons, spacers) are a 404."""
    from PIL import Image
    row = _row(article_id)
    if not row:
        return jsonify({'error': 'not found'}), 404
    _, _, images = _doc(row, need_blocks=True)
    if n < 0 or n >= len(images):
        return jsonify({'error': 'no such image'}), 404
    src = images[n]
    try:
        if src.startswith('data:'):
            raw = base64.b64decode(src.split(',', 1)[1])
        else:
            import requests
            r = requests.get(src, timeout=20, headers={'User-Agent': 'Mozilla/5.0 (listen-later reader)'})
            r.raise_for_status()
            raw = r.content
        img = Image.open(io.BytesIO(raw))
        img.load()
    except Exception as e:
        logger.warning(f'kobo: image {article_id}/{n} unavailable: {e}')
        return jsonify({'error': 'image unavailable'}), 404
    if img.width < 80 or img.height < 40:
        return jsonify({'error': 'decorative'}), 404
    width = _int_arg('w', 1100, 200, 2400)
    if img.mode in ('RGBA', 'LA', 'P'):
        img = img.convert('RGBA')
        bg = Image.new('RGB', img.size, (255, 255, 255))
        bg.paste(img, mask=img.split()[-1])
        img = bg
    else:
        img = img.convert('RGB')
    if img.width > width:
        img = img.resize((width, max(1, round(img.height * width / img.width))), Image.LANCZOS)
    out = io.BytesIO()
    img.save(out, 'JPEG', quality=78)
    resp = Response(out.getvalue(), mimetype='image/jpeg')
    resp.headers['Cache-Control'] = 'private, max-age=604800'
    return resp


@bp.route('/api/kobo/reactive/<article_id>', methods=['GET'])
@require_device
def reactive_doc(article_id):
    """A reactive instant's spec, the owner's inputs so far and its images
    (pkm/reactive.py). The plain-text body is still /api/kobo/articles/<id>."""
    from pkm import reactive, store
    with store.read() as cur:
        payload = reactive.device_payload(cur, article_id)
    if not payload:
        return jsonify({'error': 'not found'}), 404
    return jsonify(payload)


@bp.route('/api/kobo/reactive/<article_id>/img/<image_id>', methods=['GET'])
@require_device
def reactive_image(article_id, image_id):
    from pkm import reactive, store
    with store.read() as cur:
        got = reactive.image_data(cur, article_id, image_id)
    if not got:
        return jsonify({'error': 'not found'}), 404
    return Response(got[1], mimetype=got[0], headers={'Cache-Control': 'private, max-age=86400'})


@bp.route('/api/kobo/peek', methods=['GET'])
@require_device
def peek_url():
    """A look at a web address (nothing is stored). A page: its title and
    readable blocks, hyperlinks kept (a link straight to a book file carries
    `f`, its format), no figures; with `files`, every book file the page links
    to, and `searches`, its search boxes (see ingest.page_searches). Anything
    else is `kind: "other"`, read only far enough to say what it is: `format`
    ("epub", "pdf", "mobi", …), `size` in bytes when known, and `readable`
    (false with `why` for a kind the library cannot read). It can be saved."""
    from pkm import ingest, xposts
    url = (request.args.get('url') or '').strip()
    if not url.startswith(('http://', 'https://')) or len(url) > 2000:
        return jsonify({'error': 'not a web address'}), 400
    if xposts.post_id(url):
        try:
            post = xposts.read(url)
        except ingest.Invalid as e:
            return jsonify({'error': str(e)}), 502
        final = xposts.canonical(url)
        blocks, _ = html_to_blocks(post['html'], post['title'], final)
        return jsonify({'kind': 'page', 'title': post['title'], 'source': 'x.com', 'source_url': final,
                        'blocks': [b for b in blocks if b['t'] != 'img'][:600], 'files': [], 'searches': []})
    try:
        got = ingest.probe(url)
    except Exception as e:
        return jsonify({'error': 'could not fetch it: %s' % str(e)[:120]}), 502
    final, ctype, data = got['url'], got['ctype'], got['data']
    host = urlparse(final).netloc.replace('www.', '')
    fmt = None
    if not got['whole'] or ingest.guess_kind(final, ctype, data) != 'html':
        fmt = ingest.file_format(final, ctype, data, got['filename'])
    if fmt and fmt != 'html':
        name = got['filename'] or final.split('?')[0].rsplit('/', 1)[-1] or host
        why = ingest.unreadable_reason(fmt)
        return jsonify({'kind': 'other', 'title': name, 'source': host, 'source_url': final, 'blocks': [],
                        'format': fmt, 'size': got['size'], 'readable': why is None and fmt in _BOOK_KINDS,
                        **({'why': why} if why else {})})
    from bs4 import BeautifulSoup
    soup = BeautifulSoup(data, 'lxml')
    files, searches = ingest.page_files(soup, final), ingest.page_searches(soup, final)
    title, html = ingest.extract_page(data, final)
    blocks, _ = html_to_blocks(html, title, final)
    blocks = [b for b in blocks if b['t'] != 'img'][:600]
    for b in blocks:
        for l in b.get('links', ()):
            f = ingest.ebook_format(l['u'])
            if f:
                l['f'] = f
    return jsonify({'kind': 'page', 'title': title or host, 'source': host, 'source_url': final, 'blocks': blocks,
                    'files': files, 'searches': searches})


# What the library reads from a file (pkm.documents.add, formats.to_html).
_BOOK_KINDS = ('epub', 'pdf', 'mobi', 'fb2', 'docx', 'odt', 'rtf', 'txt', 'md')

# How long save-url waits for a big file before answering "still working":
# under the device's 30 s request timeout.
SAVE_WAIT = 22


@bp.route('/api/kobo/save-url', methods=['POST'])
@require_device
def save_url():
    """Save a web address to the library (the owner's, like any save): a page
    goes to the reading queue, a book file (EPUB, PDF, Kindle…) is fetched,
    converted and added as a book. A big file can take longer than the device
    waits: then the answer is {"status": "working"} and it arrives at a later
    sync (or the failure is logged)."""
    from pkm import documents, principals
    url = ((request.get_json(silent=True) or {}).get('url') or '').strip()
    who = principals.owner('device')
    return add_waiting(lambda: documents.add(who, url=url), url)


def add_waiting(add, what):
    """Run add() (a pkm.documents.add) and answer with its result, or with
    {"status": "working"} once SAVE_WAIT has passed: it carries on, and the
    document arrives at a later sync (or the failure is logged)."""
    import threading
    from pkm.store import PkmError
    box = {}

    def run():
        try:
            box['out'] = add()
        except PkmError as e:
            box['bad'] = str(e)
        except Exception as e:
            logger.exception('kobo: adding %s failed', what)
            box['err'] = str(e)
    t = threading.Thread(target=run, daemon=True, name='save-url')
    t.start()
    t.join(SAVE_WAIT)
    if t.is_alive():
        logger.info('kobo: still adding after %ss: %s', SAVE_WAIT, what)
        return jsonify({'status': 'working', 'duplicate_of': None,
                        'note': 'still fetching it; it arrives in the library at a later sync'})
    if 'bad' in box:
        return jsonify({'error': box['bad']}), 400
    if 'err' in box:
        return jsonify({'error': 'could not save it: %s' % box['err'][:120]}), 502
    return jsonify(box['out'])


@bp.route('/api/kobo/ink', methods=['GET'])
@require_device
def ink_list():
    """The owner's handwriting as agents see it: each unit of ink and each
    handwritten note, with what the server read in it."""
    from pkm import annotations, principals
    rows = annotations.list_(principals.owner('web'), request.args.get('article'), 'user', None, 500, 'none')['annotations']
    return jsonify({'ink': [r for r in rows if r['kind'] == 'margin' or r.get('note_ink')]})


@bp.route('/api/kobo/ink/read', methods=['POST'])
@require_device
def ink_read():
    """Read pending ink now (it otherwise happens in the background on a sync)."""
    from pkm import ink
    if not ink.configured():
        return jsonify({'error': 'no model key on the server'}), 503
    return jsonify({'read': ink.run_pending(limit=min(int(request.args.get('limit', 6)), 20))})


@bp.route('/api/kobo/ink/<annotation_id>.png', methods=['GET'])
@require_device
def ink_image(annotation_id):
    from pkm import annotations, principals
    from pkm.store import PkmError
    try:
        png = annotations.get_(principals.owner('web'), annotation_id, 'none', with_image=True).get('_image')
    except PkmError as e:
        return jsonify({'error': str(e)}), 404
    if not png:
        return jsonify({'error': 'no ink that can be drawn'}), 404
    return Response(png, mimetype='image/png')


@bp.route('/api/kobo/upload', methods=['POST'])
@require_device
def upload():
    """Add a book. Body = the raw file (or multipart field "file"; ?name= or
    the field's filename helps tell what it is): EPUB, or anything formats.py
    reads (Kindle MOBI/AZW3, FB2, Word, OpenDocument, RTF, HTML, Markdown,
    text). ?replace=<id> re-imports over an existing book instead of adding one."""
    import epub_import
    import formats
    f = request.files.get('file')
    data = f.read() if f else request.get_data()
    name = (f.filename if f else '') or request.args.get('name', '')
    if not data:
        return jsonify({'error': 'empty upload'}), 400
    try:
        kind = formats.kind_of(data, name)
        if kind == 'pdf':
            return jsonify({'error': 'send a PDF through the Add sheet or the agent API, where it is converted'}), 400
        if kind == 'epub' or kind is None:
            title, author, html = epub_import.epub_to_html(data)
        else:
            out = formats.to_html(data, name)
            title, author, html = out['title'], out['author'], out['html']
    except formats.Unreadable as e:
        return jsonify({'error': str(e)}), 400
    except Exception as e:
        logger.error(f'kobo: book import failed: {e}')
        return jsonify({'error': f'not a readable book file: {e}'}), 400
    replace = request.args.get('replace')
    if replace and _row(replace):
        # Re-import over an existing book (a better conversion): same id, so
        # its position, highlights and history stay attached.
        result = {'id': replace}
        conn = _db.get_connection()
        conn.execute("UPDATE articles SET title = ?, html = ?, kind = 'book', author = ? WHERE id = ?",
                     (title, html, author, replace))
    else:
        result = _db.add_article(title, html, ttl_days=36500)
        conn = _db.get_connection()
        conn.execute("UPDATE articles SET kind = 'book', author = ? WHERE id = ?", (author, result['id']))
    conn.commit()
    conn.close()
    meta, _, _ = _doc(_row(result['id']))
    logger.info(f"kobo: imported book {result['id']}: {title} ({meta['words']} words)")
    return jsonify({'id': result['id'], 'title': title, 'author': author, 'words': meta['words'],
                    'chapters': len(meta['toc']), 'images': meta['images']})


@bp.route('/api/kobo/feedback', methods=['GET'])
@require_device
def agent_feedback():
    """What agents have said about the agent interface (pkm/feedback.py) --
    the same list the /agents page shows, for the owner's own tools."""
    from pkm import feedback
    if request.args.get('since') is not None:
        return jsonify(feedback.since(request.args.get('since'), request.args.get('limit', 200)))
    return jsonify({'feedback': feedback.recent(limit=200, open_only=request.args.get('all') != '1')})


@bp.route('/api/kobo/annotations', methods=['GET'])
@require_device
def annotations():
    article_id = request.args.get('article')
    # ?kinds=highlight,note: every live row of those kinds, uncapped, marked
    # "complete" so a client can treat a row it holds but does not see here as
    # removed (the capped listing cannot tell removed from beyond the cap).
    kinds_arg = request.args.get('kinds')
    kinds = [k.strip() for k in (kinds_arg or '').split(',') if k.strip()]
    conn = _db.get_connection()
    cur = conn.cursor()
    if kinds_arg is not None:
        marks = ','.join('?' * len(kinds)) or "''"
        where, args = f'deleted = 0 AND kind IN ({marks})', list(kinds)
        if article_id:
            where, args = where + ' AND article_id = ?', args + [article_id]
        cur.execute(f'SELECT * FROM kobo_annotations WHERE {where} ORDER BY updated_at DESC', args)
    elif article_id:
        cur.execute('SELECT * FROM kobo_annotations WHERE article_id = ? AND deleted = 0 ORDER BY created_at', (article_id,))
    else:
        cur.execute('SELECT * FROM kobo_annotations WHERE deleted = 0 ORDER BY updated_at DESC LIMIT 500')
    # author: 'user' for the owner's own (every row before schema 2), else the
    # agent id; parent_id: the annotation a reply answers (additive, schema 2)
    out = [{'id': r['id'], 'kind': r['kind'], 'article': r['article_id'], 'device': r['device'],
            'updated_at': r['updated_at'], 'data': json.loads(r['data']),
            'author': r['author'] or 'user', 'parent_id': r['parent_id']} for r in cur.fetchall()]
    conn.close()
    if kinds_arg is not None:
        return jsonify({'annotations': out, 'complete': True})
    return jsonify({'annotations': out})


def _get_settings():
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute("SELECT value, ts FROM kobo_settings WHERE key = 'reader'")
    r = cur.fetchone()
    conn.close()
    if not r:
        return {'reader': {}, 'ts': None}
    return {'reader': json.loads(r['value']), 'ts': r['ts']}


@bp.route('/api/kobo/settings', methods=['GET', 'PUT'])
@require_device
def settings():
    """Reader layout (font, size, margins, line spacing…) as one JSON object
    shared by every client. Keys a client doesn't understand are preserved."""
    if request.method == 'PUT':
        body = request.get_json(silent=True) or {}
        reader = body.get('reader')
        if not isinstance(reader, dict):
            return jsonify({'error': 'reader object required'}), 400
        ts = _utc(body.get('ts'))
        current = _get_settings()
        if not current['ts'] or ts >= current['ts']:
            merged = {**current['reader'], **reader}
            conn = _db.get_connection()
            conn.execute("INSERT OR REPLACE INTO kobo_settings (key, value, ts) VALUES ('reader', ?, ?)",
                         (json.dumps(merged), ts))
            conn.commit()
            conn.close()
    return jsonify(_get_settings())


@bp.route('/api/kobo/scratchpad', methods=['GET'])
@require_device
def scratchpad():
    """The device's scratchpad note: its text, when it last changed, and how
    many pen strokes it holds besides (those are not transcribed).

    Additive for clients that edit it (the web reader): `blocks`, the note
    blocks exactly as last sent (NOTE-08 shape, handwriting included), so a
    client can change the text and send the ink back untouched with op
    `scratchpad`. Agents' scratchpad_get does not carry them."""
    import pkm.device
    from pkm import store
    out = dict(pkm.device.scratchpad())
    with store.read() as cur:
        row = cur.execute("SELECT value FROM kobo_settings WHERE key = 'scratchpad'").fetchone()
    val = (store.loads(row['value'], {}) or {}) if row else {}
    blocks = val.get('blocks') if isinstance(val.get('blocks'), list) else []
    if not blocks and out.get('text'):
        blocks = [{'t': 'text', 'text': out['text']}]   # sent before blocks existed: the text is the note
    out['blocks'] = blocks
    return jsonify(out)


_FW_APP = re.compile(r'^[a-z0-9_-]{1,40}$')


@bp.route('/api/kobo/firmware', methods=['GET', 'POST'])
@require_device
def firmware():
    """The newest build of a device app. GET ?app= describes it; POST
    publishes one (multipart: file = the gzipped binary; fields app, build,
    seq, sha256, sig, notes). The server only stores and serves: the device
    trusts a build because of its signature (sig, made with a key that is
    not here), never because it came from this server."""
    if request.method == 'POST':
        f = request.files.get('file')
        app_name = request.form.get('app', '')
        if not f or not _FW_APP.match(app_name):
            return jsonify({'error': 'file and app required'}), 400
        data = f.read()
        try:
            seq = int(request.form.get('seq', ''))
        except ValueError:
            return jsonify({'error': 'seq must be an integer'}), 400
        build, sha, sig = (request.form.get(k, '')[:200] for k in ('build', 'sha256', 'sig'))
        if not data or not build or not re.fullmatch(r'[0-9a-f]{64}', sha) or not re.fullmatch(r'[0-9a-f]{128}', sig):
            return jsonify({'error': 'build, sha256 (hex) and sig (hex) required'}), 400
        conn = _db.get_connection()
        conn.execute('INSERT OR REPLACE INTO kobo_firmware (app, build, seq, sha256, sig, size, notes, ts, data) '
                     'VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)',
                     (app_name, build, seq, sha, sig, len(data), request.form.get('notes', '')[:500],
                      datetime.utcnow().isoformat() + 'Z', data))
        conn.commit()
        conn.close()
        logger.info(f'kobo: firmware {app_name} build {build} published ({len(data)} bytes)')
    else:
        app_name = request.args.get('app', '')
    conn = _db.get_connection()
    r = conn.execute('SELECT app, build, seq, sha256, sig, size, notes, ts FROM kobo_firmware WHERE app = ?',
                     (app_name,)).fetchone()
    conn.close()
    if not r:
        return jsonify({'app': app_name, 'build': None})
    return jsonify(dict(r))


@bp.route('/api/kobo/firmware/<app_name>.gz', methods=['GET'])
@require_device
def firmware_file(app_name):
    conn = _db.get_connection()
    r = conn.execute('SELECT data FROM kobo_firmware WHERE app = ?', (app_name,)).fetchone()
    conn.close()
    if not r:
        return jsonify({'error': 'no build'}), 404
    return Response(bytes(r['data']), mimetype='application/gzip')


@bp.route('/api/kobo/stats', methods=['GET'])
@require_device
def stats():
    """Reading sessions rolled up by day and by document. A session is one
    sitting in one document, reported by the client with its active seconds
    (idle gaps already removed), and the pages and words it
    actually read."""
    days = _int_arg('days', 30, 1, 365)
    import pkm.reading
    return jsonify(pkm.reading.stats(days))


def _apply(cur, device, op):
    """Apply one device op. Shapes come straight from app/store.go's queue:
        {op: add|update|delete, highlight: {...}}
        {op: add-margin | add-ponder-ink | delete-margin | delete-ponder-ink |
             para-margin | event | progress | archive, data: {...}}
    """
    name = op.get('op', '')
    now = datetime.utcnow().isoformat()

    def upsert(kind, obj, deleted=0):
        cur.execute('''
            INSERT INTO kobo_annotations (id, kind, article_id, data, device, deleted, created_at, updated_at)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?)
            ON CONFLICT(id) DO UPDATE SET data = excluded.data, deleted = excluded.deleted,
                                          updated_at = excluded.updated_at
        ''', (obj['id'], kind, obj.get('article'), json.dumps(obj), device, deleted,
              obj.get('created_at') or now, now))

    if name in ('add', 'update', 'delete') and isinstance(op.get('highlight'), dict):
        upsert('highlight', op['highlight'], deleted=1 if name == 'delete' else 0)
    elif name == 'add-margin' and isinstance(op.get('data'), dict):
        upsert('margin', op['data'])
    elif name == 'add-ponder-ink' and isinstance(op.get('data'), dict):
        upsert('ponder', op['data'])
    elif name in ('delete-margin', 'delete-ponder-ink') and isinstance(op.get('data'), dict):
        # the pen's eraser end: keep the row (it is history) but mark it gone
        cur.execute('UPDATE kobo_annotations SET deleted = 1, updated_at = ? WHERE id = ?',
                    (now, op['data'].get('id')))
    elif name == 'para-margin' and isinstance(op.get('data'), dict):
        # a paragraph's margins pushed in to make room for notes: layout, but
        # also a signal that the passage got attention
        upsert('layout', op['data'], deleted=1 if not (op['data'].get('left') or op['data'].get('right')) else 0)
    elif name == 'progress' and isinstance(op.get('data'), dict):
        d = op['data']
        # a client that only knows a percentage may omit "block"
        set_progress(cur, d.get('article'), d.get('pct') or 0, d.get('ts'), device,
                     block=d.get('block'), word=d.get('word'), finished=bool(d.get('finished')))
    elif name == 'archive' and isinstance(op.get('data'), dict):
        d = op['data']
        cur.execute('UPDATE articles SET archived = ? WHERE id = ?',
                    (0 if d.get('archived') is False else 1, d.get('article')))
    elif name == 'event' and isinstance(op.get('data'), dict):
        d = op['data']
        if d.get('type') == 'session' and isinstance(d.get('data'), dict):
            from pkm.reading import plausible
            if not plausible(d['data']):
                # faster than anyone reads: travel (a contents jump, links,
                # flicking), not reading. Acknowledged so the client drops it.
                logger.info(f'kobo push: dropped a {d["data"].get("words")}-word, '
                            f'{d["data"].get("seconds")} s session from {device} as not reading')
                return
        cur.execute('INSERT INTO kobo_events (type, article_id, ts, data, device) VALUES (?, ?, ?, ?, ?)',
                    (d.get('type', '?'), d.get('article'), d.get('ts'), json.dumps(d.get('data') or {}), device))
    else:
        import pkm.device  # ops added with the service layer: card actions, replies, keep
        if not pkm.device.apply_new(cur, device, op):
            raise ValueError(f'unknown op {name!r}')


@bp.route('/api/kobo/push', methods=['POST'])
@require_device
def push():
    """Body: {"device": "...", "ops": [{"id": "<unique>", ...op...}]}.
    Returns the ids that are now safely stored (applied or already seen); the
    device deletes exactly those from its queue."""
    body = request.get_json(silent=True) or {}
    device = str(body.get('device') or 'kobo')[:64]
    ops = body.get('ops') or []
    done, failed = [], []
    # Resolve percentage-only positions to blocks BEFORE taking the write
    # connection: finding the block may parse the document and write the parse
    # cache on another connection, which would wait on our own open transaction.
    for op in ops:
        d = op.get('data') if isinstance(op, dict) else None
        if isinstance(d, dict) and op.get('op') == 'progress' and d.get('block') is None:
            try:
                d['block'] = block_for_pct(d.get('article'), d.get('pct') or 0)
            except Exception:
                d['block'] = 0
    import pkm.device
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('BEGIN')  # one transaction for the whole push; savepoints per op inside it
    touched = []
    for op in ops:
        op_id = str(op.get('id') or '')
        if not op_id:
            continue
        cur.execute('SELECT 1 FROM kobo_ops WHERE op_id = ?', (op_id,))
        if cur.fetchone():
            done.append(op_id)
            continue
        try:
            cur.execute('SAVEPOINT op')  # a failing op leaves nothing half-written
            _apply(cur, device, op)
            cur.execute('INSERT INTO kobo_ops (op_id) VALUES (?)', (op_id,))
            cur.execute('RELEASE op')
            done.append(op_id)
        except Exception as e:  # one bad op must not wedge the device's queue
            cur.execute('ROLLBACK TO op')
            cur.execute('RELEASE op')
            logger.error(f'kobo: op {op_id} failed: {e}')
            failed.append({'id': op_id, 'error': str(e)})
            continue
        # what the rest of the system hears about it (events, expiry, proposals);
        # never a reason to reject an op the device has already applied
        try:
            cur.execute('SAVEPOINT obs')
            touched.append(pkm.device.observe(cur, device, op))
            cur.execute('RELEASE obs')
        except Exception:
            cur.execute('ROLLBACK TO obs')
            cur.execute('RELEASE obs')
            logger.exception(f'kobo: observing op {op_id} failed')
    try:
        cur.execute('SAVEPOINT after')
        pkm.device.after_push(cur, touched)
        cur.execute('RELEASE after')
    except Exception:
        cur.execute('ROLLBACK TO after')
        cur.execute('RELEASE after')
        logger.exception('kobo: post-push bookkeeping failed')
    conn.commit()
    conn.close()
    if ops:
        logger.info(f'kobo: push from {device}: {len(done)} stored, {len(failed)} failed')
    return jsonify({'stored': done, 'failed': failed})


_ADMIN = '''<!doctype html><meta charset="utf-8"><title>Kobo sync</title>
<body style="font:16px/1.5 system-ui;max-width:760px;margin:40px auto;padding:0 16px">
<h1>Kobo sync</h1>
<p>Device token (goes in the Kobo's <code>config.cfg</code> as <code>token = …</code>):</p>
<pre style="background:#eee;padding:12px;overflow:auto">{{ token or "not configured" }}</pre>
<p>Agents (tokens, OAuth connections, what each has done, undo): <a href="/agents">/agents</a></p>
<p>Agent token (read-only library access for an external reading agent, <code>GET /api/agent/library</code>):</p>
<pre style="background:#eee;padding:12px;overflow:auto">{{ agent_token or "not configured" }}</pre>
<p>Ingest catalogue (Claude): {{ "on" if enrich_on else "off — set ANTHROPIC_API_KEY in the server's .env" }}</p>
<p>{{ n_articles }} article(s) in the device queue · {{ n_ann }} annotation(s) · {{ n_events }} event(s)</p>
<h2>Recent annotations</h2>
<table cellpadding="6" style="border-collapse:collapse;font-size:14px">
{% for a in recent %}<tr style="border-top:1px solid #ccc"><td>{{ a.updated_at }}</td><td>{{ a.kind }}</td>
<td>{{ a.title or a.article_id or "" }}</td><td>{{ a.preview }}</td></tr>{% endfor %}
</table>
<h2>Recent events</h2>
<table cellpadding="6" style="border-collapse:collapse;font-size:14px">
{% for e in events %}<tr style="border-top:1px solid #ccc"><td>{{ e.ts or e.received_at }}</td><td>{{ e.type }}</td>
<td>{{ e.title or e.article_id or "" }}</td><td>{{ e.data }}</td></tr>{% endfor %}
</table>
</body>'''


@bp.route('/kobo')
@login_required
def admin():
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT COUNT(*) c FROM kobo_annotations WHERE deleted = 0')
    n_ann = cur.fetchone()['c']
    cur.execute('SELECT COUNT(*) c FROM kobo_events')
    n_events = cur.fetchone()['c']
    cur.execute('''SELECT k.*, a.title FROM kobo_annotations k LEFT JOIN articles a ON a.id = k.article_id
                   WHERE k.deleted = 0 ORDER BY k.updated_at DESC LIMIT 30''')
    recent = []
    for r in cur.fetchall():
        r = dict(r)
        d = json.loads(r['data'])
        r['preview'] = (d.get('text') or ('%d stroke points' % len(d.get('stroke') or [])))[:120]
        recent.append(r)
    cur.execute('''SELECT e.*, a.title FROM kobo_events e LEFT JOIN articles a ON a.id = e.article_id
                   ORDER BY e.id DESC LIMIT 30''')
    events = [dict(r) for r in cur.fetchall()]
    conn.close()
    import agent_api
    import enrich
    return render_template_string(_ADMIN, token=device_token(), agent_token=agent_api.agent_token(),
                                  enrich_on=enrich.configured(), n_articles=len(_queue_rows()),
                                  n_ann=n_ann, n_events=n_events, recent=recent, events=events)
