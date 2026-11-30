"""OAuth 2.1 authorization server + protected-resource metadata, so remote
MCP clients (Claude.ai custom connectors, Claude Code, …) can connect with the
owner's consent instead of a pasted token.

Written against the MCP authorization spec (revision 2026-07-28, which also
covers clients on 2025-06-18 / 2025-11-25) and Claude's connector auth docs:

    GET  /.well-known/oauth-protected-resource[/mcp]   RFC 9728
    GET  /.well-known/oauth-authorization-server       RFC 8414
    POST /oauth/register                               RFC 7591 DCR (public clients)
    GET  /oauth/authorize   consent page (flask-login session required)
    POST /oauth/authorize   the owner's answer (CSRF token)
    POST /oauth/token       authorization_code (+PKCE S256) | refresh_token (rotating)
    POST /oauth/revoke      RFC 7009

Clients identify themselves by DCR or by a Client ID Metadata Document (an
https URL as client_id, fetched and validated here). Every token is bound to
the resource it was issued for (RFC 8707); /mcp accepts only tokens for
itself. Codes and tokens are stored as sha256 hashes. Each client the owner
approves acts as an `agents` row (kind oauth) with the scopes granted.
"""

import base64
import hashlib
import hmac
import logging
import secrets
import time
from datetime import timedelta
from urllib.parse import urlencode, urlparse

from flask import Blueprint, jsonify, redirect, render_template_string, request, session, url_for
from flask_login import current_user

from . import events, principals, store
from .principals import SCOPES, SCOPE_HELP, hash_token

logger = logging.getLogger(__name__)
bp = Blueprint('pkm_oauth', __name__)

ACCESS_TTL = timedelta(hours=1)
REFRESH_TTL = timedelta(days=60)
CODE_TTL = timedelta(minutes=5)
CIMD_TTL = timedelta(hours=24)
ACCESS_PREFIX, REFRESH_PREFIX = 'pkat_', 'pkrt_'


def base_url():
    from config import Config
    return (Config.BASE_URL or request.host_url).rstrip('/')


def issuer():
    return base_url()


def mcp_resource():
    return base_url() + '/mcp'


def prm_url():
    return base_url() + '/.well-known/oauth-protected-resource/mcp'


def _canon_resource(r):
    """Scheme/host are case-insensitive; a trailing slash is ignored."""
    if not r:
        return None
    u = urlparse(r.strip())
    if not u.scheme or not u.netloc or u.fragment:
        return '!invalid'
    return f'{u.scheme.lower()}://{u.netloc.lower()}{u.path.rstrip("/")}'


def resource_ok(r):
    c = _canon_resource(r)
    return c in (_canon_resource(mcp_resource()), _canon_resource(base_url()))


# ------------------------------------------------------------------ metadata

@bp.route('/.well-known/oauth-protected-resource', methods=['GET'])
@bp.route('/.well-known/oauth-protected-resource/mcp', methods=['GET'])
def protected_resource():
    resp = jsonify({
        'resource': mcp_resource(),
        'authorization_servers': [issuer()],
        'scopes_supported': list(SCOPES),
        'bearer_methods_supported': ['header'],
        'resource_name': 'Reading library',
    })
    resp.headers['Cache-Control'] = 'public, max-age=3600'
    return resp


@bp.route('/.well-known/oauth-authorization-server', methods=['GET'])
def authorization_server():
    b = base_url()
    resp = jsonify({
        'issuer': issuer(),
        'authorization_endpoint': b + '/oauth/authorize',
        'token_endpoint': b + '/oauth/token',
        'registration_endpoint': b + '/oauth/register',
        'revocation_endpoint': b + '/oauth/revoke',
        'response_types_supported': ['code'],
        'response_modes_supported': ['query'],
        'grant_types_supported': ['authorization_code', 'refresh_token'],
        'code_challenge_methods_supported': ['S256'],
        'token_endpoint_auth_methods_supported': ['none'],
        'revocation_endpoint_auth_methods_supported': ['none'],
        'scopes_supported': list(SCOPES),
        'client_id_metadata_document_supported': True,
        'authorization_response_iss_parameter_supported': True,
    })
    resp.headers['Cache-Control'] = 'public, max-age=3600'
    return resp


# ------------------------------------------------------------------ clients

