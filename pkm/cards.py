"""Cards: what agents put on the e-reader's home screen.

An agent writes a card under a key it chooses; writing the same (agent, key)
again updates that card instead of adding one, so a morning brief is one card
rewritten each morning, not thirty cards. The server composes the feed
(feed()), so ranking and caps are one function, tested and tuned in one place.

Every card has plain `title` + `text` (a client that does not know a kind
shows those) and a kind-specific `body`. Text only, never HTML. Limits are
set for a 1264x1680 e-ink screen where a card is roughly a third of the
width-and-a-bit of the height: about 8-14 lines of body text.

    brief     {text}                                       a status line, a morning brief
    list      {items: [{id, text, checked}], checkable}    to-dos; ticks come back as events
    agenda    {date?, rows: [{time, label, detail?}]}      a day's calendar
    document  {article_id, reason}                         "read this", with why
    quote     {article_id, text, annotation_id?, note?}    a resurfaced highlight
    question  {question, choices?: [str], allow_text}      asks the owner something

State: active -> done | dismissed (the owner's tap). Rewriting a dismissed
or done card with CHANGED content makes it active again (tomorrow's brief);
rewriting it unchanged leaves it where the owner put it.
"""

import re
import uuid

from . import audit, events, store
from .store import Forbidden, Invalid, NotFound

KINDS = ('brief', 'list', 'agenda', 'document', 'quote', 'question', 'weather')

# Weather conditions the e-reader has a drawing for. Anything else is refused,
# so an agent maps its source's wording onto these.
WEATHER = ('clear', 'partly_cloudy', 'cloudy', 'fog', 'drizzle', 'rain', 'showers', 'storm', 'snow', 'wind')
STATES = ('active', 'done', 'dismissed')
ACTIONS = ('dismiss', 'done', 'open', 'check', 'answer')

TITLE_MAX = 80
TEXT_MAX = 280
KEY_RX = re.compile(r'^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$')
MAX_ACTIVE_PER_AGENT = 20
MAX_PINNED_PER_AGENT = 2

FEED_TOTAL = 8          # cards on the home screen at most
FEED_PER_AGENT = None   # from any one agent at most; None = no cap (the owner's call, 2026-12-02)

DEFAULT_ACTIONS = {
    'brief': ['dismiss'],
    'list': ['check', 'done', 'dismiss'],
    'agenda': ['dismiss'],
    'document': ['open', 'dismiss'],
    'quote': ['open', 'dismiss'],
    'question': ['answer', 'dismiss'],
    'weather': ['dismiss'],
}


def _s(v, field, limit, required=False):
    return store.text_arg(v, field, limit, required=required)


