"""A small, deterministic, populated library — built only through what exists
on `main` (SQL the old code wrote, and the device's own push endpoint), so the
same script can produce the contract snapshots from `main` and re-check them
against this branch.

    python tests/fixture_data.py snapshot <out.json>   (run with DATABASE_PATH etc. set)
"""

import json
import os
import sys

DEVICE = 'kobo-test'

PARA = ('The quick brown fox jumps over the lazy dog while the "careful" reader '
        'watches from the riverbank — taking notes on every well-known move it makes.')

DOCS = [
    # id, title, kind, author, created_at, html
    ('11111111-1111-1111-1111-111111111111', 'On Foxes', 'article', 'A. Writer', '2026-10-01 09:00:00',
     '<html><body><h1>On Foxes</h1><p>' + PARA + '</p><h2>Habits</h2><p>Foxes are '
     'crepuscular animals. They hunt at dawn and dusk, and they cache food for later.</p>'
     '<ul><li>First item about dens.</li><li>Second item about cubs.</li></ul>'
     '<blockquote>A fox knows many things.</blockquote><p>Closing paragraph with enough words to read '
     'and a final thought about the long winter ahead of every animal.</p></body></html>'),
    ('22222222-2222-2222-2222-222222222222', 'A Long Book', 'book', 'B. Author', '2026-09-01 08:00:00',
     '<html><body><h1>Chapter One</h1>' + ''.join(
         f'<p>Paragraph {i} of the first chapter tells a slow story about rivers and stones and time.</p>'
         for i in range(12)) + '<h1>Chapter Two</h1>' + ''.join(
         f'<p>Paragraph {i} of the second chapter continues with mountains, weather and memory.</p>'
         for i in range(12)) + '</body></html>'),
    ('33333333-3333-3333-3333-333333333333', 'Stale News Item', 'article', '', '2026-06-01 12:00:00',
     '<html><body><p>Yesterday something happened that seemed important at the time and was '
     'reported at length by several outlets with differing opinions.</p></body></html>'),
    ('44444444-4444-4444-4444-444444444444', 'Archived Essay', 'article', 'C. Old', '2026-05-01 12:00:00',
     '<html><body><p>An essay that was read and archived a long time ago, about gardens, '
     'patience and the slow work of growing things.</p></body></html>'),
]