def _redirect_ok(uri):
    u = urlparse(uri or '')
    if u.fragment or not u.scheme or not u.netloc:
        return False
    if u.scheme == 'https':
        return True
    return u.scheme == 'http' and u.hostname in ('localhost', '127.0.0.1', '::1')


def _redirect_matches(given, registered):
    """Exact match, except loopback redirects match on any port (RFC 8252
    §7.3; Claude Code uses an ephemeral port on localhost or 127.0.0.1)."""
    if given in registered:
        return True
    g = urlparse(given)
    if g.scheme != 'http' or g.hostname not in ('localhost', '127.0.0.1', '::1'):
        return False
    for r in registered:
        u = urlparse(r)
        if u.scheme == 'http' and u.hostname == g.hostname and u.path == g.path and u.query == g.query:
            return True
    return False


def _oauth_error(error, description, status=400):
    resp = jsonify({'error': error, 'error_description': description})
    resp.status_code = status
    resp.headers['Cache-Control'] = 'no-store'
    return resp


@bp.route('/oauth/register', methods=['POST'])
def register():
    body = request.get_json(silent=True)
    if not isinstance(body, dict):
        return _oauth_error('invalid_client_metadata', 'JSON body required')
    uris = body.get('redirect_uris')
    if not isinstance(uris, list) or not uris or len(uris) > 10 or not all(isinstance(u, str) and _redirect_ok(u) for u in uris):
        return _oauth_error('invalid_redirect_uri', 'redirect_uris: 1-10 https URLs or http loopback URLs')
    name = str(body.get('client_name') or 'Unnamed client')[:80]
    grant_types = body.get('grant_types') or ['authorization_code', 'refresh_token']
    if not set(grant_types) <= {'authorization_code', 'refresh_token'}:
        return _oauth_error('invalid_client_metadata', 'only authorization_code and refresh_token grants')
    client_id = 'dcr_' + secrets.token_urlsafe(18)
    meta = {k: body.get(k) for k in ('client_uri', 'logo_uri', 'software_id', 'software_version', 'application_type')
            if isinstance(body.get(k), str)}
    with store.tx() as cur:
        cur.execute('''INSERT INTO oauth_clients (client_id, name, kind, redirect_uris, meta, created_at)
                       VALUES (?, ?, 'dcr', ?, ?, ?)''', (client_id, name, store.dumps(uris), store.dumps(meta), store.now()))
    logger.info(f'oauth: registered client {client_id} ({name})')
    resp = jsonify({'client_id': client_id, 'client_id_issued_at': int(time.time()), 'client_name': name,
                    'redirect_uris': uris, 'grant_types': ['authorization_code', 'refresh_token'],
                    'response_types': ['code'], 'token_endpoint_auth_method': 'none', **meta})
    resp.status_code = 201
    resp.headers['Cache-Control'] = 'no-store'
    return resp


def _is_cimd(client_id):
    u = urlparse(client_id or '')
    return u.scheme == 'https' and bool(u.netloc) and u.path not in ('', '/')


def _fetch_cimd(client_id):
    """Client ID Metadata Document: fetch, check client_id == URL exactly,
    require client_name and redirect_uris. Cached for a day."""
    from . import ingest
    import json
    _, _, data = ingest.safe_get(client_id, max_bytes=64 * 1024, timeout=5, accept='application/json')
    doc = json.loads(data.decode('utf-8'))
    if not isinstance(doc, dict) or doc.get('client_id') != client_id:
        raise ValueError('client_id in the document does not match its URL')
    uris = doc.get('redirect_uris')
    if not isinstance(uris, list) or not uris or not all(isinstance(u, str) and _redirect_ok(u) for u in uris):
        raise ValueError('redirect_uris missing or invalid')
    if doc.get('token_endpoint_auth_method') not in (None, 'none'):
        raise ValueError('only public clients (token_endpoint_auth_method "none") are supported')
    return str(doc.get('client_name') or urlparse(client_id).netloc)[:80], uris, \
        {k: doc.get(k) for k in ('client_uri', 'logo_uri') if isinstance(doc.get(k), str)}


