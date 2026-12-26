"""MCP over Streamable HTTP at /mcp, implemented directly in Flask: stateless
JSON-RPC over POST, one JSON response per request, no SSE (the Python SDK is
ASGI; this app is WSGI under gunicorn).

Dual-era, per the MCP spec revision 2026-07-28 ("Versioning: backward
compatibility with initialization-based versions"):

  * modern clients (2026-07-28): every request carries
    params._meta["io.modelcontextprotocol/protocolVersion"] and the
    MCP-Protocol-Version / Mcp-Method / Mcp-Name headers, which must match
    the body (else 400, -32020 HeaderMismatch). server/discover is served.
  * legacy clients (2025-03-26 … 2025-11-25): initialize, then requests with
    an MCP-Protocol-Version header. No Mcp-Session-Id is issued (allowed:
    sessions are optional), nothing is kept between requests.

GET / DELETE on /mcp: 405 (no standalone SSE stream, no sessions).
Notifications (no id): 202, no body. Origin: if present it must be this
server, claude.ai / claude.com, or one listed in MCP_ALLOWED_ORIGINS (403).
Auth: bearer — an OAuth access token issued for this resource, or a named
agent token. Missing/invalid -> 401 with WWW-Authenticate resource_metadata.
"""

import base64
import json
import logging
import os
from urllib.parse import urlparse

from flask import Blueprint, Response, jsonify, request

from . import oauth, tools
from .schema import SCHEMA_VERSION
from .store import InsufficientScope, PkmError
from .web import principal_for

logger = logging.getLogger(__name__)
bp = Blueprint('pkm_mcp', __name__)

MODERN = ('2026-07-28',)
LEGACY = ('2025-11-25', '2025-06-18', '2025-03-26')
SUPPORTED = MODERN + LEGACY
META_VERSION = 'io.modelcontextprotocol/protocolVersion'
SERVER_INFO = {'name': 'reading-library', 'title': 'Reading library', 'version': f'1.{SCHEMA_VERSION}.0'}

HEADER_MISMATCH = -32020
UNSUPPORTED_VERSION = -32022


def _origin_ok(origin):
    if not origin:
        return True
    allowed = {'https://claude.ai', 'https://claude.com', 'https://www.claude.ai'}
    b = urlparse(oauth.base_url())
    allowed.add(f'{b.scheme}://{b.netloc}')
    allowed |= {o.strip().rstrip('/') for o in os.environ.get('MCP_ALLOWED_ORIGINS', '').split(',') if o.strip()}
    return origin.rstrip('/') in allowed


def _rpc_error(id_, code, message, status=200, data=None):
    err = {'code': code, 'message': message}
    if data is not None:
        err['data'] = data
    body = {'jsonrpc': '2.0', 'error': err}
    if id_ is not None:
        body['id'] = id_
    resp = jsonify(body)
    resp.status_code = status
    return resp


def _result(id_, result, modern):
    if modern:
        result = dict(result, resultType='complete')
    return jsonify({'jsonrpc': '2.0', 'id': id_, 'result': result})


def _decode_header(v):
    if v and v.startswith('=?base64?') and v.endswith('?='):
        try:
            return base64.b64decode(v[9:-2]).decode('utf-8')
        except Exception:
            return None
    return v


def _unauthorized():
    resp = _rpc_error(None, -32001, 'authorization required', status=401)
    resp.headers['WWW-Authenticate'] = oauth.www_authenticate()
    return resp


@bp.route('/mcp', methods=['GET', 'DELETE'])
def not_offered():
    resp = Response(status=405)
    resp.headers['Allow'] = 'POST'
    return resp


