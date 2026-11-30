"""The service layer of the reading system ("agent-native").

Plain functions over the database for documents, annotations, collections,
cards, suggestions, events, agents and audit. Every surface — the REST API
(/api/agent/v1), MCP (/mcp), the device sync (/api/kobo/*) and the built-in
curator — calls these; none of them holds business logic of its own.

    pkm.init(db)                    migrations (additive, idempotent) — any process
    pkm.init_app(app, db, limiter)  + blueprints: REST, MCP, OAuth, /agents

See docs/AGENT-NATIVE.md.
"""

import hashlib

from . import store

_ready = False


def init(db):
    """Point the layer at the database and bring the schema up to date."""
    global _ready
    from . import schema
    store.set_db(db)
    schema.migrate(db)
    # modules that register undo handlers
    from . import annotations, cards, collections, documents, organise  # noqa: F401
    _ready = True


def client_ip():
    """The caller's address behind Cloudflare Tunnel + Caddy (remote_addr is
    the proxy's, which would put every caller in one rate-limit bucket)."""
    from flask import request
    return (request.headers.get('CF-Connecting-IP')
            or (request.headers.get('X-Forwarded-For') or '').split(',')[0].strip()
            or request.remote_addr or '-')


def bearer_key():
    from flask import request
    h = request.headers.get('Authorization', '')
    return 'tok:' + hashlib.sha256(h.encode()).hexdigest()[:16] if h else 'ip:' + client_ip()


def init_app(app, db, limiter=None):
    init(db)
    from . import admin, mcp, oauth, rest
    for bp in (rest.bp, mcp.bp, oauth.bp, admin.bp):
        app.register_blueprint(bp)
    if limiter is not None:
        for bp in (rest.bp, mcp.bp, oauth.bp):
            limiter.exempt(bp)  # the default limit keys on the proxy's address; these get their own
        limiter.limit('600 per minute', key_func=bearer_key)(rest.bp)
        limiter.limit('600 per minute', key_func=bearer_key)(mcp.bp)
        limiter.limit('30 per minute', key_func=client_ip)(app.view_functions['pkm_oauth.token'])
        limiter.limit('20 per minute', key_func=client_ip)(app.view_functions['pkm_oauth.revoke'])
        limiter.limit('10 per hour', key_func=client_ip)(app.view_functions['pkm_oauth.register'])
        limiter.limit('30 per minute', key_func=client_ip)(app.view_functions['pkm_oauth.authorize_post'])