def _validate_body(kind, body, cur):
    """-> (clean body, fallback text)"""
    if body is None:
        body = {}
    if not isinstance(body, dict):
        raise Invalid('body must be an object')
    if kind == 'brief':
        text = _s(body.get('text'), 'body.text', 600, required=True)
        return {'text': text}, text
    if kind == 'list':
        items = body.get('items')
        if not isinstance(items, list) or not 1 <= len(items) <= 12:
            raise Invalid('body.items: 1 to 12 items')
        out, ids = [], set()
        for n, it in enumerate(items):
            if isinstance(it, str):
                it = {'text': it}
            if not isinstance(it, dict):
                raise Invalid('each list item is a string or {id, text, checked}')
            iid = str(it.get('id') or n + 1)[:32]
            if iid in ids:
                raise Invalid(f'duplicate item id {iid!r}')
            ids.add(iid)
            out.append({'id': iid, 'text': _s(it.get('text'), 'item text', 120, required=True),
                        'checked': bool(it.get('checked'))})
        clean = {'items': out, 'checkable': body.get('checkable', True) is not False}
        return clean, '\n'.join(('[x] ' if i['checked'] else '[ ] ') + i['text'] for i in out)
    if kind == 'agenda':
        rows = body.get('rows')
        if not isinstance(rows, list) or not 1 <= len(rows) <= 12:
            raise Invalid('body.rows: 1 to 12 rows')
        out = []
        for r in rows:
            if not isinstance(r, dict):
                raise Invalid('each agenda row is {time, label, detail?}')
            out.append({'time': _s(r.get('time'), 'row time', 16) or '', 'label': _s(r.get('label'), 'row label', 100, required=True),
                        **({'detail': _s(r.get('detail'), 'row detail', 100)} if r.get('detail') else {})})
        clean = {'rows': out}
        if body.get('date'):
            clean['date'] = _s(body.get('date'), 'body.date', 40)
        return clean, '\n'.join(f"{r['time']} {r['label']}".strip() for r in out)
    if kind in ('document', 'quote'):
        aid = body.get('article_id')
        if not isinstance(aid, str) or not cur.execute('SELECT 1 FROM articles WHERE id = ?', (aid,)).fetchone():
            raise Invalid('body.article_id must be a document id')
        if kind == 'document':
            reason = _s(body.get('reason'), 'body.reason', 200, required=True)
            return {'article_id': aid, 'reason': reason}, reason
        text = _s(body.get('text'), 'body.text', 400, required=True)
        clean = {'article_id': aid, 'text': text}
        if body.get('annotation_id'):
            ann = cur.execute('SELECT article_id FROM kobo_annotations WHERE id = ?', (body['annotation_id'],)).fetchone()
            if not ann or ann['article_id'] != aid:
                raise Invalid('body.annotation_id must be an annotation on that document')
            clean['annotation_id'] = body['annotation_id']
        if body.get('note'):
            clean['note'] = _s(body.get('note'), 'body.note', 200)
        return clean, text
    if kind == 'question':
        q = _s(body.get('question'), 'body.question', 280, required=True)
        choices = body.get('choices') or []
        if not isinstance(choices, list) or len(choices) > 6:
            raise Invalid('body.choices: at most 6')
        choices = [_s(c, 'choice', 40, required=True) for c in choices]
        allow_text = bool(body.get('allow_text', not choices))
        if not choices and not allow_text:
            raise Invalid('a question needs choices or allow_text')
        return {'question': q, 'choices': choices, 'allow_text': allow_text}, q
    if kind == 'weather':
        return _validate_weather(body)
    raise Invalid(f'kind must be one of {", ".join(KINDS)}')


def _temp(v, field, required=False):
    if v is None:
        if required:
            raise Invalid(f'{field} is required')
        return None
    if isinstance(v, bool) or not isinstance(v, (int, float)) or not -90 <= v <= 60:
        raise Invalid(f'{field} must be a temperature (a number)')
    return round(float(v), 1)


def _condition(v, field, required=False):
    if v is None or v == '':
        if required:
            raise Invalid(f'{field} is required: one of {", ".join(WEATHER)}')
        return None
    if v not in WEATHER:
        raise Invalid(f'{field} must be one of {", ".join(WEATHER)}')
    return v


