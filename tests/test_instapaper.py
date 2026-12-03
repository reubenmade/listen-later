"""Instapaper imports: newest saved is newest here, a fresh save that has no
text yet is tried again, and the worker's quick look finds new saves."""

import json
import secrets
import time

import pytest

BODY = '<p>' + 'A sentence long enough to count as an article body. ' * 20 + '</p>'


class Resp:
    def __init__(self, payload, status=200):
        self.status_code, self._p, self.text = status, payload, json.dumps(payload)

    def json(self):
        return self._p


class FakeInstapaper:
    """The v2 API, newest save first, as Instapaper lists it."""

    def __init__(self, bookmarks, unparsed=()):
        self.bookmarks, self.unparsed, self.calls = bookmarks, set(unparsed), []
        self.headers = {}

    def get(self, url, params=None, timeout=None):
        self.calls.append(url)
        if url.endswith('/bookmarks'):
            rows = self.bookmarks if params['section'] == 'home' else []
            rows = rows[params['offset']:params['offset'] + params['limit']]
            return Resp({'bookmarks': rows, 'total': len(self.bookmarks) if params['section'] == 'home' else 0})
        bid = url.rstrip('/').split('/')[-2]
        if bid in self.unparsed:
            return Resp({'content': {'body': ''}, 'metadata': {}})
        return Resp({'content': {'body': BODY}, 'metadata': {'title': 't', 'author': {'name': ''}}})

    def post(self, *a, **k):
        return Resp({})


@pytest.fixture()
def insta(app_module, monkeypatch):
    import instapaper_sync
    monkeypatch.setattr(instapaper_sync, 'PAUSE', 0)
    monkeypatch.setattr(instapaper_sync, '_token', lambda: 'tok')
    monkeypatch.setattr(instapaper_sync, 'auto_enabled', lambda: True)
    monkeypatch.setattr(instapaper_sync.time, 'sleep', lambda s: None)
    return instapaper_sync


def bookmark(title, saved):
    bid = str(secrets.randbelow(10 ** 9) + 10 ** 9)
    return {'id': bid, 'title': title, 'url': f'https://example.org/{bid}', 'time': saved}


def article_row(app_module, insta, bid):
    conn = app_module.db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT a.* FROM instapaper_items i JOIN articles a ON a.id = i.article_id WHERE i.bookmark_id = ?', (bid,))
    r = cur.fetchone()
    conn.close()
    return dict(r) if r else None


def test_import_takes_the_instapaper_save_time(app_module, insta, monkeypatch):
    now = int(time.time())
    newer, older = bookmark('Saved a minute ago', now - 60), bookmark('Saved an hour ago', now - 3600)
    fake = FakeInstapaper([newer, older])  # Instapaper lists newest first, so it is imported first
    monkeypatch.setattr(insta, '_session', lambda: fake)
    rep = insta.run()
    assert rep['ok'], rep
    a, b = article_row(app_module, insta, newer['id']), article_row(app_module, insta, older['id'])
    assert a['created_at'] > b['created_at']
    assert a['created_at'] == time.strftime('%Y-%m-%d %H:%M:%S', time.gmtime(now - 60))
    # and the listing every client takes its order from has the newer above the older
    import kobo_sync
    ids = [r['id'] for r in kobo_sync._queue_rows()]
    assert ids.index(a['id']) < ids.index(b['id'])


def test_a_save_without_text_yet_is_tried_again(app_module, insta, monkeypatch):
    fresh = bookmark('Just saved', int(time.time()) - 5)
    fake = FakeInstapaper([fresh], unparsed={fresh['id']})
    monkeypatch.setattr(insta, '_session', lambda: fake)
    insta.run()
    assert article_row(app_module, insta, fresh['id']) is None
    # Instapaper has parsed it by the next run, after the retry wait
    fake.unparsed.clear()
    monkeypatch.setattr(insta, 'RETRY_AFTER', 0)
    insta.run()
    assert article_row(app_module, insta, fresh['id']) is not None


