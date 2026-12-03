"""The e-reader's side of the service layer: what /api/kobo/sync adds to its
listing, the new push ops, and what the push endpoint tells the rest of the
system after applying the ops it always applied.

New push ops (idempotent by op id, like every op):

    {"op": "card-action", "data": {"card": "<card id>", "action": "check" | "uncheck" |
        "dismiss" | "done" | "answer" | "open", "item": "<list item id>",
        "choice": "<one of the question's choices>", "text": "<typed or recognised answer>",
        "ts": "<RFC 3339>"}}
    {"op": "reply", "data": {"id": "<new annotation id>", "parent": "<annotation id>",
        "text": "<reply>", "created_at": "<RFC 3339>"}}
    {"op": "keep", "data": {"article": "<id>"}}        same as the existing keep event

The existing {"op": "event", "data": {"type": "keep", "article": ...}} is the
canonical keep: it answers an archive proposal and cancels a document's expiry.
"""

import logging

from . import annotations, cards, collections, documents, events, organise, store
from .schema import SCHEMA_VERSION

logger = logging.getLogger(__name__)


def apply_new(cur, device, op):
    """Ops the device push did not know before this layer. Returns True if
    handled (raises ValueError on a malformed op, like _apply)."""
    name = op.get('op', '')
    d = op.get('data') if isinstance(op.get('data'), dict) else None
    if d is None:
        return False
    if name == 'card-action':
        if not d.get('card') or not d.get('action'):
            raise ValueError('card-action needs card and action')
        cards.act(cur, d['card'], d['action'], item=d.get('item'), checked=d.get('checked'),
                  choice=d.get('choice'), text=d.get('text'), ts=d.get('ts'))
        return True
    if name == 'reply':
        parent = cur.execute('SELECT article_id, data FROM kobo_annotations WHERE id = ?', (d.get('parent'),)).fetchone()
        if not d.get('id') or not parent:
            raise ValueError('reply needs id and an existing parent')
        text = str(d.get('text') or '').strip()[:2000]
        if not text:
            raise ValueError('reply needs text')
        pd = store.loads(parent['data'], {}) or {}
        obj = {'id': d['id'], 'article': parent['article_id'], 'parent': d['parent'], 'start': pd.get('start'),
               'end': pd.get('end'), 'para': pd.get('para'), 'text': pd.get('text'),
               'note': {'type': 'text', 'text': text}, 'created_at': d.get('created_at') or store.now()}
        cur.execute('''INSERT INTO kobo_annotations (id, kind, article_id, data, device, deleted, created_at, updated_at,
                                                     author, parent_id)
                       VALUES (?, 'note', ?, ?, ?, 0, ?, ?, NULL, ?)
                       ON CONFLICT(id) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at''',
                    (d['id'], parent['article_id'], store.dumps(obj), device, obj['created_at'], store.now(), d['parent']))
        annotations.observe_owner(cur, 'note', obj, 'reply', parent_id=d['parent'])
        return True
    if name == 'scratchpad':
        # the device's one free-standing note, sent whole each time it changes
        ts = d.get('ts') or store.now()
        row = cur.execute("SELECT ts FROM kobo_settings WHERE key = 'scratchpad'").fetchone()
        if not row or not row['ts'] or ts >= row['ts']:
            val = {'text': str(d.get('text') or '')[:20000], 'blocks': d.get('blocks') or [], 'device': device}
            cur.execute("INSERT OR REPLACE INTO kobo_settings (key, value, ts) VALUES ('scratchpad', ?, ?)",
                        (store.dumps(val), ts))
        return True
    if name == 'keep':
        if not d.get('article'):
            raise ValueError('keep needs article')
        cur.execute("INSERT INTO kobo_events (type, article_id, ts, data, device) VALUES ('keep', ?, ?, '{}', ?)",
                    (d['article'], d.get('ts') or store.now(), device))
        return True
    return False


def observe(cur, device, op):
    """After an op is applied: events, expiry, proposals. Returns the article
    id it touched (for the engagement check at the end of the push)."""
    name = op.get('op', '')
    d = op.get('data') if isinstance(op.get('data'), dict) else {}
    if name in ('add', 'update') and isinstance(op.get('highlight'), dict):
        annotations.observe_owner(cur, 'highlight', op['highlight'], name)
        return op['highlight'].get('article')
    if name in ('add-margin', 'add-ponder-ink'):
        annotations.observe_owner(cur, 'margin' if name == 'add-margin' else 'ponder', d, name)
        return d.get('article')
    if name == 'archive':
        if d.get('archived') is False:
            documents.keep(cur, d.get('article'), 'restored')
        else:
            organise.resolve(cur, d.get('article'), 'archived')
        return d.get('article')
    if (name == 'event' and d.get('type') in ('keep', 'drop')) or name == 'keep':
        if name == 'keep' or d.get('type') == 'keep':
            documents.keep(cur, d.get('article'), 'kept')
            organise.resolve(cur, d.get('article'), 'kept')
        else:
            organise.resolve(cur, d.get('article'), 'archived')
        return d.get('article')
    if name in ('progress', 'event'):
        return d.get('article')
    return None


