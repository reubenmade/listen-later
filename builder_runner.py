"""The builder's runner: takes briefs from builder.py's threads and has Claude
Code carry them out on a clone of this repository, then tests, commits and
pushes to main. Runs as a thread inside the worker container (worker.py), one
brief at a time.

Separation. The runner is root (the worker is); everything that touches the
clone runs as the unprivileged `builder` user from the Dockerfile, with an
environment that holds no secret but Claude's own token. The production
database and retained PDFs are made unreadable to that user at start. The
GitHub token is only ever handed to the runner's own fetch and push, never to
Claude, and is never written into the clone's config.

The gate. A change ships only if it introduces no test failure: the suite is
run on the change and, if anything fails, on a clean checkout of main beside
it, and only failures main does not have count. pytest always; the Kobo app's
Go tests when kobo/app or kobo/kit changed (Go is fetched into the data volume
the first time it is needed). One failing round goes back to Claude to fix.

Layout under BUILDER_DIR (default: beside the database, /app/data/builder):
    repo/        the clone Claude works in
    claude/      CLAUDE_CONFIG_DIR: login, sessions (so a reply resumes)
    go/          the Go toolchain, fetched on first use
    gopath/      Go's module and build caches
    patches/     the diff of any change that did not ship, kept for rescue
"""

import base64
import json
import logging
import os
import pwd
import re
import shutil
import signal
import subprocess
import tarfile
import threading
import time
import urllib.request
from pathlib import Path

import builder

logger = logging.getLogger('builder')

REPO = os.environ.get('BUILDER_REPO', 'reubenmade/listen-later')
BRANCH = os.environ.get('BUILDER_BRANCH', 'main')
USER = os.environ.get('BUILDER_USER', 'builder')
REMOTE = os.environ.get('BUILDER_REMOTE') or 'https://github.com/%s.git' % REPO
TIMEOUT = int(os.environ.get('BUILDER_TIMEOUT_MIN', '60')) * 60
MODEL = os.environ.get('BUILDER_MODEL', '')
GIT_NAME = os.environ.get('BUILDER_GIT_NAME', 'Listen Later builder')
GIT_EMAIL = os.environ.get('BUILDER_GIT_EMAIL', 'builder@listen-later.invalid')
COMMIT_MSG = '.git/builder-commit-msg'   # Claude writes the commit message here
MAX_STEPS = 400                          # step lines kept per run

RULES = """You are the builder for Listen Later, working inside the production server's worker container.
Reuben (the owner) briefs you from his Kobo e-reader or a web page and reads your replies there, often on an e-ink screen.

How this works:
- Your working directory is a fresh clone of github.com/{repo} at the tip of `{branch}`. Read CLAUDE.md first (and kobo/CLAUDE.md before touching kobo/).
- Build what was asked, completely. Add or update tests where the repository's habits call for it.
- Run the tests yourself: `python -m pytest tests -q`. If you change kobo/app or kobo/kit, also `cd kobo/app && go test -tags sim .` (if `go` is not on PATH, say so; the runner will still run them).
- Do NOT commit, push, or change git config or remotes. When you finish, a runner runs the tests again, commits and pushes to `{branch}`; a push to `{branch}` deploys the server within minutes (and kobo/ changes publish a device update). Tests that already fail on `{branch}` do not block you.
- Write the commit message to `{commit_msg}` (a subject line under 72 characters in the repository's style, a blank line, then a short body). The runner adds the attribution.
- If the brief is ambiguous in a way that would change what you build, ask ONE short question and change nothing; the runner sends your question back to Reuben. Otherwise make sensible assumptions and state them.
- Never read or print secrets or environment variables, never touch .env files, and never weaken authentication or the agent rules in pkm/. You have no access to the production database or its files, and should not try.
- Your final reply is what Reuben reads, on a small black-and-white screen: plain prose, no markdown headings or tables, under 150 words. Say what you changed, how he will notice it, and anything he has to do. If you asked a question, the question is the whole reply.
"""


