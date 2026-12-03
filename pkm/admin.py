"""/agents — the owner's control panel for agents (login session required):
create a named token (shown once), see each agent's scopes, last use and
recent actions, change scopes, disconnect, undo an action, see the feed."""

import hmac
import secrets

from flask import Blueprint, flash, get_flashed_messages, redirect, render_template_string, request, session, url_for
from flask_login import login_required

from . import audit, cards, feedback, principals, store
from .principals import SCOPES, SCOPE_HELP
from .store import PkmError

bp = Blueprint('pkm_admin', __name__)

_PAGE = '''<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Agents</title>
<style>body{font:15px/1.5 system-ui;max-width:900px;margin:32px auto;padding:0 16px;color:#222}
table{border-collapse:collapse;width:100%;font-size:14px}td,th{padding:6px;border-top:1px solid #ddd;text-align:left;vertical-align:top}
.agent{border:1px solid #ddd;border-radius:8px;padding:12px 16px;margin:16px 0}.muted{color:#666;font-size:13px}
.tok{background:#ffe;border:1px solid #cc9;padding:12px;word-break:break-all;font-family:monospace}
button{font-size:13px}code{font-size:13px}</style>
<h1>Agents</h1>
<p class="muted">Every agent acts under its own name. Everything an agent changes is listed under it and can be undone.
Agents connect by token (REST <code>/api/agent/v1</code> or MCP <code>/mcp</code>) or by signing in with OAuth (Claude.ai, Claude Code).
MCP server URL: <code>{{ mcp_url }}</code></p>
{% for m in messages %}<div class="tok">{{ m }}</div>{% endfor %}
{% if new_token %}<p><b>Token for {{ new_token.name }}</b> (<code>{{ new_token.id }}</code>) — copy it now, it is not shown again:</p>
<div class="tok">{{ new_token.token }}</div>{% endif %}

<h2>New agent token</h2>
<form method="post" action="{{ url_for('pkm_admin.create') }}">
<input type="hidden" name="csrf" value="{{ csrf }}">
Name <input name="name" required maxlength="60" placeholder="GrokBot">
{% for s in scopes %}<label style="margin-left:10px"><input type="checkbox" name="scope" value="{{ s }}" {% if s == 'read' %}checked{% endif %}> {{ s }}</label>{% endfor %}
<button>Create</button></form>

{% for a in agents %}{% if a.kind not in ('owner', 'device') and a.id != 'system' %}
<div class="agent"><b>{{ a.name }}</b> <code>{{ a.id }}</code> <span class="muted">{{ a.kind }}{% if a.token_hint %} · token …{{ a.token_hint }}{% endif %}
· created {{ a.created_at or '?' }} · last seen {{ a.last_seen_at or 'never' }}</span>
{% if a.revoked_at %}<b style="color:#a00"> · disconnected {{ a.revoked_at }}</b>{% endif %}
<form method="post" action="{{ url_for('pkm_admin.scopes', pid=a.id) }}" style="margin:6px 0">
<input type="hidden" name="csrf" value="{{ csrf }}">
{% for s in scopes %}<label title="{{ help[s] }}" style="margin-right:8px"><input type="checkbox" name="scope" value="{{ s }}" {% if s in a.scopes %}checked{% endif %}> {{ s }}</label>{% endfor %}
<button>Save scopes</button></form>
<form method="post" action="{{ url_for('pkm_admin.revoke', pid=a.id) }}" style="display:inline">
<input type="hidden" name="csrf" value="{{ csrf }}">
{% if a.revoked_at %}<button name="restore" value="1">Reconnect</button>{% else %}<button>Disconnect</button>{% endif %}</form>
{% set acts = actions.get(a.id, []) %}{% if acts %}
<table><tr><th>When</th><th>Via</th><th>Action</th><th>On</th><th></th></tr>
{% for e in acts %}<tr><td class="muted">{{ e.ts }}</td><td>{{ e.via }}</td><td>{{ e.action }}</td>
<td>{{ e.target_type }} <code>{{ e.target_id[:40] }}</code><div class="muted">{{ e.summary }}</div></td>
<td>{% if e.undone_at %}<span class="muted">undone</span>{% elif e.can_undo %}
<form method="post" action="{{ url_for('pkm_admin.undo', audit_id=e.id) }}"><input type="hidden" name="csrf" value="{{ csrf }}"><button>Undo</button></form>{% endif %}</td></tr>{% endfor %}
</table>{% else %}<p class="muted">No actions yet.</p>{% endif %}
</div>{% endif %}{% endfor %}

<h2 id="feedback">Feedback from agents</h2>
<p class="muted">Open items below. <a href="{{ url_for('pkm_admin.feedback_page') }}">All feedback, including done</a> ·
short link <code>/feedback</code></p>
{% if feedback %}<table>{% for f in feedback %}<tr><td>{{ f.agent }}<div class="muted">{{ f.created_at[:16] }}</div></td>
<td>{{ f.kind }}{% if f.tool %}<div class="muted">{{ f.tool }}</div>{% endif %}</td>
<td>{{ f.message }}{% if f.detail %}<div class="muted" style="white-space:pre-wrap">{{ f.detail }}</div>{% endif %}</td>
<td><form method="post" action="/agents/feedback/{{ f.id }}/resolve"><input type="hidden" name="csrf" value="{{ csrf }}"><button>done</button></form></td></tr>{% endfor %}</table>
{% else %}<p class="muted">Nothing open. Agents report here with the feedback_give tool.</p>{% endif %}
<h2>Home screen now</h2>
{% if feed %}<table>{% for c in feed %}<tr><td>{{ c.agent_name }}</td><td>{{ c.kind }}</td><td><b>{{ c.title }}</b><div class="muted">{{ c.text }}</div></td>
<td class="muted">p{{ c.priority }}{% if c.pinned %} · pinned{% endif %}</td></tr>{% endfor %}</table>
{% else %}<p class="muted">No cards.</p>{% endif %}
'''


