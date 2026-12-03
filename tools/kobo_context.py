#!/usr/bin/env python3
"""Ask Reuben's Kobo for context, from inside a builder run.

    python tools/kobo_context.py log [LINES] --why "..."     the tail of the app's log (default 200, max 1000)
    python tools/kobo_context.py screen [top] --why "..."    a PNG of the screen (default: the screen under
                                                             the control centre / Claude screen; "top": as shown)
    python tools/kobo_context.py state --why "..."           build, screen, device settings, last sync, update
    python tools/kobo_context.py files --why "..."           the files in its data folder (names and sizes)
    python tools/kobo_context.py file PATH --why "..."       one file from its data folder (PATH relative to it)

Prints the answer (text), or the path of the saved PNG, which you can then
read. Every request and what it was for is shown to Reuben, so ask only for
what you need and say why in a few words. The Kobo answers after its next
sync, or within about 15 seconds while the Claude screen is open on it; this
waits up to --wait seconds (default 300). It may refuse (Reuben can switch
answering off; it never sends its config, token or secret-looking files).

Works only inside a builder run (builder_runner.py sets BUILDER_CONTEXT_URL
and BUILDER_CONTEXT_TOKEN); see builder_context.py.
"""

import argparse
import base64
import json
import os
import sys
import tempfile
import time
import urllib.error
import urllib.request


def call(method, path, body=None):
    url = os.environ['BUILDER_CONTEXT_URL'].rstrip('/') + path
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method, headers={
        'X-Builder-Context': os.environ['BUILDER_CONTEXT_TOKEN'], 'Content-Type': 'application/json'})
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return json.loads(r.read())
    except urllib.error.HTTPError as e:
        try:
            msg = json.loads(e.read()).get('error') or e.reason
        except ValueError:
            msg = e.reason
        sys.exit('kobo_context: %s (HTTP %d)' % (msg, e.code))


def main():
    p = argparse.ArgumentParser(description='Ask the Kobo for context (builder runs only).')
    p.add_argument('kind', choices=['log', 'screen', 'state', 'files', 'file'])
    p.add_argument('arg', nargs='?', default='')
    p.add_argument('--why', required=True, help='why you need it, in a few words (Reuben sees this)')
    p.add_argument('--wait', type=int, default=300, help='seconds to wait for the Kobo (default 300)')
    p.add_argument('--out', help='where to save a PNG (default: a temporary file)')
    p.add_argument('--id', help='keep waiting on a request made earlier, instead of asking again')
    a = p.parse_args()
    if not os.environ.get('BUILDER_CONTEXT_URL') or not os.environ.get('BUILDER_CONTEXT_TOKEN'):
        sys.exit('kobo_context: only works inside a builder run on the server')
    if a.kind == 'file' and not a.arg:
        sys.exit('kobo_context: file needs a PATH (see: files)')
    if a.id:
        rid = a.id
    else:
        rid = call('POST', '/api/builder/context', {'kind': a.kind, 'arg': a.arg, 'reason': a.why})['id']
    deadline = time.time() + max(a.wait, 5)
    print('Asked the Kobo (request %s); waiting for it…' % rid, file=sys.stderr)
    while True:
        r = call('GET', '/api/builder/context/' + rid)
        if r['state'] != 'pending':
            break
        if time.time() > deadline:
            sys.exit('kobo_context: the Kobo has not answered yet (it answers after a sync, or while the '
                     'Claude screen is open on it). The request stays open for this run: wait on it again '
                     'with --id %s, or carry on without it.' % rid)
        time.sleep(3)
    if r['state'] == 'refused':
        sys.exit('kobo_context: the Kobo refused: %s' % (r.get('note') or 'no reason given'))
    if r['state'] != 'answered':
        sys.exit('kobo_context: request %s' % r['state'])
    data = base64.b64decode(r.get('data_b64') or '')
    if r.get('note'):
        print('(Kobo: %s)' % r['note'], file=sys.stderr)
    if (r.get('mime') or '').startswith('image/'):
        out = a.out or tempfile.mkstemp(prefix='kobo-%s-' % a.kind, suffix='.png')[1]
        with open(out, 'wb') as f:
            f.write(data)
        print(out)
    else:
        sys.stdout.write(data.decode('utf-8', 'replace'))
        if data and not data.endswith(b'\n'):
            print()


if __name__ == '__main__':
    main()