def _validate_weather(body):
    """{place?, unit?, now: {temp, condition, feels_like?}, today?: {high, low,
    rain_chance?, summary?}, hours?: [{time, temp, condition, rain_chance?}],
    days?: [{day, high, low, condition, rain_chance?}], updated?}"""
    def chance(v, field):
        if v is None:
            return None
        if isinstance(v, bool) or not isinstance(v, (int, float)) or not 0 <= v <= 100:
            raise Invalid(f'{field} must be a percentage 0-100')
        return int(round(v))

    def put(d, key, value):
        if value is not None and value != '':
            d[key] = value

    unit = body.get('unit') or 'C'
    if unit not in ('C', 'F'):
        raise Invalid('body.unit must be "C" or "F"')
    now = body.get('now')
    if not isinstance(now, dict):
        raise Invalid('body.now is required: {temp, condition}')
    clean = {'unit': unit, 'now': {'temp': _temp(now.get('temp'), 'now.temp', True),
                                   'condition': _condition(now.get('condition'), 'now.condition', True)}}
    put(clean['now'], 'feels_like', _temp(now.get('feels_like'), 'now.feels_like'))
    put(clean, 'place', _s(body.get('place'), 'body.place', 40))
    put(clean, 'updated', _s(body.get('updated'), 'body.updated', 24))
    today = body.get('today')
    if today is not None:
        if not isinstance(today, dict):
            raise Invalid('body.today must be an object')
        t = {}
        put(t, 'high', _temp(today.get('high'), 'today.high'))
        put(t, 'low', _temp(today.get('low'), 'today.low'))
        put(t, 'rain_chance', chance(today.get('rain_chance'), 'today.rain_chance'))
        put(t, 'summary', _s(today.get('summary'), 'today.summary', 140))
        clean['today'] = t
    hours = body.get('hours') or []
    if not isinstance(hours, list) or len(hours) > 8:
        raise Invalid('body.hours: at most 8')
    if hours:
        clean['hours'] = []
        for h in hours:
            if not isinstance(h, dict):
                raise Invalid('each hour is {time, temp, condition, rain_chance?}')
            row = {'time': _s(h.get('time'), 'hour time', 8, required=True), 'temp': _temp(h.get('temp'), 'hour temp', True),
                   'condition': _condition(h.get('condition'), 'hour condition', True)}
            put(row, 'rain_chance', chance(h.get('rain_chance'), 'hour rain_chance'))
            clean['hours'].append(row)
    days = body.get('days') or []
    if not isinstance(days, list) or len(days) > 5:
        raise Invalid('body.days: at most 5')
    if days:
        clean['days'] = []
        for dd in days:
            if not isinstance(dd, dict):
                raise Invalid('each day is {day, high, low, condition, rain_chance?}')
            row = {'day': _s(dd.get('day'), 'day name', 12, required=True), 'high': _temp(dd.get('high'), 'day high', True),
                   'low': _temp(dd.get('low'), 'day low', True), 'condition': _condition(dd.get('condition'), 'day condition', True)}
            put(row, 'rain_chance', chance(dd.get('rain_chance'), 'day rain_chance'))
            clean['days'].append(row)
    n = clean['now']
    text = f"{n['temp']:g}°{unit} {n['condition'].replace('_', ' ')}"
    t = clean.get('today') or {}
    if 'high' in t and 'low' in t:
        text += f" · {t['low']:g}–{t['high']:g}°"
    if t.get('summary'):
        text += f" · {t['summary']}"
    return clean, text


def _view(r, names=None):
    return {'id': r['id'], 'agent': r['agent'], 'agent_name': (names or {}).get(r['agent'], r['agent']),
            'key': r['key'], 'kind': r['kind'], 'title': r['title'], 'text': r['text'],
            'body': store.loads(r['body'], {}), 'priority': r['priority'], 'pinned': bool(r['pinned']),
            'not_before': r['not_before'], 'expires_at': r['expires_at'], 'state': r['state'],
            'actions': store.loads(r['actions'], []) or [], 'response': store.loads(r['response']),
            'created_at': r['created_at'], 'updated_at': r['updated_at']}


