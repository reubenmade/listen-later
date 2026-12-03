"""Instapaper <-> reading queue, through Instapaper's official API (v2).

Instapaper is the clipper (share sheet, browser button); this server owns the
copy from then on, and the two archive states are kept the same.

    unread list    -> each bookmark becomes an article here (Instapaper's
                      parsed text), or is linked to the document it points at
                      when that document is hosted here (PDF conversions)
    archive list   -> a bookmark seen there is archived here
    archived here  -> archived there

Auth is a personal access token from the user's own Instapaper application
(instapaper.com/developers), stored with POST /api/kobo/instapaper/token or
INSTAPAPER_TOKEN. Never raises into the caller; every step degrades to
"changed nothing".

    POST /api/kobo/instapaper/token         store the access token
    POST /api/kobo/instapaper/sync?dry=1    what would happen (no writes)
    POST /api/kobo/instapaper/sync          do it now
    POST /api/kobo/instapaper/auto?on=1     run by itself on client syncs
    GET  /api/kobo/instapaper/status        last run

Once automatic runs are on, the worker looks at the newest few unread
bookmarks every PROBE_EVERY (one small request) and syncs as soon as one is
new, so a save shows up within minutes, not at the second sync after it. A
full run (which also walks the archive) still happens at most every INTERVAL,
on a client sync or from the worker. A lease in kobo_settings keeps the web
and worker processes from running at once (which would import a bookmark
twice).
"""

import json
import logging
import os
import re
import threading
import time
from datetime import datetime, timezone
from urllib.parse import urljoin, urlparse

import requests
from bs4 import BeautifulSoup
from flask import Blueprint, jsonify, request

from config import Config

logger = logging.getLogger(__name__)

bp = Blueprint('instapaper', __name__)
_db = None
_lock = threading.Lock()

BASE = 'https://www.instapaper.com'
INTERVAL = 20 * 60      # seconds between automatic full runs
PROBE_EVERY = 2 * 60    # seconds between the worker's looks for new saves
PROBE_SIZE = 25         # newest unread bookmarks looked at
LEASE = 10 * 60         # a run's claim on the sync, in case it dies
MAX_PAGES = 10          # pages of 200 to walk per section
MAX_IMPORT = 20         # new articles fetched per run (the rest next time)
PAUSE = 1.0             # seconds between requests: be a polite guest


