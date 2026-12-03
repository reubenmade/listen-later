"""The curator: Claude looking over the whole library on the reader's behalf.

Cataloguing (enrich.py) describes one document at ingest. The curator reads
all of those descriptions together with what the reader has actually done —
what was opened, how far, for how long, what was highlighted, what has sat
untouched — and produces four things a reading device can show:

    threads   named groups of documents on one subject, each an ordered
              reading list (stable: names are kept from run to run)
    next      up to seven things to read now, each with a one-line reason
    prune     documents it would drop, each with a reason. Only proposals —
              nothing is archived until the reader says so on a device
    note      two or three sentences on how the reading is going

It runs in the background after a device sync: when the library has changed
(a document added, removed, finished or catalogued) and not within six hours
of the last run; otherwise once a day; or on demand. Everything it
writes is advice: a failure here never breaks a sync.

    GET  /api/kobo/curator          last result and status   (device auth)
    POST /api/kobo/curator/run      run now (?wait=1 to wait for it)
"""

import hashlib
import json
import logging
import os
import re
import threading
from datetime import datetime, timedelta

from flask import Blueprint, jsonify, request

import enrich
import kobo_sync

logger = logging.getLogger(__name__)
bp = Blueprint('curator', __name__)
_db = None
_lock = threading.Lock()

MODEL = 'claude-opus-5-5'  # reasons over the whole library; cataloguing (enrich.py) uses a small model
MIN_GAP_HOURS = 6      # no more often than this, however much changes
MAX_AGE_HOURS = 24     # at least this often while devices are syncing
MAX_DOCS = 400

SCHEMA = {
    'type': 'object',
    'properties': {
        'threads': {
            'type': 'array',
            'description': 'Subjects that at least two documents share.',
            'items': {
                'type': 'object',
                'properties': {
                    'name': {'type': 'string', 'description': 'Two to four plain words, title case.'},
                    'summary': {'type': 'string', 'description': 'One sentence: what the thread is about.'},
                    'documents': {'type': 'array', 'items': {'type': 'integer'},
                                  'description': 'Document numbers, in the order worth reading them.'},
                },
                'required': ['name', 'summary', 'documents'],
                'additionalProperties': False,
            },
        },
        'next': {
            'type': 'array',
            'items': {
                'type': 'object',
                'properties': {
                    'doc': {'type': 'integer'},
                    'reason': {'type': 'string', 'description': 'At most 12 words, concrete, no flattery.'},
                },
                'required': ['doc', 'reason'],
                'additionalProperties': False,
            },
        },
        'prune': {
            'type': 'array',
            'items': {
                'type': 'object',
                'properties': {
                    'doc': {'type': 'integer'},
                    'reason': {'type': 'string', 'description': 'At most 12 words: why it can go.'},
                },
                'required': ['doc', 'reason'],
                'additionalProperties': False,
            },
        },
        'note': {'type': 'string', 'description': 'Two or three plain sentences to the reader about their reading.'},
    },
    'required': ['note', 'next', 'prune', 'threads'],
    'additionalProperties': False,
}
SCHEMA['properties'] = {k: SCHEMA['properties'][k] for k in ('note', 'next', 'prune', 'threads')}

