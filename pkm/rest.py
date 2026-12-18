"""REST: /api/agent/v1/... — JSON over bearer auth (a named agent token, or the
legacy AGENT_TOKEN). Every route is a thin call into pkm.tools / the service.

Errors: {"error": {"code": "...", "message": "...", ...}} with 400 invalid,
401 unauthorized, 403 forbidden / insufficient_scope, 404 not_found,
409 conflict. Lists page with an opaque `cursor`; pass back `next_cursor`.
"""

import logging
from functools import wraps

from flask import Blueprint, g, jsonify, request

from . import annotations, audit, cards, collections, documents, events, feedback, organise, principals, reading, tools
from .store import NotFound, PkmError, Unauthorized
from .web import error_response, principal_for

logger = logging.getLogger(__name__)
bp = Blueprint('pkm_rest', __name__, url_prefix='/api/agent/v1')


def authed(f):
    @wraps(f)
    def wrapped(*args, **kwargs):
        p = principal_for('rest', allow_oauth=False)
        if p is None:
            resp = error_response(Unauthorized('a valid bearer token is required'))
            resp.headers['WWW-Authenticate'] = 'Bearer realm="agent"'
            return resp
        g.principal = p
        try:
            return jsonify(f(p, *args, **kwargs))
        except PkmError as e:
            return error_response(e)
        except Exception as e:
            logger.exception(f'pkm rest: {request.method} {request.path} failed')
            return error_response(e)
    return wrapped


def body():
    b = request.get_json(silent=True)
    return b if isinstance(b, dict) else {}


def q(name, default=None):
    return request.args.get(name, default)


def qbool(name):
    v = request.args.get(name)
    if v is None:
        return None
    return v.lower() in ('1', 'true', 'yes')


@bp.route('/me', methods=['GET'])
@authed
def me(p):
    return {'id': p.id, 'name': p.name, 'kind': p.kind, 'scopes': sorted(p.scopes),
            'tools': [t.name for t in tools.visible(p)]}


@bp.route('/documents', methods=['GET'])
@authed
def documents_list(p):
    archived = q('archived', 'false')
    archived = 'any' if archived == 'any' else archived.lower() in ('1', 'true')
    return documents.search(p, q=q('q'), kind=q('kind'), status=q('status'), archived=archived,
                            added_by=q('added_by'), collection=q('collection'), limit=q('limit', 25), cursor=q('cursor'),
                            instant=q('instant'))


@bp.route('/documents', methods=['POST'])
@authed
def documents_add(p):
    return tools.call(p, 'document_add', body())


@bp.route('/documents/<article_id>', methods=['GET'])
@authed
def documents_get(p, article_id):
    return documents.get(p, article_id)


@bp.route('/documents/<article_id>', methods=['PATCH'])
@authed
def documents_update(p, article_id):
    return tools.call(p, 'document_update', dict(body(), id=article_id))


@bp.route('/documents/<article_id>/text', methods=['GET'])
@authed
def documents_text(p, article_id):
    return documents.text(p, article_id, q('from_block', 0), q('max_chars', 20000))


@bp.route('/documents/<article_id>/expiry', methods=['PUT', 'DELETE'])
@authed
def documents_expiry(p, article_id):
    b = body()
    if request.method == 'DELETE':
        return documents.set_expiry(p, article_id, clear=True)
    return documents.set_expiry(p, article_id, expires_at=b.get('expires_at'), ttl=b.get('ttl'),
                                clear=bool(b.get('clear')))


@bp.route('/documents/<article_id>/notes', methods=['POST'])
@authed
def notes_add(p, article_id):
    b = body()
    return annotations.note_add(p, article_id, b.get('body'), b.get('quote'), b.get('block'))


@bp.route('/documents/<article_id>/archive-proposal', methods=['POST'])
@authed
def propose(p, article_id):
    return organise.propose_archive(p, article_id, body().get('reason'))


@bp.route('/annotations', methods=['GET'])
@authed
def annotations_list(p):
    return annotations.list_(p, q('article'), q('author'), q('since'), q('limit', 100), q('context', 'short'))


