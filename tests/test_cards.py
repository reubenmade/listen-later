import pytest

from pkm import cards, events, principals, store
from pkm.store import Invalid

from conftest import FOXES, make_agent, push


def card(agent, key, prio=50, pinned=False, upd='2026-12-01T00:00:00Z', state='active', nb=None, ex=None):
    return {'id': f'{agent}-{key}', 'agent': agent, 'key': key, 'priority': prio, 'pinned': pinned,
            'updated_at': upd, 'state': state, 'not_before': nb, 'expires_at': ex}


NOW = '2026-12-01T12:00:00Z'


def test_rank_order_pinned_then_priority_then_recency():
    cs = [card('a', 'low', 10), card('b', 'pin', 5, pinned=True), card('c', 'high', 90),
          card('d', 'old', 50, upd='2026-11-01T00:00:00Z'), card('e', 'new', 50, upd='2026-11-30T00:00:00Z')]
    assert [c['key'] for c in cards.rank_feed(cs, NOW)] == ['pin', 'high', 'new', 'old', 'low']


def test_rank_windows_and_states():
    cs = [card('a', 'later', nb='2026-12-02T00:00:00Z'), card('a', 'gone', ex='2026-12-01T11:00:00Z'),
          card('a', 'done', state='done'), card('a', 'dismissed', state='dismissed'),
          card('a', 'now', nb='2026-12-01T11:00:00Z', ex='2026-12-01T13:00:00Z')]
    assert [c['key'] for c in cards.rank_feed(cs, NOW)] == ['now']


def test_rank_caps_total_and_optionally_per_agent():
    cs = [card('spam', f's{i}', 99) for i in range(10)] + [card(f'q{i}', 'one', 10) for i in range(10)]
    out = cards.rank_feed(cs, NOW)
    assert len(out) == cards.FEED_TOTAL
    assert cards.FEED_PER_AGENT is None          # no per-agent cap: one agent may fill the screen
    assert all(c['agent'] == 'spam' for c in out)
    capped = cards.rank_feed(cs, NOW, total=50, per_agent=3)
    assert sum(1 for c in capped if c['agent'] == 'spam') == 3 and len(capped) == 13


def test_fit_hint_for_long_cards():
    assert cards.fit_hint('brief', {'text': 'All quiet.'}) is None
    long = 'One chapter is enough. ' * 20                                  # ~460 chars, 8 lines
    assert 'lines on the e-reader' in cards.fit_hint('brief', {'text': long})
    assert cards.fit_hint('list', {'items': [{'text': str(i)} for i in range(9)]}).startswith('9 items')
    assert cards.fit_hint('weather', {'now': {'temp': 3}}) is None


@pytest.mark.parametrize('kind,body,title', [
    ('nope', {}, 'x'),
    ('brief', {}, 'x'),
    ('brief', {'text': 'x'}, 'y' * 81),
    ('brief', {'text': 'y' * 601}, 'x'),
    ('list', {'items': [f'i{n}' for n in range(13)]}, 'x'),
    ('list', {'items': [{'id': '1', 'text': 'a'}, {'id': '1', 'text': 'b'}]}, 'x'),
    ('agenda', {'rows': []}, 'x'),
    ('document', {'article_id': 'no-such', 'reason': 'r'}, 'x'),
    ('quote', {'article_id': FOXES}, 'x'),
    ('question', {'question': 'q?', 'choices': [], 'allow_text': False}, 'x'),
    ('question', {'question': 'q?', 'choices': ['a'] * 7}, 'x'),
])
def test_validation(app_module, agent, kind, body, title):
    _, p = agent
    with pytest.raises(Invalid):
        cards.upsert(p, 'k1', kind, title, body=body)


def test_bad_keys_and_priority(app_module, agent):
    _, p = agent
    for key in ('', 'has space', 'x' * 65, '-lead'):
        with pytest.raises(Invalid):
            cards.upsert(p, key, 'brief', 't', body={'text': 'x'})
    with pytest.raises(Invalid):
        cards.upsert(p, 'k', 'brief', 't', body={'text': 'x'}, priority=101)