def init_app(app, db, require_device):
    """require_device is kobo_sync's auth decorator (token or admin session)."""
    global _db
    _db = db
    conn = db.get_connection()
    conn.execute('''
        CREATE TABLE IF NOT EXISTS instapaper_items (
            bookmark_id TEXT PRIMARY KEY,
            url TEXT,
            title TEXT,
            article_id TEXT,
            state TEXT DEFAULT 'unread',
            first_seen TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
            updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
        )
    ''')
    try:
        conn.execute('ALTER TABLE instapaper_items ADD COLUMN meta TEXT')
    except Exception:
        pass  # already there
    conn.execute('''
        CREATE TABLE IF NOT EXISTS instapaper_runs (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            started_at TEXT,
            report TEXT
        )
    ''')
    conn.commit()
    conn.close()
    try:
        backdate_imports()
    except Exception:
        logger.exception('instapaper: could not backdate imported documents')

    @bp.route('/api/kobo/instapaper/sync', methods=['POST'])
    @require_device
    def sync_now():
        dry = request.args.get('dry') in ('1', 'true', 'yes')
        return jsonify(run(dry=dry))

    @bp.route('/api/kobo/instapaper/status', methods=['GET'])
    @require_device
    def status():
        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute('SELECT started_at, report FROM instapaper_runs ORDER BY id DESC LIMIT 1')
        r = cur.fetchone()
        cur.execute('SELECT state, COUNT(*) c FROM instapaper_items GROUP BY state')
        counts = {row['state']: row['c'] for row in cur.fetchall()}
        conn.close()
        return jsonify({'configured': configured(), 'auto': auto_enabled(), 'items': counts,
                        'last_run': json.loads(r['report']) if r else None})

    @bp.route('/api/kobo/instapaper/token', methods=['POST'])
    @require_device
    def set_token():
        """Store the Instapaper access token (body: {"token": "..."}). It is
        kept in this server's database and never returned by any endpoint."""
        token = str((request.get_json(silent=True) or {}).get('token') or '').strip()
        if not token:
            return jsonify({'error': 'token required'}), 400
        conn = _db.get_connection()
        conn.execute("INSERT OR REPLACE INTO kobo_settings (key, value, ts) VALUES ('instapaper_token', ?, ?)",
                     (token, datetime.utcnow().isoformat() + 'Z'))
        conn.commit()
        conn.close()
        return jsonify({'configured': True})

    @bp.route('/api/kobo/instapaper/progress', methods=['POST'])
    @require_device
    def import_progress():
        """Carry reading positions over from another reader of the same
        Instapaper bookmarks (the Kobo's built-in Instapaper integration keeps
        its own). Body: {"items": [{"bookmark_id", "pct" 0..1, "ts"}]}. A
        position is only taken if it is newer than what we hold."""
        import kobo_sync
        items = (request.get_json(silent=True) or {}).get('items') or []
        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute('SELECT bookmark_id, article_id FROM instapaper_items WHERE article_id IS NOT NULL')
        mapping = {r['bookmark_id']: r['article_id'] for r in cur.fetchall()}
        conn.close()
        # Work out every block first (this may parse documents and write the
        # parse cache), and only then open the connection that writes.
        resolved, unknown = [], 0
        for it in items:
            aid = mapping.get(str(it.get('bookmark_id')))
            if not aid:
                unknown += 1
                continue
            pct = max(0.0, min(float(it.get('pct') or 0), 1.0))
            resolved.append((aid, pct, kobo_sync.block_for_pct(aid, pct), it.get('ts')))
        applied, stale = 0, 0
        conn = _db.get_connection()
        cur = conn.cursor()
        for aid, pct, block, ts in resolved:
            if kobo_sync.set_progress(cur, aid, pct, ts, 'kobo-nickel', block=block, finished=pct >= 0.98):
                applied += 1
            else:
                stale += 1
        conn.commit()
        conn.close()
        return jsonify({'applied': applied, 'not_in_queue': unknown, 'older_than_ours': stale})

    @bp.route('/api/kobo/instapaper/auto', methods=['POST'])
    @require_device
    def auto():
        on = request.args.get('on') in ('1', 'true', 'yes')
        conn = _db.get_connection()
        conn.execute("INSERT OR REPLACE INTO kobo_settings (key, value, ts) VALUES ('instapaper_auto', ?, ?)",
                     ('1' if on else '0', datetime.utcnow().isoformat() + 'Z'))
        conn.commit()
        conn.close()
        return jsonify({'auto': on})

    app.register_blueprint(bp)


def auto_enabled():
    """Automatic runs are opt-in (POST /api/kobo/instapaper/auto?on=1), so the
    first real sync is always a deliberate one."""
    try:
        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute("SELECT value FROM kobo_settings WHERE key = 'instapaper_auto'")
        r = cur.fetchone()
        conn.close()
        return bool(r and r['value'] == '1')
    except Exception:
        return False


def configured():
    return bool(_token())


# ------------------------------------------------- instapaper's API (v2)

# The official developer API: https://www.instapaper.com/developers
#   GET  /api/2/bookmarks?section=home|archive&limit=&offset=   -> {bookmarks, total}
#   GET  /api/2/bookmarks/<id>/parse                            -> {metadata, content{body,…}}
#   POST /api/2/bookmarks/<id>/move  {"section": "archive"}
# Auth is a personal access token (Authorization: Bearer), created under the
# user's own application — personal use, so the parse endpoint needs no
# Instaparser key. Its terms: parsed text is for showing the article to the
# person who saved it; do not republish it or build a corpus from it.
API = BASE + '/api/2'
PAGE = 200


def _token():
    """The access token: INSTAPAPER_TOKEN, or the one stored through
    POST /api/kobo/instapaper/token (so it can be set without server access)."""
    env = os.environ.get('INSTAPAPER_TOKEN')
    if env:
        return env
    try:
        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute("SELECT value FROM kobo_settings WHERE key = 'instapaper_token'")
        r = cur.fetchone()
        conn.close()
        return r['value'] if r and r['value'] else None
    except Exception:
        return None