def after_push(cur, touched):
    """Once per push, inside its transaction."""
    events.mirror_device(cur)
    documents.check_engagement(cur, touched)


def sync_extras():
    """What /api/kobo/sync adds: per-document sender/expiry, the feed, every
    collection, and the schema version. Runs the (lazy) expiry first."""
    try:
        documents.expire_due()
    except Exception:
        logger.exception('pkm: expiry sweep failed')
    with store.read() as cur:
        per_doc = {}
        for r in cur.execute('''SELECT id, added_by, added_note, reading_expires_at, kept_at, expired_at FROM articles
                                WHERE added_by IS NOT NULL OR reading_expires_at IS NOT NULL''').fetchall():
            x = {}
            if r['added_by'] and r['added_by'] != 'user':
                x['added_by'] = r['added_by']
                if r['added_note']:
                    x['added_note'] = r['added_note']
            exp = documents._expiry_view(dict(r))
            if exp:
                x['expires_at'] = exp
            if x:
                per_doc[r['id']] = x
    feed = [{k: c[k] for k in ('id', 'agent', 'agent_name', 'key', 'kind', 'title', 'text', 'body', 'priority',
                               'pinned', 'actions', 'response', 'updated_at', 'expires_at')} for c in cards.feed()]
    return {'per_doc': per_doc, 'feed': feed, 'collections': collections.for_device(), 'schema': SCHEMA_VERSION}


def scratchpad():
    """The owner's scratchpad as the device last sent it."""
    with store.read() as cur:
        row = cur.execute("SELECT value, ts FROM kobo_settings WHERE key = 'scratchpad'").fetchone()
    if not row:
        return {'text': '', 'updated_at': None, 'handwriting': 0}
    val = store.loads(row['value'], {}) or {}
    ink = sum(len(b.get('strokes') or []) for b in val.get('blocks') or [] if isinstance(b, dict) and b.get('t') == 'ink')
    return {'text': val.get('text') or '', 'updated_at': row['ts'], 'handwriting': ink}


RATINGS = ('', 'not for me', 'fine', 'good', 'very good', 'one to keep')


def reflection_left(cur, article_id):
    """The newest 'reflect' event for one document, as the client that wrote it
    sent it (blocks and all), so another client can show what was left on the
    page after the last page and carry on from it (END-01). None if nothing."""
    r = cur.execute("SELECT ts, data FROM kobo_events WHERE type = 'reflect' AND article_id = ? ORDER BY ts DESC, id DESC LIMIT 1",
                    (article_id,)).fetchone()
    if not r:
        return None
    d = store.loads(r['data'], {}) or {}
    out = {k: d.get(k) for k in ('rating', 'question', 'answer', 'answer_blocks', 'connects', 'connect', 'connect_blocks')
           if d.get(k) not in (None, '', [])}
    out['ts'] = r['ts']
    return out


def reflections(cur, article_id=None):
    """What the owner left on the page after the last page of a document
    (FEATURES.md END-01), newest per document: {article id: {rating 1..5 or
    None, rating_label, question, answer, connects (thread names), connect
    (their note on what it connects to), handwriting (pen strokes not yet
    read), at}}. The device sends it as a 'reflect' event each time it changes."""
    q = "SELECT article_id, ts, data FROM kobo_events WHERE type = 'reflect'"
    args = ()
    if article_id:
        q, args = q + ' AND article_id = ?', (article_id,)
    out = {}
    for r in cur.execute(q + ' ORDER BY ts, id', args).fetchall():
        d = store.loads(r['data'], {}) or {}
        try:
            rating = int(d.get('rating') or 0)
        except (TypeError, ValueError):
            rating = 0
        rating = rating if 1 <= rating <= 5 else 0
        out[r['article_id']] = {
            'rating': rating or None, 'rating_label': RATINGS[rating] or None,
            'question': str(d.get('question') or '')[:300], 'answer': str(d.get('answer') or '')[:4000],
            'connects': [str(c)[:80] for c in (d.get('connects') or []) if c][:12],
            'connect': str(d.get('connect') or '')[:4000],
            'handwriting': int(d.get('answer_ink') or 0) + int(d.get('connect_ink') or 0),
            'at': r['ts'],
        }
    return out
