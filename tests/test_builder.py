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
    {'type': 'text', 'text': 'Adding the feature.'},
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


def test_builder_page_needs_login(client):
    assert client.get('/builder').status_code in (302, 401)
    login(client)
    assert b'Builder' in client.get('/builder').data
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
