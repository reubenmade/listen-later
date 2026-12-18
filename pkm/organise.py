"""Reading suggestions ("what to read next") and archive proposals.

Suggestions: each agent keeps one ranked set (agent_suggestions rows tagged
with its principal); setting it replaces that agent's set only. Clients show
the most recently written set, which is what they did before this layer
(the curator and the legacy agent token each replaced the whole table).

Archive proposals: an agent may only PROPOSE that a document leave the
reading list; the owner answers Keep or Drop on the device. The curator's
whole proposal list is replaced on each run; other agents add one at a time.
Never proposed: documents the owner kept when asked, highlighted, or is
partway through.
"""

from . import audit, events, store
from .store import Invalid, NotFound, Forbidden

MAX_SUGGESTIONS = 20


def set_suggestions(principal, items, note=None, label=None, cur=None):
    """items: [{article_id, reason}] best first. Unknown ids are ignored (and
    counted). Returns {stored, ignored}."""
    principal.need('organise')
    if not isinstance(items, list):
        raise Invalid('items list required')
    note = str(note or '')[:1000]
    with store.using(cur) as cur:
        # instants are not reading: they cannot be suggested as what to read next
        known = {r['id'] for r in cur.execute('SELECT id FROM articles WHERE COALESCE(instant, 0) = 0').fetchall()}
        kept = [i for i in items if isinstance(i, dict) and i.get('article_id') in known][:MAX_SUGGESTIONS]
        before = [{'article_id': r['article_id'], 'reason': r['reason'], 'note': r['note'], 'agent': r['agent']}
                  for r in cur.execute('SELECT * FROM agent_suggestions WHERE principal = ? ORDER BY rank',
                                       (principal.id,)).fetchall()]
        cur.execute('DELETE FROM agent_suggestions WHERE principal = ?', (principal.id,))  # this agent's set only
        now = store.now()
        for rank, i in enumerate(kept, 1):
            cur.execute('''INSERT INTO agent_suggestions (article_id, rank, reason, note, agent, created_at, principal)
                           VALUES (?, ?, ?, ?, ?, ?, ?)''',
                        (i['article_id'], rank, str(i.get('reason') or '')[:500], note,
                         str(label if label is not None else principal.id)[:80], now, principal.id))
        after = [{'article_id': i['article_id'], 'reason': str(i.get('reason') or '')[:500]} for i in kept]
        ev = events.emit(cur, 'suggestions.set', principal.id, subject=f'suggestions:{principal.id}',
                         data={'count': len(kept), 'ids': [i['article_id'] for i in kept]})
        audit.record(cur, principal, 'suggestions.set', 'suggestions', principal.id, before, after, ev)
    return {'stored': len(kept), 'ignored': len(items) - len(kept)}


def current_suggestions(include_archived=True):
    """The set clients show: the most recently written agent's, in rank order.
    Rows: {article_id, rank, reason, note, agent, created_at, principal}."""
    with store.read() as cur:
        last = cur.execute('SELECT principal FROM agent_suggestions ORDER BY id DESC LIMIT 1').fetchone()
        if not last:
            return []
        sql = '''SELECT s.*, a.title FROM agent_suggestions s JOIN articles a ON a.id = s.article_id
                 WHERE s.principal IS ? AND COALESCE(a.instant, 0) = 0'''
        if not include_archived:
            sql += ' AND (a.archived = 0 OR a.archived IS NULL)'
        rows = cur.execute(sql + ' ORDER BY s.rank', (last['principal'],)).fetchall()
        return [dict(r) for r in rows]


def suggestions_view(principal):
    principal.need('read')
    with store.read() as cur:
        rows = cur.execute('''SELECT s.principal, s.article_id, s.rank, s.reason, s.note, s.created_at, a.title
                              FROM agent_suggestions s LEFT JOIN articles a ON a.id = s.article_id
                              ORDER BY s.principal, s.rank''').fetchall()
    sets = {}
    for r in rows:
        sets.setdefault(r['principal'] or 'legacy', []).append(
            {'article_id': r['article_id'], 'title': r['title'], 'reason': r['reason'], 'created_at': r['created_at']})
    shown = (current_suggestions() or [{}])[0].get('principal')
    return {'shown': shown, 'sets': sets}


@audit.undoable('suggestions.set')
def _undo_suggestions(cur, e):
    pid = e['target_id']
    cur.execute('DELETE FROM agent_suggestions WHERE principal = ?', (pid,))
    for rank, i in enumerate(e['before'] or [], 1):
        cur.execute('''INSERT INTO agent_suggestions (article_id, rank, reason, note, agent, created_at, principal)
                       VALUES (?, ?, ?, ?, ?, ?, ?)''',
                    (i['article_id'], rank, i.get('reason') or '', i.get('note') or '', i.get('agent') or pid,
                     store.now(), pid))
    return {}


# ------------------------------------------------------------------ archive proposals

def protected_reason(cur, article_id):
    """Why a document must not be proposed for archiving, or None."""
    from . import documents
    f = documents.engagement_facts(cur, article_id)
    if f['kept_by_owner']:
        return 'the owner chose to keep it'
    if f['owner_annotations']:
        return 'the owner annotated it'
    if 0 < f['progress'] < 1 and not f['finished']:
        return 'the owner is partway through it'
    return None