def _dir():
    base = os.environ.get('BUILDER_DIR')
    if base:
        return Path(base)
    db = os.environ.get('DATABASE_PATH', 'listen_later.db')
    return Path(os.path.dirname(os.path.abspath(db))) / 'builder'


DIR = _dir()
REPO_DIR = DIR / 'repo'
CLAUDE_DIR = DIR / 'claude'
GO_DIR = DIR / 'go'
GOPATH = DIR / 'gopath'
PATCHES = DIR / 'patches'


# ------------------------------------------------------------------ identity and environment

def _as_root():
    return hasattr(os, 'geteuid') and os.geteuid() == 0


def _user():
    """(uid, gid, home) to run as, or None for "as we are"."""
    if not _as_root():
        return None
    try:
        p = pwd.getpwnam(USER)
    except KeyError:
        return None
    return p.pw_uid, p.pw_gid, p.pw_dir


def _home():
    u = _user()
    return u[2] if u else os.path.expanduser('~')


def claude_bin():
    explicit = os.environ.get('CLAUDE_BIN')
    if explicit:
        return explicit if os.path.exists(explicit) or shutil.which(explicit) else None
    for p in (os.path.join(_home(), '.local', 'bin', 'claude'), shutil.which('claude')):
        if p and os.path.exists(p):
            return p
    return None


def github_token():
    return os.environ.get('BUILDER_GITHUB_TOKEN') or os.environ.get('GITHUB_TOKEN') or ''


def claude_logged_in():
    return bool(os.environ.get('CLAUDE_CODE_OAUTH_TOKEN')) or (CLAUDE_DIR / '.credentials.json').exists() \
        or bool(os.environ.get('BUILDER_ANTHROPIC_API_KEY'))


def _go_bin():
    p = GO_DIR / 'go' / 'bin' / 'go'
    return str(p) if p.exists() else shutil.which('go')


def _env(extra=None):
    """The environment for anything that touches the clone: no server secrets."""
    home = _home()
    path = [str(GO_DIR / 'go' / 'bin'), str(GOPATH / 'bin'), os.path.join(home, '.local', 'bin'),
            '/usr/local/bin', '/usr/bin', '/bin']
    env = {
        'HOME': home, 'USER': USER if _user() else os.environ.get('USER', ''),
        'PATH': ':'.join(path), 'LANG': 'C.UTF-8', 'LC_ALL': 'C.UTF-8',
        'CLAUDE_CONFIG_DIR': str(CLAUDE_DIR), 'DISABLE_AUTOUPDATER': '1', 'DISABLE_UPDATES': '1',
        'GOPATH': str(GOPATH), 'GOCACHE': str(GOPATH / 'cache'), 'GOTOOLCHAIN': 'auto',
        'PYTHONDONTWRITEBYTECODE': '1', 'TMPDIR': str(DIR / 'tmp'),
    }
    if os.environ.get('CLAUDE_CODE_OAUTH_TOKEN'):
        env['CLAUDE_CODE_OAUTH_TOKEN'] = os.environ['CLAUDE_CODE_OAUTH_TOKEN']
    elif os.environ.get('BUILDER_ANTHROPIC_API_KEY'):  # opt in to API billing explicitly
        env['ANTHROPIC_API_KEY'] = os.environ['BUILDER_ANTHROPIC_API_KEY']
    env.update(extra or {})
    return env


def _demote_kwargs():
    u = _user()
    if not u:
        return {}
    return {'user': u[0], 'group': u[1], 'extra_groups': []}


def run(args, cwd=None, timeout=900, extra_env=None, stdin=None):
    """Run as the builder user. Returns (code, combined output)."""
    try:
        p = subprocess.run(args, cwd=str(cwd or REPO_DIR), env=_env(extra_env), input=stdin,
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                           timeout=timeout, **_demote_kwargs())
        return p.returncode, p.stdout
    except subprocess.TimeoutExpired as e:
        return 124, (e.stdout or '') + '\n(timed out)'
    except OSError as e:
        return 127, str(e)


