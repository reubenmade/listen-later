"""One app per test session, started (like a deploy) on a copy of the
populated database recorded from `main` (tests/snapshots/main_populated.sqlite).
Tests make their own agents and documents, so they do not depend on order."""

import base64
import hashlib
import os
import secrets
import shutil
import sys
import tempfile

import pytest

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, ROOT)
sys.path.insert(0, os.path.join(ROOT, 'tests'))

import fixture_data  # noqa: E402

_TMP = tempfile.mkdtemp(prefix='pkm-test-')
fixture_data.setup_env(_TMP)
shutil.copy(os.path.join(ROOT, 'tests', 'snapshots', 'main_populated.sqlite'), os.environ['DATABASE_PATH'])

FOXES = fixture_data.DOCS[0][0]
BOOK = fixture_data.DOCS[1][0]
STALE = fixture_data.DOCS[2][0]


@pytest.fixture(scope='session')
def app_module():
    import app as app_module
    app_module.app.config['TESTING'] = True
    return app_module


@pytest.fixture()
def client(app_module):
    return app_module.app.test_client()


@pytest.fixture(scope='session')
def device_headers(app_module):
    import kobo_sync
    return {'Authorization': 'Bearer ' + kobo_sync.device_token()}


@pytest.fixture()
def owner(app_module):
    from pkm import principals
    return principals.owner('test')


def make_agent(name='Test agent', scopes=('read', 'documents:write', 'notes:write', 'organise', 'feed:write')):
    from pkm import principals
    res = principals.create_token_agent(principals.owner('test'), f'{name} {secrets.token_hex(3)}', list(scopes))
    return res['token'], principals.get(res['id'], 'rest')


@pytest.fixture()
def agent(app_module):
    return make_agent()


def login(client):
    return client.post('/login', data={'username': 'admin', 'password': 'pw'})


def push(client, headers, ops, device='kobo-test'):
    r = client.post('/api/kobo/push', json={'device': device, 'ops': ops}, headers=headers)
    assert r.status_code == 200, r.data
    return r.get_json()


def pkce():
    verifier = secrets.token_urlsafe(48)
    challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).rstrip(b'=').decode()
    return verifier, challenge


@pytest.fixture(autouse=True)
def _no_surfaced_cards_left():
    """AGENT-04 puts a card on Today for an agent's note behind the owner's
    place (FOXES is read past in the fixture). Tests that count the feed's
    eight places must not find another test's there."""
    yield
    if 'app' not in sys.modules:
        return
    from pkm import store
    with store.tx() as cur:
        cur.execute("UPDATE cards SET removed_at = ? WHERE removed_at IS NULL AND json_extract(body, '$.peek') = 1",
                    (store.now(),))
