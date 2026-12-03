"""Agent API: the read side of the reading system, for an external agent
(GrokBot or any other) that suggests what to read and helps improve how.

The agent gets everything this server knows in one pull, and can write
suggestions back. It has its own token (AGENT_TOKEN, or derived from
SECRET_KEY; shown on /kobo) so it never holds device-level access.

    GET  /api/agent/library                 every document with its catalogue
                                            entry and engagement signals, plus
                                            reading habits and recent highlights
    GET  /api/agent/documents/<id>/text     plain text (for the agent's own
                                            embedding / deeper reading)
    POST /api/agent/suggestions             {"items":[{"article_id","reason"}],
                                             "note": "..."}  replaces the set
    GET  /api/kobo/suggestions              what clients show (device auth)

The server computes signals, not opinions: counts, durations, positions and
timestamps. Interpreting them is the agent's job.
"""

import hashlib
import hmac
import json
import logging
import os
from collections import defaultdict
from datetime import datetime
from functools import wraps

from flask import Blueprint, Response, g, jsonify, request

from config import Config
import enrich
import kobo_sync

logger = logging.getLogger(__name__)
bp = Blueprint('agent', __name__)
_db = None


def init_app(app, db):
    global _db
    _db = db
    conn = db.get_connection()
    conn.execute('''
        CREATE TABLE IF NOT EXISTS agent_suggestions (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            article_id TEXT,
            rank INTEGER,
            reason TEXT,
            note TEXT,
            agent TEXT,
            created_at TEXT
        )
    ''')
    conn.commit()
    conn.close()
    app.register_blueprint(bp)


def agent_token():
    explicit = os.environ.get('AGENT_TOKEN')
    if explicit:
        return explicit
    if not Config.SECRET_KEY:
        return None
    return hmac.new(Config.SECRET_KEY.encode(), b'agent-token-v1', hashlib.sha256).hexdigest()[:40]


def require_agent(f):
    """The legacy AGENT_TOKEN (principal `legacy`) or any named agent token
    with the read scope (pkm.principals). Revoking `legacy` on /agents turns
    the old token off."""
    @wraps(f)
    def wrapped(*args, **kwargs):
        import pkm.principals
        header = request.headers.get('Authorization', '')
        given = header[7:] if header.startswith('Bearer ') else ''
        principal = pkm.principals.authenticate_token(given, 'legacy') if given else None
        if principal is None:
            if not agent_token():
                return jsonify({'error': 'agent API not configured'}), 503
            return jsonify({'error': 'bad token'}), 401
        if 'read' not in principal.scopes:
            return jsonify({'error': 'this token lacks the read scope'}), 403
        g.agent_principal = principal
        return f(*args, **kwargs)
    return wrapped


def _days_between(a, b):
    try:
        da = datetime.fromisoformat(str(a).replace('Z', '').replace(' ', 'T')[:19])
        db_ = datetime.fromisoformat(str(b).replace('Z', '').replace(' ', 'T')[:19])
        return round((db_ - da).total_seconds() / 86400, 2)
    except (ValueError, TypeError):
        return None


@bp.route('/api/agent/library', methods=['GET'])
@require_agent
def library():
    return jsonify(library_data())


