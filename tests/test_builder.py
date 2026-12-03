"""The builder: threads over the API (device token and admin session), and the
runner end to end against a local git remote with a stand-in for Claude Code
that edits files and speaks stream-json."""

import importlib
import json
import os
import stat
import subprocess
import sys
import tempfile
import textwrap

import pytest

from conftest import login

FAKE_CLAUDE = r'''#!/usr/bin/env python3
import json, os, sys
prompt = sys.stdin.read()
args = sys.argv[1:]
sid = args[args.index('--resume') + 1] if '--resume' in args else 'sess-1'
def out(ev):
    ev['session_id'] = sid
    print(json.dumps(ev), flush=True)
out({'type': 'system', 'subtype': 'init'})
if 'QUESTION' in prompt:
    out({'type': 'result', 'result': 'Which page should it go on?', 'is_error': False, 'total_cost_usd': 0.01})
    sys.exit(0)
if 'BREAK' in prompt and 'test gate failed' not in prompt:
    open('tests/test_new.py', 'w').write('def test_new():\n    assert False\n')
else:
    if os.path.exists('tests/test_new.py'):
        os.remove('tests/test_new.py')
    with open('feature.txt', 'a') as f:
        f.write(prompt[:40] + '\n')
out({'type': 'assistant', 'message': {'content': [
    {'type': 'text', 'text': 'Adding the feature (kobo context: %s).'
     % ('yes' if os.environ.get('BUILDER_CONTEXT_TOKEN') and os.environ.get('BUILDER_CONTEXT_URL') else 'no')},
    {'type': 'tool_use', 'name': 'Edit', 'input': {'file_path': os.getcwd() + '/feature.txt'}}]}})
open('.git/builder-commit-msg', 'w').write('Add the feature\n\nAs briefed.')
out({'type': 'result', 'result': 'Done: feature.txt has it.', 'is_error': False, 'total_cost_usd': 0.02})
'''


def _git(cwd, *args):
    return subprocess.run(['git', '-c', 'user.name=t', '-c', 'user.email=t@t', *args], cwd=cwd,
                          check=True, capture_output=True, text=True).stdout.strip()


@pytest.fixture()
def runner(app_module, monkeypatch):
    tmp = tempfile.mkdtemp(prefix='builder-')
    origin = os.path.join(tmp, 'origin.git')
    seed = os.path.join(tmp, 'seed')
    subprocess.run(['git', 'init', '--bare', '-b', 'main', origin], check=True, capture_output=True)
    os.makedirs(os.path.join(seed, 'tests'))
    _git(tmp, 'init', '-b', 'main', seed)
    with open(os.path.join(seed, 'tests', 'test_ok.py'), 'w') as f:
        f.write('def test_ok():\n    assert True\n')
    _git(seed, 'add', '-A')
    _git(seed, 'commit', '-m', 'seed')
    _git(seed, 'remote', 'add', 'origin', origin)
    _git(seed, 'push', 'origin', 'main')
    fake = os.path.join(tmp, 'claude')
    with open(fake, 'w') as f:
        f.write(FAKE_CLAUDE.replace('#!/usr/bin/env python3', '#!' + sys.executable))
    os.chmod(fake, os.stat(fake).st_mode | stat.S_IEXEC)
    monkeypatch.setenv('BUILDER_DIR', os.path.join(tmp, 'work'))
    monkeypatch.setenv('BUILDER_REMOTE', origin)
    monkeypatch.setenv('BUILDER_GITHUB_TOKEN', 'test-token')
    monkeypatch.setenv('CLAUDE_BIN', fake)
    monkeypatch.setenv('CLAUDE_CODE_OAUTH_TOKEN', 'test')
    monkeypatch.setenv('BUILDER_USER', 'no-such-user-here')
    import builder_runner
    importlib.reload(builder_runner)
    # tests run as root in some containers: act as "ourselves" there too
    monkeypatch.setattr(builder_runner, '_user', lambda: None)
    builder_runner.harden()
    return builder_runner, origin