def _session():
    s = requests.Session()
    s.headers.update({'Authorization': 'Bearer ' + (_token() or ''), 'User-Agent': 'listen-later (personal reader)'})
    return s


def _walk(session, section, report):
    """Every bookmark in a section: [{id, title, url, meta}]."""
    out, offset, total = [], 0, None
    while offset < MAX_PAGES * PAGE:
        resp = session.get(f'{API}/bookmarks', params={'section': section, 'limit': PAGE, 'offset': offset}, timeout=40)
        if resp.status_code != 200:
            report['notes'].append(f'{section}: HTTP {resp.status_code} {resp.text[:120]}')
            break
        payload = resp.json()
        rows = payload.get('bookmarks') or []
        total = payload.get('total', total)
        for r in rows:
            prog = r.get('progress') or {}
            meta = {'saved_at': r.get('time'), 'liked': r.get('liked'), 'author': r.get('author'),
                    'published_at': r.get('pubtime'), 'category': r.get('category'),
                    'tags': [t.get('name') for t in (r.get('tags') or []) if t.get('name')],
                    'progress': prog.get('percentage'), 'progress_at': prog.get('timestamp')}
            out.append({'id': str(r['id']), 'title': (r.get('title') or '').strip(),
                        'url': (r.get('url') or '').strip(),
                        'meta': {k: v for k, v in meta.items() if v not in (None, '', [], 0, False)}})
        offset += len(rows)
        if not rows or (total is not None and offset >= total):
            break
        time.sleep(PAUSE)
    report['totals'][section] = total
    return out


def _fetch_text(session, bid, report=None):
    """(title, author, html) of Instapaper's parsed article, or None."""
    resp = session.get(f'{API}/bookmarks/{bid}/parse', timeout=60)
    if resp.status_code != 200:
        if report is not None:
            report['notes'].append(f'no text for {bid}: HTTP {resp.status_code} {resp.text[:80]}')
        return None
    payload = resp.json()
    body = (payload.get('content') or {}).get('body') or ''
    if len(BeautifulSoup(body, 'lxml').get_text(strip=True)) < 200:
        return None
    md = payload.get('metadata') or {}
    return md.get('title') or '', ((md.get('author') or {}).get('name') or ''), '<html><body>' + body + '</body></html>'


def archive_bookmark(session, bid):
    """Archive one bookmark in Instapaper. True on success."""
    resp = session.post(f'{API}/bookmarks/{bid}/move', json={'section': 'archive'}, timeout=30)
    return resp.status_code == 200


RETRIES = 4             # tries at a bookmark whose text would not come
RETRY_AFTER = 15 * 60   # seconds between them


def _with_tries(item):
    try:
        item['meta_tries'] = int((json.loads(item.get('meta') or '{}') or {}).get('tries') or 0)
    except (TypeError, ValueError, AttributeError):
        item['meta_tries'] = 0
    return item


def _retry_due(item):
    """A bookmark seen before whose text did not come: worth another go? Rows
    from before retries existed carry no count and are left alone."""
    if item.get('article_id') or item.get('state') != 'unread':
        return False
    tries = item.get('meta_tries') or 0
    if not 0 < tries < RETRIES:
        return False
    try:
        last = datetime.fromisoformat(str(item.get('updated_at'))[:19])
    except ValueError:
        return True
    return (datetime.utcnow() - last).total_seconds() >= RETRY_AFTER


def _saved_at(value):
    """Instapaper's save time (unix seconds, or an ISO string) as the
    articles table writes times ('YYYY-MM-DD HH:MM:SS', UTC), or None."""
    if value in (None, '', 0):
        return None
    try:
        if isinstance(value, (int, float)) or str(value).replace('.', '', 1).isdigit():
            dt = datetime.utcfromtimestamp(float(value))
        else:
            dt = datetime.fromisoformat(str(value).replace('Z', '+00:00'))
            if dt.tzinfo is not None:
                dt = dt.astimezone(timezone.utc).replace(tzinfo=None)
    except (TypeError, ValueError, OverflowError, OSError):
        return None
    if dt.year < 2008 or dt > datetime.utcnow():  # Instapaper began in 2008
        return None
    return dt.strftime('%Y-%m-%d %H:%M:%S')


