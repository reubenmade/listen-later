"""Instapaper -> reading queue, by logging in to instapaper.com.

Instapaper is the clipper (share sheet, browser button); this server owns the
copy from then on. There is no API key involved: we sign in to the website
with INSTAPAPER_USERNAME / INSTAPAPER_PASSWORD (the same credentials the
"send to Instapaper" feature already uses) and read the list pages.

    unread list    -> each bookmark becomes an article here
    archive list   -> a bookmark seen there is archived here
    archived here  -> archived there (so the two queues stay the same)

THIS IS AN UNOFFICIAL INTERFACE: the JSON endpoints instapaper.com's own web
app calls, with a login session. It can change without notice, so every step
degrades to "found nothing, changed nothing" and the dry run reports the
response structure it saw (keys only) instead of guessing. Never raises into
the caller. Instapaper also has an official developer API (v2, self-serve
applications at instapaper.com/developers) — the right long-term home.

    POST /api/kobo/instapaper/sync?dry=1    what would happen (no writes)
    POST /api/kobo/instapaper/sync          do it now
    GET  /api/kobo/instapaper/status        last run

Runs by itself at most every INTERVAL when a client syncs.
"""

import json
import logging
import re
import threading
import time
from datetime import datetime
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
UA = ('Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/605.1.15 '
      '(KHTML, like Gecko) Version/17.0 Safari/605.1.15')
INTERVAL = 20 * 60      # seconds between automatic runs
MAX_PAGES = 8           # list pages to walk per folder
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
    return bool(Config.INSTAPAPER_USERNAME and Config.INSTAPAPER_PASSWORD)


# ------------------------------------------------------- instapaper's site

# instapaper.com is a JavaScript app; these are the JSON endpoints that app
# itself calls (found in its bundle, 2026-11). They take the login session
# cookie plus X-Requested-With, and writes also need X-Form-Key.
#
#   GET  /data/user_session                         who am I (401 = signed out)
#   GET  /data/bookmarks?section_type=unread|archive&page=N
#   GET  /data/bookmarks/<id>/content               extracted article text
#   POST /data/bookmarks/actions  {"actions":[{"bookmark_id":id,"action":"archive"}]}
XHR = {'X-Requested-With': 'XMLHttpRequest', 'Accept': 'application/json'}


def _login():
    """(session, form_key, None) when signed in, else (None, None, reason)."""
    s = requests.Session()
    s.headers['User-Agent'] = UA
    page = s.get(BASE + '/user/login', timeout=30)
    soup = BeautifulSoup(page.text, 'lxml')
    form = soup.find('form', action=re.compile(r'/user/login'))
    if not form:
        return None, None, f'login form not found (HTTP {page.status_code})'
    data = {}
    for inp in form.find_all('input'):
        if inp.get('name') and inp.get('type') not in ('submit', 'checkbox'):
            data[inp['name']] = inp.get('value') or ''
    data['username'] = Config.INSTAPAPER_USERNAME
    data['password'] = Config.INSTAPAPER_PASSWORD
    data['keep_logged_in'] = 'yes'
    s.post(BASE + '/user/login', data=data, timeout=30, headers={'Referer': BASE + '/user/login'})
    # The only trustworthy test: the session endpoint answers.
    who = s.get(BASE + '/data/user_session', headers=XHR, timeout=30)
    if who.status_code != 200:
        return None, None, f'login rejected (session check HTTP {who.status_code}; check INSTAPAPER_USERNAME / INSTAPAPER_PASSWORD)'
    form_key = None
    try:
        form_key = _dig(who.json(), ('formKey', 'form_key'))
    except ValueError:
        pass
    return s, form_key, None


