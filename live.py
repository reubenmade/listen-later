"""Code deployed on the server, without an image build.

Python needs no build step, so a change the builder ships (builder_runner.py)
can run as soon as it is on main: the runner unpacks that commit into
<data>/live/<sha>/ (owned by root; the `builder` user cannot write it) and
points <data>/live/current.json at it. Each process then switches to it:

  * web: gunicorn.conf.py (from the image) chdirs into the live tree before
    the app is imported, and its master exits when the pointer moves, so
    Docker restarts it on the new code (a few seconds of 502).
  * worker: worker.py's first lines re-exec into the live tree's worker.py,
    and its loop exits between jobs when the pointer moves.
  * cleanup: re-execs like the worker.

The image stays the source of truth. A live tree is used only while it is
newer than the code baked into the image (commit times: IMAGE_TIME, which the
Docker build records). So the next image GitHub builds — a push from
anywhere else, or the weekly rebuild — takes over by itself, and the live
tree is ignored from then on.

Safety:
  * a tree that keeps crashing (3 starts of one process within 3 minutes) is
    marked bad and never chosen again; the process falls back to the image;
  * the runner probes /health after switching and, if the web does not come
    back, marks the tree bad (the web then restarts on the image's code) and
    reverts the commit on main;
  * only commits whose changes need nothing new from the image are deployed
    this way (no Dockerfile, requirements or compose change; see eligible()).

This module is imported by the image's own gunicorn.conf.py, worker.py and
cleanup.py before anything else, so keep it dependency-free.
"""

import json
import os
import sys
import time

APP_DIR = os.path.dirname(os.path.abspath(__file__))


def _data_dir():
    db = os.environ.get('DATABASE_PATH', 'listen_later.db')
    return os.path.dirname(os.path.abspath(db))


def live_dir():
    return os.environ.get('LIVE_DIR') or os.path.join(_data_dir(), 'live')


def _read(name, default):
    try:
        with open(os.path.join(live_dir(), name)) as f:
            return json.load(f)
    except (OSError, ValueError):
        return default


def _write(name, value):
    d = live_dir()
    os.makedirs(d, exist_ok=True)
    tmp = os.path.join(d, name + '.tmp')
    with open(tmp, 'w') as f:
        json.dump(value, f)
    os.replace(tmp, os.path.join(d, name))


def image_time():
    try:
        return int(os.environ.get('IMAGE_TIME') or 0)
    except ValueError:
        return 0


def current():
    """{"sha", "time", "dir"} of the live tree, or None."""
    return _read('current.json', None)


def choose():
    """The directory to run from: a live tree, or None for the image's own code."""
    if os.environ.get('LIVE_DEPLOY', '1') == '0':
        return None
    cur = current()
    if not cur or not cur.get('sha') or not cur.get('dir'):
        return None
    if cur['sha'] in _read('bad.json', []):
        return None
    if int(cur.get('time') or 0) <= image_time():
        return None   # the image already has this commit, or a newer one
    if not os.path.isfile(os.path.join(cur['dir'], 'app.py')):
        return None
    return cur['dir']


def mark_bad(sha, why=''):
    bad = _read('bad.json', [])
    if sha not in bad:
        bad.append(sha)
        _write('bad.json', bad[-50:])
    print('live: %s marked bad%s' % (sha[:7], ': ' + why if why else ''), file=sys.stderr)


def count_start(process, d):
    """Record a start of `process` on tree `d`; mark the tree bad (and return
    False) when it is crash-looping."""
    cur = current() or {}
    sha = cur.get('sha', '')
    starts = _read('starts.json', {})
    key = '%s:%s' % (process, sha)
    now = time.time()
    recent = [t for t in starts.get(key, []) if now - t < 180] + [now]
    starts = {k: v for k, v in starts.items() if k.endswith(':' + sha)}  # forget older trees
    starts[key] = recent
    try:
        _write('starts.json', starts)
    except OSError:
        pass
    if len(recent) > 3:
        mark_bad(sha, '%s started %d times in 3 minutes' % (process, len(recent)))
        return False
    return True


def exec_if_live(process, script):
    """At the top of a script from the image: continue in the live tree instead."""
    d = choose()
    if not d:
        return
    here = os.path.dirname(os.path.abspath(sys.argv[0]))
    if os.path.realpath(here) == os.path.realpath(d):
        return   # already running the live tree
    if not count_start(process, d):
        return
    os.environ['LIVE_RUNNING'] = d
    os.chdir(d)
    os.execv(sys.executable, [sys.executable, os.path.join(d, script)] + sys.argv[1:])


def running():
    """The live tree this process runs, or None for the image's code."""
    return os.environ.get('LIVE_RUNNING') or None


def moved():
    """The code this process should be running is no longer what it runs."""
    return (choose() or None) != running()


# ------------------------------------------------------------------ the runner's side

# Files whose change needs a new image (or a hand-made change on the server).
NEEDS_IMAGE = ('Dockerfile', 'Dockerfile.caddy', 'Dockerfile.ddclient', '.dockerignore', 'requirements.txt',
               'requirements-dev.txt', 'docker-compose.yml', 'docker-compose.dev.yml', 'Caddyfile',
               'gunicorn.conf.py', 'live.py')


def eligible(files):
    """Can these changed files go live without an image build? (server side only)"""
    server = [f for f in files if not f.startswith('kobo/')]
    if not server:
        return False
    return not any(f in NEEDS_IMAGE or f.startswith('.github/') for f in server)