def get_client(client_id):
    """-> dict(client_id, name, kind, redirect_uris, agent_id) or None."""
    if not client_id or len(client_id) > 512:
        return None
    with store.read() as cur:
        r = cur.execute('SELECT * FROM oauth_clients WHERE client_id = ?', (client_id,)).fetchone()
    fresh = r and (r['kind'] != 'cimd' or (r['fetched_at'] or '') >= store.iso(store.now_dt() - CIMD_TTL))
    if r is None and not _is_cimd(client_id):
        return None
    if not fresh and _is_cimd(client_id):
        try:
            name, uris, meta = _fetch_cimd(client_id)
        except Exception as e:
            logger.warning(f'oauth: client metadata document {client_id} unusable: {e}')
            return None
        with store.tx() as cur:
            cur.execute('''INSERT INTO oauth_clients (client_id, name, kind, redirect_uris, meta, created_at, fetched_at)
                           VALUES (?, ?, 'cimd', ?, ?, ?, ?)
                           ON CONFLICT(client_id) DO UPDATE SET name = excluded.name, redirect_uris = excluded.redirect_uris,
                               meta = excluded.meta, fetched_at = excluded.fetched_at''',
                        (client_id, name, store.dumps(uris), store.dumps(meta), store.now(), store.now()))
            r = cur.execute('SELECT * FROM oauth_clients WHERE client_id = ?', (client_id,)).fetchone()
    return {'client_id': r['client_id'], 'name': r['name'], 'kind': r['kind'],
            'redirect_uris': store.loads(r['redirect_uris'], []), 'agent_id': r['agent_id'],
            'meta': store.loads(r['meta'], {}) or {}}


# ------------------------------------------------------------------ authorize

_CONSENT = '''<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Connect {{ client.name }}</title>
<body style="font:16px/1.5 system-ui;max-width:560px;margin:40px auto;padding:0 16px">
{% if error %}<h1>Cannot connect</h1><p>{{ error }}</p>{% else %}
<h1>Connect {{ client.name }}?</h1>
<p><b>{{ client.name }}</b> wants to act as an agent in your reading library.</p>
<p style="color:#555;font-size:14px">Client: <code>{{ client.client_id }}</code><br>
It will send you back to <b>{{ redirect_host }}</b>{% if loopback %} — a program on your own computer.
Only continue if you just started this from a tool you trust{% endif %}.</p>
<form method="post" action="{{ url_for('pkm_oauth.authorize_post') }}">
<input type="hidden" name="csrf" value="{{ csrf }}"><input type="hidden" name="req" value="{{ req }}">
<p>Allow it to:</p>
{% for s in scopes %}<label style="display:block;margin:6px 0"><input type="checkbox" name="scope" value="{{ s }}" checked>
{{ help[s] }}</label>{% endfor %}
<p style="margin-top:18px">It will act as
{% if existing %}<b>{{ existing.name }}</b> (<code>{{ existing.id }}</code>, connected before).
<label style="display:block;font-size:14px"><input type="checkbox" name="separate" value="1"> connect as a separate new agent instead</label>
{% else %}a new agent named <input name="agent_name" value="{{ client.name }}" maxlength="60">{% endif %}</p>
<p style="color:#555;font-size:14px">Everything it does is logged under its name and can be undone from
<a href="{{ url_for('pkm_admin.agents_page') }}">Agents</a>, where you can also disconnect it.
It can never delete anything, archive a document you saved, or change your own highlights and notes.</p>
<button name="decision" value="allow" style="font-size:16px;padding:8px 18px">Allow</button>
<button name="decision" value="deny" style="font-size:16px;padding:8px 18px">Deny</button>
</form>{% endif %}</body>'''


def _error_page(msg, status=400):
    return render_template_string(_CONSENT, error=msg, client={'name': 'client'}), status


def _redirect_with(uri, params):
    sep = '&' if urlparse(uri).query else '?'
    return redirect(uri + sep + urlencode({k: v for k, v in params.items() if v is not None}), code=302)