def backdate_imports():
    """Once: documents imported before imports took Instapaper's save time
    get it now, so "Newest" orders them by when they were saved. Only rows
    this sync created (the document's source is the bookmark's URL, and it
    was made after the save), never documents linked to a bookmark."""
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute("SELECT value FROM kobo_settings WHERE key = 'instapaper_backdated'")
    if cur.fetchone():
        conn.close()
        return 0
    cur.execute('SELECT i.meta, a.id, a.created_at FROM instapaper_items i '
                'JOIN articles a ON a.id = i.article_id WHERE a.source_url = i.url')
    n = 0
    for r in cur.fetchall():
        try:
            saved = _saved_at((json.loads(r['meta'] or '{}') or {}).get('saved_at'))
        except (TypeError, ValueError):
            saved = None
        if saved and str(r['created_at'] or '') > saved:
            cur.execute('UPDATE articles SET created_at = ? WHERE id = ?', (saved, r['id']))
            n += 1
    cur.execute("INSERT OR REPLACE INTO kobo_settings (key, value, ts) VALUES ('instapaper_backdated', ?, ?)",
                (str(n), datetime.utcnow().isoformat() + 'Z'))
    conn.commit()
    conn.close()
    if n:
        logger.info('instapaper: %d imported documents now carry their Instapaper save time', n)
    return n


# -------------------------------------------------------------------- sync

def _local_article_id(url):
    """If a bookmark points at an article this server hosts (PDF conversions
    are sent to Instapaper as BASE_URL/articles/<id>), its id here."""
    m = re.search(r'/articles/([0-9a-f-]{36})', url or '')
    if not m or urlparse(url).netloc != urlparse(Config.BASE_URL).netloc:
        return None
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT id FROM articles WHERE id = ?', (m.group(1),))
    hit = cur.fetchone()
    conn.close()
    return hit['id'] if hit else None


