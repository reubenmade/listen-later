"""The builder asks the Kobo for context: its log, its screen, its state, a file.

Claude Code (builder_runner.py) works on the server, but what it is asked to
build or fix usually runs on the Kobo. Rather than the device uploading
everything just in case, Claude asks for one thing at a time, says why, and
the Kobo answers only that request, automatically:

    Claude (in the worker container)        server                  Kobo
    python tools/kobo_context.py log 200 -> builder_context row  <- GET  .../pending
                                             (pending)               (after a sync, and
                                                                      while the Claude
                                                                      screen is open)
    ... polls GET /api/builder/context/<id> <- answered          <- POST .../<id>/answer

Least privilege, in layers:
  * Only a running brief can ask: the runner opens a per-run token
    (open_run) that Claude's environment holds and closes it when the run
    ends; requests still pending then expire. The token can ask and read
    answers to its own run's requests, nothing else.
  * The server accepts only the kinds below, with bounded arguments.
  * The Kobo decides what it sends (kobo/app/context.go): files only from its
    data directory, never its config (token, server), names that look like
    secrets refused, the device token scrubbed from any text, sizes capped.
    Reuben can switch answering off on the Claude screen; requests are then
    refused at once instead of left waiting.
  * Every request and answer is a step line in the thread, so Reuben sees
    what was asked for and what went.
"""

import base64
import hashlib
import json
import logging
import re
import secrets
import uuid

from flask import abort, jsonify, request

import builder

logger = logging.getLogger(__name__)

KINDS = {
    'log': 'its log',
    'screen': 'a picture of its screen',
    'state': 'its state (build, screen, settings, last sync)',
    'files': 'the list of files in its data folder',
    'file': 'a file from its data folder',
}
MAX_ANSWER = 3 * 1024 * 1024    # bytes, after base64 decoding
MAX_PER_RUN = 40
MAX_PENDING = 4
_PATH_OK = re.compile(r'^[A-Za-z0-9._\-/]{1,200}$')


def add_routes(bp, require_device):
    """On builder's blueprint (rate-limit exempt like the rest of it)."""
    # Claude's side: the run token, not the device token
    bp.add_url_rule('/api/builder/context', 'context_ask', ask, methods=['POST'])
    bp.add_url_rule('/api/builder/context/<req_id>', 'context_get', get, methods=['GET'])
    # the Kobo's side
    bp.add_url_rule('/api/builder/context-pending', 'context_pending', require_device(pending), methods=['GET'])
    bp.add_url_rule('/api/builder/context/<req_id>/answer', 'context_answer', require_device(answer),
                    methods=['POST'])


def ensure_schema():
    conn = builder._conn()
    conn.execute('''CREATE TABLE IF NOT EXISTS builder_context (
        id TEXT PRIMARY KEY,
        thread_id TEXT NOT NULL,
        kind TEXT NOT NULL,           -- log | screen | state | files | file
        arg TEXT NOT NULL DEFAULT '',
        reason TEXT NOT NULL DEFAULT '',
        state TEXT NOT NULL,          -- pending | answered | refused | expired
        mime TEXT,
        body BLOB,
        note TEXT,
        created_at TEXT NOT NULL,
        answered_at TEXT)''')
    conn.execute('CREATE INDEX IF NOT EXISTS idx_builder_context_state ON builder_context(state)')
    conn.commit()
    conn.close()


# ------------------------------------------------------------------ the runner's side

def _hash(token):
    return hashlib.sha256(token.encode()).hexdigest()


def open_run(thread_id):
    """A token for this run's Claude to ask the Kobo with. One run at a time."""
    token = secrets.token_urlsafe(24)
    builder.put_state('context_run', json.dumps({'hash': _hash(token), 'thread': thread_id}))
    return token


def close_run(thread_id=None):
    """The run ended: the token stops working and what is still pending expires."""
    builder.put_state('context_run', '')
    conn = builder._conn()
    if thread_id:
        conn.execute("UPDATE builder_context SET state = 'expired', answered_at = ? "
                     "WHERE state = 'pending' AND thread_id = ?", (builder.now(), thread_id))
    else:
        conn.execute("UPDATE builder_context SET state = 'expired', answered_at = ? WHERE state = 'pending'",
                     (builder.now(),))
    conn.commit()
    conn.close()


def pending_count():
    conn = builder._conn()
    try:
        n = conn.execute("SELECT COUNT(*) FROM builder_context WHERE state = 'pending'").fetchone()[0]
    except Exception:   # table not there yet (an older database before the first start)
        n = 0
    conn.close()
    return n


def _run_thread():
    """The thread whose run the request's token belongs to, or abort 401."""
    token = request.headers.get('X-Builder-Context', '')
    try:
        run = json.loads(builder.get_state('context_run') or '{}')
    except ValueError:
        run = {}
    if not token or not run.get('hash') or not secrets.compare_digest(_hash(token), run['hash']):
        abort(401)
    return run['thread']


