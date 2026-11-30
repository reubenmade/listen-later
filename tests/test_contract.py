"""The device and the old agent endpoints keep working unchanged: every field
recorded from `main` (tests/snapshots/main_contract.json, made by
tests/fixture_data.py on main) is still there, with the same value, when this
branch starts on a copy of main's populated database."""

import json
import os
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SNAP = os.path.join(ROOT, 'tests', 'snapshots')

# values that are times of the run itself
VOLATILE = {'server_time', 'updated_at', 'days_since_last_activity', 'generated_at', 'received_at'}
# rows written during the run (their created_at is "now")
VOLATILE_PATHS = {'suggestions_after_post.json.suggestions[0].created_at'}


def contained(base, cur, path=''):
    """Every key/value of `base` is in `cur` (cur may have more keys)."""
    out = []
    if isinstance(base, dict):
        if not isinstance(cur, dict):
            return [f'{path}: was an object, now {type(cur).__name__}']
        for k, v in base.items():
            if k not in cur:
                out.append(f'{path}.{k}: missing')
            elif k not in VOLATILE and f'{path}.{k}'.lstrip('.') not in VOLATILE_PATHS:
                out += contained(v, cur[k], f'{path}.{k}')
    elif isinstance(base, list):
        if not isinstance(cur, list) or len(base) != len(cur):
            return [f'{path}: list of {len(base)} became {len(cur) if isinstance(cur, list) else cur!r}']
        for i, (a, b) in enumerate(zip(base, cur)):
            out += contained(a, b, f'{path}[{i}]')
    elif base != cur:
        out.append(f'{path}: {base!r} became {cur!r}')
    return out


def test_device_and_agent_contract_unchanged():
    out = os.path.join(tempfile.mkdtemp(prefix='pkm-contract-'), 'now.json')
    r = subprocess.run([sys.executable, os.path.join(ROOT, 'tests', 'fixture_data.py'), 'check', out,
                        os.path.join(SNAP, 'main_populated.sqlite')], cwd=ROOT, capture_output=True, text=True)
    assert r.returncode == 0, r.stderr[-3000:]
    base = json.load(open(os.path.join(SNAP, 'main_contract.json')))
    now = json.load(open(out))
    problems = []
    for key, value in base.items():
        if key == 'push_first':  # made while building the fixture on main, not re-run
            continue
        problems += contained(value, now.get(key), key)
    assert not problems, '\n'.join(problems)
    # and the additive parts are there
    sync = now['sync']['json']
    assert sync['schema'] == 2
    assert isinstance(sync['feed'], list) and isinstance(sync['collections'], list)
    for a in now['annotations_all']['json']['annotations']:
        assert a['author'] == 'user' and 'parent_id' in a