def run(dry=False):
    """One sync. Returns a report dict; never raises."""
    report = {'ok': False, 'dry': dry, 'started_at': datetime.utcnow().isoformat() + 'Z',
              'totals': {}, 'notes': [], 'imported': [], 'linked': [], 'archived': [], 'skipped': []}
    if not configured():
        report['notes'].append('no Instapaper access token (POST /api/kobo/instapaper/token or set INSTAPAPER_TOKEN)')
        return report
    if not _lock.acquire(blocking=False):
        report['notes'].append('a sync is already running')
        return report
    lease = None
    if not dry:
        lease = _take_lease()
        if not lease:
            _lock.release()
            report['notes'].append('a sync is already running (another process)')
            return report
    try:
        session = _session()
        unread = _walk(session, 'home', report)
        time.sleep(PAUSE)
        archived = _walk(session, 'archive', report)
        if any('HTTP 401' in n or 'HTTP 403' in n for n in report['notes']):
            report['notes'].append('the access token was rejected: create a new one under instapaper.com/developers')
            return _finish(report, dry)
        if dry and unread:  # prove the text endpoint without importing anything
            got = _fetch_text(session, unread[0]['id'], report)
            report['text_probe'] = {'ok': bool(got), 'chars': len(got[2]) if got else 0}
        report['unread'], report['archive'] = len(unread), len(archived)
        report['sample'] = [{'id': b['id'], 'title': b['title'][:60], 'host': urlparse(b['url']).netloc}
                            for b in unread[:5]]

        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute('SELECT * FROM instapaper_items')
        known = {r['bookmark_id']: _with_tries(dict(r)) for r in cur.fetchall()}
        conn.close()

        # 1. unread bookmarks we have not seen: import (or link to a document
        #    this server already hosts)
        todo = [b for b in unread if b['id'] not in known or _retry_due(known[b['id']])]
        for b in todo:
            local = _local_article_id(b['url'])
            if local:
                report['linked'].append(b['title'][:60])
                if not dry:
                    _remember(b, local, 'unread')
                    _set_archived(local, False)
                continue
            if len(report['imported']) >= MAX_IMPORT:
                report['skipped'].append(b['title'][:60])
                continue
            if dry:
                report['imported'].append(b['title'][:60])
                continue
            time.sleep(PAUSE)
            got = _fetch_text(session, b['id'], report)
            if not got:
                # paywalled / unparseable, or Instapaper has not parsed a fresh
                # save yet: try again a few times (_retry_due), then leave it be
                tries = ((known.get(b['id']) or {}).get('meta_tries') or 0) + 1
                _remember(b, None, 'unread', tries=tries)
                continue
            title = b['title'] or got[0] or 'Untitled'
            result = _db.add_article(title, got[2], ttl_days=36500, source_url=b['url'] or None)
            author = (b.get('meta') or {}).get('author') or got[1]
            saved = _saved_at((b.get('meta') or {}).get('saved_at'))
            conn = _db.get_connection()
            if author:
                conn.execute('UPDATE articles SET author = ? WHERE id = ?', (author[:200], result['id']))
            if saved:
                # "Newest" means newest saved: a run imports a batch in
                # Instapaper's list order, so the import time would scramble it
                conn.execute('UPDATE articles SET created_at = ? WHERE id = ? AND created_at > ?',
                             (saved, result['id'], saved))
            conn.commit()
            conn.close()
            _remember(b, result['id'], 'unread')
            report['imported'].append(title[:60])

        # 2. archive state follows Instapaper, in both directions of the list
        archived_ids = {b['id'] for b in archived}
        unread_ids = {b['id'] for b in unread}
        for bid, item in known.items():
            if not item.get('article_id'):
                continue
            if item['state'] == 'unread' and bid in archived_ids:
                report['archived'].append((item.get('title') or '')[:60])
                if not dry:
                    _set_archived(item['article_id'], True)
                    _set_state(bid, 'archived')
            elif item['state'] == 'archived' and bid in unread_ids:
                # un-archived over there: bring it back here too
                if not dry:
                    _set_archived(item['article_id'], False)
                    _set_state(bid, 'unread')
        # bookmarks already archived when first seen: link the ones that point
        # at documents hosted here, so the queue matches Instapaper
        for b in archived:
            if b['id'] in known:
                continue
            local = _local_article_id(b['url'])
            if local:
                report['archived'].append(b['title'][:60])
                if not dry:
                    _remember(b, local, 'archived')
                    _set_archived(local, True)
        # 3. documents archived here (on the Kobo or the web) whose bookmark is
        #    still unread there: archive it in Instapaper too
        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute('''SELECT i.bookmark_id, i.title FROM instapaper_items i JOIN articles a ON a.id = i.article_id
                       WHERE i.state = 'unread' AND a.archived = 1''')
        outbound = [dict(r) for r in cur.fetchall() if r['bookmark_id'] in unread_ids]
        conn.close()
        report['archived_there'] = []
        for item in outbound[:25]:
            if dry:
                report['archived_there'].append((item['title'] or '')[:60])
                continue
            time.sleep(PAUSE)
            if archive_bookmark(session, item['bookmark_id']):
                _set_state(item['bookmark_id'], 'archived')
                report['archived_there'].append((item['title'] or '')[:60])
            else:
                report['notes'].append(f"could not archive {item['bookmark_id']} in Instapaper")
        report['ok'] = True
    except Exception as e:  # an unofficial interface: anything can happen
        logger.exception('instapaper: sync failed')
        report['notes'].append(f'error: {e}')
    finally:
        if lease:
            _drop_lease(lease)
        _lock.release()
    return _finish(report, dry)


def _take_lease():
    """Claim the sync across processes; a token, or None if another process
    holds a claim younger than LEASE."""
    import secrets
    token = secrets.token_hex(8)
    now = time.time()
    try:
        conn = _db.get_connection()
        conn.execute('''INSERT INTO kobo_settings (key, value, ts) VALUES ('instapaper_lease', ?, ?)
                        ON CONFLICT(key) DO UPDATE SET value = excluded.value, ts = excluded.ts
                        WHERE CAST(kobo_settings.ts AS REAL) < ?''', (token, str(now), now - LEASE))
        conn.commit()
        cur = conn.cursor()
        cur.execute("SELECT value FROM kobo_settings WHERE key = 'instapaper_lease'")
        r = cur.fetchone()
        conn.close()
        return token if r and r['value'] == token else None
    except Exception:
        logger.exception('instapaper: lease')
        return token  # never let the lease itself stop syncing