def _dig(obj, names, depth=0):
    """First value stored under any of `names`, anywhere in a small JSON tree."""
    if depth > 4:
        return None
    if isinstance(obj, dict):
        for n in names:
            if obj.get(n) not in (None, ''):
                return obj[n]
        for v in obj.values():
            got = _dig(v, names, depth + 1)
            if got not in (None, ''):
                return got
    elif isinstance(obj, list):
        for v in obj[:5]:
            got = _dig(v, names, depth + 1)
            if got not in (None, ''):
                return got
    return None


def _shape(obj, depth=0):
    """The key structure of a JSON value with every string/number removed —
    enough to adapt the parser from a dry run without exposing content."""
    if depth > 3:
        return '…'
    if isinstance(obj, dict):
        return {k: _shape(v, depth + 1) for k, v in list(obj.items())[:40]}
    if isinstance(obj, list):
        return [_shape(obj[0], depth + 1), f'x{len(obj)}'] if obj else []
    return type(obj).__name__


def _bookmark_list(payload):
    """The list of bookmark objects in a /data/bookmarks response."""
    if isinstance(payload, list):
        return payload
    if isinstance(payload, dict):
        for key in ('bookmarks', 'items', 'results', 'data'):
            v = payload.get(key)
            if isinstance(v, list):
                return v
            if isinstance(v, dict):
                inner = _bookmark_list(v)
                if inner:
                    return inner
    return []


def _walk(session, section, report):
    """Every bookmark in a section, up to MAX_PAGES pages: [{id, title, url}]."""
    out, seen, page = [], set(), 1
    while page <= MAX_PAGES:
        resp = session.get(f'{BASE}/data/bookmarks', params={'section_type': section, 'page': page},
                           headers=XHR, timeout=40)
        if resp.status_code != 200:
            report['notes'].append(f'{section}: HTTP {resp.status_code} on page {page}')
            break
        try:
            payload = resp.json()
        except ValueError:
            report['notes'].append(f'{section}: page {page} was not JSON')
            break
        if page == 1:
            report.setdefault('structure', {})[section] = _shape(payload)
        rows = _bookmark_list(payload)
        fresh = 0
        for r in rows:
            if not isinstance(r, dict):
                continue
            bid = r.get('bookmark_id') or r.get('id')
            if bid is None or str(bid) in seen:
                continue
            seen.add(str(bid))
            fresh += 1
            out.append({'id': str(bid), 'title': str(r.get('title') or '').strip(),
                        'url': str(r.get('url') or r.get('original_url') or '').strip(),
                        # what Instapaper itself knows: kept for the reading agent
                        'meta': {k: r.get(k) for k in ('time', 'liked', 'tags', 'progress', 'progress_timestamp',
                                                       'author', 'site_name', 'words', 'pubtime', 'reading_time')
                                 if r.get(k) not in (None, '', [])}})
        if not fresh:
            break
        more = payload.get('has_more') if isinstance(payload, dict) else None
        if more is False:
            break
        page += 1
        time.sleep(PAUSE)
    report['pages'][section] = page
    return out


def _fetch_text(session, bid, report=None):
    """(title, html) of Instapaper's extracted text for a bookmark, or None."""
    resp = session.get(f'{BASE}/data/bookmarks/{bid}/content', headers=XHR, timeout=40)
    if resp.status_code != 200:
        return None
    try:
        payload = resp.json()
    except ValueError:
        return None
    if report is not None and 'content' not in report.get('structure', {}):
        report.setdefault('structure', {})['content'] = _shape(payload)
    body = _dig(payload, ('content', 'html', 'story', 'text', 'body'))
    if not isinstance(body, str) or len(BeautifulSoup(body, 'lxml').get_text(strip=True)) < 200:
        return None  # Instapaper could not extract this one
    title = _dig(payload, ('title',)) or ''
    if '<' not in body:  # plain text: paragraphs on blank lines
        body = ''.join('<p>%s</p>' % p.strip().replace('<', '&lt;') for p in re.split(r'\n\s*\n', body) if p.strip())
    return str(title), '<html><body>' + body + '</body></html>'


