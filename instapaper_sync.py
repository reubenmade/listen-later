"""Instapaper -> reading queue, by logging in to instapaper.com.

Instapaper is the clipper (share sheet, browser button); this server owns the
copy from then on. There is no API key involved: we sign in to the website
with INSTAPAPER_USERNAME / INSTAPAPER_PASSWORD (the same credentials the
"send to Instapaper" feature already uses) and read the list pages.

    unread list   /u, /u/2, ...      -> each bookmark becomes an article here
    archive list  /archive           -> a bookmark seen there is archived here
    text view     /read/<id>         -> the article body Instapaper extracted

THIS IS SCRAPING. It depends on Instapaper's HTML, which can change without
notice, so every step degrades to "found nothing, changed nothing" and the
dry run reports the page structure it saw instead of guessing. Never raises
into the caller.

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
from collections import Counter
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
        return jsonify({'configured': configured(), 'items': counts,
                        'last_run': json.loads(r['report']) if r else None})

    app.register_blueprint(bp)


def configured():
    return bool(Config.INSTAPAPER_USERNAME and Config.INSTAPAPER_PASSWORD)


# ----------------------------------------------------------------- scraping

def _login():
    """A logged-in requests session, or (None, reason)."""
    s = requests.Session()
    s.headers['User-Agent'] = UA
    page = s.get(BASE + '/user/login', timeout=30)
    soup = BeautifulSoup(page.text, 'lxml')
    form = soup.find('form', action=re.compile(r'/user/login'))
    if not form:
        return None, f'login form not found (HTTP {page.status_code})'
    data = {}
    for inp in form.find_all('input'):
        if inp.get('name') and inp.get('type') not in ('submit', 'checkbox'):
            data[inp['name']] = inp.get('value') or ''
    data['username'] = Config.INSTAPAPER_USERNAME
    data['password'] = Config.INSTAPAPER_PASSWORD
    data['keep_logged_in'] = 'yes'
    resp = s.post(BASE + '/user/login', data=data, timeout=30,
                  headers={'Referer': BASE + '/user/login'})
    # Signed in = we can see the list; signed out = we are shown the form again.
    if 'name="password"' in resp.text or "name='password'" in resp.text:
        return None, 'login rejected (check INSTAPAPER_USERNAME / INSTAPAPER_PASSWORD)'
    return s, None


def _structure(html):
    """What a page is made of, without its content: for diagnosing a layout
    change from a dry run."""
    soup = BeautifulSoup(html, 'lxml')
    classes = Counter()
    for el in soup.find_all(True):
        for c in el.get('class') or []:
            classes[c] += 1
    ids = [el.get('id') for el in soup.find_all(id=True)][:40]
    return {'title': (soup.title.string.strip() if soup.title and soup.title.string else ''),
            'bytes': len(html), 'top_classes': classes.most_common(40), 'ids': ids}


def _parse_list(html):
    """Bookmarks on a list page: [{id, title, url}], and the next page's path."""
    soup = BeautifulSoup(html, 'lxml')
    items = []
    seen = set()
    # A bookmark is anything whose id is article_<digits>; fall back to links
    # into the text view if the wrapper changes.
    nodes = soup.find_all(id=re.compile(r'^article_\d+$'))
    for node in nodes:
        bid = node['id'].split('_', 1)[1]
        title_el = (node.find(class_=re.compile(r'article_title')) or
                    node.find('a', href=re.compile(r'^/read/\d+')))
        title = title_el.get_text(' ', strip=True) if title_el else ''
        url = ''
        for a in node.find_all('a', href=True):
            href = a['href']
            if href.startswith(('http://', 'https://')) and 'instapaper.com' not in urlparse(href).netloc:
                url = href
                break
        if bid not in seen:
            seen.add(bid)
            items.append({'id': bid, 'title': title, 'url': url})
    if not nodes:
        for a in soup.find_all('a', href=re.compile(r'^/read/\d+')):
            bid = re.search(r'/read/(\d+)', a['href']).group(1)
            if bid not in seen:
                seen.add(bid)
                items.append({'id': bid, 'title': a.get_text(' ', strip=True), 'url': ''})
    nxt = None
    older = soup.find('a', class_=re.compile(r'paginate_older')) or soup.find('a', string=re.compile(r'Older', re.I))
    if older and older.get('href'):
        nxt = older['href']
    return items, nxt


def _walk(session, path, report, key):
    """Every bookmark in a folder, up to MAX_PAGES pages."""
    out, pages = [], 0
    while path and pages < MAX_PAGES:
        resp = session.get(urljoin(BASE, path), timeout=30)
        pages += 1
        if resp.status_code != 200:
            report['notes'].append(f'{key}: HTTP {resp.status_code} for {path}')
            break
        items, nxt = _parse_list(resp.text)
        if pages == 1 and not items:
            report.setdefault('structure', {})[key] = _structure(resp.text)
        out.extend(items)
        if not items or nxt == path:
            break
        path = nxt
        if path:
            time.sleep(PAUSE)
    report['pages'][key] = pages
    return out


def _fetch_text(session, bid):
    """(title, html) of Instapaper's extracted text for a bookmark, or None."""
    resp = session.get(f'{BASE}/read/{bid}', timeout=40)
    if resp.status_code != 200:
        return None
    soup = BeautifulSoup(resp.text, 'lxml')
    story = soup.find(id='story') or soup.find('main') or soup.find('article')
    if not story:
        return None
    for junk in story.find_all(['script', 'style', 'nav', 'form']):
        junk.decompose()
    if len(story.get_text(strip=True)) < 200:
        return None  # Instapaper could not extract this one
    h = soup.find(id='titlebar') or soup.find('h1')
    title = h.get_text(' ', strip=True) if h else ''
    return title, '<html><body>' + story.decode_contents() + '</body></html>'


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
        session, why = _login()
        if not session:
            report['notes'].append(why)
            return _finish(report, dry)
        unread = _walk(session, '/u', report, 'unread')
        time.sleep(PAUSE)
        archived = _walk(session, '/archive', report, 'archive')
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
            got = _fetch_text(session, b['id'])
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
        report['ok'] = True
    except Exception as e:  # scraping: anything can happen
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
    conn.execute('''INSERT OR REPLACE INTO instapaper_items (bookmark_id, url, title, article_id, state, updated_at)
                    VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)''',
                 (b['id'], b['url'], b['title'], article_id, state))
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
    if not configured() or _db is None:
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