PROMPT = """You are the curator of one person's private reading library. They read on an \
e-ink device and a phone. They save far more than they read, like most people, and they \
want help choosing what to read and what to let go. Everything below is fact: the catalogue \
entries were written when each document was saved; the numbers are what they actually did.

Today is {today}.

## How they have been reading
{reading}

## What they highlighted most recently
{highlights}

## What they said on finishing something (their own words and rating, the strongest signal here)
{reflections}

## Threads from your last run (keep a name when the thread still fits, so the device's lists stay stable)
{threads}

## Documents they chose to keep when you last proposed dropping them (do not propose these again)
{kept}

## Suggestions they have been leaving alone (you put these in "next" and they read other things instead)
{ignored}

## The library ({n} unarchived documents)
Each line: number | title | type | minutes to read | saved N days ago | progress | opens | \
days since last touched | highlights | topics | summary
{docs}

## What to produce
threads: Group documents that are genuinely about the same subject, so that reading one \
makes the next more valuable. Between 3 and 12 threads. A thread needs at least two \
documents. A document may sit in two threads if it truly belongs to both, and many \
documents will belong to none: do not force them. Order each thread's documents the way \
you would read them: the one that frames the subject first, in-progress ones early, the \
densest last. Prefer the names from your last run where they still fit.

next: Up to seven documents to read now, best first. Start from what they are already \
doing: something in progress that is close to finished, the next piece in a thread they \
have been reading or highlighting in, a short piece that fits a gap. Mix lengths. Do not \
suggest anything finished. A document they have been leaving alone starts at a \
disadvantage that grows with the days and the number of times it was offered: other \
documents of similar merit go ahead of it, and after several days ignored it usually \
drops off this list so something else can surface. It is a disadvantage, not a ban: keep \
it (lower down) when the case for it is strong, such as the next piece in a thread they \
are in the middle of, or something tied to what they highlighted this week. Read the \
pattern too: several ignored pieces of one kind say what they are not in the mood for. \
What they said on finishing something outranks every count: a piece rated "one to keep" or \
"very good" argues for more from its thread and its author; "not for me" argues against \
its near neighbours, however well they match on topic. When they named what a piece \
connects to, treat that as a thread they see, and use their words for it where a thread \
of yours covers the same ground. \
Each reason is at most twelve words and says something \
specific ("40 minutes left; you highlighted it six times"), never praise.

prune: Up to eight documents you would drop, or none. Good candidates: saved long ago and \
never opened, superseded by a better piece in the same thread, badly converted (garbled), \
news that has gone stale. Never propose a document they are partway through, one they \
highlighted, or one on the keep list.

note: Two or three plain sentences to the reader, second person. What their recent \
reading has been about, one thing worth noticing in the numbers, nothing motivational.

The reader never sees the document numbers: refer to a document by its title or a \
short description, never as "doc 6". Keep the note under 45 words.

Fill in all four. "next" must name at least three documents unless fewer than three are \
unfinished, and "note" must not be empty. Only "prune" may be an empty list."""


def init_app(app, db):
    global _db
    _db = db
    conn = db.get_connection()
    conn.execute('''CREATE TABLE IF NOT EXISTS curator_threads (
        id TEXT PRIMARY KEY, name TEXT, summary TEXT, members TEXT, position INTEGER, updated_at TEXT)''')
    conn.execute('CREATE TABLE IF NOT EXISTS curator_state (key TEXT PRIMARY KEY, value TEXT)')
    conn.commit()
    conn.close()
    app.register_blueprint(bp)


# ------------------------------------------------------------------ state

def _get(key, default=None):
    conn = _db.get_connection()
    row = conn.execute('SELECT value FROM curator_state WHERE key = ?', (key,)).fetchone()
    conn.close()
    if not row:
        return default
    try:
        return json.loads(row['value'])
    except (TypeError, ValueError):
        return default


def _set(key, value):
    conn = _db.get_connection()
    conn.execute('INSERT OR REPLACE INTO curator_state (key, value) VALUES (?, ?)', (key, json.dumps(value)))
    conn.commit()
    conn.close()


def _threads():
    """The curator's threads: its collections of kind "thread" (pkm.collections)."""
    import pkm.collections
    return pkm.collections.curator_threads()


def _kept_ids():
    """Documents the reader said to keep when asked (a 'keep' event from a device)."""
    conn = _db.get_connection()
    rows = conn.execute("SELECT DISTINCT article_id FROM kobo_events WHERE type = 'keep'").fetchall()
    conn.close()
    return {r['article_id'] for r in rows}


# ------------------------------------------------------------------ input

def _library():
    import agent_api
    return agent_api.library_data()


def _days(n):
    return '?' if n is None else str(int(n))


FORGET_AFTER_DAYS = 21  # an ignored suggestion's record fades this long after it was last offered