def upsert(principal, key, kind, title, text=None, body=None, priority=50, pinned=False, not_before=None,
           expires_at=None, ttl=None, actions=None, cur=None):
    principal.need('feed:write')
    if not isinstance(key, str) or not KEY_RX.match(key):
        raise Invalid('key: 1-64 characters, letters, digits and . _ : -, starting with a letter or digit')
    if kind not in KINDS:
        raise Invalid(f'kind must be one of {", ".join(KINDS)}')
    title = _s(title, 'title', TITLE_MAX, required=True)
    text = _s(text, 'text', TEXT_MAX)
    try:
        priority = int(priority if priority is not None else 50)
    except (TypeError, ValueError):
        raise Invalid('priority must be an integer 0-100')
    if not 0 <= priority <= 100:
        raise Invalid('priority must be 0-100')
    nb = store.parse_time(not_before, 'not_before')
    if expires_at not in (None, '') and ttl not in (None, ''):
        raise Invalid('give expires_at or ttl, not both')
    ex = store.iso(store.now_dt() + store.parse_duration(ttl)) if ttl not in (None, '') else store.parse_time(expires_at, 'expires_at')
    if ex and ex <= store.now():
        raise Invalid('expires_at is in the past')
    if actions is None:
        actions = DEFAULT_ACTIONS[kind]
    if not isinstance(actions, list) or any(a not in ACTIONS for a in actions):
        raise Invalid(f'actions: a list drawn from {", ".join(ACTIONS)}')
    now = store.now()
    with store.using(cur) as cur:
        clean, fallback = _validate_body(kind, body, cur)
        text = text if text else fallback[:TEXT_MAX]
        old = cur.execute('SELECT * FROM cards WHERE agent = ? AND key = ?', (principal.id, key)).fetchone()
        if pinned:
            n = cur.execute('''SELECT COUNT(*) FROM cards WHERE agent = ? AND pinned = 1 AND state = 'active'
                               AND removed_at IS NULL AND key != ?''', (principal.id, key)).fetchone()[0]
            if n >= MAX_PINNED_PER_AGENT:
                raise Invalid(f'an agent may pin at most {MAX_PINNED_PER_AGENT} cards')
        content = (kind, title, text, store.dumps(clean))
        if old is None:
            n = cur.execute("SELECT COUNT(*) FROM cards WHERE agent = ? AND state = 'active' AND removed_at IS NULL",
                            (principal.id,)).fetchone()[0]
            if n >= MAX_ACTIVE_PER_AGENT:
                raise Invalid(f'an agent may keep at most {MAX_ACTIVE_PER_AGENT} active cards; update or remove some')
            cid = 'c-' + uuid.uuid4().hex[:12]
            cur.execute('''INSERT INTO cards (id, agent, key, kind, title, text, body, priority, pinned, not_before,
                                              expires_at, state, actions, created_at, updated_at)
                           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)''',
                        (cid, principal.id, key, kind, title, text, store.dumps(clean), priority, 1 if pinned else 0,
                         nb, ex, store.dumps(actions), now, now))
            before = None
        else:
            cid = old['id']
            before = _view(old)
            changed = content != (old['kind'], old['title'], old['text'], old['body'])
            state = 'active' if (changed or old['removed_at']) else old['state']
            response = None if changed else old['response']
            cur.execute('''UPDATE cards SET kind = ?, title = ?, text = ?, body = ?, priority = ?, pinned = ?,
                           not_before = ?, expires_at = ?, actions = ?, state = ?, response = ?, updated_at = ?,
                           removed_at = NULL WHERE id = ?''',
                        (kind, title, text, store.dumps(clean), priority, 1 if pinned else 0, nb, ex,
                         store.dumps(actions), state, response, now if changed or before['state'] != state else old['updated_at'],
                         cid))
        r = cur.execute('SELECT * FROM cards WHERE id = ?', (cid,)).fetchone()
        after = _view(r)
        ev = events.emit(cur, 'card.upserted', principal.id, subject=f'card:{cid}',
                         data={'key': key, 'kind': kind, 'created': before is None, 'state': after['state']})
        audit.record(cur, principal, 'card.upsert', 'card', cid, before, after, ev)
    return after


