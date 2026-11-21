#!/usr/bin/env python3
"""
Container health check, shared by every service built from this image.

    python healthcheck.py web      # GET localhost:5000/health (the default)
    python healthcheck.py worker   # heartbeat file is recent

The worker serves no HTTP, so asking it for /health always failed and it
always reported unhealthy. Instead it touches WORKER_HEARTBEAT_FILE on every
loop iteration and between long-running steps; this checks the file is no
older than WORKER_HEARTBEAT_MAX_AGE seconds.

Kept free of app imports (no models, no logging setup) so it is cheap to run
every 30 seconds.
"""
import os
import sys
import time

DEFAULT_HEARTBEAT_FILE = '/tmp/listen-later-worker.heartbeat'
DEFAULT_MAX_AGE = 2400


def check_web() -> int:
    import requests
    port = os.environ.get('PORT', '5000')
    try:
        requests.get(f'http://localhost:{port}/health', timeout=5).raise_for_status()
    except Exception as e:
        print(f'web unhealthy: {e}')
        return 1
    return 0


def check_worker() -> int:
    path = os.environ.get('WORKER_HEARTBEAT_FILE', DEFAULT_HEARTBEAT_FILE)
    max_age = int(os.environ.get('WORKER_HEARTBEAT_MAX_AGE', DEFAULT_MAX_AGE))
    try:
        age = time.time() - os.path.getmtime(path)
    except OSError:
        print(f'worker unhealthy: no heartbeat at {path}')
        return 1
    if age > max_age:
        print(f'worker unhealthy: last heartbeat {int(age)}s ago (limit {max_age}s)')
        return 1
    return 0


def main(argv) -> int:
    role = argv[1] if len(argv) > 1 else os.environ.get('SERVICE_ROLE', 'web')
    if role == 'worker':
        return check_worker()
    return check_web()


if __name__ == '__main__':
    sys.exit(main(sys.argv))