def test_threads_over_the_api(client, device_headers):
    r = client.post('/api/builder/threads', json={'text': 'Add a dark mode\nto the web reader', 'source': 'kobo'},
                    headers=device_headers)
    assert r.status_code == 200, r.data
    t = r.get_json()['thread']
    assert t['title'] == 'Add a dark mode' and t['state'] == 'queued' and t['source'] == 'kobo'
    assert t['messages'][0]['role'] == 'you'
    assert client.post('/api/builder/threads', json={'text': '  '}, headers=device_headers).status_code == 400

    full = client.get('/api/builder/threads?full=1', headers=device_headers).get_json()
    mine = next(x for x in full['threads'] if x['id'] == t['id'])
    assert mine['messages'][0]['text'].startswith('Add a dark mode')
    assert full['status']['alive'] is False and 'not running' in full['status']['reason']

    # nothing shipped: no undo; stop while queued ends it
    assert client.post('/api/builder/threads/%s/undo' % t['id'], headers=device_headers).status_code == 400
    s = client.post('/api/builder/threads/%s/stop' % t['id'], headers=device_headers).get_json()['thread']
    assert s['state'] == 'failed'
    # a reply queues it again
    s = client.post('/api/builder/threads/%s/messages' % t['id'], json={'text': 'go on then'},
                    headers=device_headers).get_json()['thread']
    assert s['state'] == 'queued'
    client.post('/api/builder/threads/%s/stop' % t['id'], headers=device_headers)

    assert client.get('/api/builder/threads').status_code == 401
    assert client.get('/api/builder/threads/nope', headers=device_headers).status_code == 404


def test_claude_asks_the_kobo_for_context(client, device_headers):
    import base64
    import builder
    import builder_context
    t = builder.create_thread('Why does the reader freeze?', source='kobo')
    token = builder_context.open_run(t['id'])
    claude = {'X-Builder-Context': token}

    # only the run's token asks, with a reason, for a known kind with a sane argument
    assert client.post('/api/builder/context', json={'kind': 'log', 'reason': 'x'}).status_code == 401
    assert client.post('/api/builder/context', json={'kind': 'log', 'reason': 'x'},
                       headers=device_headers).status_code == 401
    assert client.post('/api/builder/context', json={'kind': 'shell', 'reason': 'x'}, headers=claude).status_code == 400
    assert client.post('/api/builder/context', json={'kind': 'log'}, headers=claude).status_code == 400
    for bad in ('../config.cfg', '/etc/passwd', 'a/../../b', 'x y'):
        r = client.post('/api/builder/context', json={'kind': 'file', 'arg': bad, 'reason': 'x'}, headers=claude)
        assert r.status_code == 400, bad
    r = client.post('/api/builder/context', json={'kind': 'log', 'arg': '5000', 'reason': 'see the freeze'},
                    headers=claude)
    assert r.status_code == 200
    log_id = r.get_json()['id']
    shot_id = client.post('/api/builder/context', json={'kind': 'screen', 'reason': 'what it shows'},
                          headers=claude).get_json()['id']
    assert client.get('/api/builder/context/' + log_id, headers=claude).get_json()['state'] == 'pending'

    # the Kobo hears of it at sync and on the Claude screen, and answers
    assert client.get('/api/kobo/sync', headers=device_headers).get_json()['builder_context'] == 2
    assert client.get('/api/builder/threads?full=1', headers=device_headers).get_json()['context_pending'] == 2
    assert client.get('/api/builder/context-pending').status_code == 401
    reqs = client.get('/api/builder/context-pending', headers=device_headers).get_json()['requests']
    assert {(q['kind'], q['arg']) for q in reqs} == {('log', '1000'), ('screen', '')}
    assert client.post('/api/builder/context/%s/answer' % log_id, json={'text': 'line 1\nline 2'}).status_code == 401
    r = client.post('/api/builder/context/%s/answer' % log_id, json={'text': 'line 1\nline 2', 'mime': 'text/plain'},
                    headers=device_headers)
    assert r.status_code == 200
    assert client.post('/api/builder/context/%s/answer' % log_id, json={'text': 'again'},
                       headers=device_headers).status_code == 409
    png = b'\x89PNG\r\n\x1a\nfake'
    client.post('/api/builder/context/%s/answer' % shot_id, headers=device_headers,
                json={'data_b64': base64.b64encode(png).decode(), 'mime': 'image/png', 'note': 'the reader'})

    got = client.get('/api/builder/context/' + log_id, headers=claude).get_json()
    assert got['state'] == 'answered' and base64.b64decode(got['data_b64']) == b'line 1\nline 2'
    got = client.get('/api/builder/context/' + shot_id, headers=claude).get_json()
    assert got['mime'] == 'image/png' and base64.b64decode(got['data_b64']) == png

    # a refusal reaches Claude with its reason
    rid = client.post('/api/builder/context', json={'kind': 'file', 'arg': 'highlights.json', 'reason': 'x'},
                      headers=claude).get_json()['id']
    client.post('/api/builder/context/%s/answer' % rid, json={'refused': 'switched off'}, headers=device_headers)
    got = client.get('/api/builder/context/' + rid, headers=claude).get_json()
    assert got['state'] == 'refused' and got['note'] == 'switched off'

    # Reuben sees every request and answer in the thread
    steps = [m['text'] for m in builder.get_thread(t['id'])['messages'] if m['role'] == 'step']
    assert any('Asked the Kobo for the last 1000 lines of its log: see the freeze' in s for s in steps)
    assert any(s.startswith('The Kobo sent a picture of its screen') for s in steps)
    assert any('did not send the file highlights.json: switched off' in s for s in steps)

    # when the run ends the token stops working and what is pending expires
    rid = client.post('/api/builder/context', json={'kind': 'state', 'reason': 'x'}, headers=claude).get_json()['id']
    other = builder_context.open_run('another-thread')
    assert client.get('/api/builder/context/' + rid, headers={'X-Builder-Context': other}).status_code == 404
    builder_context.close_run('another-thread')
    builder_context.close_run(t['id'])
    assert client.get('/api/builder/context/' + rid, headers=claude).status_code == 401
    assert builder_context.pending_count() == 0
    builder.stop(t['id'])


