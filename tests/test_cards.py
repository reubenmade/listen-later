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