_FEEDBACK_PAGE = '''<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Agent feedback</title>
<style>body{font:15px/1.5 system-ui;max-width:900px;margin:32px auto;padding:0 16px;color:#222}
table{border-collapse:collapse;width:100%;font-size:14px}td,th{padding:6px;border-top:1px solid #ddd;text-align:left;vertical-align:top}
.muted{color:#666;font-size:13px}.done{opacity:.55}a{color:#225}button{font-size:13px}
.k{display:inline-block;padding:0 6px;border-radius:4px;background:#eee;font-size:12px}
.k-problem{background:#fdd}.k-missing{background:#ffe2b8}.k-confusing{background:#fff3b0}.k-works_well{background:#d8f3d8}.k-idea{background:#dde8ff}</style>
<p class="muted"><a href="{{ url_for('pkm_admin.agents_page') }}">&larr; Agents</a></p>
<h1>Agent feedback</h1>
<p class="muted">What agents said with <code>feedback_give</code>. {{ open_n }} open of {{ items|length }} shown.
{% if show == 'open' %}<a href="?show=all">Show done too</a>{% else %}<a href="?show=open">Open only</a>{% endif %}
· Kinds: {% for k, n in counts %}<span class="k k-{{ k }}">{{ k }} {{ n }}</span> {% endfor %}</p>
{% if items %}<table>{% for f in items %}<tr class="{% if f.resolved_at %}done{% endif %}" id="f{{ f.id }}">
<td><a href="#f{{ f.id }}">#{{ f.id }}</a><div class="muted">{{ f.created_at[:16].replace('T', ' ') }}</div></td>
<td>{{ names.get(f.agent, f.agent) }}<div class="muted">{{ f.via }}</div></td>
<td><span class="k k-{{ f.kind }}">{{ f.kind }}</span>{% if f.tool %}<div class="muted">{{ f.tool }}</div>{% endif %}</td>
<td>{{ f.message }}{% if f.detail %}<div class="muted" style="white-space:pre-wrap">{{ f.detail }}</div>{% endif %}</td>
<td>{% if f.resolved_at %}<span class="muted">done {{ f.resolved_at[:10] }}</span>{% else %}
<form method="post" action="{{ url_for('pkm_admin.feedback_resolve', fid=f.id) }}"><input type="hidden" name="csrf" value="{{ csrf }}">
<input type="hidden" name="back" value="feedback"><button>done</button></form>{% endif %}</td></tr>{% endfor %}</table>
{% else %}<p class="muted">Nothing here yet.</p>{% endif %}
'''