def remove(principal, key, cur=None):
    """Take this agent's card off the screen (soft: kept with removed_at)."""
    principal.need('feed:write')
    with store.using(cur) as cur:
        r = cur.execute('SELECT * FROM cards WHERE agent = ? AND key = ?', (principal.id, key)).fetchone()
        if not r or r['removed_at']:
            raise NotFound(f'no card {key!r}')
        cur.execute('UPDATE cards SET removed_at = ?, updated_at = ? WHERE id = ?', (store.now(), store.now(), r['id']))
        ev = events.emit(cur, 'card.removed', principal.id, subject=f'card:{r["id"]}', data={'key': key})
        audit.record(cur, principal, 'card.remove', 'card', r['id'], _view(r), None, ev)
    return {'id': r['id'], 'key': key, 'removed': True}


# How much room a card takes on the e-reader's Today page, roughly: a line of
# card text holds about 60 characters at full width, a page about 22 lines,
# and the device shows at most 14 lines of a brief. Agents are told when a
# card runs long, in the tool result, so they can learn the space.
LINE_CHARS = 60
FIT_LINES = 6


def fit_hint(kind, body):
    """A sentence for the agent when a card is long for the home screen, else None."""
    body = body or {}
    if kind in ('brief', 'document'):
        text = body.get('text') if kind == 'brief' else body.get('reason')
        paras = [p for p in str(text or '').split('\n') if p.strip()]
        lines = sum(-(-len(p) // LINE_CHARS) for p in paras)
        if lines > FIT_LINES:
            return (f'This card is about {lines} lines on the e-reader (a Today page holds about 22; a brief '
                    f'is cut at 14). Cards of {FIT_LINES} lines or fewer (about {FIT_LINES * LINE_CHARS - 10} '
                    'characters) read best and can sit two to a row. Say the one thing that matters; put several '
                    'questions or steps in a list card; send anything longer as a document (document_add).')
    if kind in ('list', 'agenda'):
        rows = body.get('items') if kind == 'list' else body.get('rows')
        if isinstance(rows, list) and len(rows) > 6:
            return (f'{len(rows)} {"items" if kind == "list" else "rows"} is a lot for one home-screen card; '
                    '6 or fewer read best. Keep the ones that matter today.')
    return None


def mine(principal, include_inactive=True):
    principal.need('read')
    with store.read() as cur:
        rows = cur.execute('SELECT * FROM cards WHERE agent = ? AND removed_at IS NULL ORDER BY updated_at DESC',
                           (principal.id,)).fetchall()
    return {'cards': [_view(r) for r in rows if include_inactive or r['state'] == 'active']}


# ------------------------------------------------------------------ the feed

def rank_feed(cards, now, total=FEED_TOTAL, per_agent=FEED_PER_AGENT):
    """THE ranking. cards: card views. Eligible: active, not removed, inside
    its [not_before, expires_at) window. Order: pinned first, then priority,
    then most recently updated. Caps: `total` overall, and at most
    `per_agent` from one agent when that is not None (a capped card leaves
    room for the next agent's)."""
    live = [c for c in cards
            if c['state'] == 'active' and not c.get('removed_at')
            and (not c['not_before'] or c['not_before'] <= now)
            and (not c['expires_at'] or c['expires_at'] > now)]
    live.sort(key=lambda c: (c['updated_at'] or '', c['id']), reverse=True)   # recency breaks ties...
    live.sort(key=lambda c: (not c['pinned'], -c['priority']))                # ...after pin and priority (stable)
    out, per = [], {}
    for c in live:
        if per_agent is not None and per.get(c['agent'], 0) >= per_agent:
            continue
        per[c['agent']] = per.get(c['agent'], 0) + 1
        out.append(c)
        if len(out) >= total:
            break
    return out


def feed(principal=None, now=None):
    """The composed home screen, in order."""
    if principal is not None:
        principal.need('read')
    from . import principals
    names = principals.names()
    now = now or store.now()
    with store.read() as cur:
        rows = cur.execute('''SELECT c.* FROM cards c JOIN agents a ON a.id = c.agent
                              WHERE c.state = 'active' AND c.removed_at IS NULL AND a.revoked_at IS NULL''').fetchall()
    return rank_feed([_view(r, names) for r in rows], now)


# ------------------------------------------------------------------ the owner acts on the device

def act(cur, card_id, action, item=None, checked=None, choice=None, text=None, ts=None, actor='user'):
    """Apply a device card action inside the push transaction. Idempotency is
    the push's (by op id); acting on a removed/unknown card is a no-op."""
    r = cur.execute('SELECT * FROM cards WHERE id = ?', (card_id,)).fetchone()
    if not r:
        return None
    resp = store.loads(r['response'], {}) or {}
    body = store.loads(r['body'], {}) or {}
    data = {'key': r['key'], 'kind': r['kind'], 'title': r['title']}
    state = r['state']
    if action in ('check', 'uncheck'):
        if r['kind'] != 'list':
            raise ValueError('check applies to list cards')
        on = action == 'check' if checked is None else bool(checked)
        item = str(item)
        found = False
        for it in body.get('items', []):
            if it['id'] == item:
                it['checked'] = on
                found = True
        if not found:
            raise ValueError(f'no item {item!r} on card {card_id}')
        resp.setdefault('checks', {})[item] = on
        cur.execute('UPDATE cards SET body = ?, response = ?, acted_at = ? WHERE id = ?',
                    (store.dumps(body), store.dumps(resp), store.now(), card_id))
        kind = 'card.checked' if on else 'card.unchecked'
        data.update(item=item, item_text=next((i['text'] for i in body.get('items', []) if i['id'] == item), None),
                    checked=on, all_checked=all(i['checked'] for i in body.get('items', [])))
    elif action == 'answer':
        if r['kind'] != 'question':
            raise ValueError('answer applies to question cards')
        if choice is not None and choice not in body.get('choices', []):
            raise ValueError('choice is not one of the card\'s choices')
        resp['answer'] = {'choice': choice, 'text': (str(text)[:2000] if text else None), 'ts': ts or store.now()}
        state = 'done'
        cur.execute('UPDATE cards SET response = ?, state = ?, acted_at = ? WHERE id = ?',
                    (store.dumps(resp), state, store.now(), card_id))
        kind = 'card.answered'
        data.update(question=body.get('question'), choice=choice, text=text)
    elif action in ('dismiss', 'done'):
        state = 'dismissed' if action == 'dismiss' else 'done'
        cur.execute('UPDATE cards SET state = ?, acted_at = ? WHERE id = ?', (state, store.now(), card_id))
        kind = 'card.dismissed' if action == 'dismiss' else 'card.done'
    elif action == 'open':
        kind = 'card.opened'
        data.update(article_id=body.get('article_id'))
    else:
        raise ValueError(f'unknown card action {action!r}')
    events.emit(cur, kind, actor, article_id=body.get('article_id'), subject=f'card:{card_id}', audience=r['agent'],
                data=data)
    return kind


@audit.undoable('card.upsert')
def _undo_upsert(cur, e):
    b = e['before']
    if b is None:
        cur.execute('UPDATE cards SET removed_at = ? WHERE id = ?', (store.now(), e['target_id']))
    else:
        cur.execute('''UPDATE cards SET kind = ?, title = ?, text = ?, body = ?, priority = ?, pinned = ?, not_before = ?,
                       expires_at = ?, state = ?, actions = ?, response = ?, removed_at = NULL WHERE id = ?''',
                    (b['kind'], b['title'], b['text'], store.dumps(b['body']), b['priority'], 1 if b['pinned'] else 0,
                     b['not_before'], b['expires_at'], b['state'], store.dumps(b['actions']), store.dumps(b['response']),
                     e['target_id']))
    return {}


@audit.undoable('card.remove')
def _undo_remove(cur, e):
    cur.execute('UPDATE cards SET removed_at = NULL WHERE id = ?', (e['target_id'],))
    return {}