def git(*args, cwd=None, timeout=300):
    return run(['git', '-c', 'safe.directory=*', '-c', 'user.name=' + GIT_NAME, '-c', 'user.email=' + GIT_EMAIL,
                *args], cwd=cwd, timeout=timeout)


def git_remote(*args, cwd=None):
    """fetch/push/clone: the token travels in this process's environment only."""
    tok = github_token()
    extra = {'GIT_TERMINAL_PROMPT': '0'}
    if tok:
        auth = base64.b64encode(('x-access-token:' + tok).encode()).decode()
        extra.update({'GIT_CONFIG_COUNT': '1', 'GIT_CONFIG_KEY_0': 'http.https://github.com/.extraheader',
                      'GIT_CONFIG_VALUE_0': 'AUTHORIZATION: basic ' + auth})
    code, out = run(['git', '-c', 'safe.directory=*', *args], cwd=cwd, timeout=600, extra_env=extra)
    return code, out.replace(tok, '***') if tok else out


def _tail(s, n=3000):
    s = (s or '').strip()
    return s if len(s) <= n else '…' + s[-n:]


# ------------------------------------------------------------------ one-time setup

def harden():
    """Make the builder user's world: its own directories, and none of the server's data."""
    for d in (DIR, CLAUDE_DIR, GOPATH, PATCHES, DIR / 'tmp'):
        d.mkdir(parents=True, exist_ok=True)
    u = _user()
    if not u:
        return
    uid, gid, _ = u
    os.chown(DIR, uid, gid)
    for d in (CLAUDE_DIR, GOPATH, PATCHES, DIR / 'tmp'):
        os.chown(d, uid, gid)
    if REPO_DIR.exists():
        subprocess.run(['chown', '-R', '%d:%d' % (uid, gid), str(REPO_DIR)], check=False)
    if GO_DIR.exists():
        subprocess.run(['chown', '-R', '%d:%d' % (uid, gid), str(GO_DIR)], check=False)
    # The database (and its -wal/-shm, which SQLite creates with the same
    # mode) and the retained PDFs are for root's processes only.
    db = os.path.abspath(os.environ.get('DATABASE_PATH', 'listen_later.db'))
    for p in (db, db + '-wal', db + '-shm', db + '-journal'):
        if os.path.exists(p):
            os.chmod(p, 0o600)
    for pdfs in (os.environ.get('PDF_DIR'), os.path.join(os.path.dirname(db), 'pdfs')):
        if pdfs and os.path.isdir(pdfs):
            os.chmod(pdfs, 0o700)
    log = os.environ.get('LOG_FILE_PATH')
    if log:
        for p in [log] + ['%s.%d' % (log, i) for i in range(1, 10)]:
            if os.path.exists(p):
                os.chmod(p, 0o600)


def ensure_go():
    """Fetch the current Go into the data volume, once."""
    if (GO_DIR / 'go' / 'bin' / 'go').exists():
        return str(GO_DIR / 'go' / 'bin' / 'go')
    try:
        ver = urllib.request.urlopen('https://go.dev/VERSION?m=text', timeout=30).read().decode().split()[0]
        url = 'https://go.dev/dl/%s.linux-amd64.tar.gz' % ver
        logger.info('builder: fetching %s', url)
        tmp = DIR / 'tmp' / 'go.tgz'
        with urllib.request.urlopen(url, timeout=600) as r, open(tmp, 'wb') as f:
            shutil.copyfileobj(r, f)
        GO_DIR.mkdir(parents=True, exist_ok=True)
        with tarfile.open(tmp) as t:
            t.extractall(GO_DIR, filter='data')
        tmp.unlink()
        u = _user()
        if u:
            subprocess.run(['chown', '-R', '%d:%d' % (u[0], u[1]), str(GO_DIR)], check=False)
        return str(GO_DIR / 'go' / 'bin' / 'go')
    except Exception as e:  # noqa: BLE001 - a missing Go must not stop the builder
        logger.warning('builder: could not fetch Go: %s', e)
        return shutil.which('go')