def populate(app_module):
    db = app_module.db
    client = app_module.app.test_client()
    import kobo_sync
    token = kobo_sync.device_token()
    h = {'Authorization': 'Bearer ' + token}

    conn = db.get_connection()
    for aid, title, kind, author, created, html in DOCS:
        conn.execute('''INSERT INTO articles (id, title, html, created_at, expires_at, source_url, status, kind, author, archived)
                        VALUES (?, ?, ?, ?, '2126-01-01T00:00:00', ?, 'ready', ?, ?, ?)''',
                     (aid, title, html, created, f'https://example.com/{aid[:4]}' if kind == 'article' else None,
                      kind, author, 1 if aid.startswith('4') else 0))
    # catalogue entries (enrich.py's table)
    conn.commit()
    import kobo_sync as ks
    for aid, topics in ((DOCS[0][0], ['foxes', 'nature']), (DOCS[1][0], ['rivers', 'memory'])):
        # the current fingerprint, so background cataloguing sees it as done
        fp = ks._fingerprint(ks._row(aid))
        conn.execute('INSERT INTO doc_enrichment (article_id, fp, text_hash, data, model, created_at) VALUES (?, ?, ?, ?, ?, ?)',
                     (aid, fp, None, json.dumps({'title': 't', 'author': '', 'summary': 'A summary of ' + aid[:4],
                                                  'topics': topics, 'doc_type': 'essay', 'difficulty': 2,
                                                  'language': 'en', 'garbled': False}),
                      'claude-haiku-5-5', '2026-10-02T00:00:00Z'))
    # the curator's last run
    conn.execute('INSERT INTO curator_threads (id, name, summary, members, position, updated_at) VALUES (?, ?, ?, ?, ?, ?)',
                 ('wild-things', 'Wild Things', 'Animals and landscapes.', json.dumps([DOCS[0][0], DOCS[1][0]]), 0,
                  '2026-10-03T00:00:00Z'))
    conn.execute('INSERT INTO curator_threads (id, name, summary, members, position, updated_at) VALUES (?, ?, ?, ?, ?, ?)',
                 ('time-passing', 'Time Passing', 'Slow change.', json.dumps([DOCS[1][0], DOCS[2][0]]), 1,
                  '2026-10-03T00:00:00Z'))
    for k, v in (('prune', [{'id': DOCS[2][0], 'reason': 'Stale news, never opened.'}]),
                 ('note', 'You have been reading about foxes.'),
                 ('last', {'at': '2026-10-03T00:00:00Z', 'model': 'm', 'usage': {}, 'documents': 3, 'threads': 2,
                           'next': 1, 'prune': 1, 'fingerprint': 'f', 'error': None}),
                 ('raw', {'threads': 2, 'next': 1, 'prune': 1, 'note_chars': 33})):
        conn.execute('INSERT OR REPLACE INTO curator_state (key, value) VALUES (?, ?)', (k, json.dumps(v)))
    conn.execute('''INSERT INTO agent_suggestions (article_id, rank, reason, note, agent, created_at)
                    VALUES (?, 1, 'Close to finished.', 'You have been reading about foxes.', 'curator', '2026-10-03T00:00:00Z')''',
                 (DOCS[1][0],))
    conn.execute('''CREATE TABLE IF NOT EXISTS instapaper_items (bookmark_id TEXT PRIMARY KEY, url TEXT, title TEXT,
                    article_id TEXT, state TEXT DEFAULT 'unread', first_seen TIMESTAMP, updated_at TIMESTAMP, meta TEXT)''')
    conn.execute("INSERT INTO instapaper_items (bookmark_id, url, title, article_id, state, meta) VALUES "
                 "('b1', 'https://example.com/1111', 'On Foxes', ?, 'unread', '{\"liked\": 1}')", (DOCS[0][0],))
    conn.commit()
    conn.close()

    ops = [
        {'id': 'op-hl-1', 'op': 'add', 'highlight': {'id': 'hl-1', 'article': DOCS[0][0], 'start': 1, 'end': 3,
                                                     'text': 'quick brown fox', 'color': 'yellow',
                                                     'created_at': '2026-10-05T10:00:00Z'}},
        {'id': 'op-hl-2', 'op': 'add', 'highlight': {'id': 'hl-2', 'article': DOCS[1][0], 'start': 0, 'end': 1,
                                                     'text': 'Paragraph 0', 'note': {'type': 'text', 'text': 'nice'},
                                                     'created_at': '2026-10-05T11:00:00Z'}},
        {'id': 'op-m-1', 'op': 'add-margin', 'data': {'id': 'm-1', 'article': DOCS[0][0], 'page': 0, 'para': 1,
                                                      'stroke': [[1, 2], [3, 4]], 'created_at': '2026-10-05T12:00:00Z'}},
        {'id': 'op-p-1', 'op': 'progress', 'data': {'article': DOCS[1][0], 'block': 5, 'word': 2, 'pct': 0.4,
                                                    'ts': '2026-10-06T08:00:00Z'}},
        {'id': 'op-p-2', 'op': 'progress', 'data': {'article': DOCS[0][0], 'pct': 0.5, 'ts': '2026-10-06T09:00:00Z'}},
        {'id': 'op-e-1', 'op': 'event', 'data': {'type': 'open', 'article': DOCS[1][0], 'ts': '2026-10-06T07:00:00Z',
                                                 'data': {'pages': 30}}},
        {'id': 'op-e-2', 'op': 'event', 'data': {'type': 'session', 'article': DOCS[1][0], 'ts': '2026-10-06T08:00:00Z',
                                                 'data': {'seconds': 900, 'words': 2000, 'pages': 8,
                                                          'local_day': '2026-10-06', 'local_hour': 8}}},
        {'id': 'op-e-3', 'op': 'event', 'data': {'type': 'keep', 'article': DOCS[0][0], 'ts': '2026-10-06T09:30:00Z'}},
        {'id': 'op-e-4', 'op': 'event', 'data': {'type': 'finish', 'article': DOCS[3][0], 'ts': '2026-05-02T09:30:00Z'}},
        {'id': 'op-pm-1', 'op': 'para-margin', 'data': {'id': 'pm-1', 'article': DOCS[0][0], 'para': 2, 'left': 1, 'right': 0}},
        {'id': 'op-bad', 'op': 'nonsense', 'data': {}},
    ]
    r = client.post('/api/kobo/push', json={'device': DEVICE, 'ops': ops}, headers=h)
    assert r.status_code == 200, r.data
    r2 = client.put('/api/kobo/settings', json={'reader': {'font': 'serif', 'size': 3}, 'ts': '2026-10-01T00:00:00Z'},
                    headers=h)
    assert r2.status_code == 200
    return {'push_first': r.get_json()}