def _ignored(docs, now=None):
    """Suggestions the reader has left alone, for the model to weigh:
    [(article id, days since first offered, times offered)]. `offered`
    remembers, per document, when it was first put in "next", how often, and
    when last. Opening the document at any point clears its record (it is
    judged fresh again), as does finishing it; a record also fades once the
    document has not been offered for a few weeks. Nothing here blocks a
    document: it is a count against it that a strong enough reason can beat."""
    now = now or datetime.utcnow()
    offered = _get('offered') or {}
    by_id = {d['id']: d for d in docs}
    out, changed = [], False
    for aid, o in list(offered.items()):
        d = by_id.get(aid)
        try:
            first = datetime.fromisoformat(o['first'][:19])
            last = datetime.fromisoformat((o.get('last') or o['first'])[:19])
        except (KeyError, TypeError, ValueError):
            d = None
        since = d['engagement']['days_since_last_activity'] if d else None
        touched = since is not None and since < (now - first).days
        if d is None or d['engagement']['finished'] or touched or (now - last).days >= FORGET_AFTER_DAYS:
            del offered[aid]
            changed = True
        elif (now - first).days >= 1 and o.get('runs', 0) >= 2:
            out.append((aid, (now - first).days, o['runs']))
    if changed:
        _set('offered', offered)
    return out


def _note_offered(next_ids, now=None):
    """Record this pass's suggestions. A document left out this time keeps
    its record: being skipped once must not wipe the count against it."""
    now = (now or datetime.utcnow()).isoformat()
    offered = _get('offered') or {}
    for aid in next_ids:
        o = offered.setdefault(aid, {'first': now, 'runs': 0})
        o['runs'] = o.get('runs', 0) + 1
        o['last'] = now
        o.pop('passed', None)
    _set('offered', offered)


def _build_input(lib):
    briefs = _brief_ids()
    docs = [d for d in lib['documents'] if not d['archived'] and d['id'] not in briefs][:MAX_DOCS]
    today = datetime.utcnow()
    lines = []
    for i, d in enumerate(docs, 1):
        cat = d.get('catalogue') or {}
        e = d['engagement']
        saved = '?'
        try:
            saved = str((today - datetime.fromisoformat((d['saved_at'] or '')[:19])).days)
        except (TypeError, ValueError):
            pass
        progress = 'finished' if e['finished'] else ('unopened' if not e['opens'] and not e['progress']
                                                    else f"{round(e['progress'] * 100)}%")
        flags = ' [garbled conversion]' if cat.get('garbled') else ''
        lines.append(' | '.join([
            str(i), (d['title'] or 'Untitled')[:90], cat.get('doc_type') or d['kind'], str(d['est_minutes']),
            saved, progress, str(e['opens']), _days(e['days_since_last_activity']),
            str(e['highlights'] + e['ink_notes']), ', '.join((cat.get('topics') or [])[:5]),
            (cat.get('summary') or '')[:260] + flags]))
    by_day = lib['reading']['by_day'][-21:]
    reading = '\n'.join(f"{d['day']}: {round(d['seconds'] / 60)} min in {d['sittings']} sittings" for d in by_day) \
        or 'No reading sessions recorded yet.'
    index = {d['id']: i for i, d in enumerate(docs, 1)}
    hl = [h for h in lib['recent_highlights'] if h.get('text') and h['article_id'] in index][-20:]
    highlights = '\n'.join(f"[{index[h['article_id']]}] {h['text'][:200]}" for h in hl) or 'None yet.'
    old = _threads()
    threads = '\n'.join(f"{t['name']}: " + ', '.join(str(index[m]) for m in t['members'] if m in index)
                        for t in old) or 'None yet: this is the first run.'
    kept = ', '.join(str(index[k]) for k in _kept_ids() if k in index) or 'None.'
    said = []
    for d in sorted((d for d in lib['documents'] if d.get('reflection')), key=lambda d: d['reflection']['at'] or '')[-25:]:
        r = d['reflection']
        ref = f"[{index[d['id']]}]" if d['id'] in index else f"(archived) {(d['title'] or 'Untitled')[:70]}"
        parts = [r['rating_label'] or 'no rating']
        if r['connects']:
            parts.append('connects to: ' + ', '.join(r['connects']))
        if r['connect']:
            parts.append('on what it connects to: "' + r['connect'][:400] + '"')
        if r['answer']:
            parts.append(f"asked \"{r['question'][:160]}\" they wrote: \"{r['answer'][:400]}\"")
        if r['handwriting'] and not (r['connect'] or r['answer']):
            parts.append('a handwritten note, not read')
        said.append(f"{ref} {' | '.join(parts)}")
    reflections = '\n'.join(said) or 'Nothing yet.'
    ignored = '\n'.join(f"[{index[aid]}] in \"next\" {runs} times over {days} days, not opened since"
                        for aid, days, runs in sorted(_ignored(docs), key=lambda t: -t[1]) if aid in index) or 'None.'
    prompt = PROMPT.format(today=today.strftime('%A %d %B %Y'), reading=reading, highlights=highlights,
                           threads=threads, kept=kept, ignored=ignored, reflections=reflections, n=len(docs), docs='\n'.join(lines))
    return docs, prompt