def test_upsert_updates_and_respects_dismissal(app_module, agent, client, device_headers):
    _, p = agent
    a = cards.upsert(p, 'brief', 'brief', 'Morning', body={'text': 'Rain later.'})
    b = cards.upsert(p, 'brief', 'brief', 'Morning', body={'text': 'Rain later.'}, priority=70)
    assert a['id'] == b['id'] and b['priority'] == 70 and b['text'] == 'Rain later.'
    push(client, device_headers, [{'id': 'dismiss-' + a['id'], 'op': 'card-action',
                                   'data': {'card': a['id'], 'action': 'dismiss'}}])
    assert cards.upsert(p, 'brief', 'brief', 'Morning', body={'text': 'Rain later.'})['state'] == 'dismissed'
    assert cards.upsert(p, 'brief', 'brief', 'Morning', body={'text': 'Sun tomorrow.'})['state'] == 'active'


def test_every_kind_and_device_actions(app_module, client, device_headers):
    tok, p = make_agent('Cards')
    hl = 'hl-1'  # on FOXES in the fixture
    made = {
        'brief': cards.upsert(p, 'b', 'brief', 'Brief', body={'text': 'All quiet.'}),
        'list': cards.upsert(p, 'todo', 'list', 'Today', body={'items': ['Call Sam', {'id': 'x', 'text': 'Post letter'}]}),
        'agenda': cards.upsert(p, 'cal', 'agenda', 'Tuesday', body={'date': 'Tue', 'rows': [{'time': '09:30', 'label': 'Standup'}]}),
        'document': cards.upsert(p, 'doc', 'document', 'Read this', body={'article_id': FOXES, 'reason': 'Short and apt.'}),
        'quote': cards.upsert(p, 'q', 'quote', 'From your highlights',
                              body={'article_id': FOXES, 'text': 'quick brown fox', 'annotation_id': hl}),
        'question': cards.upsert(p, 'ask', 'question', 'Quick one', body={'question': 'Tea or coffee?', 'choices': ['Tea', 'Coffee']}),
    }
    assert made['list']['text'] == '[ ] Call Sam\n[ ] Post letter'
    assert made['agenda']['text'] == '09:30 Standup'
    sync = client.get('/api/kobo/sync', headers=device_headers).get_json()
    mine = [c for c in sync['feed'] if c['agent'] == p.id]
    assert len(mine) == len(made)                                   # no per-agent cap: all six show
    cursor = events.since(p, 0, ['no.such.kind'])['next_cursor']   # = the head of the log
    push(client, device_headers, [
        {'id': 'chk-' + made['list']['id'], 'op': 'card-action', 'data': {'card': made['list']['id'], 'action': 'check', 'item': 'x'}},
        {'id': 'ans-' + made['question']['id'], 'op': 'card-action',
         'data': {'card': made['question']['id'], 'action': 'answer', 'choice': 'Tea'}},
        {'id': 'bad-' + made['question']['id'], 'op': 'card-action',
         'data': {'card': made['question']['id'], 'action': 'answer', 'choice': 'Beer'}},
    ])
    evs = events.since(p, cursor, ['card.'], mine=True)['events']
    kinds = {e['kind']: e for e in evs}
    assert kinds['card.checked']['data']['item'] == 'x' and kinds['card.checked']['data']['item_text'] == 'Post letter'
    assert kinds['card.answered']['data']['choice'] == 'Tea'
    assert all(e['audience'] == p.id for e in evs)
    mine = {c['key']: c for c in cards.mine(p)['cards']}
    assert mine['ask']['state'] == 'done' and mine['ask']['response']['answer']['choice'] == 'Tea'
    assert mine['todo']['body']['items'][1]['checked'] is True


def test_revoked_agents_cards_leave_the_feed(app_module):
    tok, p = make_agent('Gone')
    cards.upsert(p, 'b', 'brief', 'Brief', body={'text': 'Here.'}, priority=100)
    assert any(c['agent'] == p.id for c in cards.feed())
    principals.revoke(principals.owner(), p.id)
    assert not any(c['agent'] == p.id for c in cards.feed())


# ------------------------------------------------------------------ from agent feedback, 2026-12-02

