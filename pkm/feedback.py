"""Feedback from agents about this interface itself: what worked, what did
not, what is missing. It is the cheapest way to find out where the tools,
their descriptions or the etiquette mislead a model — the agent is the one
who knows. Stored as written, attributed, shown to the owner on /agents.
It changes nothing in the library and needs no scope beyond being connected.
"""

from . import store
from .store import Invalid

KINDS = ('works_well', 'problem', 'missing', 'confusing', 'idea')
PER_AGENT_PER_DAY = 50  # plenty for honest use; stops a loop filling the table


def give(principal, kind, message, tool=None, detail=None):
    principal.need('read')
    if kind not in KINDS:
        raise Invalid(f'kind must be one of: {", ".join(KINDS)}')
    message = store.text_arg(message, 'message', 2000, required=True)
    tool = store.text_arg(tool, 'tool', 64)
    detail = store.text_arg(detail, 'detail', 4000)
    with store.tx() as cur:
        day = store.now()[:10]
        n = cur.execute('SELECT COUNT(*) FROM agent_feedback WHERE agent = ? AND created_at >= ?',
                        (principal.id, day)).fetchone()[0]
        if n >= PER_AGENT_PER_DAY:
            raise Invalid(f'at most {PER_AGENT_PER_DAY} pieces of feedback a day; this one was not recorded')
        cur.execute('''INSERT INTO agent_feedback (agent, via, kind, tool, message, detail, created_at)
                       VALUES (?, ?, ?, ?, ?, ?, ?)''',
                    (principal.id, principal.via, kind, tool or None, message, detail or None, store.now()))
        fid = cur.lastrowid
    return {'ok': True, 'id': fid, 'recorded': 'The owner will see this on their agents page. Thank you.'}


def recent(limit=100, open_only=False):
    with store.read() as cur:
        where = 'WHERE resolved_at IS NULL' if open_only else ''
        cur.execute(f'''SELECT id, agent, via, kind, tool, message, detail, created_at, resolved_at
                        FROM agent_feedback {where} ORDER BY id DESC LIMIT ?''', (int(limit),))
        return [dict(r) for r in cur.fetchall()]


def resolve(actor, fid):
    """The owner has dealt with it (or read it): take it off the open list."""
    if not actor.is_owner:
        raise store.Forbidden('only the owner can do that')
    with store.tx() as cur:
        cur.execute('UPDATE agent_feedback SET resolved_at = ? WHERE id = ? AND resolved_at IS NULL',
                    (store.now(), int(fid)))
    return {'ok': True}