def _brief_ids():
    """The daily reading briefs (pkm.brief): the curator's own write-ups, not
    reading to suggest, group or drop."""
    try:
        import pkm.brief
        import pkm.store
        with pkm.store.read() as cur:
            return pkm.brief.brief_ids(cur)
    except Exception:
        return set()


def _fingerprint(lib):
    """Changes when the library itself has: a document arrived, left, was
    finished or got catalogued. Reading further into something, or
    highlighting it, does not count — that happens all day, and a note and
    threads that are rewritten every few hours stop being worth reading. The
    daily pass (MAX_AGE_HOURS) picks those up."""
    parts = []
    briefs = _brief_ids()
    for d in lib['documents']:
        if d['archived'] or d['id'] in briefs:
            continue
        e = d['engagement']
        parts.append(f"{d['id']}:{int(e['finished'])}:{bool(d.get('catalogue'))}")
    return hashlib.sha1('|'.join(sorted(parts)).encode()).hexdigest()


# ------------------------------------------------------------------ the call

def _ask(prompt):
    import anthropic
    client = anthropic.Anthropic()
    response = client.beta.messages.create(
        model=MODEL,
        max_tokens=12000,
        betas=['server-side-fallback-2026-07-01'],
        fallbacks='default',
        output_config={'effort': 'medium', 'format': {'type': 'json_schema', 'schema': SCHEMA}},
        messages=[{'role': 'user', 'content': prompt}],
    )
    if response.stop_reason == 'refusal':
        raise RuntimeError('declined by the model')
    if response.stop_reason == 'max_tokens':
        raise RuntimeError('answer cut off (max_tokens)')
    text = next(b.text for b in response.content if b.type == 'text')
    return json.loads(text), response.model, {'input': response.usage.input_tokens, 'output': response.usage.output_tokens}


def _slug(name):
    return re.sub(r'[^a-z0-9]+', '-', name.lower()).strip('-')[:40] or 'thread'


def _store(docs, out, model, usage, fp):
    ids = {i: d['id'] for i, d in enumerate(docs, 1)}
    by_id = {d['id']: d for d in docs}
    now = datetime.utcnow().isoformat() + 'Z'
    old = {t['name'].strip().lower(): t['id'] for t in _threads()}

    threads, used = [], set()
    for t in out.get('threads') or []:
        members = []
        for n in t.get('documents') or []:
            if n in ids and ids[n] not in members:
                members.append(ids[n])
        name = str(t.get('name') or '').strip()[:60]
        if len(members) < 2 or not name:
            continue
        tid = old.get(name.lower()) or _slug(name)
        while tid in used:
            tid += '-2'
        used.add(tid)
        threads.append({'id': tid, 'name': name, 'summary': str(t.get('summary') or '')[:300], 'members': members})

    def picks(key, limit, ok):
        res, seen = [], set()
        for it in out.get(key) or []:
            aid = ids.get(it.get('doc'))
            if aid and aid not in seen and ok(by_id[aid]):
                seen.add(aid)
                res.append({'id': aid, 'reason': str(it.get('reason') or '')[:160]})
        return res[:limit]

    kept = _kept_ids()
    nxt = picks('next', 7, lambda d: not d['engagement']['finished'])
    _note_offered([n['id'] for n in nxt])
    prune = picks('prune', 8, lambda d: d['id'] not in kept and not d['engagement']['highlights']
                  and not (0 < d['engagement']['progress'] < 1 and not d['engagement']['finished']))

    note = str(out.get('note') or '')[:1000]
    _publish(threads, nxt, prune, note, now)
    _set('prune', prune)
    _set('note', note)
    # what the model actually returned, by size: tells "it said nothing" from "we filtered it"
    _set('raw', {'threads': len(out.get('threads') or []), 'next': len(out.get('next') or []),
                 'prune': len(out.get('prune') or []), 'note_chars': len(str(out.get('note') or ''))})
    _set('last', {'at': now, 'model': model, 'usage': usage, 'documents': len(docs), 'threads': len(threads),
                  'next': len(nxt), 'prune': len(prune), 'fingerprint': fp, 'error': None})
    logger.info(f'curator: {len(docs)} documents -> {len(threads)} threads, {len(nxt)} next, {len(prune)} to prune ({usage})')


