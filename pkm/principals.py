"""Who is acting. Every request to the service layer carries a Principal: the
owner (`user`), the e-reader (`kobo`), the built-in curator (`curator`), the
old shared agent token (`legacy`), or a named agent with its own token or
OAuth grant. Tokens are stored only as sha256 hashes.

Scopes (an agent holds a subset; the owner holds all of them):

    read             see the library, annotations, collections, feed, events
    documents:write  add documents, edit their title/author/metadata, expiry
    notes:write      add notes anchored to passages, reply to annotations
    organise         collections, reading suggestions, archive proposals
    feed:write       cards on the home screen
"""

import hashlib
import hmac
import re
import secrets
from dataclasses import dataclass, field

from . import store
from .store import Forbidden, Invalid, NotFound, InsufficientScope

SCOPES = ('read', 'documents:write', 'notes:write', 'organise', 'feed:write')
SCOPE_HELP = {
    'read': 'Read your library, annotations, collections, home-screen feed and activity',
    'documents:write': 'Send you documents and edit their titles and details',
    'notes:write': 'Write notes on passages and reply to your highlights',
    'organise': 'Make collections, suggest what to read next, propose archiving',
    'feed:write': 'Put cards on your e-reader home screen',
}

# Principals that always exist. The legacy row stands for the AGENT_TOKEN that
# predates this layer (GrokBot): it keeps exactly what that token could do.
BUILTIN = {
    'user': ('You', 'owner', SCOPES),
    'kobo': ('E-reader', 'device', ()),
    'curator': ('Curator', 'builtin', ('read', 'organise', 'feed:write')),
    'legacy': ('Agent token (legacy)', 'token', ('read', 'organise')),
    'system': ('System', 'builtin', ()),
}
RESERVED = set(BUILTIN) | {'owner', 'admin', 'device', 'me'}


@dataclass
class Principal:
    id: str
    name: str
    kind: str                       # owner | device | builtin | token | oauth
    scopes: frozenset = field(default_factory=frozenset)
    via: str = 'internal'           # rest | mcp | legacy | device | internal | system

    @property
    def is_owner(self):
        return self.kind == 'owner'

    @property
    def is_agent(self):
        return self.kind in ('builtin', 'token', 'oauth')

    def need(self, scope):
        if scope not in self.scopes:
            raise InsufficientScope(scope)


def hash_token(token):
    return hashlib.sha256(token.encode()).hexdigest()


def ensure_builtin(cur):
    now = store.now()
    for pid, (name, kind, scopes) in BUILTIN.items():
        cur.execute('''INSERT OR IGNORE INTO agents (id, name, kind, scopes, created_at)
                       VALUES (?, ?, ?, ?, ?)''', (pid, name, kind, ' '.join(scopes), now))


def _from_row(r, via='internal'):
    scopes = frozenset(s for s in (r['scopes'] or '').split() if s in SCOPES)
    if r['kind'] == 'owner':
        scopes = frozenset(SCOPES)
    return Principal(r['id'], r['name'], r['kind'], scopes, via)


def get(pid, via='internal'):
    with store.read() as cur:
        r = cur.execute('SELECT * FROM agents WHERE id = ?', (pid,)).fetchone()
    if not r:
        raise NotFound(f'no agent {pid!r}')
    return _from_row(r, via)


def owner(via='internal'):
    return get('user', via)


def device(via='device'):
    return get('kobo', via)


def curator():
    return get('curator', 'internal')


def system():
    return get('system', 'system')


def _touch(pid):
    try:
        with store.tx() as cur:
            cur.execute('UPDATE agents SET last_seen_at = ? WHERE id = ?', (store.now(), pid))
    except Exception:
        pass  # a busy database must not fail the request over a timestamp


def authenticate_token(token, via):
    """Bearer token -> Principal, or None. Named agent tokens and the legacy
    AGENT_TOKEN. (OAuth access tokens are checked by pkm.oauth, which knows
    the audience.)"""
    if not token:
        return None
    with store.read() as cur:
        r = cur.execute('SELECT * FROM agents WHERE token_hash = ? AND kind = ?',
                        (hash_token(token), 'token')).fetchone()
    if r is None:
        import agent_api
        legacy = agent_api.agent_token()
        if legacy and hmac.compare_digest(token, legacy):
            with store.read() as cur:
                r = cur.execute("SELECT * FROM agents WHERE id = 'legacy'").fetchone()
            via = 'legacy' if via == 'legacy' else via
    if r is None or r['revoked_at']:
        return None
    _touch(r['id'])
    return _from_row(r, via)


# ------------------------------------------------------------------ owner-only management