@bp.route('/annotations/<annotation_id>', methods=['GET'])
@authed
def annotation_get(p, annotation_id):
    d = annotations.get_(p, annotation_id, q('context', 'page'), with_image=True)
    d['image'] = f'{request.path}/image.png' if d.pop('_image', None) else None
    return d


@bp.route('/annotations/<annotation_id>/image.png', methods=['GET'])
def annotation_image(annotation_id):
    p = principal_for('rest', allow_oauth=False)
    if p is None:
        return error_response(Unauthorized('a valid bearer token is required'))
    try:
        png = annotations.get_(p, annotation_id, 'none', with_image=True).get('_image')
    except PkmError as e:
        return error_response(e)
    if not png:
        return error_response(NotFound('that annotation has no ink that can be drawn'))
    from flask import Response
    return Response(png, mimetype='image/png', headers={'Cache-Control': 'private, max-age=300'})


@bp.route('/annotations/<annotation_id>/replies', methods=['POST'])
@authed
def reply(p, annotation_id):
    return annotations.note_reply(p, annotation_id, body().get('body'))


@bp.route('/annotations/<annotation_id>', methods=['PATCH', 'DELETE'])
@authed
def note_edit(p, annotation_id):
    if request.method == 'DELETE':
        return annotations.note_edit(p, annotation_id, withdraw=True)
    return annotations.note_edit(p, annotation_id, body().get('body'))


@bp.route('/collections', methods=['GET'])
@authed
def collections_list(p):
    return collections.list_(p, q('owner'), q('kind'))


@bp.route('/collections', methods=['POST'])
@authed
def collections_create(p):
    return tools.call(p, 'collection_upsert', body())


@bp.route('/collections/<path:cid>/items', methods=['PUT'])
@authed
def collections_items(p, cid):
    b = body()
    return collections.set_items(p, cid, b.get('items'), b.get('mode', 'replace'))


@bp.route('/collections/<path:cid>', methods=['GET', 'PUT', 'DELETE'])
@authed
def collections_one(p, cid):
    if request.method == 'GET':
        return collections.get(p, cid)
    if request.method == 'DELETE':
        return collections.remove(p, cid)
    return tools.call(p, 'collection_upsert', dict(body(), id=cid))


@bp.route('/suggestions', methods=['GET', 'PUT'])
@authed
def suggestions(p):
    if request.method == 'GET':
        return organise.suggestions_view(p)
    b = body()
    return organise.set_suggestions(p, b.get('items'), b.get('note'))


@bp.route('/feed', methods=['GET'])
@authed
def feed(p):
    return tools.call(p, 'feed_get', {})


@bp.route('/cards', methods=['GET'])
@authed
def cards_mine(p):
    return cards.mine(p)


@bp.route('/cards/<key>', methods=['PUT', 'DELETE'])
@authed
def card_one(p, key):
    if request.method == 'DELETE':
        return cards.remove(p, key)
    return tools.call(p, 'card_upsert', dict(body(), key=key))


@bp.route('/events', methods=['GET'])
@authed
def events_list(p):
    kinds = request.args.getlist('kind') or q('kinds')
    return events.since(p, q('cursor', 0), kinds, q('limit', 100), bool(qbool('mine')))


@bp.route('/feedback', methods=['GET'])
@authed
def list_feedback(p):
    return feedback.since(q('since', 0), q('limit', 200))


@bp.route('/feedback', methods=['POST'])
@authed
def give_feedback(p):
    b = body()
    return feedback.give(p, b.get('kind'), b.get('message'), b.get('tool'), b.get('detail'))


@bp.route('/stats', methods=['GET'])
@authed
def stats(p):
    return reading.stats(q('days', 30), p)


@bp.route('/tools', methods=['GET'])
@authed
def tool_list(p):
    """The same tool catalogue MCP serves, for scripts that prefer REST."""
    return {'tools': [{'name': t.name, 'scope': t.scope, 'description': t.description, 'input_schema': t.schema}
                      for t in tools.visible(p)]}


@bp.route('/tools/<name>', methods=['POST'])
@authed
def tool_call(p, name):
    return tools.call(p, name, body())