def _publish(threads, nxt, prune, note, now):
    """Act as the agent `curator` through the service layer: threads ->
    collections, next -> its suggestion set, prune -> archive proposals, the
    note -> a brief card. One transaction; audited like any agent. The old
    tables are still written so a rollback of this code loses nothing."""
    import pkm.cards
    import pkm.collections
    import pkm.organise
    import pkm.principals
    import pkm.store
    me = pkm.principals.curator()
    with pkm.store.tx() as cur:
        keep = set()
        for pos, t in enumerate(threads):
            pkm.collections.upsert(me, id=t['id'], name=t['name'], description=t['summary'], kind='thread',
                                   position=pos, cur=cur)
            pkm.collections.set_items(me, t['id'], t['members'], 'replace', cur=cur)
            keep.add(t['id'])
        for r in cur.execute("SELECT id FROM collections WHERE owner = 'curator' AND kind = 'thread' AND deleted_at IS NULL")\
                .fetchall():
            if r['id'] not in keep:
                pkm.collections.remove(me, r['id'], cur=cur)
        # "next" is what every client already shows as suggestions
        pkm.organise.set_suggestions(me, [{'article_id': s['id'], 'reason': s['reason']} for s in nxt], note,
                                     label='curator', cur=cur)
        pkm.organise.replace_proposals(me, prune, cur=cur)
        if note:
            text = note if len(note) <= 600 else note[:597].rsplit(' ', 1)[0] + '…'
            pkm.cards.upsert(me, 'curator-note', 'brief', 'From the curator', body={'text': text}, priority=40,
                             cur=cur)
        # legacy mirror (pre-service-layer readers, and rollback safety)
        cur.execute('DELETE FROM curator_threads')
        for pos, t in enumerate(threads):
            cur.execute('INSERT INTO curator_threads (id, name, summary, members, position, updated_at) VALUES (?, ?, ?, ?, ?, ?)',
                        (t['id'], t['name'], t['summary'], json.dumps(t['members']), pos, now))


def run(force=False):
    """One curation pass. Returns a status dict; never raises."""
    if _db is None or not enrich.configured():
        return {'ran': False, 'why': 'no ANTHROPIC_API_KEY on the server'}
    if not _lock.acquire(blocking=False):
        return {'ran': False, 'why': 'already running'}
    try:
        last = _get('last') or {}
        # two server processes share the database: a recent start elsewhere means it is in hand
        started = _get('started')
        if started and not force:
            try:
                if datetime.utcnow() - datetime.fromisoformat(started[:19]) < timedelta(minutes=10):
                    return {'ran': False, 'why': 'already running'}
            except ValueError:
                pass
        import pkm.principals
        if not pkm.principals.is_active('curator'):
            return {'ran': False, 'why': 'the curator is disconnected (see /agents)'}
        lib = _library()
        fp = _fingerprint(lib)
        if not force and last.get('at'):
            age = datetime.utcnow() - datetime.fromisoformat(last['at'][:19])
            if age < timedelta(hours=MIN_GAP_HOURS):
                return {'ran': False, 'why': 'ran recently'}
            if fp == last.get('fingerprint') and age < timedelta(hours=MAX_AGE_HOURS):
                return {'ran': False, 'why': 'nothing has changed'}
        docs, prompt = _build_input(lib)
        if len(docs) < 3:
            return {'ran': False, 'why': 'fewer than three documents'}
        _set('started', datetime.utcnow().isoformat())
        try:
            out, model, usage = _ask(prompt)
            _store(docs, out, model, usage, fp)
            return {'ran': True, **(_get('last') or {})}
        except Exception as e:
            logger.warning(f'curator: failed: {e}')
            _set('last', dict(last, error=str(e)[:300], error_at=datetime.utcnow().isoformat() + 'Z'))
            return {'ran': False, 'why': str(e)[:300]}
        finally:
            _set('started', None)
    except Exception as e:  # advice must never break the caller
        logger.exception('curator: unexpected failure')
        return {'ran': False, 'why': str(e)[:300]}
    finally:
        _lock.release()


