"""Request -> Principal for the HTTP surfaces, and the one error format."""

from flask import jsonify, request

from . import oauth, principals
from .store import PkmError


def bearer():
    h = request.headers.get('Authorization', '')
    return h[7:].strip() if h[:7].lower() == 'bearer ' else ''


def principal_for(via, allow_oauth):
    tok = bearer()
    if not tok:
        return None
    if tok.startswith(oauth.ACCESS_PREFIX):
        return oauth.verify_access(tok, via) if allow_oauth else None
    return principals.authenticate_token(tok, via)


def error_response(e):
    if isinstance(e, PkmError):
        resp = jsonify(e.to_dict())
        resp.status_code = e.status
        return resp
    resp = jsonify({'error': {'code': 'internal', 'message': 'internal error'}})
    resp.status_code = 500
    return resp