def archive_bookmark(session, form_key, bid):
    """Archive one bookmark in Instapaper. True on success."""
    headers = dict(XHR, **{'Content-Type': 'application/json'})
    if form_key:
        headers['X-Form-Key'] = form_key
    resp = session.post(f'{BASE}/data/bookmarks/actions', headers=headers, timeout=30,
                        data=json.dumps({'actions': [{'bookmark_id': int(bid) if str(bid).isdigit() else bid,
                                                      'action': 'archive'}]}))
    return resp.status_code == 200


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
              'pages': {}, 'notes': [], 'imported': [], 'linked': [], 'archived': [], 'skipped': []}
    if not configured():
        report['notes'].append('INSTAPAPER_USERNAME / INSTAPAPER_PASSWORD not set')
        return report
    if not _lock.acquire(blocking=False):
        report['notes'].append('a sync is already running')
        return report
    try:
        session, form_key, why = _login()
        if not session:
            report['notes'].append(why)
            return _finish(report, dry)
        report['form_key'] = bool(form_key)
        # The unread list is the app's "home" section ("unread" is rejected
        # with a 400, seen 2026-11-30); keep the other name as a fallback.
        unread = _walk(session, 'home', report)
        if not unread and any(n.startswith('home: HTTP') for n in report['notes']):
            unread = _walk(session, 'unread', report)
        time.sleep(PAUSE)
        archived = _walk(session, 'archive', report)
        if dry and unread:  # prove the text endpoint without importing anything
            got = _fetch_text(session, unread[0]['id'], report)
            report['text_probe'] = {'ok': bool(got), 'chars': len(got[1]) if got else 0}
        report['unread'], report['archive'] = len(unread), len(archived)
        report['sample'] = [{'id': b['id'], 'title': b['title'][:60], 'host': urlparse(b['url']).netloc}
                            for b in unread[:5]]

        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute('SELECT * FROM instapaper_items')
        known = {r['bookmark_id']: dict(r) for r in cur.fetchall()}
        conn.close()

        # 1. unread bookmarks we have not seen: import (or link to a document
        #    this server already hosts)
        todo = [b for b in unread if b['id'] not in known]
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
                report['notes'].append(f"no text for {b['id']} ({b['title'][:40]})")
                _remember(b, None, 'unread')  # don't retry every run
                continue
            title = b['title'] or got[0] or 'Untitled'
            result = _db.add_article(title, got[1], ttl_days=36500, source_url=b['url'] or None)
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
            if archive_bookmark(session, form_key, item['bookmark_id']):
                _set_state(item['bookmark_id'], 'archived')
                report['archived_there'].append((item['title'] or '')[:60])
            else:
                report['notes'].append(f"could not archive {item['bookmark_id']} in Instapaper")
        report['ok'] = True
    except Exception as e:  # an unofficial interface: anything can happen
        logger.exception('instapaper: sync failed')
        report['notes'].append(f'error: {e}')
    finally:
        _lock.release()
    return _finish(report, dry)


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


def _remember(b, article_id, state):
    conn = _db.get_connection()
    conn.execute('''INSERT OR REPLACE INTO instapaper_items (bookmark_id, url, title, article_id, state, meta, updated_at)
                    VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)''',
                 (b['id'], b['url'], b['title'], article_id, state, json.dumps(b.get('meta') or {})))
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


def maybe_sync_async():
    """Called on every client sync: start a background run if one is due."""
    if not configured() or _db is None or not auto_enabled():
        return
    try:
        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute('SELECT started_at FROM instapaper_runs ORDER BY id DESC LIMIT 1')
        r = cur.fetchone()
        conn.close()
        if r and r['started_at']:
            last = datetime.fromisoformat(r['started_at'].replace('Z', ''))
            if (datetime.utcnow() - last).total_seconds() < INTERVAL:
                return
        threading.Thread(target=run, daemon=True, name='instapaper-sync').start()
    except Exception:
        logger.exception('instapaper: could not schedule a sync')