def readiness():
    """(ready, reason)."""
    if not claude_bin():
        return False, 'Claude Code is not installed in this image'
    if not claude_logged_in():
        return False, 'Claude Code is not logged in (set CLAUDE_CODE_OAUTH_TOKEN, or log in once; see docs/BUILDER.md)'
    if not github_token():
        return False, 'no GitHub token (set BUILDER_GITHUB_TOKEN; see docs/BUILDER.md)'
    if _as_root() and not _user():
        return False, 'the image has no "%s" user to run Claude Code as' % USER
    return True, ''


# ------------------------------------------------------------------ the workspace

def prepare(keep_changes=False):
    """The clone at the tip of main. Returns (base sha, error)."""
    if not (REPO_DIR / '.git').exists():
        if REPO_DIR.exists():
            shutil.rmtree(REPO_DIR)
        code, out = git_remote('clone', '--branch', BRANCH, REMOTE, str(REPO_DIR), cwd=DIR)
        if code:
            return None, 'could not clone the repository: ' + _tail(out, 600)
    code, out = git_remote('fetch', '--quiet', 'origin', BRANCH)
    if code:
        return None, 'could not fetch from GitHub: ' + _tail(out, 600)
    if keep_changes and _dirty():
        _, base = git('rev-parse', 'HEAD')
        return base.strip(), None
    git('checkout', '--quiet', '-B', BRANCH, 'origin/' + BRANCH)
    git('reset', '--quiet', '--hard', 'origin/' + BRANCH)
    git('clean', '-fdq')
    try:
        os.unlink(REPO_DIR / COMMIT_MSG)
    except FileNotFoundError:
        pass
    _, base = git('rev-parse', 'HEAD')
    return base.strip(), None


def _dirty():
    _, out = git('status', '--porcelain')
    return bool(out.strip())


def changed_files(base):
    """Everything that differs from base: commits Claude made anyway, staged, unstaged, untracked."""
    git('add', '-A')
    _, out = git('diff', '--cached', '--name-only', base)
    return [ln for ln in out.splitlines() if ln.strip()]


def save_patch(thread_id, base):
    git('add', '-A')
    _, diff = git('diff', '--cached', base)
    if diff.strip():
        p = PATCHES / ('%s-%d.diff' % (thread_id, int(time.time())))
        p.write_text(diff)
        return str(p)
    return ''


# ------------------------------------------------------------------ tests

_FAIL = re.compile(r'^(?:FAILED|ERROR) (\S+)', re.M)


def _pytest(cwd):
    code, out = run(['python', '-m', 'pytest', 'tests', '-q', '-rfE', '-p', 'no:cacheprovider'],
                    cwd=cwd, timeout=1800)
    fails = set(_FAIL.findall(out))
    if code not in (0, 1, 5) and not fails:   # collection crashed, interrupted, timed out
        fails = {'pytest exited %d' % code}
    return fails, out


def _gotest(cwd):
    go = ensure_go()
    if not go:
        return set(), 'Go is not available: the Kobo tests were skipped.'
    code, out = run([go, 'test', '-tags', 'sim', '.'], cwd=Path(cwd) / 'kobo' / 'app', timeout=1800)
    fails = set(re.findall(r'^--- FAIL: (\S+)', out, re.M))
    if code and not fails:
        fails = {'go test exited %d' % code}
    return fails, out


def checks(files):
    """[(name, fn)] the change calls for."""
    out = [('pytest', _pytest)]
    if any(f.startswith(('kobo/app/', 'kobo/kit/')) for f in files):
        out.append(('Kobo Go tests', _gotest))
    return out


def gate(files, base):
    """Run the checks on the change; anything failing is compared with base
    in a separate worktree. Returns (ok, report)."""
    report, new_fails = [], {}
    for name, fn in checks(files):
        fails, out = fn(REPO_DIR)
        if not fails:
            report.append('%s passed' % name)
            continue
        old = _baseline(name, fn, base)
        new = fails - old
        if new:  # a flaky test must not send Claude chasing it: it has to fail twice
            again, out = fn(REPO_DIR)
            new &= again
        if new:
            new_fails[name] = (sorted(new), out)
        else:
            report.append('%s: %d failing, all failing on %s already' % (name, len(fails), BRANCH))
    if not new_fails:
        return True, '; '.join(report)
    text = '\n\n'.join('%s — newly failing: %s\n\n%s' % (n, ', '.join(f[:20]), _tail(o, 4000))
                       for n, (f, o) in new_fails.items())
    return False, text


