"""Audit and undo. Every agent mutation is written here in the same
transaction as the change itself: who, through what (rest / mcp / legacy /
internal / system), which service action, on what, and a compact before /
after. The owner can undo any entry from /agents; an undo is itself recorded
(as an event) and is never undone again by accident.

Each action that can be undone registers an inverse in UNDO below. Undo
restores the recorded "before" state; it never hard-deletes: undoing a
document an agent added archives it, undoing a card or note removes it from
view (soft).
"""

from . import store
from .store import Forbidden, NotFound, Invalid

UNDO = {}  # action -> fn(cur, entry) ; filled in by the modules that own the actions


def undoable(action):
    def deco(fn):
        UNDO[action] = fn
        return fn
    return deco


def record(cur, principal, action, target_type, target_id, before=None, after=None, event_id=None):
    """Called by service functions after they mutate. The owner's and the
    device's own actions are not audited (they are the source of truth)."""
    if not principal.is_agent:
        return None
    cur.execute('''INSERT INTO audit (ts, actor, via, action, target_type, target_id, before, after, event_id)
                   VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)''',
                (store.now(), principal.id, principal.via, action, target_type, str(target_id),
                 store.dumps(before), store.dumps(after), event_id))
    return cur.lastrowid


def _entry(r):
    return {'id': r['id'], 'ts': r['ts'], 'actor': r['actor'], 'via': r['via'], 'action': r['action'],
            'target_type': r['target_type'], 'target_id': r['target_id'],
            'before': store.loads(r['before']), 'after': store.loads(r['after']),
            'undone_at': r['undone_at'], 'undone_by': r['undone_by'], 'can_undo': r['action'] in UNDO}


def recent(actor=None, limit=50):
    with store.read() as cur:
        if actor:
            rows = cur.execute('SELECT * FROM audit WHERE actor = ? ORDER BY id DESC LIMIT ?', (actor, limit)).fetchall()
        else:
            rows = cur.execute('SELECT * FROM audit ORDER BY id DESC LIMIT ?', (limit,)).fetchall()
    return [_entry(r) for r in rows]


def undo(principal, audit_id):
    if not principal.is_owner:
        raise Forbidden('only the owner can undo')
    from . import events
    with store.tx() as cur:
        r = cur.execute('SELECT * FROM audit WHERE id = ?', (audit_id,)).fetchone()
        if not r:
            raise NotFound(f'no audit entry {audit_id}')
        if r['undone_at']:
            raise Invalid('already undone')
        fn = UNDO.get(r['action'])
        if not fn:
            raise Invalid(f'{r["action"]} cannot be undone')
        entry = _entry(r)
        result = fn(cur, entry) or {}
        cur.execute('UPDATE audit SET undone_at = ?, undone_by = ? WHERE id = ?', (store.now(), principal.id, audit_id))
        events.emit(cur, 'audit.undone', principal.id, subject=f'{r["target_type"]}:{r["target_id"]}',
                    audience=r['actor'], data={'audit_id': audit_id, 'action': r['action'], **result})
    return {'undone': audit_id, 'action': r['action'], **result}