def _csrf():
    if 'pkm_csrf' not in session:
        session['pkm_csrf'] = secrets.token_urlsafe(24)
    return session['pkm_csrf']


def _check():
    if not hmac.compare_digest(request.form.get('csrf', ''), session.get('pkm_csrf', '-')):
        raise PkmError('this form expired; reload the page')


def _summary(e):
    a = e.get('after') or {}
    if isinstance(a, dict):
        for k in ('title', 'name', 'note', 'reason', 'key'):
            if a.get(k):
                return str(a[k])[:100]
    return ''


@bp.route('/agents', methods=['GET'])
@login_required
def agents_page():
    from . import oauth
    actions = {}
    for e in audit.recent(limit=400):
        e['summary'] = _summary(e)
        actions.setdefault(e['actor'], [])
        if len(actions[e['actor']]) < 15:
            actions[e['actor']].append(e)
    new_token = session.pop('pkm_new_token', None)
    return render_template_string(_PAGE, agents=principals.list_all(), actions=actions, scopes=SCOPES, help=SCOPE_HELP,
                                  csrf=_csrf(), new_token=new_token, feed=cards.feed(),
                                  feedback=feedback.recent(limit=100, open_only=True),
                                  messages=get_flashed_messages(), mcp_url=oauth.mcp_resource())


def _act(fn):
    try:
        _check()
        fn()
    except PkmError as e:
        flash(e.message)
    return redirect(url_for('pkm_admin.agents_page'))


@bp.route('/agents/feedback/<int:fid>/resolve', methods=['POST'])
@login_required
def feedback_resolve(fid):
    resp = _act(lambda: feedback.resolve(principals.owner(), fid))
    if request.form.get('back') == 'feedback':
        return redirect(url_for('pkm_admin.feedback_page') + f'#f{fid}')
    return resp


@bp.route('/agents/feedback', methods=['GET'])
@login_required
def feedback_page():
    show = 'all' if request.args.get('show') == 'all' else 'open'
    items = feedback.recent(limit=500, open_only=(show == 'open'))
    everything = items if show == 'all' else feedback.recent(limit=500)
    counts = {}
    for f in everything:
        counts[f['kind']] = counts.get(f['kind'], 0) + 1
    names = {a['id']: a['name'] for a in principals.list_all()}
    return render_template_string(_FEEDBACK_PAGE, items=items, show=show, csrf=_csrf(), names=names,
                                  open_n=sum(1 for f in everything if not f['resolved_at']),
                                  counts=sorted(counts.items(), key=lambda kv: -kv[1]))


@bp.route('/feedback', methods=['GET'])
@login_required
def feedback_short():
    return redirect(url_for('pkm_admin.feedback_page'))


@bp.route('/agents/create', methods=['POST'])
@login_required
def create():
    def go():
        res = principals.create_token_agent(principals.owner('admin'), request.form.get('name'),
                                            request.form.getlist('scope'))
        session['pkm_new_token'] = res
    return _act(go)


@bp.route('/agents/<pid>/scopes', methods=['POST'])
@login_required
def scopes(pid):
    return _act(lambda: principals.set_scopes(principals.owner('admin'), pid, request.form.getlist('scope')))


@bp.route('/agents/<pid>/revoke', methods=['POST'])
@login_required
def revoke(pid):
    if request.form.get('restore'):
        return _act(lambda: principals.restore(principals.owner('admin'), pid))
    return _act(lambda: principals.revoke(principals.owner('admin'), pid))


@bp.route('/agents/undo/<int:audit_id>', methods=['POST'])
@login_required
def undo(audit_id):
    return _act(lambda: audit.undo(principals.owner('admin'), audit_id))
