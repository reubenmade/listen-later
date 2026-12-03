"""The builder: Reuben briefs Claude Code, which works on this repository
inside the server's own worker container and ships the change to `main`.

A *thread* is one piece of work. Reuben opens it with a brief (from the Kobo's
control centre or the /builder page), Claude Code works on a clone of the
repository, and the runner (builder_runner.py, in the worker container) tests,
commits and pushes what it changed. Reuben can reply in the same thread to ask
for more (Claude resumes the same session), or undo what it shipped.

States:
    queued        waiting for the runner (a new brief, or a reply)
    running       Claude Code is working on it
    waiting       Claude answered without changing anything (often a question)
    shipped       pushed to main; the server rebuilds by itself
    failed        stopped without shipping; the last message says why
    stopping      Reuben pressed Stop while it ran
    undo-queued   Reuben asked for what it shipped to be reverted
    undone        reverted and pushed

This module is storage plus the HTTP API. The device (bearer token) and the
logged-in web session share the API, exactly like kobo_sync.py.
"""

import json
import logging
import uuid
from datetime import datetime, timezone

from flask import Blueprint, abort, jsonify, render_template_string, request
from flask_login import login_required

logger = logging.getLogger(__name__)
bp = Blueprint('builder', __name__)
_db = None

BUSY = ('queued', 'running', 'stopping', 'undo-queued')
MAX_TEXT = 8000          # one message from Reuben
MAX_STORED = 20000       # one message from Claude or the runner
HEARTBEAT_STALE = 60     # seconds without a heartbeat = the runner is not running


def init_app(app, db, require_device):
    global _db
    _db = db
    ensure_schema(db)
    # the device and the web page share these; require_device also admits
    # the admin login session
    for rule, fn, methods in (
        ('/api/builder', api_status, ['GET']),
        ('/api/builder/threads', api_threads, ['GET', 'POST']),
        ('/api/builder/threads/<thread_id>', api_thread, ['GET']),
        ('/api/builder/threads/<thread_id>/messages', api_reply, ['POST']),
        ('/api/builder/threads/<thread_id>/stop', api_stop, ['POST']),
        ('/api/builder/threads/<thread_id>/undo', api_undo, ['POST']),
    ):
        bp.add_url_rule(rule, fn.__name__, require_device(fn), methods=methods)
    import builder_context   # the builder asks the Kobo for its log, screen, files
    builder_context.ensure_schema()
    builder_context.add_routes(bp, require_device)
    app.register_blueprint(bp)


def ensure_schema(db):
    """Additive only, like pkm/schema.py: safe at every start, from every process."""
    conn = db.get_connection()
    conn.execute('''CREATE TABLE IF NOT EXISTS builder_threads (
        id TEXT PRIMARY KEY,
        title TEXT NOT NULL,
        state TEXT NOT NULL,
        source TEXT,                 -- kobo | web
        session_id TEXT,             -- Claude Code session, resumed on a reply
        commits TEXT NOT NULL DEFAULT '[]',   -- JSON list of shas it pushed
        cost_usd REAL NOT NULL DEFAULT 0,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL)''')
    conn.execute('''CREATE TABLE IF NOT EXISTS builder_messages (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        thread_id TEXT NOT NULL,
        role TEXT NOT NULL,          -- you | claude | step | runner
        text TEXT NOT NULL,
        handled INTEGER NOT NULL DEFAULT 0,   -- a "you" message the runner has passed on
        created_at TEXT NOT NULL)''')
    cols = {r[1] for r in conn.execute('PRAGMA table_info(builder_messages)').fetchall()}
    if 'ink' not in cols:   # the picture of a handwritten brief, for Claude to look at
        conn.execute('ALTER TABLE builder_messages ADD COLUMN ink TEXT')
    conn.execute('CREATE INDEX IF NOT EXISTS idx_builder_messages_thread ON builder_messages(thread_id, id)')
    conn.execute('CREATE TABLE IF NOT EXISTS builder_state (key TEXT PRIMARY KEY, value TEXT)')
    conn.commit()
    conn.close()