def test_builder_page_needs_login(client):
    assert client.get('/builder').status_code in (302, 401)
    login(client)
    assert b'Brief Claude Code' in client.get('/builder').data
    page = client.get('/read/claude').data   # the reader app's Claude tab
    assert b'Brief Claude Code' in page and b'href="/read"' in page
    assert client.get('/build').status_code == 200
    assert b'id="tabClaude"' in client.get('/read').data
    client.get('/logout')


def _stop_others():
    import builder
    conn = builder._conn()
    conn.execute("UPDATE builder_threads SET state = 'failed' WHERE state IN ('queued', 'undo-queued')")
    conn.commit()
    conn.close()


def test_runner_ships_a_change_and_undoes_it(runner):
    import builder
    br, origin = runner
    _stop_others()
    t = builder.create_thread('Add the feature please', source='web')
    assert br._next()['id'] == t['id']
    br.work(t['id'])
    t = builder.get_thread(t['id'])
    assert t['state'] == 'shipped', t['messages']
    assert len(t['commits']) == 1
    log = _git(origin, 'log', '--format=%s%n%b', '-1', 'main')
    assert log.startswith('Add the feature') and 'builder thread %s' % t['id'] in log
    roles = [m['role'] for m in t['messages']]
    assert 'claude' in roles and 'step' in roles and roles[-1] == 'runner'
    assert any(m['text'].startswith('Shipped') for m in t['messages'])
    assert t['session_id'] == 'sess-1'
    # Claude could ask the Kobo during the run, and cannot once it ended
    assert any('kobo context: yes' in m['text'] for m in t['messages'])
    assert not builder.get_state('context_run')

    # a reply resumes the same session on the new tip
    builder.reply(t['id'], 'And a second line')
    br.work(t['id'])
    t = builder.get_thread(t['id'])
    assert t['state'] == 'shipped' and len(t['commits']) == 2
    assert _git(origin, 'show', 'main:feature.txt').count('\n') == 1  # two lines

    builder.undo(t['id'])
    assert br._next() == {'id': t['id'], 'state': 'undo-queued'}
    br.undo(t['id'])
    t = builder.get_thread(t['id'])
    assert t['state'] == 'undone', t['messages']
    files = _git(origin, 'ls-tree', '--name-only', 'main')
    assert 'feature.txt' not in files.split()


def test_runner_question_ships_nothing(runner):
    import builder
    br, origin = runner
    _stop_others()
    before = _git(origin, 'rev-parse', 'main')
    t = builder.create_thread('QUESTION: add a button')
    br.work(t['id'])
    t = builder.get_thread(t['id'])
    assert t['state'] == 'waiting'
    assert t['messages'][-1] == {**t['messages'][-1], 'role': 'claude', 'text': 'Which page should it go on?'}
    assert _git(origin, 'rev-parse', 'main') == before


def test_runner_sends_failing_tests_back_once(runner):
    import builder
    br, origin = runner
    _stop_others()
    t = builder.create_thread('BREAK something')
    br.work(t['id'])
    t = builder.get_thread(t['id'])
    # the stand-in fixes it when told the gate failed
    assert t['state'] == 'shipped', [m['text'] for m in t['messages']]
    assert any('Tests failed' in m['text'] for m in t['messages'])
    assert 'test_new.py' not in _git(origin, 'ls-tree', '-r', '--name-only', 'main')