def library_data():
    """The whole library with its reading signals, as a dict (the agent
    endpoint serves it; the curator reads it directly)."""
    import pkm.reading
    now = datetime.utcnow().isoformat() + 'Z'
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT type, article_id, ts, data, device FROM kobo_events ORDER BY ts')
    opens = defaultdict(list)
    sessions = defaultdict(list)
    finishes = {}
    for r in cur.fetchall():
        d = json.loads(r['data'] or '{}')
        if r['type'] == 'open':
            opens[r['article_id']].append(r['ts'])
        elif r['type'] == 'finish':
            finishes[r['article_id']] = r['ts']
        elif r['type'] == 'session' and int(d.get('seconds') or 0) > 0:
            sessions[r['article_id']].append({
                'ts': r['ts'], 'device': r['device'], 'seconds': int(d.get('seconds') or 0),
                'words': pkm.reading.session_words(d), 'pages': int(d.get('pages') or 0),
                'local_day': d.get('local_day'), 'local_hour': d.get('local_hour'),
            })
    cur.execute('SELECT article_id, kind, data, updated_at FROM kobo_annotations WHERE deleted = 0 ORDER BY updated_at')
    highlights = defaultdict(list)
    ink = defaultdict(int)
    for r in cur.fetchall():
        d = json.loads(r['data'])
        if r['kind'] == 'highlight':
            highlights[r['article_id']].append({'text': d.get('text'), 'color': d.get('color'),
                                                'has_note': bool(d.get('note')), 'at': d.get('created_at') or r['updated_at']})
        else:
            ink[r['article_id']] += 1
    cur.execute('SELECT id, archived FROM articles')
    archived = {r['id']: bool(r['archived']) for r in cur.fetchall()}
    import pkm.device
    reflections = pkm.device.reflections(cur)
    conn.close()

    # what Instapaper recorded about the same items (saved time, liked, tags…)
    insta = {}
    try:
        conn = _db.get_connection()
        for r in conn.execute('SELECT article_id, state, meta FROM instapaper_items WHERE article_id IS NOT NULL').fetchall():
            insta[r['article_id']] = dict(json.loads(r['meta'] or '{}'), state=r['state'])
        conn.close()
    except Exception:
        pass  # table appears with the first Instapaper sync

    progress = kobo_sync._progress_map()
    catalogue = enrich.get_all()
    docs = []
    for row in kobo_sync._queue_rows(include_archived=True):
        meta, _, _ = kobo_sync._doc(row)
        if meta['words'] == 0:
            continue
        aid = row['id']
        cat = catalogue.get(aid, {})
        ss = sessions.get(aid, [])
        secs = sum(s['seconds'] for s in ss)
        words = sum(s['words'] for s in ss)
        pr = progress.get(aid) or {}
        last = max([s['ts'] for s in ss] + opens.get(aid, []) + ([pr['ts']] if pr.get('ts') else []), default=None)
        docs.append({
            'id': aid,
            'title': meta['title'], 'kind': meta['kind'], 'author': meta['author'],
            'source': meta['source'], 'source_url': meta['source_url'],
            'saved_at': meta['created_at'], 'words': meta['words'], 'est_minutes': meta['mins'],
            'archived': archived.get(aid, False),
            'catalogue': {k: v for k, v in cat.items() if not k.startswith('_')} or None,
            'duplicate_of': cat.get('_duplicate_of'),
            'instapaper': insta.get(aid),
            # what they left on finishing it: a rating, an answer, what it connects to
            'reflection': reflections.get(aid),
            'engagement': {
                'opens': len(opens.get(aid, [])),
                'first_open': (opens.get(aid) or [None])[0],
                'days_saved_before_first_open': _days_between(meta['created_at'], opens[aid][0]) if opens.get(aid) else None,
                'sittings': len(ss),
                'active_seconds': secs,
                'words_read': words,
                'wpm': round(words * 60 / secs) if secs >= 60 and words else None,
                'progress': round(pr.get('pct') or 0, 3),
                'finished': bool(pr.get('finished')),
                'finished_at': finishes.get(aid),
                'last_activity': last,
                'days_since_last_activity': _days_between(last, now) if last else None,
                'highlights': len(highlights.get(aid, [])),
                'ink_notes': ink.get(aid, 0),
                'devices': sorted({s['device'] for s in ss if s['device']}),
            },
        })

    all_sessions = sorted((dict(s, article_id=a) for a, ss in sessions.items() for s in ss), key=lambda s: s['ts'] or '')
    by_day = defaultdict(lambda: {'seconds': 0, 'words': 0, 'sittings': 0})
    for s in all_sessions:
        day = s.get('local_day') or (s['ts'] or '')[:10]
        by_day[day]['seconds'] += s['seconds']
        by_day[day]['words'] += s['words']
        by_day[day]['sittings'] += 1
    recent_hl = sorted(({'article_id': a, **h} for a, hs in highlights.items() for h in hs),
                       key=lambda h: h.get('at') or '')[-100:]
    return {
        'generated_at': now,
        'about': ('A personal reading library. Signals are facts (counts, durations, positions); '
                  'catalogue entries are model-written descriptions made at ingest. '
                  'POST suggestions to /api/agent/suggestions.'),
        'documents': docs,
        'reading': {
            'by_day': [dict(day=k, **v) for k, v in sorted(by_day.items())][-90:],
            'recent_sessions': all_sessions[-100:],
        },
        'recent_highlights': recent_hl,
        'counts': {'documents': len(docs), 'unarchived': sum(1 for d in docs if not d['archived']),
                   'finished': sum(1 for d in docs if d['engagement']['finished']),
                   'never_opened': sum(1 for d in docs if not d['archived'] and d['engagement']['opens'] == 0),
                   'catalogued': sum(1 for d in docs if d['catalogue'])},
    }