def now():
    return datetime.now(timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ')


# ------------------------------------------------------------------ storage

def _conn():
    return _db.get_connection()


def _thread_dict(r):
    d = dict(r)
    try:
        d['commits'] = json.loads(d.get('commits') or '[]')
    except ValueError:
        d['commits'] = []
    return d


def get_thread(thread_id, messages=True, limit=200):
    conn = _conn()
    r = conn.execute('SELECT * FROM builder_threads WHERE id = ?', (thread_id,)).fetchone()
    if not r:
        conn.close()
        return None
    t = _thread_dict(r)
    if messages:
        rows = conn.execute('''SELECT * FROM (SELECT id, role, text, ink, created_at FROM builder_messages
                               WHERE thread_id = ? ORDER BY id DESC LIMIT ?) ORDER BY id''',
                            (thread_id, limit)).fetchall()
        t['messages'] = [dict(m) for m in rows]
    conn.close()
    return t


def list_threads(limit=30):
    conn = _conn()
    rows = conn.execute('SELECT * FROM builder_threads ORDER BY updated_at DESC LIMIT ?', (limit,)).fetchall()
    out = []
    for r in rows:
        t = _thread_dict(r)
        last = conn.execute('''SELECT role, text, created_at FROM builder_messages
                               WHERE thread_id = ? AND role IN ('claude', 'runner', 'you')
                               ORDER BY id DESC LIMIT 1''', (t['id'],)).fetchone()
        t['last'] = dict(last) if last else None
        out.append(t)
    conn.close()
    return out


def add_message(thread_id, role, text, handled=None, conn=None, ink=None):
    own = conn is None
    conn = conn or _conn()
    text = (text or '').strip()[:MAX_STORED]
    if handled is None:
        handled = 0 if role == 'you' else 1
    conn.execute('INSERT INTO builder_messages (thread_id, role, text, handled, created_at, ink) VALUES (?, ?, ?, ?, ?, ?)',
                 (thread_id, role, text, handled, now(), ink))
    conn.execute('UPDATE builder_threads SET updated_at = ? WHERE id = ?', (now(), thread_id))
    if own:
        conn.commit()
        conn.close()


def set_thread(thread_id, **fields):
    if 'commits' in fields:
        fields['commits'] = json.dumps(fields['commits'])
    fields['updated_at'] = now()
    cols = ', '.join('%s = ?' % k for k in fields)
    conn = _conn()
    conn.execute('UPDATE builder_threads SET %s WHERE id = ?' % cols, (*fields.values(), thread_id))
    conn.commit()
    conn.close()


def _title_of(text):
    line = next((ln.strip() for ln in text.splitlines() if ln.strip()), 'Untitled')
    line = line[len(HANDWRITTEN):].strip() if line.startswith(HANDWRITTEN) else line
    return line if len(line) <= 70 else line[:67].rstrip() + '…'


HANDWRITTEN = '[handwritten] '


def handwriting(blocks, typed=''):
    """A brief written with the pen (the Kobo sends its note blocks): the
    picture of the ink, saved where Claude can look at it, and the server's
    transcription of it. Returns (text to add, picture path or None)."""
    inks = [b for b in blocks or [] if isinstance(b, dict) and b.get('t') == 'ink' and b.get('strokes')]
    if not inks:
        return '', None
    from pkm import ink
    import builder_runner
    png = ink.render_note({'blocks': inks})
    if not png:
        return '', None
    d = builder_runner.DIR / 'ink'
    d.mkdir(parents=True, exist_ok=True)
    path = d / ('%s.png' % uuid.uuid4().hex[:16])
    path.write_bytes(png)
    try:
        d.chmod(0o755)
        path.chmod(0o644)
    except OSError:
        pass
    said = ''
    if ink.configured():
        try:
            note = '\n\nHe also typed this with it: "%s"' % typed[:1500] if typed else ''
            data, _ = ink._ask(ink.BRIEF_PROMPT.format(typed=note), png, timeout=12)
            said = (data.get('transcript') or '').strip()
        except Exception as e:
            logger.warning('builder: reading a handwritten brief failed: %s', e)
    if not said:
        said = '(not read: Claude will look at the handwriting itself)'
    return HANDWRITTEN + said, str(path)


def _compose(text, blocks):
    text = (text or '').strip()
    written, picture = handwriting(blocks, text)
    if written:
        text = (text + '\n\n' + written).strip()
    return text, picture


def create_thread(text, source='web', blocks=None):
    text, picture = _compose(text, blocks)
    if not text:
        raise ValueError('Say what you would like built.')
    tid = uuid.uuid4().hex[:12]
    conn = _conn()
    conn.execute('''INSERT INTO builder_threads (id, title, state, source, created_at, updated_at)
                    VALUES (?, ?, 'queued', ?, ?, ?)''', (tid, _title_of(text), source, now(), now()))
    add_message(tid, 'you', text[:MAX_TEXT], conn=conn, ink=picture)
    conn.commit()
    conn.close()
    logger.info('builder: new thread %s from %s: %s', tid, source, _title_of(text))
    return get_thread(tid)


def reply(thread_id, text, blocks=None):
    text, picture = _compose(text, blocks)
    if not text:
        raise ValueError('The reply is empty.')
    t = get_thread(thread_id, messages=False)
    if not t:
        raise LookupError('No such thread.')
    if t['state'] in ('undo-queued',):
        raise ValueError('Wait for the undo to finish first.')
    conn = _conn()
    add_message(thread_id, 'you', text[:MAX_TEXT], conn=conn, ink=picture)
    # A reply while it runs is picked up when this run ends: the runner sees
    # an unhandled message and queues the thread again.
    if t['state'] not in ('running', 'stopping'):
        conn.execute("UPDATE builder_threads SET state = 'queued' WHERE id = ?", (thread_id,))
    conn.commit()
    conn.close()
    return get_thread(thread_id)


def stop(thread_id):
    t = get_thread(thread_id, messages=False)
    if not t:
        raise LookupError('No such thread.')
    if t['state'] == 'running':
        set_thread(thread_id, state='stopping')
    elif t['state'] in ('queued', 'undo-queued'):
        set_thread(thread_id, state='failed' if not t['commits'] else 'shipped')
        add_message(thread_id, 'runner', 'Stopped before it started.')
    return get_thread(thread_id)


def undo(thread_id):
    t = get_thread(thread_id, messages=False)
    if not t:
        raise LookupError('No such thread.')
    if not t['commits'] or t['state'] in BUSY or t['state'] == 'undone':
        raise ValueError('There is nothing shipped to undo (or it is still busy).')
    set_thread(thread_id, state='undo-queued')
    add_message(thread_id, 'runner', 'Undo asked for: reverting what this thread shipped.')
    return get_thread(thread_id)


# ------------------------------------------------------------------ runner state

def get_state(key, default=None):
    conn = _conn()
    r = conn.execute('SELECT value FROM builder_state WHERE key = ?', (key,)).fetchone()
    conn.close()
    if not r:
        return default
    try:
        return json.loads(r['value'])
    except ValueError:
        return default


def put_state(key, value):
    conn = _conn()
    conn.execute('INSERT INTO builder_state (key, value) VALUES (?, ?) '
                 'ON CONFLICT(key) DO UPDATE SET value = excluded.value', (key, json.dumps(value)))
    conn.commit()
    conn.close()


def runner_status():
    """What the runner last said about itself: is it alive, can it work, on what."""
    hb = get_state('heartbeat') or {}
    alive = False
    if hb.get('at'):
        try:
            at = datetime.strptime(hb['at'], '%Y-%m-%dT%H:%M:%SZ').replace(tzinfo=timezone.utc)
            alive = (datetime.now(timezone.utc) - at).total_seconds() < HEARTBEAT_STALE
        except ValueError:
            pass
    ready = alive and bool(hb.get('ready'))
    reason = hb.get('reason') or ''
    if not alive:
        reason = 'the builder is not running on the server (it runs in the worker container)'
    return {'alive': alive, 'ready': ready, 'reason': reason, 'busy': hb.get('busy') if alive else None,
            'head': hb.get('head', ''), 'claude': hb.get('claude', '')}


# ------------------------------------------------------------------ API

def _brief(t, device=False):
    """A thread for the list. The device gets the messages too (one fetch
    shows everything offline), without the step-by-step tool lines."""
    out = {k: t[k] for k in ('id', 'title', 'state', 'source', 'commits', 'created_at', 'updated_at')}
    out['last'] = t.get('last')
    if device:
        full = get_thread(t['id'], limit=60)
        out['messages'] = [m for m in full['messages'] if m['role'] != 'step'][-30:]
        steps = [m for m in full['messages'] if m['role'] == 'step']
        out['step'] = steps[-1]['text'] if steps and t['state'] in ('running', 'stopping') else ''
    return out


def api_status():
    return jsonify(runner_status())


def api_threads():
    if request.method == 'POST':
        body = request.get_json(silent=True) or {}
        try:
            t = create_thread(body.get('text', ''), source=body.get('source') or 'web', blocks=body.get('blocks'))
        except ValueError as e:
            return jsonify({'error': str(e)}), 400
        return jsonify({'thread': t, 'status': runner_status()})
    device = request.args.get('full') == '1'
    limit = min(max(int(request.args.get('limit', 20) or 20), 1), 50)
    import builder_context
    return jsonify({'threads': [_brief(t, device) for t in list_threads(limit)], 'status': runner_status(),
                    # requests from Claude the Kobo has not answered yet (builder_context.py)
                    'context_pending': builder_context.pending_count()})


def api_thread(thread_id):
    t = get_thread(thread_id)
    if not t:
        abort(404)
    return jsonify({'thread': t, 'status': runner_status()})


def _act(fn, thread_id, *args):
    try:
        return jsonify({'thread': fn(thread_id, *args), 'status': runner_status()})
    except LookupError as e:
        return jsonify({'error': str(e)}), 404
    except ValueError as e:
        return jsonify({'error': str(e)}), 400


def api_reply(thread_id):
    body = request.get_json(silent=True) or {}
    return _act(reply, thread_id, body.get('text', ''), body.get('blocks'))


def api_stop(thread_id):
    return _act(stop, thread_id)


def api_undo(thread_id):
    return _act(undo, thread_id)


# ------------------------------------------------------------------ web page

@bp.route('/builder')
@bp.route('/build')
@bp.route('/read/claude')   # inside the reader app's scope: opens in the installed web app
@login_required
def page():
    in_reader = request.path.startswith('/read')
    return render_template_string(_PAGE, back_href='/read' if in_reader else '/',
                                  back_label='Reader' if in_reader else 'Listen Later')


_PAGE = r'''<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="apple-mobile-web-app-capable" content="yes">
<title>Claude</title>
<style>
:root{--bg:#fbfaf7;--fg:#1d1c1a;--mute:#6d6a64;--line:#e2ded6;--card:#fff;--acc:#1d1c1a;--ok:#2f6b3a;--bad:#9b2c2c}
@media (prefers-color-scheme:dark){:root{--bg:#161514;--fg:#ecebe8;--mute:#9a968f;--line:#2e2c29;--card:#1f1e1c;--acc:#ecebe8;--ok:#7fc28b;--bad:#e58a8a}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}
main{max-width:860px;margin:0 auto;padding:calc(24px + env(safe-area-inset-top)) calc(16px + env(safe-area-inset-right)) calc(80px + env(safe-area-inset-bottom)) calc(16px + env(safe-area-inset-left))}
h1{font-size:24px;margin:0 0 4px}.mute{color:var(--mute)}a{color:inherit}
.status{font-size:14px;margin-bottom:20px}
textarea{width:100%;min-height:110px;padding:12px;border:1px solid var(--line);border-radius:10px;background:var(--card);color:var(--fg);font:inherit;resize:vertical}
button{font:inherit;padding:8px 16px;border-radius:8px;border:1px solid var(--acc);background:var(--acc);color:var(--bg);cursor:pointer}
button.ghost{background:transparent;color:var(--fg);border-color:var(--line)}
button:disabled{opacity:.5;cursor:default}
.row{display:flex;gap:8px;align-items:center;margin-top:8px;flex-wrap:wrap}
.thread{border:1px solid var(--line);background:var(--card);border-radius:12px;padding:14px 16px;margin-top:12px;cursor:pointer}
.thread h3{margin:0;font-size:16px}.pill{font-size:12px;padding:2px 8px;border-radius:99px;border:1px solid var(--line);margin-left:8px;white-space:nowrap}
.pill.shipped{color:var(--ok);border-color:var(--ok)}.pill.failed{color:var(--bad);border-color:var(--bad)}
.msg{white-space:pre-wrap;padding:10px 0;border-top:1px solid var(--line)}
.msg .who{font-size:12px;font-weight:600;text-transform:uppercase;letter-spacing:.04em;color:var(--mute)}
.msg.step{font-size:13px;color:var(--mute);padding:3px 0;border:0}
.msg.runner{color:var(--mute)}
.err{color:var(--bad)}
</style></head><body><main>
<p><a href="{{ back_href }}">← {{ back_label }}</a></p>
<h1>Claude</h1>
<p class="mute">Brief Claude Code. It works on the repository in the server's worker container, runs the tests, pushes to main, and the server rebuilds itself.</p>
<div class="status" id="status"></div>
<div id="new">
  <textarea id="brief" placeholder="What should be built or changed?"></textarea>
  <div class="row"><button id="send">Start a thread</button><span id="err" class="err"></span></div>
</div>
<div id="list"></div>
<div id="one" hidden>
  <p><a href="#" id="back">← All threads</a></p>
  <h2 id="t-title" style="margin:0"></h2>
  <div class="mute" id="t-meta"></div>
  <div id="t-msgs" style="margin-top:12px"></div>
  <textarea id="reply" placeholder="Reply, or ask for more"></textarea>
  <div class="row"><button id="t-reply">Send</button><button class="ghost" id="t-stop">Stop</button><button class="ghost" id="t-undo">Undo what it shipped</button><span id="t-err" class="err"></span></div>
</div>
</main>
<script>
const $=id=>document.getElementById(id);let open=null,timer=null;
const label={queued:'queued',running:'working',waiting:'replied',shipped:'shipped',failed:'failed',stopping:'stopping','undo-queued':'undoing',undone:'undone'};
const esc=s=>String(s).replace(/[&<>"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));
const when=t=>new Date(t).toLocaleString([], {dateStyle:'medium',timeStyle:'short'});
async function api(path,body){const r=await fetch(path,body?{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)}:{});const j=await r.json().catch(()=>({}));if(!r.ok)throw new Error(j.error||('HTTP '+r.status));return j}
function showStatus(s){$('status').innerHTML=s.ready?('<span style="color:var(--ok)">●</span> Ready'+(s.busy?' · working on a thread':'')+(s.claude?' · '+esc(s.claude):'')):('<span class="err">●</span> Not ready: '+esc(s.reason))}
async function loadList(){const j=await api('/api/builder/threads');showStatus(j.status);
 $('list').innerHTML=j.threads.map(t=>`<div class="thread" data-id="${t.id}"><h3>${esc(t.title)}<span class="pill ${t.state}">${label[t.state]||t.state}</span></h3><div class="mute" style="font-size:14px">${when(t.updated_at)}${t.last?' · '+esc(t.last.text.slice(0,140)):''}</div></div>`).join('')||'<p class="mute">No threads yet.</p>';
 document.querySelectorAll('.thread').forEach(e=>e.onclick=()=>show(e.dataset.id))}
async function show(id){open=id;location.hash=id;$('new').hidden=true;$('list').hidden=true;$('one').hidden=false;await loadOne()}
async function loadOne(){const j=await api('/api/builder/threads/'+open);const t=j.thread;showStatus(j.status);
 $('t-title').textContent=t.title;$('t-meta').textContent=(label[t.state]||t.state)+' · started '+when(t.created_at)+(t.commits.length?' · commits '+t.commits.map(c=>c.slice(0,7)).join(', '):'');
 $('t-msgs').innerHTML=t.messages.map(m=>`<div class="msg ${m.role}">${m.role==='step'?'':'<div class="who">'+(m.role==='you'?'You':m.role==='claude'?'Claude':'Builder')+' · '+when(m.created_at)+'</div>'}${m.role==='step'?'› ':''}${esc(m.text)}</div>`).join('');
 $('t-stop').hidden=!['running','queued','undo-queued'].includes(t.state);$('t-undo').hidden=!(t.commits.length&&['shipped','waiting','failed'].includes(t.state))}
function back(){open=null;location.hash='';$('new').hidden=false;$('list').hidden=false;$('one').hidden=true;loadList()}
$('back').onclick=e=>{e.preventDefault();back()};
$('send').onclick=async()=>{$('err').textContent='';try{const j=await api('/api/builder/threads',{text:$('brief').value,source:'web'});$('brief').value='';show(j.thread.id)}catch(e){$('err').textContent=e.message}};
$('t-reply').onclick=async()=>{$('t-err').textContent='';try{await api('/api/builder/threads/'+open+'/messages',{text:$('reply').value});$('reply').value='';loadOne()}catch(e){$('t-err').textContent=e.message}};
$('t-stop').onclick=async()=>{try{await api('/api/builder/threads/'+open+'/stop',{});loadOne()}catch(e){$('t-err').textContent=e.message}};
$('t-undo').onclick=async()=>{if(!confirm('Revert the commits this thread pushed to main?'))return;try{await api('/api/builder/threads/'+open+'/undo',{});loadOne()}catch(e){$('t-err').textContent=e.message}};
setInterval(()=>{if(document.hidden)return;open?loadOne():loadList()},5000);
location.hash.length>1?show(location.hash.slice(1)):loadList();
</script></body></html>'''