def _validate_request(args):
    """-> (client, request dict) or raises (msg, redirect-able?)."""
    client = get_client(args.get('client_id'))
    if not client:
        return None, None, 'Unknown client. It must register first or use a client metadata document.'
    ru = args.get('redirect_uri')
    if not ru or not _redirect_matches(ru, client['redirect_uris']):
        return client, None, 'The redirect address does not match what the client registered.'
    req = {'client_id': client['client_id'], 'redirect_uri': ru, 'state': args.get('state'),
           'challenge': args.get('code_challenge'), 'method': args.get('code_challenge_method'),
           'resource': args.get('resource') or mcp_resource(), 'scope': args.get('scope') or ' '.join(SCOPES)}
    if args.get('response_type') != 'code':
        req['error'] = ('unsupported_response_type', 'response_type must be code')
    elif not req['challenge'] or req['method'] != 'S256':
        req['error'] = ('invalid_request', 'PKCE with code_challenge_method=S256 is required')
    elif not resource_ok(req['resource']):
        req['error'] = ('invalid_target', 'unknown resource')
    else:
        asked = [s for s in req['scope'].split() if s in SCOPES]
        if not asked:
            req['error'] = ('invalid_scope', 'none of the requested scopes exist here')
        req['scopes'] = asked
    return client, req, None


@bp.route('/oauth/authorize', methods=['GET'])
def authorize():
    client, req, err = _validate_request(request.args)
    if err:
        return _error_page(err)
    if req.get('error'):
        code, desc = req['error']
        return _redirect_with(req['redirect_uri'], {'error': code, 'error_description': desc,
                                                    'state': req['state'], 'iss': issuer()})
    if not current_user.is_authenticated:
        return redirect(url_for('login', next=request.full_path))
    nonce = secrets.token_urlsafe(16)
    pending = session.get('pkm_oauth', {})
    pending = {k: v for k, v in pending.items() if v.get('t', 0) > time.time() - 900}
    pending[nonce] = dict(req, t=time.time())
    session['pkm_oauth'] = pending
    session.setdefault('pkm_csrf', secrets.token_urlsafe(24))
    existing = None
    with store.read() as cur:
        aid = client['agent_id']
        if not aid:
            slug = principals._slug(client['name'])
            r = cur.execute("SELECT * FROM agents WHERE kind = 'oauth' AND revoked_at IS NULL AND (id = ? OR name = ?) "
                            'ORDER BY created_at DESC LIMIT 1', (slug, client['name'])).fetchone()
        else:
            r = cur.execute('SELECT * FROM agents WHERE id = ? AND revoked_at IS NULL', (aid,)).fetchone()
        if r:
            existing = {'id': r['id'], 'name': r['name']}
    u = urlparse(req['redirect_uri'])
    resp = render_template_string(_CONSENT, error=None, client=client, redirect_host=u.hostname,
                                  loopback=u.hostname in ('localhost', '127.0.0.1', '::1'), csrf=session['pkm_csrf'],
                                  req=nonce, scopes=req['scopes'], help=SCOPE_HELP, existing=existing)
    return resp


@bp.route('/oauth/authorize', methods=['POST'])
def authorize_post():
    if not current_user.is_authenticated:
        return _error_page('Sign in first.', 401)
    if not hmac.compare_digest(request.form.get('csrf', ''), session.get('pkm_csrf', '-')):
        return _error_page('This form expired. Start the connection again.', 400)
    pending = session.get('pkm_oauth', {})
    req = pending.pop(request.form.get('req', ''), None)
    session['pkm_oauth'] = pending
    if not req or req.get('t', 0) < time.time() - 900:
        return _error_page('This request expired. Start the connection again.', 400)
    client = get_client(req['client_id'])
    if not client:
        return _error_page('Unknown client.')
    if request.form.get('decision') != 'allow':
        return _redirect_with(req['redirect_uri'], {'error': 'access_denied', 'state': req['state'], 'iss': issuer()})
    granted = [s for s in request.form.getlist('scope') if s in req['scopes']]
    if not granted:
        return _redirect_with(req['redirect_uri'], {'error': 'access_denied', 'error_description': 'no scopes granted',
                                                    'state': req['state'], 'iss': issuer()})
    now = store.now()
    with store.tx() as cur:
        agent_id = None
        if not request.form.get('separate'):
            aid = client['agent_id']
            if aid:
                r = cur.execute('SELECT id FROM agents WHERE id = ? AND revoked_at IS NULL', (aid,)).fetchone()
            else:
                r = cur.execute("SELECT id FROM agents WHERE kind = 'oauth' AND revoked_at IS NULL AND (id = ? OR name = ?) "
                                'ORDER BY created_at DESC LIMIT 1',
                                (principals._slug(client['name']), client['name'])).fetchone()
            agent_id = r['id'] if r else None
        if agent_id:
            cur.execute('UPDATE agents SET scopes = ?, client_id = ? WHERE id = ?', (' '.join(granted), client['client_id'], agent_id))
        else:
            name = (request.form.get('agent_name') or client['name'] or 'Agent').strip()[:60] or 'Agent'
            agent_id = principals.new_agent_id(cur, name)
            cur.execute('''INSERT INTO agents (id, name, kind, scopes, client_id, meta, created_at)
                           VALUES (?, ?, 'oauth', ?, ?, ?, ?)''',
                        (agent_id, name, ' '.join(granted), client['client_id'],
                         store.dumps({'client_name': client['name']}), now))
            events.emit(cur, 'agent.created', 'user', subject=f'agent:{agent_id}',
                        data={'name': name, 'scopes': granted, 'client': client['name']})
        cur.execute('UPDATE oauth_clients SET agent_id = ? WHERE client_id = ?', (agent_id, client['client_id']))
        code = secrets.token_urlsafe(32)
        cur.execute('''INSERT INTO oauth_codes (code_hash, client_id, agent_id, redirect_uri, challenge, scopes, resource, expires_at)
                       VALUES (?, ?, ?, ?, ?, ?, ?, ?)''',
                    (hash_token(code), client['client_id'], agent_id, req['redirect_uri'], req['challenge'],
                     ' '.join(granted), req['resource'], store.iso(store.now_dt() + CODE_TTL)))
    logger.info(f'oauth: {client["name"]} authorised as {agent_id} ({" ".join(granted)})')
    return _redirect_with(req['redirect_uri'], {'code': code, 'state': req['state'], 'iss': issuer()})


