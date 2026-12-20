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
    {"op": "instant", "data": {"article": "<id>", "life": "hour" | "day" | "week" | "forever" | "archive"}}
        the owner's choice at the end of an instant (documents.instant_life):
        it now expires that long from now, is kept on the instants page for
        good, or is archived. The sender hears instant.extended / .saved /
        .archived. Reading an instant is never an engagement (observe() returns
        nothing for it); only this op, or writing on it, changes its life.

    {"op": "reactive-state", "data": {"article": "<id>", "vars": {"<name>": <number | option id>}, "ts": "<RFC 3339>"}}
        the owner's current inputs to a reactive instant (pkm.reactive.apply_state),
        sent whole each time they change; the newest ts wins. The sender hears
        instant.state with what changed. Not an engagement.

The existing {"op": "event", "data": {"type": "keep", "article": ...}} is the
canonical keep: it answers an archive proposal and cancels a document's expiry.
"""

import logging

from . import annotations, cards, collections, documents, events, organise, store, surface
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
        surface.owner_replied(cur, d['parent'])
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
    if name == 'instant':
        # the owner's choice at the end of an instant: how long it lives now
        if not d.get('article') or not d.get('life'):
            raise ValueError('instant needs article and life')
        documents.instant_life(cur, d['article'], str(d['life']), device=device)
        return True
    if name == 'reactive-state':
        from . import reactive
        if not d.get('article'):
            raise ValueError('reactive-state needs article and vars')
        reactive.apply_state(cur, d['article'], d.get('vars'), ts=d.get('ts'), device=device)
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
        for aid, st in paper_states(cur).items():   # READ-16: how each book read on paper opens, on every client
            per_doc.setdefault(aid, {})['paper'] = st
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
    blocks = [b for b in val.get('blocks') or [] if isinstance(b, dict)]
    ink = sum(len(b.get('strokes') or []) for b in blocks if b.get('t') == 'ink')
    out = {'text': val.get('text') or '', 'updated_at': row['ts'], 'handwriting': ink}
    if ink:
        # the handwriting, read by the server (pkm.ink), in its place among the typing
        from . import ink as inkmod
        with store.read() as cur:
            stored = inkmod.readings(cur)
        parts, pending = [], 0
        for b in blocks:
            if b.get('t') == 'text' and (b.get('text') or '').strip():
                parts.append(b['text'].strip())
            elif b.get('t') == 'ink' and b.get('strokes'):
                r = stored.get('pad:' + inkmod.block_hash(b))
                t = ((r or {}).get('data') or {}).get('transcript')
                if t:
                    parts.append('[handwritten] ' + t.strip())
                else:
                    pending += 1
                    parts.append('[handwriting not read yet]' if not (r and r.get('error')) else '[handwriting unreadable]')
        out['with_handwriting'] = '\n\n'.join(parts)
        out['handwriting_status'] = 'read' if not pending else f'{pending} patch(es) not read yet'
    return out


def paper_states(cur, article_id=None):
    """Reading on paper (FEATURES.md READ-16), per book: how it opens ('paper'
    or 'screen'), the owner's page numbers against the ebook's (shift, and
    whether they checked it) and their learned pace on paper (wpm, None until
    learned), with the time the newest of them was set. Every client sends the
    whole of it as a 'paper' event each time any of it changes; the newest
    wins. A book whose clients predate that event is read from what the Kobo
    sent before: the newest 'open' (with {"paper": true} or not) for the mode
    and the newest 'paper_pages' for the shift. Books never read on paper are
    left out. {article id: {mode, shift, checked, wpm, ts}}"""
    where, args = '', ()
    if article_id:
        where, args = ' AND article_id = ?', (article_id,)
    out = {}
    for r in cur.execute(f"""SELECT article_id, type, ts, data FROM kobo_events
                             WHERE type IN ('paper', 'paper_pages', 'open'){where} ORDER BY ts, id""", args).fetchall():
        d = store.loads(r['data'], {}) or {}
        if not isinstance(d, dict):
            d = {}
        cur_ = out.get(r['article_id'])
        if r['type'] == 'paper':
            try:
                shift = int(d.get('shift') or 0)
            except (TypeError, ValueError):
                shift = 0
            try:
                wpm = float(d.get('wpm') or 0)
            except (TypeError, ValueError):
                wpm = 0
            out[r['article_id']] = {'mode': 'paper' if d.get('mode') == 'paper' else 'screen',
                                    'shift': max(-2000, min(2000, shift)), 'checked': bool(d.get('checked')),
                                    'wpm': round(wpm, 1) if 60 <= wpm <= 800 else None, 'ts': r['ts'], 'v': 2}
            continue
        if cur_ and cur_.get('v') == 2:
            continue                       # the whole state has been sent since: older shapes no longer count
        if r['type'] == 'open':
            if not cur_ and not d.get('paper'):
                continue
            cur_ = cur_ or {'mode': 'screen', 'shift': 0, 'checked': False, 'wpm': None}
            cur_.update(mode='paper' if d.get('paper') else 'screen', ts=r['ts'])
        else:                              # paper_pages
            cur_ = cur_ or {'mode': 'paper', 'shift': 0, 'checked': False, 'wpm': None}
            try:
                cur_.update(shift=int(d.get('shift') or 0), checked=True, ts=r['ts'])
            except (TypeError, ValueError):
                continue
        out[r['article_id']] = cur_
    for v in out.values():
        v.pop('v', None)
    return out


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