def test_runner_never_hands_claude_server_secrets(runner, monkeypatch):
    br, _ = runner
    monkeypatch.setenv('GITHUB_TOKEN', 'ghp_secret')
    monkeypatch.setenv('ANTHROPIC_API_KEY', 'sk-ant-secret')
    env = br._env()
    assert 'ghp_secret' not in json.dumps(env) and 'sk-ant-secret' not in json.dumps(env)
    assert env['CLAUDE_CODE_OAUTH_TOKEN'] == 'test'
    assert 'SECRET_KEY' not in env and 'DATABASE_PATH' not in env
    assert textwrap.dedent(br.RULES).count('Do NOT commit') == 1


# ------------------------------------------------------------------ deploying on the server

def test_live_tree_is_chosen_only_while_newer_than_the_image(tmp_path, monkeypatch):
    import live
    monkeypatch.setenv('LIVE_DIR', str(tmp_path / 'live'))
    tree = tmp_path / 'live' / 'abc'
    tree.mkdir(parents=True)
    (tree / 'app.py').write_text('')
    assert live.choose() is None
    live._write('current.json', {'sha': 'abc', 'time': 2000, 'dir': str(tree)})
    monkeypatch.setenv('IMAGE_TIME', '1000')
    assert live.choose() == str(tree)
    monkeypatch.setenv('IMAGE_TIME', '2000')          # the image has caught up
    assert live.choose() is None
    monkeypatch.setenv('IMAGE_TIME', '1000')
    monkeypatch.setenv('LIVE_RUNNING', str(tree))
    assert not live.moved()
    # crash-looping: the fourth start inside three minutes marks it bad
    assert all(live.count_start('web', str(tree)) for _ in range(3))
    assert not live.count_start('web', str(tree))
    assert live.choose() is None and live.moved()
    assert live.eligible(['app.py', 'templates/x.html'])
    assert not live.eligible(['app.py', 'requirements.txt'])
    assert not live.eligible(['kobo/app/feed.go'])
    assert not live.eligible(['.github/workflows/x.yml', 'app.py'])


class _Health:
    """A stand-in for the web's /health: answers with the live tree it would run."""
    def __init__(self, healthy=True):
        import http.server
        import threading
        import live
        outer = self

        class H(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                d = live.choose() if outer.healthy else None
                body = json.dumps({'status': 'healthy', 'code': os.path.basename(d) if d else 'image'}).encode()
                self.send_response(200)
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *a):
                pass

        self.healthy = healthy
        self.srv = http.server.HTTPServer(('127.0.0.1', 0), H)
        threading.Thread(target=self.srv.serve_forever, daemon=True).start()
        self.url = 'http://127.0.0.1:%d/health' % self.srv.server_port


@pytest.fixture()
def fast(runner, monkeypatch, tmp_path):
    br, origin = runner
    seed_sha = _git(origin, 'rev-parse', 'main')
    monkeypatch.setenv('IMAGE_SHA', seed_sha)
    monkeypatch.setenv('IMAGE_TIME', '1')
    monkeypatch.setenv('LIVE_DIR', str(tmp_path / 'live'))
    monkeypatch.setattr(br, 'LIVE_WAIT', 12)
    return br, origin


def _app_file(origin):
    """The seed repository needs an app.py for a tree to count as runnable."""
    tmp = tempfile.mkdtemp()
    _git(tmp, 'clone', '-q', origin, 'c')
    c = os.path.join(tmp, 'c')
    with open(os.path.join(c, 'app.py'), 'w') as f:
        f.write('# app\n')
    _git(c, 'add', '-A')
    _git(c, 'commit', '-q', '-m', 'app')
    _git(c, 'push', '-q', 'origin', 'main')
    return _git(c, 'rev-parse', 'HEAD')