def _describe(kind, arg):
    what = KINDS[kind]
    if kind == 'log':
        what = 'the last %s lines of its log' % arg
    elif kind == 'file':
        what = 'the file %s' % arg
    elif kind == 'screen' and arg == 'top':
        what = 'a picture of exactly what is on its screen'
    return what


def _clean(kind, arg):
    arg = str(arg or '').strip()
    if kind == 'log':
        try:
            n = int(arg or 200)
        except ValueError:
            return None
        return str(max(1, min(n, 1000)))
    if kind == 'screen':
        return 'top' if arg == 'top' else ''
    if kind == 'file':
        if not _PATH_OK.match(arg) or arg.startswith('/') or '..' in arg.split('/'):
            return None
        return arg
    return ''


def ask():
    thread_id = _run_thread()
    body = request.get_json(silent=True) or {}
    kind = body.get('kind')
    if kind not in KINDS:
        return jsonify({'error': 'kind must be one of: ' + ', '.join(KINDS)}), 400
    arg = _clean(kind, body.get('arg'))
    if arg is None:
        return jsonify({'error': 'bad argument for %s' % kind}), 400
    reason = ' '.join(str(body.get('reason') or '').split())[:300]
    if not reason:
        return jsonify({'error': 'say why you need it (reason): Reuben sees it'}), 400
    conn = builder._conn()
    asked = conn.execute('SELECT state FROM builder_context WHERE thread_id = ?', (thread_id,)).fetchall()
    if len(asked) >= MAX_PER_RUN:
        conn.close()
        return jsonify({'error': 'too many requests in this thread (%d)' % MAX_PER_RUN}), 429
    if sum(1 for r in asked if r['state'] == 'pending') >= MAX_PENDING:
        conn.close()
        return jsonify({'error': 'wait for the requests already pending'}), 429
    req_id = uuid.uuid4().hex[:12]
    conn.execute('''INSERT INTO builder_context (id, thread_id, kind, arg, reason, state, created_at)
                    VALUES (?, ?, ?, ?, ?, 'pending', ?)''', (req_id, thread_id, kind, arg, reason, builder.now()))
    conn.commit()
    conn.close()
    builder.add_message(thread_id, 'step', 'Asked the Kobo for %s: %s' % (_describe(kind, arg), reason))
    return jsonify({'id': req_id, 'state': 'pending'})


def _row(req_id):
    conn = builder._conn()
    r = conn.execute('SELECT * FROM builder_context WHERE id = ?', (req_id,)).fetchone()
    conn.close()
    return r


def get(req_id):
    thread_id = _run_thread()
    r = _row(req_id)
    if not r or r['thread_id'] != thread_id:
        abort(404)
    out = {'id': r['id'], 'kind': r['kind'], 'arg': r['arg'], 'state': r['state'], 'note': r['note'] or ''}
    if r['state'] == 'answered':
        out['mime'] = r['mime']
        out['data_b64'] = base64.b64encode(r['body'] or b'').decode()
    return jsonify(out)


# ------------------------------------------------------------------ the Kobo's side

def pending():
    conn = builder._conn()
    rows = conn.execute('''SELECT id, kind, arg, reason FROM builder_context WHERE state = 'pending'
                           ORDER BY created_at LIMIT 10''').fetchall()
    conn.close()
    return jsonify({'requests': [dict(r) for r in rows]})


def _size(n):
    return '%d bytes' % n if n < 2048 else '%d KB' % round(n / 1024)


def answer(req_id):
    r = _row(req_id)
    if not r:
        abort(404)
    if r['state'] != 'pending':
        return jsonify({'ok': False, 'state': r['state']}), 409
    body = request.get_json(silent=True) or {}
    note = ' '.join(str(body.get('note') or '').split())[:300]
    if body.get('refused'):
        why = ' '.join(str(body['refused']).split())[:300]
        state, mime, data = 'refused', None, None
        note = why
        line = 'The Kobo did not send %s: %s' % (_describe(r['kind'], r['arg']), why)
    else:
        try:
            if 'data_b64' in body:
                data = base64.b64decode(body['data_b64'], validate=True)
            else:
                data = str(body.get('text') or '').encode()
        except (ValueError, TypeError):
            return jsonify({'error': 'bad data_b64'}), 400
        if len(data) > MAX_ANSWER:
            return jsonify({'error': 'too large'}), 413
        mime = str(body.get('mime') or 'text/plain')[:60]
        state = 'answered'
        line = 'The Kobo sent %s (%s)%s' % (_describe(r['kind'], r['arg']), _size(len(data)),
                                           ': ' + note if note else '')
    conn = builder._conn()
    cur = conn.execute('''UPDATE builder_context SET state = ?, mime = ?, body = ?, note = ?, answered_at = ?
                          WHERE id = ? AND state = 'pending' ''', (state, mime, data, note, builder.now(), req_id))
    conn.commit()
    conn.close()
    if cur.rowcount:
        builder.add_message(r['thread_id'], 'step', line)
    return jsonify({'ok': True, 'state': state})