def maybe_run_async():
    """Called on client syncs."""
    if _db is None or not enrich.configured():
        return
    threading.Thread(target=run, daemon=True, name='curator').start()


# ------------------------------------------------------------------ for the sync listing

def for_sync():
    """What a device needs: thread names per document, the threads in order,
    the prune proposals and the note. Empty before the first run."""
    try:
        threads = _threads()
        per_doc = {}
        for t in threads:
            for m in t['members']:
                per_doc.setdefault(m, []).append(t['name'])
        last = _get('last') or {}
        import pkm.organise
        # every agent's open archive proposals; the curator's first, in its order
        # (other agents' carry an extra "agent" field)
        prune = [dict({'id': p['article_id'], 'reason': p['reason'] or ''},
                      **({} if p['agent'] == 'curator' else {'agent': p['agent']}))
                 for p in pkm.organise.open_proposals()]
        return per_doc, {'threads': [{'id': t['id'], 'name': t['name'], 'summary': t['summary'], 'ids': t['members']}
                                     for t in threads],
                         'prune': prune, 'note': _get('note') or '', 'updated_at': last.get('at')}
    except Exception:
        logger.debug('curator: nothing to sync yet', exc_info=True)
        return {}, {'threads': [], 'prune': [], 'note': '', 'updated_at': None}


# ------------------------------------------------------------------ routes

@bp.route('/api/kobo/curator', methods=['GET'])
@kobo_sync.require_device
def status():
    _, data = for_sync()
    conn = _db.get_connection()
    sugg = [dict(r) for r in conn.execute(
        '''SELECT s.article_id AS id, s.reason, a.title FROM agent_suggestions s
           JOIN articles a ON a.id = s.article_id ORDER BY s.rank''').fetchall()]
    titles = {r['id']: r['title'] for r in conn.execute('SELECT id, title FROM articles').fetchall()}
    conn.close()
    for t in data['threads']:
        t['titles'] = [titles.get(i, i) for i in t['ids']]
    for p in data['prune']:
        p['title'] = titles.get(p['id'], p['id'])
    return jsonify({'configured': enrich.configured(), 'last': _get('last'), 'raw': _get('raw'), 'next': sugg, **data})


@bp.route('/api/kobo/curator/run', methods=['POST'])
@kobo_sync.require_device
def run_now():
    if request.args.get('wait'):
        return jsonify(run(force=True))
    threading.Thread(target=run, kwargs={'force': True}, daemon=True, name='curator').start()
    return jsonify({'started': True})


@bp.route('/api/kobo/brief', methods=['GET'])
@kobo_sync.require_device
def brief_status():
    """The daily reading briefs made so far (pkm.brief)."""
    import pkm.brief
    return jsonify({'configured': enrich.configured(), 'hour': pkm.brief.BRIEF_HOUR,
                    'due': pkm.brief.due_day(), 'briefs': pkm.brief.status()})


@bp.route('/api/kobo/brief/run', methods=['POST'])
@kobo_sync.require_device
def brief_run():
    """Make (or with ?force=1 remake) the brief for ?day=YYYY-MM-DD, default
    yesterday in the owner's time zone. Waits for it."""
    import pkm.brief
    from datetime import date
    day = request.args.get('day') or (pkm.brief.local_now().date() - timedelta(days=1)).isoformat()
    try:
        date.fromisoformat(day)
    except ValueError:
        return jsonify({'error': 'day must be YYYY-MM-DD'}), 400
    return jsonify(pkm.brief.make(day, force=bool(request.args.get('force'))))