def _drop_lease(token):
    try:
        conn = _db.get_connection()
        conn.execute("UPDATE kobo_settings SET ts = '0' WHERE key = 'instapaper_lease' AND value = ?", (token,))
        conn.commit()
        conn.close()
    except Exception:
        logger.exception('instapaper: lease')


def _finish(report, dry):
    report['finished_at'] = datetime.utcnow().isoformat() + 'Z'
    if not dry:
        conn = _db.get_connection()
        conn.execute('INSERT INTO instapaper_runs (started_at, report) VALUES (?, ?)',
                     (report['started_at'], json.dumps(report)))
        conn.commit()
        conn.close()
    logger.info('instapaper: %s unread=%s archive=%s imported=%d linked=%d archived=%d notes=%s',
                'dry run' if dry else 'sync', report.get('unread'), report.get('archive'),
                len(report['imported']), len(report['linked']), len(report['archived']), report['notes'])
    return report


def _remember(b, article_id, state, tries=0):
    meta = dict(b.get('meta') or {})
    if tries:
        meta['tries'] = tries
    conn = _db.get_connection()
    conn.execute('''INSERT OR REPLACE INTO instapaper_items (bookmark_id, url, title, article_id, state, meta, updated_at)
                    VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)''',
                 (b['id'], b['url'], b['title'], article_id, state, json.dumps(meta)))
    conn.commit()
    conn.close()


def _set_state(bid, state):
    conn = _db.get_connection()
    conn.execute('UPDATE instapaper_items SET state = ?, updated_at = CURRENT_TIMESTAMP WHERE bookmark_id = ?', (state, bid))
    conn.commit()
    conn.close()


def _set_archived(article_id, archived):
    conn = _db.get_connection()
    conn.execute('UPDATE articles SET archived = ? WHERE id = ?', (1 if archived else 0, article_id))
    conn.commit()
    conn.close()


def _full_run_due():
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT started_at FROM instapaper_runs ORDER BY id DESC LIMIT 1')
    r = cur.fetchone()
    conn.close()
    if r and r['started_at']:
        last = datetime.fromisoformat(r['started_at'].replace('Z', ''))
        if (datetime.utcnow() - last).total_seconds() < INTERVAL:
            return False
    return True


def maybe_sync_async():
    """Called on every client sync: start a background run if one is due."""
    if not configured() or _db is None or not auto_enabled():
        return
    try:
        if _full_run_due():
            threading.Thread(target=run, daemon=True, name='instapaper-sync').start()
    except Exception:
        logger.exception('instapaper: could not schedule a sync')


def bind(db):
    """For a process without the Flask app (the worker)."""
    global _db
    if _db is None:
        _db = db


def _has_new(session):
    """Is one of the newest unread bookmarks not here yet (or due a retry)?"""
    resp = session.get(f'{API}/bookmarks', params={'section': 'home', 'limit': PROBE_SIZE, 'offset': 0}, timeout=30)
    if resp.status_code != 200:
        return False
    ids = [str(r['id']) for r in (resp.json().get('bookmarks') or []) if r.get('id') is not None]
    if not ids:
        return False
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute(f"SELECT * FROM instapaper_items WHERE bookmark_id IN ({','.join('?' * len(ids))})", ids)
    known = {r['bookmark_id']: _with_tries(dict(r)) for r in cur.fetchall()}
    conn.close()
    return any(i not in known or _retry_due(known[i]) for i in ids)


_probed_at = 0.0


def poll():
    """The worker's clock (every few seconds; does something every
    PROBE_EVERY): a full run when one is due, else a quick look for new saves
    and a run if there is one. Never raises."""
    global _probed_at
    if _db is None or time.time() - _probed_at < PROBE_EVERY:
        return None
    _probed_at = time.time()
    try:
        if not configured() or not auto_enabled():
            return None
        if _full_run_due() or _has_new(_session()):
            return run()
    except Exception:
        logger.exception('instapaper: poll failed')
    return None
