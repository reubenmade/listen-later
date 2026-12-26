"""The audio queue, for agents: links to listen to rather than read.

An item here is a row in the `items` table the worker downloads (yt-dlp) and
the podcast RSS feed serves. It is not a document and has no annotations.
intake.add_link routes the web's links the same way; it is not imported here
because intake imports pkm.documents."""

from urllib.parse import urlparse

from . import store
from .store import Invalid, NotFound

STATUSES = ('queued', 'downloading', 'completed', 'failed')
# A link already in one of these is not queued twice (an agent retrying after a
# 502 would otherwise put the same episode in the feed twice). A failed one is.
LIVE = ('queued', 'downloading', 'completed')


def _view(r):
    return {'item_id': r['id'], 'url': r['url'], 'title': r.get('title'), 'status': r['status'],
            'duration': r.get('duration'), 'created_at': r.get('created_at'),
            'downloaded_at': r.get('downloaded_at'), 'error_message': r.get('error_message')}


def add(principal, url):
    url = url.strip() if isinstance(url, str) else ''
    u = urlparse(url)
    if u.scheme not in ('http', 'https') or not u.netloc:
        raise Invalid('url must be an http(s) link to the audio or video page, e.g. https://www.youtube.com/watch?v=...')
    db = store.db()
    for r in db.get_all_items():  # newest first
        if r['url'] == url and r['status'] in LIVE:
            return {'item_id': r['id'], 'url': url, 'status': r['status'], 'went': 'audio', 'duplicate_of': r['id']}
    return {'item_id': db.add_item(url), 'url': url, 'status': 'queued', 'went': 'audio'}


def list_(principal, limit=20, status=None):
    if status is not None and status not in STATUSES:
        raise Invalid(f'status must be one of: {", ".join(STATUSES)}')
    if not isinstance(limit, int) or isinstance(limit, bool) or not 1 <= limit <= 100:
        raise Invalid('limit must be an integer from 1 to 100')
    rows = [r for r in store.db().get_all_items() if status in (None, r['status'])]
    rows.sort(key=lambda r: (r['created_at'] or '', r['id']), reverse=True)
    return {'items': [_view(r) for r in rows[:limit]]}


def get(principal, item_id):
    r = store.db().get_item(item_id) if isinstance(item_id, int) and not isinstance(item_id, bool) else None
    if r is None:
        raise NotFound(f'no audio item {item_id}; item ids come from audio_add or audio_list')
    return _view(r)
