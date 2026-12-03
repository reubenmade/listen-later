"""Read by gunicorn from the working directory (/app) at every start; the
command line in docker-compose.yml still sets bind, workers and timeout.

Its one job: run the builder's live tree when there is one newer than this
image (live.py), and restart when that changes."""

import os
import signal
import threading
import time

import live

_tree = live.choose()
if _tree and live.count_start('web', _tree):
    chdir = _tree               # gunicorn chdirs here and puts it first on sys.path
    os.environ['LIVE_RUNNING'] = _tree
else:
    os.environ.pop('LIVE_RUNNING', None)


def when_ready(server):
    """In the master: when the live pointer moves, shut down gracefully;
    Docker starts the container again on the code it now points at."""
    def watch():
        while True:
            time.sleep(3)
            try:
                if live.moved():
                    server.log.info('live: the code to run changed; restarting')
                    os.kill(os.getpid(), signal.SIGTERM)
                    return
            except Exception as e:  # noqa: BLE001 - never take the server down from here
                server.log.warning('live: watch failed: %s', e)
    if os.environ.get('LIVE_DEPLOY', '1') != '0':
        threading.Thread(target=watch, daemon=True, name='live-watch').start()