def _slug(name):
    return re.sub(r'[^a-z0-9]+', '-', (name or '').lower()).strip('-')[:32]


def _clean_scopes(scopes):
    if isinstance(scopes, str):
        scopes = scopes.split()
    out = [s for s in SCOPES if s in set(scopes or ())]
    unknown = set(scopes or ()) - set(SCOPES)
    if unknown:
        raise Invalid(f'unknown scope(s): {", ".join(sorted(unknown))}')
    return out


def _owner_only(actor):
    if not actor.is_owner:
        raise Forbidden('only the owner can manage agents and their access')


def new_agent_id(cur, name):
    base = _slug(name) or 'agent'
    if base in RESERVED:
        base = base + '-agent'
    pid, n = base, 2
    while cur.execute('SELECT 1 FROM agents WHERE id = ?', (pid,)).fetchone():
        pid, n = f'{base}-{n}', n + 1
    return pid


def create_token_agent(actor, name, scopes):
    """A named agent with a bearer token. The raw token is returned once."""
    _owner_only(actor)
    name = store.text_arg(name, 'name', 60, required=True)
    scopes = _clean_scopes(scopes)
    token = 'pkm_' + secrets.token_urlsafe(32)
    with store.tx() as cur:
        pid = new_agent_id(cur, name)
        cur.execute('''INSERT INTO agents (id, name, kind, token_hash, token_hint, scopes, created_at)
                       VALUES (?, ?, 'token', ?, ?, ?, ?)''',
                    (pid, name, hash_token(token), token[-4:], ' '.join(scopes), store.now()))
        from . import events
        events.emit(cur, 'agent.created', actor.id, subject=f'agent:{pid}', data={'name': name, 'scopes': scopes})
    return {'id': pid, 'name': name, 'scopes': scopes, 'token': token}


def set_scopes(actor, pid, scopes):
    _owner_only(actor)
    scopes = _clean_scopes(scopes)
    with store.tx() as cur:
        r = cur.execute('SELECT kind FROM agents WHERE id = ?', (pid,)).fetchone()
        if not r:
            raise NotFound(f'no agent {pid!r}')
        if r['kind'] not in ('token', 'oauth', 'builtin') or pid == 'system':
            raise Forbidden(f'{pid} has fixed access')
        cur.execute('UPDATE agents SET scopes = ? WHERE id = ?', (' '.join(scopes), pid))
        if r['kind'] == 'oauth':  # outstanding tokens may not exceed the agent's grant
            for t in cur.execute('SELECT token_hash, scopes FROM oauth_tokens WHERE agent_id = ? AND revoked_at IS NULL',
                                 (pid,)).fetchall():
                keep = ' '.join(s for s in (t['scopes'] or '').split() if s in scopes)
                cur.execute('UPDATE oauth_tokens SET scopes = ? WHERE token_hash = ?', (keep, t['token_hash']))
    return scopes


def revoke(actor, pid):
    _owner_only(actor)
    if pid in ('user', 'kobo', 'system'):
        raise Forbidden(f'{pid} cannot be revoked')
    now = store.now()
    with store.tx() as cur:
        if not cur.execute('SELECT 1 FROM agents WHERE id = ?', (pid,)).fetchone():
            raise NotFound(f'no agent {pid!r}')
        cur.execute('UPDATE agents SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL', (now, pid))
        cur.execute('UPDATE oauth_tokens SET revoked_at = ? WHERE agent_id = ? AND revoked_at IS NULL', (now, pid))
        from . import events
        events.emit(cur, 'agent.revoked', actor.id, subject=f'agent:{pid}')


def restore(actor, pid):
    """Un-revoke (a token agent's old token works again; OAuth clients sign in again)."""
    _owner_only(actor)
    with store.tx() as cur:
        cur.execute('UPDATE agents SET revoked_at = NULL WHERE id = ?', (pid,))


def is_active(pid):
    with store.read() as cur:
        r = cur.execute('SELECT revoked_at FROM agents WHERE id = ?', (pid,)).fetchone()
    return bool(r) and not r['revoked_at']


def list_all():
    with store.read() as cur:
        rows = cur.execute('SELECT * FROM agents ORDER BY created_at, id').fetchall()
    out = []
    for r in rows:
        d = {k: r[k] for k in ('id', 'name', 'kind', 'token_hint', 'client_id', 'created_at', 'last_seen_at', 'revoked_at')}
        d['scopes'] = list(SCOPES) if r['kind'] == 'owner' else (r['scopes'] or '').split()
        out.append(d)
    return out


def names():
    with store.read() as cur:
        return {r['id']: r['name'] for r in cur.execute('SELECT id, name FROM agents').fetchall()}