def test_fit_hint_covers_quotes_and_questions():
    assert cards.fit_hint('quote', {'text': 'Short and true.', 'note': 'One line.'}) is None
    long_quote = 'There is always a countermove. ' * 18                       # ~560 chars: 10 lines, cut at 8
    assert 'at most 8 lines' in cards.fit_hint('quote', {'text': long_quote})
    assert 'at most 3' in cards.fit_hint('quote', {'text': 'x', 'note': 'n' * 150, 'question': 'q' * 100})
    assert 'lines on the e-reader' in cards.fit_hint('quote', {'text': 'q' * 300, 'note': 'n' * 110})
    assert cards.fit_hint('question', {'question': 'Tea?'}) is None
    assert 'at most 6 lines' in cards.fit_hint('question', {'question': 'w' * 420})


def test_document_and_quote_cards_open_at_a_block(app_module, agent):
    _, p = agent
    d = cards.upsert(p, 'chapter', 'document', 'Next chapter', body={'article_id': FOXES, 'reason': 'Ch. 3', 'block': 12})
    assert d['body']['block'] == 12
    q = cards.upsert(p, 'qb', 'quote', 'Q', body={'article_id': FOXES, 'text': 'fox', 'block': 0})
    assert q['body']['block'] == 0
    for bad in (-1, 1.5, '3', True):
        with pytest.raises(Invalid):
            cards.upsert(p, 'chapter', 'document', 'x', body={'article_id': FOXES, 'reason': 'r', 'block': bad})
    assert 'block' not in cards.upsert(p, 'chapter', 'document', 'x', body={'article_id': FOXES, 'reason': 'r'})['body']
    for k in ('chapter', 'qb'):                     # the feed holds 8: leave room for the other tests' cards
        cards.remove(p, k)


def test_quote_card_with_a_question_can_be_answered(app_module, client, device_headers):
    tok, p = make_agent('Quoter')
    plain = cards.upsert(p, 'plain', 'quote', 'Q', body={'article_id': FOXES, 'text': 'quick brown fox'})
    assert 'answer' not in plain['actions']
    c = cards.upsert(p, 'ask', 'quote', 'Obstacle', body={'article_id': FOXES, 'text': 'quick brown fox',
                                                          'annotation_id': 'hl-1', 'question': "What's today's countermove?"})
    assert c['actions'] == ['open', 'answer', 'dismiss'] and c['body']['question'].startswith('What')
    cursor = events.since(p, 0, ['no.such.kind'])['next_cursor']
    push(client, device_headers, [
        {'id': 'qa-' + c['id'], 'op': 'card-action', 'data': {'card': c['id'], 'action': 'answer', 'text': 'Call Raymond first.'}},
        {'id': 'qa-bad-' + plain['id'], 'op': 'card-action', 'data': {'card': plain['id'], 'action': 'answer', 'text': 'no'}},
    ])
    evs = [e for e in events.since(p, cursor, ['card.answered'], mine=True)['events']]
    assert len(evs) == 1
    e = evs[0]['data']
    assert e['text'] == 'Call Raymond first.' and e['quote'] == 'quick brown fox' and e['annotation_id'] == 'hl-1'
    assert e['question'] == "What's today's countermove?"
    cards.remove(p, 'plain')