def snapshot(app_module, extra):
    import agent_api
    import kobo_sync
    client = app_module.app.test_client()
    dh = {'Authorization': 'Bearer ' + kobo_sync.device_token()}
    ah = {'Authorization': 'Bearer ' + agent_api.agent_token()}
    out = dict(extra)

    def get(path, headers):
        r = client.get(path, headers=headers)
        return {'status': r.status_code, 'json': r.get_json(silent=True),
                'text': None if r.is_json else r.get_data(as_text=True)}

    out['sync'] = get('/api/kobo/sync', dh)
    out['article'] = get(f'/api/kobo/articles/{DOCS[0][0]}', dh)
    out['article_book'] = get(f'/api/kobo/articles/{DOCS[1][0]}', dh)
    out['annotations_all'] = get('/api/kobo/annotations', dh)
    out['annotations_doc'] = get(f'/api/kobo/annotations?article={DOCS[0][0]}', dh)
    out['settings'] = get('/api/kobo/settings', dh)
    out['stats'] = get('/api/kobo/stats?days=3650', dh)
    out['suggestions'] = get('/api/kobo/suggestions', dh)
    out['curator'] = get('/api/kobo/curator', dh)
    out['agent_library'] = get('/api/agent/library', ah)
    out['agent_text'] = get(f'/api/agent/documents/{DOCS[0][0]}/text', ah)
    out['agent_library_badtoken'] = get('/api/agent/library', {'Authorization': 'Bearer nope'})
    out['sync_badtoken'] = get('/api/kobo/sync', {'Authorization': 'Bearer nope'})
    # a retried push (idempotent) and a new one
    r = client.post('/api/kobo/push', json={'device': DEVICE, 'ops': [
        {'id': 'op-hl-1', 'op': 'add', 'highlight': {'id': 'hl-1', 'article': DOCS[0][0]}},
        {'id': 'op-e-9', 'op': 'event', 'data': {'type': 'open', 'article': DOCS[0][0], 'ts': '2026-10-07T07:00:00Z'}},
        {'id': 'op-hl-x', 'op': 'delete', 'highlight': {'id': 'hl-2', 'article': DOCS[1][0]}},
    ]}, headers=dh)
    out['push_retry'] = {'status': r.status_code, 'json': r.get_json()}
    out['annotations_after_delete'] = get('/api/kobo/annotations', dh)
    r = client.post('/api/agent/suggestions', json={'items': [{'article_id': DOCS[0][0], 'reason': 'Read it'},
                                                              {'article_id': 'nope', 'reason': 'x'}],
                                                    'note': 'from grok', 'agent': 'grokbot'}, headers=ah)
    out['agent_post_suggestions'] = {'status': r.status_code, 'json': r.get_json()}
    out['suggestions_after_post'] = get('/api/kobo/suggestions', dh)
    out['sync_after_post'] = get('/api/kobo/sync', dh)
    return out


def setup_env(tmpdir):
    os.environ.update({
        'SECRET_KEY': 'test-secret-key', 'ADMIN_PASSWORD': 'pw', 'API_KEY': 'api-key',
        'DATABASE_PATH': os.path.join(tmpdir, 'test.db'), 'LOG_FILE_PATH': os.path.join(tmpdir, 'test.log'),
        'AUDIO_DIR': os.path.join(tmpdir, 'audio'), 'PDF_DIR': os.path.join(tmpdir, 'pdfs'),
        'BASE_URL': 'http://localhost:5000', 'RATE_LIMIT_ENABLED': 'false',
    })
    for k in ('ANTHROPIC_API_KEY', 'AGENT_TOKEN', 'KOBO_TOKEN', 'INSTAPAPER_TOKEN'):
        os.environ.pop(k, None)


if __name__ == '__main__':
    import tempfile
    cmd, path = sys.argv[1], sys.argv[2]
    tmp = tempfile.mkdtemp()
    setup_env(tmp)
    sys.path.insert(0, os.getcwd())
    import shutil
    if cmd == 'baseline':
        # On `main`: build the library, keep the database as it stands, then
        # record every response. argv: <snapshot.json> <populated.sqlite>
        import app as app_module
        extra = populate(app_module)
        shutil.copy(os.environ['DATABASE_PATH'], sys.argv[3])
        with open(path, 'w') as f:
            json.dump(snapshot(app_module, extra), f, indent=1, sort_keys=True)
    elif cmd == 'check':
        # On this branch: start the app on a copy of main's populated
        # database (exactly a deploy) and record the same responses.
        # argv: <out.json> <populated.sqlite>
        shutil.copy(sys.argv[3], os.environ['DATABASE_PATH'])
        import app as app_module
        with open(path, 'w') as f:
            json.dump(snapshot(app_module, {}), f, indent=1, sort_keys=True)
    print('ok', path)