def test_runner_deploys_on_the_server_and_tells_github_to_stand_down(fast, monkeypatch):
    import builder
    import live
    br, origin = fast
    monkeypatch.setenv('IMAGE_SHA', _app_file(origin))
    h = _Health()
    monkeypatch.setattr(br, 'HEALTH_URL', h.url)
    _stop_others()
    t = builder.create_thread('Add the feature please')
    br.work(t['id'])
    t = builder.get_thread(t['id'])
    assert t['state'] == 'shipped', [m['text'] for m in t['messages']]
    sha = t['commits'][0]
    assert 'Deployed-on-server: yes' in _git(origin, 'log', '-1', '--format=%B', 'main')
    cur = live.current()
    assert cur['sha'] == sha and os.path.isfile(os.path.join(cur['dir'], 'feature.txt'))
    assert live.choose() == cur['dir']
    assert 'live on the server' in t['messages'][-1]['text']

    # undo goes live the same way
    builder.undo(t['id'])
    br.undo(t['id'])
    t = builder.get_thread(t['id'])
    assert t['state'] == 'undone', [m['text'] for m in t['messages']]
    assert live.current()['sha'] != sha
    assert not os.path.exists(os.path.join(live.current()['dir'], 'feature.txt'))


def test_a_deploy_that_does_not_come_up_is_rolled_back_and_reverted(fast, monkeypatch):
    import builder
    import live
    br, origin = fast
    monkeypatch.setenv('IMAGE_SHA', _app_file(origin))
    h = _Health(healthy=False)
    monkeypatch.setattr(br, 'HEALTH_URL', h.url)
    _stop_others()
    before = live.current()
    t = builder.create_thread('Add the feature please')
    br.work(t['id'])
    t = builder.get_thread(t['id'])
    assert t['state'] == 'failed', [m['text'] for m in t['messages']]
    assert t['commits'] == []
    assert live.current() == before
    assert 'feature.txt' not in _git(origin, 'ls-tree', '--name-only', 'main').split()
    assert _git(origin, 'log', '-1', '--format=%s', 'main').startswith('Revert')


def test_kobo_build_signed_on_the_server(runner, monkeypatch, tmp_path):
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
    from cryptography.hazmat.primitives import serialization
    import builder
    br, origin = runner
    seed = bytes(range(32))
    pub = Ed25519PrivateKey.from_private_bytes(seed).public_key()
    raw = pub.public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw).hex()
    secrets_dir = tmp_path / 'secrets'
    secrets_dir.mkdir()
    (secrets_dir / 'kobo-update.key').write_text(seed.hex())
    monkeypatch.setenv('BUILDER_SECRETS_DIR', str(secrets_dir))
    base, _ = br.prepare()
    os.makedirs(br.REPO_DIR / 'kobo' / 'app', exist_ok=True)
    # the key must be the one the device trusts as of base: not yet there
    assert br.kobo_key(base) is None
    (br.REPO_DIR / 'kobo' / 'app' / 'update.go').write_text('const updatePubKey = "%s"\n' % raw)
    br.git('add', '-A')
    br.run(['git', '-c', 'user.name=t', '-c', 'user.email=t@t', 'commit', '-q', '-m', 'key'])
    _, head = br.git('rev-parse', 'HEAD')
    assert br.kobo_key(head.strip()) == seed

    fake = tmp_path / 'listenlater'
    fake.write_bytes(b'\x7fELF fake device binary')

    def build(build_id):
        br.KOBO_BIN = fake
        return True, ''
    monkeypatch.setattr(br, 'kobo_build', build)
    conn = builder._conn()
    conn.execute('''CREATE TABLE IF NOT EXISTS kobo_firmware (app TEXT PRIMARY KEY, build TEXT, seq INTEGER,
                    sha256 TEXT, sig TEXT, size INTEGER, notes TEXT, ts TEXT, data BLOB)''')
    conn.commit()
    conn.close()
    conn = builder._conn()
    kept = conn.execute("SELECT * FROM kobo_firmware WHERE app = 'listenlater'").fetchone()
    conn.close()
    try:
        note = br.kobo_publish('abcdef1234', 'Make it so')
        assert 'abcdef1' in note
        conn = builder._conn()
        r = dict(conn.execute("SELECT * FROM kobo_firmware WHERE app = 'listenlater'").fetchone())
        conn.close()
    finally:  # other tests publish too: leave the table as it was
        conn = builder._conn()
        conn.execute("DELETE FROM kobo_firmware WHERE app = 'listenlater'")
        if kept:
            conn.execute('INSERT INTO kobo_firmware VALUES (%s)' % ','.join('?' * len(kept)), tuple(kept))
        conn.commit()
        conn.close()
    import gzip
    import hashlib
    assert gzip.decompress(r['data']) == fake.read_bytes()
    assert r['sha256'] == hashlib.sha256(fake.read_bytes()).hexdigest()
    pub.verify(bytes.fromhex(r['sig']), ('listenlater\nabcdef1\n%d\n%s' % (r['seq'], r['sha256'])).encode())
