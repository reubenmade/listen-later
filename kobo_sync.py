"""Kobo sync API — the device-facing side of the knowledge system.

The Kobo (reubenOS, github.com/reubenmade/kobo-pkm) talks ONLY to these
endpoints. The model is "room-temperature inbox": the device syncs on wake or
on a manual tap, never live.

    GET  /api/kobo/sync            the article queue (metadata + content hash)
    GET  /api/kobo/articles/<id>   one article as paragraph blocks (no HTML —
                                   the device has no HTML engine and addresses
                                   annotations by paragraph/word index)
    POST /api/kobo/push            the device's queued mutations, idempotent
    GET  /kobo                     admin page: device token + what has synced

Auth: `Authorization: Bearer <token>`. The token is KOBO_TOKEN if set,
otherwise derived from SECRET_KEY, so no new production config is required;
the logged-in admin reads it from /kobo.

Nothing here expires anything. Articles are kept; the device records saves,
opens, reads and highlights as events so pruning can be a deliberate (AI
assisted) act later rather than a timer.
"""

import hashlib
import hmac
import json
import logging
import os
import re
from datetime import datetime
from functools import wraps
from urllib.parse import urlparse

from bs4 import BeautifulSoup, NavigableString
from flask import Blueprint, jsonify, request, render_template_string
from flask_login import login_required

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
    conn.commit()
    conn.close()
    app.register_blueprint(bp)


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


def _text(node):
    # No separator: inline elements carry their own spacing, and joining them
    # with ' ' produces "a link , then" artefacts. Only <br> needs a space.
    for br in node.find_all('br'):
        br.replace_with(' ')
    return _WS.sub(' ', node.get_text()).strip()


def html_to_blocks(html, title=''):
    """Flatten article HTML into reading-order blocks:
    {"t": "p"|"h"|"li"|"quote"|"img", "text": ..., "level": n (headings)}.
    Inline markup is dropped for now; block structure is what annotations
    address."""
    soup = BeautifulSoup(html or '', 'lxml')
    blocks = []

    def emit(kind, text, **extra):
        text = text.strip()
        if text:
            blocks.append({'t': kind, 'text': text, **extra})

    def walk(node):
        loose = []  # stray text directly inside a container

        def flush():
            if loose:
                emit('p', _WS.sub(' ', ' '.join(loose)))
                loose.clear()

        for child in node.children:
            if isinstance(child, NavigableString):
                s = str(child).strip()
                if s:
                    loose.append(s)
                continue
            name = (child.name or '').lower()
            if name in _SKIP:
                continue
            if name in _HEAD:
                flush()
                emit('h', _text(child), level=_HEAD[name])
            elif name == 'p':
                flush()
                emit('p', _text(child))
            elif name in ('ul', 'ol'):
                flush()
                for li in child.find_all('li', recursive=False):
                    emit('li', _text(li))
            elif name == 'blockquote':
                flush()
                emit('quote', _text(child))
            elif name == 'pre':
                flush()
                emit('p', child.get_text().strip())
            elif name == 'img':
                flush()
                blocks.append({'t': 'img', 'text': (child.get('alt') or '').strip()})
            elif name == 'figcaption':
                flush()
                emit('p', _text(child))
            elif name in _CONTAINERS:
                flush()
                walk(child)
            elif name == 'br':
                flush()
            else:  # inline element at block level (a, em, strong…)
                s = _text(child)
                if s:
                    loose.append(s)
        flush()

    walk(soup.body or soup)
    # The stored HTML usually repeats the title as its first heading.
    if blocks and blocks[0]['t'] == 'h' and title and blocks[0]['text'].strip().lower() == title.strip().lower():
        blocks = blocks[1:]
    return blocks


def _summarise(article):
    """Queue-list metadata for one article row. The hash covers title + html,
    so a reprocessed conversion is re-fetched by the device."""
    html = article.get('html') or ''
    blocks = html_to_blocks(html, article.get('title') or '')
    words = sum(len(b['text'].split()) for b in blocks)
    dek = next((b['text'] for b in blocks if b['t'] == 'p' and len(b['text']) > 60), '')
    if len(dek) > 220:
        dek = dek[:217].rsplit(' ', 1)[0] + '…'
    host = ''
    if article.get('source_url'):
        host = urlparse(article['source_url']).netloc.replace('www.', '')
    return {
        'id': article['id'],
        'title': article.get('title') or 'Untitled',
        'source': host,
        'source_url': article.get('source_url'),
        'created_at': article.get('created_at'),
        'hash': hashlib.sha1((article.get('title', '') + '\0' + html).encode('utf-8', 'replace')).hexdigest()[:16],
        'words': words,
        'mins': max(1, round(words / 230)),
        'dek': dek,
    }, blocks


def _queue_rows():
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('''
        SELECT * FROM articles
        WHERE (archived = 0 OR archived IS NULL) AND (status IS NULL OR status = 'ready')
        ORDER BY created_at DESC
    ''')
    rows = [dict(r) for r in cur.fetchall()]
    conn.close()
    return rows


# ------------------------------------------------------------------ routes

@bp.route('/api/kobo/sync', methods=['GET'])
@require_device
def sync():
    articles = []
    for row in _queue_rows():
        meta, blocks = _summarise(row)
        if blocks:  # nothing readable (image-only conversion): not queue material
            articles.append(meta)
    return jsonify({'server_time': datetime.utcnow().isoformat() + 'Z', 'articles': articles})


@bp.route('/api/kobo/articles/<article_id>', methods=['GET'])
@require_device
def article(article_id):
    row = _db.get_article_admin(article_id)
    if not row:
        return jsonify({'error': 'not found'}), 404
    meta, blocks = _summarise(row)
    meta['blocks'] = blocks
    return jsonify(meta)


def _apply(cur, device, op):
    """Apply one device op. Shapes come straight from app/store.go's queue:
        {op: add|update|delete, highlight: {...}}
        {op: add-margin | add-ponder-ink | event, data: {...}}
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
    elif name == 'event' and isinstance(op.get('data'), dict):
        d = op['data']
        cur.execute('INSERT INTO kobo_events (type, article_id, ts, data, device) VALUES (?, ?, ?, ?, ?)',
                    (d.get('type', '?'), d.get('article'), d.get('ts'), json.dumps(d.get('data') or {}), device))
    else:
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
    conn = _db.get_connection()
    cur = conn.cursor()
    for op in ops:
        op_id = str(op.get('id') or '')
        if not op_id:
            continue
        cur.execute('SELECT 1 FROM kobo_ops WHERE op_id = ?', (op_id,))
        if cur.fetchone():
            done.append(op_id)
            continue
        try:
            _apply(cur, device, op)
            cur.execute('INSERT INTO kobo_ops (op_id) VALUES (?)', (op_id,))
            done.append(op_id)
        except Exception as e:  # one bad op must not wedge the device's queue
            logger.error(f'kobo: op {op_id} failed: {e}')
            failed.append({'id': op_id, 'error': str(e)})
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
    return render_template_string(_ADMIN, token=device_token(), n_articles=len(_queue_rows()),
                                  n_ann=n_ann, n_events=n_events, recent=recent, events=events)