def test_gives_up_after_a_few_tries(app_module, insta, monkeypatch):
    walled = bookmark('Paywalled', int(time.time()) - 5)
    fake = FakeInstapaper([walled], unparsed={walled['id']})
    monkeypatch.setattr(insta, '_session', lambda: fake)
    monkeypatch.setattr(insta, 'RETRY_AFTER', 0)
    for _ in range(insta.RETRIES + 2):
        insta.run()
    parses = [c for c in fake.calls if c.endswith(f"/{walled['id']}/parse")]
    assert len(parses) == insta.RETRIES


def test_poll_finds_a_new_save(app_module, insta, monkeypatch):
    first = bookmark('Already here', int(time.time()) - 600)
    fake = FakeInstapaper([first])
    monkeypatch.setattr(insta, '_session', lambda: fake)
    insta.run()
    monkeypatch.setattr(insta, '_full_run_due', lambda: False)
    monkeypatch.setattr(insta, '_probed_at', 0.0)
    assert insta.poll() is None  # nothing new: one look, no run
    new = bookmark('Saved just now', int(time.time()) - 2)
    fake.bookmarks.insert(0, new)
    monkeypatch.setattr(insta, '_probed_at', 0.0)
    assert insta.poll()['ok']
    assert article_row(app_module, insta, new['id']) is not None


def test_a_held_lease_stops_a_second_process(app_module, insta, monkeypatch):
    token = insta._take_lease()
    assert token
    assert insta._take_lease() is None
    insta._drop_lease(token)
    again = insta._take_lease()
    assert again
    insta._drop_lease(again)


def test_backdate_fixes_earlier_imports_once(app_module, insta):
    conn = app_module.db.get_connection()
    conn.execute("DELETE FROM kobo_settings WHERE key = 'instapaper_backdated'")
    conn.commit()
    conn.close()
    res = app_module.db.add_article('Imported late', '<p>x</p>', ttl_days=36500, source_url='https://example.org/late')
    conn = app_module.db.get_connection()
    conn.execute("INSERT INTO instapaper_items (bookmark_id, url, title, article_id, state, meta) VALUES (?, ?, ?, ?, 'unread', ?)",
                 ('late-' + res['id'][:8], 'https://example.org/late', 'Imported late', res['id'],
                  json.dumps({'saved_at': 1764547200})))  # 2025-12-01 00:00 UTC
    conn.commit()
    conn.close()
    assert insta.backdate_imports() >= 1
    conn = app_module.db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT created_at FROM articles WHERE id = ?', (res['id'],))
    assert cur.fetchone()['created_at'] == '2025-12-01 00:00:00'
    conn.close()
    assert insta.backdate_imports() == 0  # once only


def test_saved_at_formats(insta):
    assert insta._saved_at(1764547200) == '2025-12-01 00:00:00'
    assert insta._saved_at('1764547200') == '2025-12-01 00:00:00'
    assert insta._saved_at('2025-12-01T13:00:00+13:00') == '2025-12-01 00:00:00'
    assert insta._saved_at(None) is None
    assert insta._saved_at(time.time() + 86400) is None  # never in the future


def test_finished_documents_carry_when_they_were_finished(app_module):
    import kobo_sync
    a = app_module.db.add_article('Finished first', '<p>x</p>', ttl_days=36500)['id']
    b = app_module.db.add_article('Finished second', '<p>x</p>', ttl_days=36500)['id']
    conn = app_module.db.get_connection()
    cur = conn.cursor()
    kobo_sync.set_progress(cur, a, 1, '2026-12-03T09:00:00Z', 'kobo', finished=True)
    kobo_sync.set_progress(cur, b, 1, '2026-12-01T09:00:00Z', 'kobo', finished=True)
    cur.execute("INSERT INTO kobo_events (type, article_id, ts, data, device) VALUES ('finish', ?, ?, '{}', 'kobo')",
                (a, '2026-11-20T10:00:00+13:00'))
    conn.commit()
    conn.close()
    pm = kobo_sync._progress_map()
    assert pm[a]['finished_at'] == '2026-11-19T21:00:00Z'  # the finish event, in UTC
    assert pm[b]['finished_at'] == '2026-12-01T09:00:00Z'  # no event: the position's time