# ------------------------------------------------------------------ token

def _form():
    if request.mimetype == 'application/json':
        return request.get_json(silent=True) or {}
    return request.form


def _pkce_ok(verifier, challenge):
    if not verifier or not 43 <= len(verifier) <= 128:
        return False
    if any(c not in 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~' for c in verifier):
        return False
    digest = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).rstrip(b'=').decode()
    return hmac.compare_digest(digest, challenge or '')


def _issue(cur, agent_id, client_id, scopes, resource, family=None):
    access = ACCESS_PREFIX + secrets.token_urlsafe(32)
    refresh = REFRESH_PREFIX + secrets.token_urlsafe(32)
    family = family or secrets.token_hex(8)
    now = store.now_dt()
    for tok, kind, ttl in ((access, 'access', ACCESS_TTL), (refresh, 'refresh', REFRESH_TTL)):
        cur.execute('''INSERT INTO oauth_tokens (token_hash, kind, agent_id, client_id, scopes, resource, family,
                                                 created_at, expires_at)
                       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)''',
                    (hash_token(tok), kind, agent_id, client_id, scopes, resource, family, store.iso(now), store.iso(now + ttl)))
    resp = jsonify({'access_token': access, 'token_type': 'Bearer', 'expires_in': int(ACCESS_TTL.total_seconds()),
                    'refresh_token': refresh, 'scope': scopes})
    resp.headers['Cache-Control'] = 'no-store'
    resp.headers['Pragma'] = 'no-cache'
    return resp