@bp.route('/api/agent/documents/<article_id>/text', methods=['GET'])
@require_agent
def document_text(article_id):
    row = kobo_sync._row(article_id)
    if not row:
        return jsonify({'error': 'not found'}), 404
    _, blocks, _ = kobo_sync._doc(row, need_blocks=True)
    lines = []
    for b in blocks:
        if b['t'] == 'img':
            continue
        lines.append(('#' * min(b.get('level', 2), 3) + ' ' if b['t'] == 'h' else '- ' if b['t'] == 'li' else
                      '> ' if b['t'] == 'quote' else '') + b['text'])
    return Response('\n\n'.join(lines), mimetype='text/plain; charset=utf-8')


@bp.route('/api/agent/suggestions', methods=['POST'])
@require_agent
def put_suggestions():
    import pkm.organise
    from pkm.store import PkmError
    body = request.get_json(silent=True) or {}
    items = body.get('items')
    if not isinstance(items, list):
        return jsonify({'error': 'items list required'}), 400
    try:
        # replaces this agent's set only (each agent keeps its own; clients show the latest)
        return jsonify(pkm.organise.set_suggestions(g.agent_principal, items, body.get('note'),
                                                    label=str(body.get('agent') or '')[:80]))
    except PkmError as e:
        return jsonify({'error': e.message}), e.status


@bp.route('/api/kobo/enrich/status', methods=['GET'])
@kobo_sync.require_device
def enrich_status():
    """How far cataloguing has got, and the most recent failures."""
    cat = enrich.get_all()
    live = [r['id'] for r in kobo_sync._queue_rows()]
    described = [i for i in live if any(not k.startswith('_') for k in cat.get(i, {}))]
    errors = sorted({v['_error'] for v in cat.values() if v.get('_error')})[:5]
    return jsonify({'key_configured': enrich.configured(), 'model': enrich.MODEL,
                    'documents': len(live), 'catalogued': len(described),
                    'duplicates_archived': sum(1 for v in cat.values() if v.get('_duplicate_of')),
                    'errors': errors})


@bp.route('/api/kobo/enrich/run', methods=['POST'])
@kobo_sync.require_device
def enrich_run():
    """Catalogue up to ?limit= pending documents now (default 6, max 10 — each
    is one model call, and this request waits for them). ?retry=1 clears earlier
    failures first so they are attempted again."""
    if request.args.get('retry') in ('1', 'true'):
        conn = _db.get_connection()
        conn.execute('DELETE FROM doc_enrichment WHERE error IS NOT NULL AND data IS NULL AND duplicate_of IS NULL')
        conn.commit()
        conn.close()
    done = enrich.run_pending(limit=kobo_sync._int_arg('limit', 6, 1, 10))
    return jsonify({'processed': done})


@bp.route('/api/kobo/suggestions', methods=['GET'])
@kobo_sync.require_device
def get_suggestions():
    import pkm.organise
    keys = ('article_id', 'rank', 'reason', 'note', 'agent', 'created_at', 'title')
    rows = [{k: r[k] for k in keys} for r in pkm.organise.current_suggestions(include_archived=False)]
    return jsonify({'suggestions': rows, 'note': rows[0]['note'] if rows else '',
                    'updated_at': rows[0]['created_at'] if rows else None})