@bp.route('/mcp', methods=['POST'])
def endpoint():
    if not _origin_ok(request.headers.get('Origin')):
        return _rpc_error(None, -32600, 'origin not allowed', status=403)
    principal = principal_for('mcp', allow_oauth=True)
    if principal is None:
        return _unauthorized()

    try:
        msg = json.loads(request.get_data(as_text=True) or 'null')
    except ValueError:
        return _rpc_error(None, -32700, 'parse error', status=400)
    if isinstance(msg, list):
        return _rpc_error(None, -32600, 'batches are not supported', status=400)
    if not isinstance(msg, dict) or msg.get('jsonrpc') != '2.0' or not isinstance(msg.get('method'), str):
        if isinstance(msg, dict) and ('result' in msg or 'error' in msg):
            return Response(status=202)  # a client response: nothing asked for it, accept and ignore
        return _rpc_error(None, -32600, 'invalid request', status=400)

    method, id_ = msg['method'], msg.get('id')
    params = msg.get('params') if isinstance(msg.get('params'), dict) else {}
    is_note = 'id' not in msg
    meta = params.get('_meta') if isinstance(params.get('_meta'), dict) else {}
    hdr_version = request.headers.get('MCP-Protocol-Version')
    modern = META_VERSION in meta

    if modern:
        version = meta.get(META_VERSION)
        if version not in MODERN:
            return _rpc_error(id_, UNSUPPORTED_VERSION, 'Unsupported protocol version', status=400,
                              data={'supported': list(SUPPORTED), 'requested': version})
        if hdr_version != version:
            return _rpc_error(id_, HEADER_MISMATCH, 'Header mismatch: MCP-Protocol-Version', status=400)
        if request.headers.get('Mcp-Method') != method:
            return _rpc_error(id_, HEADER_MISMATCH, 'Header mismatch: Mcp-Method', status=400)
        if method == 'tools/call' and _decode_header(request.headers.get('Mcp-Name')) != params.get('name'):
            return _rpc_error(id_, HEADER_MISMATCH, 'Header mismatch: Mcp-Name', status=400)
    elif method != 'initialize':
        if hdr_version and hdr_version not in LEGACY:
            if hdr_version in MODERN:
                return _rpc_error(id_, HEADER_MISMATCH, 'requests at 2026-07-28 must carry _meta', status=400)
            return _rpc_error(id_, UNSUPPORTED_VERSION, 'Unsupported protocol version', status=400,
                              data={'supported': list(SUPPORTED), 'requested': hdr_version})

    if is_note:
        return Response(status=202)

    try:
        if method == 'initialize':
            asked = params.get('protocolVersion')
            version = asked if asked in LEGACY else LEGACY[0]
            return _result(id_, {'protocolVersion': version, 'capabilities': {'tools': {'listChanged': False}},
                                 'serverInfo': SERVER_INFO, 'instructions': tools.INSTRUCTIONS}, False)
        if method == 'server/discover':
            return _result(id_, {'supportedVersions': list(SUPPORTED), 'capabilities': {'tools': {}},
                                 '_meta': {'io.modelcontextprotocol/serverInfo': SERVER_INFO},
                                 'instructions': tools.INSTRUCTIONS}, True)
        if method == 'ping':
            return _result(id_, {}, modern)
        if method == 'tools/list':
            return _result(id_, {'tools': [_tool_def(t) for t in tools.visible(principal)]}, modern)
        if method == 'tools/call':
            return _result(id_, _call(principal, params), modern)
    except Exception:
        logger.exception(f'mcp: {method} failed')
        return _rpc_error(id_, -32603, 'internal error')
    return _rpc_error(id_, -32601, f'method not found: {method}', status=404 if modern else 200)


def _tool_def(t):
    d = {'name': t.name, 'title': t.title or t.name, 'description': t.description, 'inputSchema': t.schema,
         'annotations': {'readOnlyHint': t.read_only, 'destructiveHint': False, 'openWorldHint': t.name in ('document_add', 'audio_add')}}
    if t.read_only:
        d['annotations']['idempotentHint'] = True
    return d


def _call(principal, params):
    name = params.get('name')
    args = params.get('arguments') or {}
    try:
        out = tools.call(principal, name, args)
    except InsufficientScope as e:
        return _tool_error(f'{e.message}. This agent was not granted it; ask the owner to allow it on the Agents page '
                           f'(or reconnect and approve "{e.scope}").')
    except PkmError as e:
        return _tool_error(f'{e.code}: {e.message}')
    except Exception:
        logger.exception(f'mcp: tool {name} failed')
        return _tool_error('internal error while running the tool')
    image = out.pop('_image', None) if isinstance(out, dict) else None    # a picture travels as its own block
    text = json.dumps(out, ensure_ascii=False, default=str)
    content = [{'type': 'text', 'text': text}]
    if image:
        import base64
        content.append({'type': 'image', 'data': base64.b64encode(image).decode(), 'mimeType': 'image/png'})
    return {'content': content, 'structuredContent': out, 'isError': False}


def _tool_error(message):
    return {'content': [{'type': 'text', 'text': message}], 'isError': True}
