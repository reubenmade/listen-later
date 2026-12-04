"""The Kobo's web browser, server side (LINK-03): the device's calls are
passed to browser_daemon.py, one Chromium process shared by every gunicorn
worker and started on first use. See browser_daemon.py for what each does.

    POST /api/kobo/browse/<action>   open, tap, type, scroll, back, forward,
                                      reload, state, drop  -> the page's state
    POST /api/kobo/browse/add        the offered download into the library
"""

import base64
import fcntl
import json
import logging
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request
from urllib.parse import unquote

from flask import Blueprint, jsonify, request

logger = logging.getLogger(__name__)
bp = Blueprint('browser', __name__)
HERE = os.path.dirname(os.path.abspath(__file__))
ACTIONS = ('open', 'tap', 'type', 'scroll', 'back', 'forward', 'reload', 'state', 'drop')


def _port():
    return int(os.environ.get('BROWSER_PORT', '5077'))


def _ask(method, path, body=None, timeout=45):
    req = urllib.request.Request(f'http://127.0.0.1:{_port()}{path}', method=method,
                                 data=json.dumps(body).encode() if body is not None else None,
                                 headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return r.read(), r.headers


def _ensure():
    """Start the browser process unless it answers; one worker starts it."""
    try:
        _ask('GET', '/ping', timeout=2)
        return
    except Exception:
        pass
    lock_path = os.path.join(os.environ.get('TMPDIR', '/tmp'), 'listen-later-browser.lock')
    with open(lock_path, 'w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        try:
            _ask('GET', '/ping', timeout=2)
            return
        except Exception:
            pass
        logger.info('browser: starting the browser process')
        subprocess.Popen([sys.executable, os.path.join(HERE, 'browser_daemon.py')], cwd=HERE,
                         start_new_session=True, stdin=subprocess.DEVNULL)
        for _ in range(60):
            time.sleep(0.25)
            try:
                _ask('GET', '/ping', timeout=2)
                return
            except Exception:
                continue
    raise RuntimeError('the browser did not start')


def _relay(action, body):
    _ensure()
    try:
        data, _ = _ask('POST', '/' + action, body)
    except urllib.error.HTTPError as e:
        return jsonify({'error': e.read().decode(errors='replace')[:300]}), 502
    except Exception as e:
        return jsonify({'error': 'the browser did not answer: %s' % str(e)[:160]}), 502
    return data, 200, {'Content-Type': 'application/json'}


def init_app(app, require_device):
    @bp.route('/api/kobo/browse/<action>', methods=['POST'])
    @require_device
    def browse(action):
        if action not in ACTIONS:
            return jsonify({'error': 'no such action'}), 404
        return _relay(action, request.get_json(silent=True) or {})

    @bp.route('/api/kobo/browse-add', methods=['POST'])
    @require_device
    def browse_add():
        """The file the page offered (a download) into the library, as a book."""
        import kobo_sync
        from pkm import documents, principals
        who = principals.owner('device')

        def add():
            _ensure()
            try:
                data, headers = _ask('GET', '/offer', timeout=120)
            except urllib.error.HTTPError as e:
                from pkm.store import Invalid
                try:
                    why = json.loads(e.read()).get('error')
                except Exception:
                    why = None
                raise Invalid(why or 'nothing to add')
            name = unquote(headers.get('X-Filename') or '') or 'download'
            out = documents.add(who, file_base64=base64.b64encode(data).decode(), filename=name)
            try:
                _ask('POST', '/drop', {}, timeout=10)
            except Exception:
                pass
            return out
        return kobo_sync.add_waiting(add, 'a download')

    app.register_blueprint(bp)