@bp.route('/oauth/token', methods=['POST'])
def token():
    f = _form()
    grant = f.get('grant_type')
    client_id = f.get('client_id')
    now = store.now()
    if grant == 'authorization_code':
        code = f.get('code') or ''
        with store.tx() as cur:
            r = cur.execute('SELECT * FROM oauth_codes WHERE code_hash = ?', (hash_token(code),)).fetchone()
            if not r:
                return _oauth_error('invalid_grant', 'unknown code')
            if r['used_at']:
                # a replayed code: revoke whatever it produced
                cur.execute('UPDATE oauth_tokens SET revoked_at = ? WHERE family = ? AND revoked_at IS NULL',
                            (now, r['code_hash'][:16]))
                return _oauth_error('invalid_grant', 'code already used')
            cur.execute('UPDATE oauth_codes SET used_at = ? WHERE code_hash = ?', (now, r['code_hash']))
            if r['expires_at'] < now:
                return _oauth_error('invalid_grant', 'code expired')
            if client_id != r['client_id']:
                return _oauth_error('invalid_grant', 'code was issued to another client')
            if f.get('redirect_uri') != r['redirect_uri']:
                return _oauth_error('invalid_grant', 'redirect_uri does not match')
            if not _pkce_ok(f.get('code_verifier'), r['challenge']):
                return _oauth_error('invalid_grant', 'PKCE verification failed')
            resource = f.get('resource') or r['resource']
            if _canon_resource(resource) != _canon_resource(r['resource']):
                return _oauth_error('invalid_target', 'resource does not match the authorization request')
            if not principals.is_active(r['agent_id']):
                return _oauth_error('invalid_grant', 'this agent has been disconnected')
            return _issue(cur, r['agent_id'], r['client_id'], r['scopes'], r['resource'], family=r['code_hash'][:16])
    if grant == 'refresh_token':
        rt = f.get('refresh_token') or ''
        with store.tx() as cur:
            r = cur.execute("SELECT * FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh'",
                            (hash_token(rt),)).fetchone()
            if not r or r['revoked_at'] or r['expires_at'] < now:
                return _oauth_error('invalid_grant', 'refresh token is not valid')
            if client_id and client_id != r['client_id']:
                return _oauth_error('invalid_grant', 'refresh token was issued to another client')
            if r['used_at']:
                # reuse of a rotated refresh token: the chain is compromised
                cur.execute('UPDATE oauth_tokens SET revoked_at = ? WHERE family = ? AND revoked_at IS NULL',
                            (now, r['family']))
                logger.warning(f'oauth: refresh token reuse for {r["agent_id"]}; family revoked')
                return _oauth_error('invalid_grant', 'refresh token already used')
            if not principals.is_active(r['agent_id']):
                return _oauth_error('invalid_grant', 'this agent has been disconnected')
            if f.get('resource') and _canon_resource(f.get('resource')) != _canon_resource(r['resource']):
                return _oauth_error('invalid_target', 'resource does not match the grant')
            scopes = r['scopes'].split()
            if f.get('scope'):
                want = f.get('scope').split()
                if not set(want) <= set(scopes):
                    return _oauth_error('invalid_scope', 'cannot widen scopes on refresh')
                scopes = want
            cur.execute('UPDATE oauth_tokens SET used_at = ? WHERE token_hash = ?', (now, r['token_hash']))
            return _issue(cur, r['agent_id'], r['client_id'], ' '.join(scopes), r['resource'], family=r['family'])
    return _oauth_error('unsupported_grant_type', 'grant_type must be authorization_code or refresh_token')


@bp.route('/oauth/revoke', methods=['POST'])
def revoke():
    tok = _form().get('token') or ''
    with store.tx() as cur:
        r = cur.execute('SELECT family FROM oauth_tokens WHERE token_hash = ?', (hash_token(tok),)).fetchone()
        if r:
            cur.execute('UPDATE oauth_tokens SET revoked_at = ? WHERE family = ? AND revoked_at IS NULL',
                        (store.now(), r['family']))
    resp = jsonify({})
    resp.headers['Cache-Control'] = 'no-store'
    return resp


# ------------------------------------------------------------------ the resource side

def verify_access(token_value, via='mcp'):
    """An OAuth access token -> Principal (scopes = the grant ∩ the agent's
    current scopes), or None. Only tokens issued for this server's MCP
    resource are accepted (RFC 8707 audience)."""
    if not token_value or not token_value.startswith(ACCESS_PREFIX):
        return None
    with store.read() as cur:
        r = cur.execute("SELECT * FROM oauth_tokens WHERE token_hash = ? AND kind = 'access'",
                        (hash_token(token_value),)).fetchone()
        if not r or r['revoked_at'] or r['expires_at'] < store.now():
            return None
        if not resource_ok(r['resource']):
            return None
        a = cur.execute('SELECT * FROM agents WHERE id = ?', (r['agent_id'],)).fetchone()
    if not a or a['revoked_at']:
        return None
    granted = set((r['scopes'] or '').split()) & set((a['scopes'] or '').split())
    principals._touch(a['id'])
    return principals.Principal(a['id'], a['name'], 'oauth', frozenset(s for s in granted if s in SCOPES), via)


def www_authenticate(error=None, scope=None, description=None):
    parts = [f'resource_metadata="{prm_url()}"']
    if error:
        parts.insert(0, f'error="{error}"')
    parts.append(f'scope="{scope or " ".join(SCOPES)}"')
    if description:
        parts.append(f'error_description="{description}"')
    return 'Bearer ' + ', '.join(parts)