def test_progress_card_computes_days_from_sessions(app_module, client, device_headers):
    from datetime import timedelta
    from conftest import BOOK
    tok, p = make_agent('Habit')
    tz = store.owner_tz()
    now = store.now_dt()
    today = now.astimezone(tz).date()
    day = lambda k: (today - timedelta(days=k)).isoformat()
    sittings = [  # (article, ts, seconds, local day): today 12 minutes in two sittings, yesterday 3 (too few),
        (BOOK, now, 400, day(0)), (BOOK, now, 320, day(0)),          # two days ago 20; and a long sitting in
        (BOOK, now - timedelta(days=1), 180, day(1)),                  # another document yesterday, which does
        (BOOK, now - timedelta(days=2), 1200, day(2)),                 # not count for a card about BOOK
        (FOXES, now - timedelta(days=1), 3000, day(1))]
    with store.tx() as cur:      # written directly (not pushed), so nothing else sees them, and removed after
        for art, ts, secs, local in sittings:
            cur.execute("INSERT INTO kobo_events (type, article_id, ts, data, device) VALUES ('session', ?, ?, ?, 'test')",
                        (art, store.iso(ts), store.dumps({'seconds': secs, 'local_day': local})))
    c = cards.upsert(p, 'habit', 'progress', 'Daily book', body={'goal': 'One chapter a day', 'article_id': BOOK,
                                                                  'min_minutes': 10, 'window': 7})
    b = c['body']
    assert [e['done'] for e in b['log']] == [False, False, False, False, True, False, True]
    assert b['log'][-1]['today'] and b['log'][-1]['date'] == day(0) and b['log'][-1]['minutes'] == 12
    assert b['done_days'] == 2 and b['streak'] == 1 and 0 <= b['pct'] <= 100
    assert c['actions'] == ['open', 'dismiss']
    assert 'One chapter a day · 2 of the last 7 days' in c['text']
    # served live in the device's sync, and the agent's stored body stays only what it wrote
    sync = client.get('/api/kobo/sync', headers=device_headers).get_json()
    served = next(x for x in sync['feed'] if x['id'] == c['id'])
    assert served['body']['done_days'] == 2 and len(served['body']['log']) == 7
    with store.read() as cur:
        stored = store.loads(cur.execute('SELECT body FROM cards WHERE id = ?', (c['id'],)).fetchone()['body'])
    assert set(stored) == {'goal', 'article_id', 'min_minutes', 'window'}
    # any reading counts when the card names no document
    any_doc = cards.upsert(p, 'habit2', 'progress', 'Read', body={'goal': 'Read daily', 'min_minutes': 10})
    assert any_doc['body']['log'][-2]['done'] and 'open' not in any_doc['actions'] and 'pct' not in any_doc['body']
    for bad in ({}, {'goal': 'g', 'window': 2}, {'goal': 'g', 'min_minutes': 0}, {'goal': 'g', 'article_id': 'nope'}):
        with pytest.raises(Invalid):
            cards.upsert(p, 'habit3', 'progress', 'x', body=bad)
    cards.remove(p, 'habit')
    cards.remove(p, 'habit2')
    with store.tx() as cur:
        cur.execute("DELETE FROM kobo_events WHERE type = 'session' AND device = 'test'")


def test_one_connection_many_assistants(app_module):
    tok, p = make_agent('GrokBot')
    whip = cards.upsert(p, 'brief', 'brief', 'Morning', body={'text': 'From Whip.'}, assistant='Whip')
    scout = cards.upsert(p, 'brief', 'brief', 'Deals', body={'text': 'From the scout.'}, assistant='Brand Deal Scout')
    plain = cards.upsert(p, 'brief', 'brief', 'Plain', body={'text': 'From GrokBot.'})
    assert whip['key'] == 'whip:brief' and scout['key'] == 'brand-deal-scout:brief' and plain['key'] == 'brief'
    assert len({whip['id'], scout['id'], plain['id']}) == 3                 # no overwriting each other
    assert whip['agent_name'] == f'Whip · {p.name}' and whip['assistant'] == 'Whip'
    feed = {c['id']: c for c in cards.feed()}
    assert feed[whip['id']]['agent_name'] == f'Whip · {p.name}' and feed[plain['id']]['agent_name'] == p.name
    # writing the namespaced key again is the same card, not "whip:whip:brief"
    again = cards.upsert(p, 'whip:brief', 'brief', 'Morning', body={'text': 'Again.'}, assistant='Whip')
    assert again['id'] == whip['id'] and again['key'] == 'whip:brief'
    assert cards.remove(p, 'brief', assistant='Whip')['key'] == 'whip:brief'
    assert any(c['id'] == plain['id'] for c in cards.feed())
    with pytest.raises(Invalid):
        cards.upsert(p, 'x', 'brief', 't', body={'text': 'x'}, assistant='!!!')
    cards.remove(p, 'brief')
    cards.remove(p, 'brief', assistant='Brand Deal Scout')