def propose_archive(principal, article_id, reason):
    principal.need('organise')
    reason = store.text_arg(reason, 'reason', 200, required=True)
    with store.tx() as cur:
        a = cur.execute('SELECT archived, instant FROM articles WHERE id = ?', (article_id,)).fetchone()
        if not a:
            raise NotFound(f'no document {article_id!r}')
        if a['archived']:
            raise Invalid('already archived')
        if a['instant']:
            raise Invalid('an instant is not in the reading list; it leaves by itself when it expires')
        why = protected_reason(cur, article_id)
        if why:
            raise Forbidden(f'not proposed: {why}')
        open_ = cur.execute("SELECT id FROM archive_proposals WHERE article_id = ? AND agent = ? AND state = 'open'",
                            (article_id, principal.id)).fetchone()
        if open_:
            cur.execute('UPDATE archive_proposals SET reason = ? WHERE id = ?', (reason, open_['id']))
            pid = open_['id']
        else:
            n = cur.execute("SELECT COUNT(*) FROM archive_proposals WHERE agent = ? AND state = 'open'",
                            (principal.id,)).fetchone()[0]
            if n >= 20:
                raise Invalid('an agent can have at most 20 open proposals; wait for the owner to answer some')
            cur.execute('''INSERT INTO archive_proposals (article_id, agent, reason, position, state, created_at)
                           VALUES (?, ?, ?, ?, 'open', ?)''', (article_id, principal.id, reason, n, store.now()))
            pid = cur.lastrowid
        ev = events.emit(cur, 'archive.proposed', principal.id, article_id=article_id, subject=f'proposal:{pid}',
                         data={'reason': reason})
        audit.record(cur, principal, 'archive.propose', 'proposal', pid, None, {'article_id': article_id, 'reason': reason}, ev)
    return {'proposal_id': pid, 'article_id': article_id, 'state': 'open',
            'note': 'the owner answers Keep or Drop on the device; nothing is archived until then'}


def replace_proposals(principal, items, cur=None):
    """The curator's way: its open proposals become exactly `items`
    ([{id, reason}] in order); ones no longer listed are withdrawn."""
    principal.need('organise')
    with store.using(cur) as cur:
        old = {r['article_id']: r for r in cur.execute(
            "SELECT * FROM archive_proposals WHERE agent = ? AND state = 'open'", (principal.id,)).fetchall()}
        want = [i for i in items if isinstance(i, dict) and i.get('id')]
        now = store.now()
        for aid, r in old.items():
            if aid not in {i['id'] for i in want}:
                cur.execute("UPDATE archive_proposals SET state = 'withdrawn', resolved_at = ? WHERE id = ?", (now, r['id']))
        for pos, i in enumerate(want):
            if i['id'] in old:
                cur.execute('UPDATE archive_proposals SET reason = ?, position = ? WHERE id = ?',
                            (i.get('reason') or '', pos, old[i['id']]['id']))
            else:
                cur.execute('''INSERT INTO archive_proposals (article_id, agent, reason, position, state, created_at)
                               VALUES (?, ?, ?, ?, 'open', ?)''', (i['id'], principal.id, i.get('reason') or '', pos, now))
        before = [{'id': a, 'reason': r['reason']} for a, r in old.items()]
        after = [{'id': i['id'], 'reason': i.get('reason') or ''} for i in want]
        if before != after:
            ev = events.emit(cur, 'archive.proposed', principal.id, data={'count': len(after), 'replaced': True})
            audit.record(cur, principal, 'archive.replace', 'proposals', principal.id, before, after, ev)


def open_proposals():
    """For the device: the curator's first (its order), then other agents'."""
    with store.read() as cur:
        rows = cur.execute('''SELECT p.* FROM archive_proposals p JOIN articles a ON a.id = p.article_id
                              WHERE p.state = 'open' AND COALESCE(a.instant, 0) = 0
                              ORDER BY CASE WHEN p.agent = 'curator' THEN 0 ELSE 1 END, p.position, p.id''').fetchall()
    return [dict(r) for r in rows]


def resolve(cur, article_id, state, actor='user'):
    """The owner answered on the device: keep or archived (dropped)."""
    rows = cur.execute("SELECT id, agent FROM archive_proposals WHERE article_id = ? AND state = 'open'",
                       (article_id,)).fetchall()
    for r in rows:
        cur.execute('UPDATE archive_proposals SET state = ?, resolved_at = ? WHERE id = ?', (state, store.now(), r['id']))
        events.emit(cur, 'archive.resolved', actor, article_id=article_id, subject=f'proposal:{r["id"]}',
                    audience=r['agent'], data={'state': state})


@audit.undoable('archive.propose')
def _undo_propose(cur, e):
    cur.execute("UPDATE archive_proposals SET state = 'withdrawn', resolved_at = ? WHERE id = ? AND state = 'open'",
                (store.now(), int(e['target_id'])))
    return {}


@audit.undoable('archive.replace')
def _undo_replace(cur, e):
    cur.execute("UPDATE archive_proposals SET state = 'withdrawn', resolved_at = ? WHERE agent = ? AND state = 'open'",
                (store.now(), e['target_id']))
    for pos, i in enumerate(e['before'] or []):
        cur.execute('''INSERT INTO archive_proposals (article_id, agent, reason, position, state, created_at)
                       VALUES (?, ?, ?, ?, 'open', ?)''', (i['id'], e['target_id'], i.get('reason') or '', pos, store.now()))
    return {}