_baselines = {}


def _baseline(name, fn, base):
    key = (name, base)
    if key in _baselines:
        return _baselines[key]
    wt = DIR / 'tmp' / 'base'
    git('worktree', 'remove', '--force', str(wt))
    shutil.rmtree(wt, ignore_errors=True)
    code, _ = git('worktree', 'add', '--detach', str(wt), base)
    fails = set()
    if not code:
        fails, _ = fn(wt)
        git('worktree', 'remove', '--force', str(wt))
    _baselines.clear()
    _baselines[key] = fails
    return fails


# ------------------------------------------------------------------ Claude Code

def _step_of(block):
    """One line for a tool call: what Reuben sees ticking by while it works."""
    name, inp = block.get('name', ''), block.get('input') or {}
    for k in ('file_path', 'path', 'pattern', 'command', 'description', 'url', 'query'):
        if inp.get(k):
            v = str(inp[k]).replace(str(REPO_DIR) + '/', '').splitlines()[0]
            return '%s %s' % (name, v[:160])
    return name


class Stopped(Exception):
    pass


def claude(thread_id, prompt, session=None):
    """Run Claude Code to the end, streaming steps into the thread.
    Returns (result dict, session id). Raises Stopped."""
    args = [claude_bin(), '-p', '--output-format', 'stream-json', '--verbose',
            '--permission-mode', 'bypassPermissions', '--append-system-prompt',
            RULES.format(repo=REPO, branch=BRANCH, commit_msg=COMMIT_MSG)]
    if MODEL:
        args += ['--model', MODEL]
    if session:
        args += ['--resume', session]
    proc = subprocess.Popen(args, cwd=str(REPO_DIR), env=_env(), stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                            stderr=subprocess.STDOUT, text=True, bufsize=1, start_new_session=True,
                            **_demote_kwargs())
    proc.stdin.write(prompt)
    proc.stdin.close()
    stop = threading.Event()
    stopped = {'why': ''}

    def watch():
        started = time.time()
        while proc.poll() is None and not stop.wait(3):
            t = builder.get_thread(thread_id, messages=False)
            why = ''
            if t and t['state'] == 'stopping':
                why = 'Stopped.'
            elif time.time() - started > TIMEOUT:
                why = 'Stopped: it ran for more than %d minutes.' % (TIMEOUT // 60)
            if why:
                stopped['why'] = why
                try:
                    os.killpg(proc.pid, signal.SIGTERM)
                    time.sleep(5)
                    os.killpg(proc.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                return

    threading.Thread(target=watch, daemon=True, name='builder-watch').start()
    result, sid, steps, other = {}, session, 0, []
    for line in proc.stdout:
        line = line.strip()
        if not line:
            continue
        try:
            ev = json.loads(line)
        except ValueError:
            other.append(line)
            continue
        sid = ev.get('session_id') or sid
        if ev.get('type') == 'system' and ev.get('subtype') == 'init' and sid:
            builder.set_thread(thread_id, session_id=sid)
        elif ev.get('type') == 'assistant':
            for b in (ev.get('message') or {}).get('content') or []:
                if steps >= MAX_STEPS:
                    break
                if b.get('type') == 'tool_use':
                    builder.add_message(thread_id, 'step', _step_of(b))
                    steps += 1
                elif b.get('type') == 'text' and b.get('text', '').strip():
                    builder.add_message(thread_id, 'step', b['text'].strip()[:600])
                    steps += 1
        elif ev.get('type') == 'result':
            result = ev
    proc.wait()
    stop.set()
    if stopped['why']:
        raise Stopped(stopped['why'])
    if not result:
        result = {'is_error': True, 'result': 'Claude Code ended without a result (exit %s). %s'
                  % (proc.returncode, _tail('\n'.join(other), 1500))}
    return result, sid


def _transcript(thread_id):
    t = builder.get_thread(thread_id, limit=200)
    parts = []
    for m in t['messages']:
        if m['role'] == 'you':
            parts.append('Reuben: ' + m['text'])
        elif m['role'] == 'claude':
            parts.append('You replied: ' + m['text'])
    return '\n\n'.join(parts)


def _take_unhandled(thread_id):
    conn = builder._conn()
    rows = conn.execute("SELECT id, text FROM builder_messages WHERE thread_id = ? AND role = 'you' AND handled = 0 "
                        "ORDER BY id", (thread_id,)).fetchall()
    if rows:
        conn.execute('UPDATE builder_messages SET handled = 1 WHERE id IN (%s)' % ','.join('?' * len(rows)),
                     [r['id'] for r in rows])
        conn.commit()
    conn.close()
    return [r['text'] for r in rows]


def _has_unhandled(thread_id):
    conn = builder._conn()
    n = conn.execute("SELECT COUNT(*) c FROM builder_messages WHERE thread_id = ? AND role = 'you' AND handled = 0",
                     (thread_id,)).fetchone()['c']
    conn.close()
    return n > 0


# ------------------------------------------------------------------ one thread

def _finish(thread_id, state, **fields):
    if state in ('waiting', 'shipped', 'failed', 'undone') and _has_unhandled(thread_id):
        builder.add_message(thread_id, 'runner', 'You wrote while it was working: picking that up next.')
        state = 'queued'
    builder.set_thread(thread_id, state=state, **fields)


def work(thread_id):
    t = builder.get_thread(thread_id, messages=False)
    resumed = builder.get_state('interrupted') == thread_id
    builder.put_state('interrupted', None)
    builder.set_thread(thread_id, state='running')
    new = _take_unhandled(thread_id)   # taken now, so a failed start does not loop
    base, err = prepare(keep_changes=resumed)
    if err:
        builder.add_message(thread_id, 'runner', 'Could not start: %s Reply to try again.' % err)
        return _finish(thread_id, 'failed')

    session = t.get('session_id')
    if not session:
        # a first run (or a retry of one that never started): everything Reuben has said
        mine = [m['text'] for m in builder.get_thread(thread_id)['messages'] if m['role'] == 'you']
        prompt = '\n\n'.join(mine)
    elif new:
        prompt = '\n\n'.join(new)
    else:
        prompt = ('The server restarted while you were working on this. Your changes so far are still in the '
                  'working tree. Carry on and finish.')
    if session and not resumed and new:
        prompt = ('Reuben replied in this thread (the repository is back at the tip of %s, which includes '
                  'anything you shipped before):\n\n' % BRANCH) + prompt
    try:
        result, session = claude(thread_id, prompt, session)
        if result.get('is_error') and session and 'conversation' in str(result.get('result', '')).lower():
            # the session is gone (a new data volume): start again with the thread as context
            builder.add_message(thread_id, 'step', 'Earlier session not found: starting a new one with the thread so far.')
            result, session = claude(thread_id, 'This is a thread with Reuben so far:\n\n' + _transcript(thread_id)
                                     + '\n\nCarry on from his last message.')
    except Stopped as e:
        patch = save_patch(thread_id, base)
        builder.add_message(thread_id, 'runner', str(e) + ' Nothing was shipped.' +
                            (' The unfinished change is kept on the server at %s.' % patch if patch else ''))
        prepare()
        return _finish(thread_id, 'shipped' if t['commits'] else 'failed')
    cost = (t.get('cost_usd') or 0) + float(result.get('total_cost_usd') or 0)
    text = str(result.get('result') or '').strip()
    if result.get('is_error'):
        builder.add_message(thread_id, 'runner', 'Claude Code stopped with an error: ' + _tail(text, 1500))
        save_patch(thread_id, base)
        prepare()
        return _finish(thread_id, 'failed', cost_usd=cost, session_id=session)
    if text:
        builder.add_message(thread_id, 'claude', text)

    files = changed_files(base)
    if not files:
        return _finish(thread_id, 'waiting', cost_usd=cost, session_id=session)

    builder.add_message(thread_id, 'step', 'Testing %d changed file%s…' % (len(files), '' if len(files) == 1 else 's'))
    ok, report = gate(files, base)
    if not ok:
        builder.add_message(thread_id, 'step', 'Tests failed: sending them back to Claude once.')
        try:
            result, session = claude(thread_id, 'The runner\'s test gate failed on your change. Fix it without '
                                     'dropping the feature, then reply with one or two sentences on what was '
                                     'wrong.\n\n' + report, session)
        except Stopped as e:
            patch = save_patch(thread_id, base)
            builder.add_message(thread_id, 'runner', str(e) + ' Nothing was shipped. Kept at %s.' % patch)
            prepare()
            return _finish(thread_id, 'shipped' if t['commits'] else 'failed')
        cost += float(result.get('total_cost_usd') or 0)
        files = changed_files(base)
        ok, report = gate(files, base) if files else (False, 'the change disappeared')
        if not ok:
            patch = save_patch(thread_id, base)
            builder.add_message(thread_id, 'runner', 'Not shipped: the tests still fail.\n\n%s\n\nThe change is kept on '
                                'the server at %s. Reply to have Claude try again.' % (_tail(report, 2500), patch))
            prepare()
            return _finish(thread_id, 'failed', cost_usd=cost, session_id=session)

    sha, err = commit_and_push(thread_id, t['title'], base)
    if err:
        patch = save_patch(thread_id, base)
        builder.add_message(thread_id, 'runner', 'Not shipped: %s The change is kept at %s.' % (err, patch))
        prepare()
        return _finish(thread_id, 'failed', cost_usd=cost, session_id=session)
    where = []
    if any(not f.startswith('kobo/') for f in files):
        where.append('the server rebuilds and restarts in a few minutes')
    if any(f.startswith(('kobo/app/', 'kobo/kit/', 'kobo/dev/publish/')) for f in files):
        where.append('the Kobo build publishes a device update')
    builder.add_message(thread_id, 'runner', 'Shipped %s to %s (%s). %s.' % (
        sha[:7], BRANCH, report, '; '.join(where).capitalize() or 'Nothing deploys from it'))
    commits = (builder.get_thread(thread_id, messages=False)['commits'] or []) + [sha]
    _finish(thread_id, 'shipped', commits=commits, cost_usd=cost, session_id=session)


def commit_and_push(thread_id, title, base):
    msg = ''
    p = REPO_DIR / COMMIT_MSG
    if p.exists():
        msg = p.read_text().strip()
        p.unlink()
    if not msg:
        msg = 'Builder: ' + title
    msg += '\n\nBuilt by Claude Code from a brief (builder thread %s).' % thread_id
    git('reset', '--quiet', '--soft', base)   # anything Claude committed is folded in
    git('add', '-A')
    code, out = run(
        ['git','-c', 'safe.directory=*', '-c', 'user.name=' + GIT_NAME, '-c', 'user.email=' + GIT_EMAIL,
         'commit', '--quiet', '--no-verify', '-F', '-'], stdin=msg)
    if code:
        return None, 'git commit failed: ' + _tail(out, 500)
    for attempt in range(3):
        code, out = git_remote('push', '--quiet', 'origin', 'HEAD:' + BRANCH)
        if not code:
            _, sha = git('rev-parse', 'HEAD')
            return sha.strip(), None
        # main moved on while Claude worked: replay on top and try again
        git_remote('fetch', '--quiet', 'origin', BRANCH)
        code, rb = git('rebase', 'origin/' + BRANCH)
        if code:
            git('rebase', '--abort')
            return None, '%s moved on and the change no longer applies on top of it: %s' % (BRANCH, _tail(rb, 400))
    return None, 'GitHub refused the push: ' + _tail(out, 500)


def undo(thread_id):
    t = builder.get_thread(thread_id, messages=False)
    builder.set_thread(thread_id, state='running')
    base, err = prepare()
    if err:
        builder.add_message(thread_id, 'runner', 'Could not undo: ' + err)
        return _finish(thread_id, 'shipped')
    code, out = git('revert', '--no-edit', *reversed(t['commits']))
    if code:
        git('revert', '--abort')
        builder.add_message(thread_id, 'runner', 'Could not undo: later changes touch the same lines. '
                            + _tail(out, 600) + '\nReply to ask Claude to take it out by hand.')
        return _finish(thread_id, 'shipped')
    code, out = git_remote('push', '--quiet', 'origin', 'HEAD:' + BRANCH)
    if code:
        builder.add_message(thread_id, 'runner', 'Could not push the undo: ' + _tail(out, 500))
        prepare()
        return _finish(thread_id, 'shipped')
    _, sha = git('rev-parse', 'HEAD')
    builder.add_message(thread_id, 'runner', 'Undone: %s reverts %s and is on %s; it deploys like any push.'
                        % (sha.strip()[:7], ', '.join(c[:7] for c in t['commits']), BRANCH))
    _finish(thread_id, 'undone')


# ------------------------------------------------------------------ the loop

def _next():
    conn = builder._conn()
    r = conn.execute("""SELECT id, state FROM builder_threads WHERE state IN ('undo-queued', 'queued')
                        ORDER BY CASE state WHEN 'undo-queued' THEN 0 ELSE 1 END, updated_at LIMIT 1""").fetchone()
    conn.close()
    return dict(r) if r else None


def _heartbeat(state):
    while True:
        ready, reason = readiness()
        _, head = git('rev-parse', '--short', 'HEAD') if (REPO_DIR / '.git').exists() else (1, '')
        builder.put_state('heartbeat', {'at': builder.now(), 'ready': ready, 'reason': reason,
                                        'busy': state.get('busy'), 'head': head.strip(), 'claude': state.get('version', '')})
        time.sleep(15)


def loop():
    state = {}
    harden()
    # a run cut short by a restart (often our own deploy) is picked up again
    conn = builder._conn()
    for r in conn.execute("SELECT id, state FROM builder_threads WHERE state IN ('running', 'stopping')").fetchall():
        if r['state'] == 'stopping':
            conn.execute("UPDATE builder_threads SET state = 'failed' WHERE id = ?", (r['id'],))
        else:
            conn.execute("UPDATE builder_threads SET state = 'queued' WHERE id = ?", (r['id'],))
            builder.add_message(r['id'], 'runner', 'The server restarted mid-run: picking it up again.', conn=conn)
            builder.put_state('interrupted', r['id'])
    conn.commit()
    conn.close()
    if claude_bin():
        code, v = run([claude_bin(), '--version'], cwd=DIR, timeout=60)
        state['version'] = v.strip().splitlines()[0] if not code and v.strip() else ''
    threading.Thread(target=_heartbeat, args=(state,), daemon=True, name='builder-heartbeat').start()
    ready, reason = readiness()
    logger.info('builder: runner started (%s)', 'ready' if ready else 'not ready: ' + reason)
    while True:
        try:
            nxt = _next()
            ready, reason = readiness()
            if not nxt or not ready:
                time.sleep(5)
                continue
            state['busy'] = nxt['id']
            logger.info('builder: %s %s', 'undoing' if nxt['state'] == 'undo-queued' else 'working on', nxt['id'])
            if nxt['state'] == 'undo-queued':
                undo(nxt['id'])
            else:
                work(nxt['id'])
        except Exception as e:  # noqa: BLE001 - the loop must survive anything one thread does
            logger.exception('builder: run failed')
            if state.get('busy'):
                builder.add_message(state['busy'], 'runner', 'The builder hit an error: %s' % e)
                builder.set_thread(state['busy'], state='failed')
            time.sleep(10)
        finally:
            state['busy'] = None


def start(db):
    """Start the runner thread (worker.py). Off with BUILDER_RUNNER=0."""
    if os.environ.get('BUILDER_RUNNER', '1') == '0':
        return
    builder._db = db
    builder.ensure_schema(db)
    threading.Thread(target=loop, daemon=True, name='builder').start()
