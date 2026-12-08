"""The daily reading brief (pkm.brief): the model call is mocked."""

import secrets
from datetime import date, datetime, timedelta

import pytest

from pkm import brief, cards, documents, principals, store

from conftest import push

_made = []


@pytest.fixture(autouse=True)
def _tidy(app_module):
    """Archive what these tests add, so later tests that number the library
    (the curator's) see it as it was."""
    yield
    with store.tx() as cur:
        for aid in _made:
            cur.execute('UPDATE articles SET archived = 1 WHERE id = ?', (aid,))
        for r in cur.execute("SELECT id, meta FROM articles WHERE meta LIKE '%daily-brief%'").fetchall():
            cur.execute('UPDATE articles SET archived = 1 WHERE id = ?', (r['id'],))
        cur.execute("UPDATE cards SET removed_at = ? WHERE key = ?", (store.now(), brief.CARD_KEY))
    _made.clear()


def _yesterday():
    return (brief.local_now().date() - timedelta(days=1)).isoformat()


def _utc_at(day, hour):
    """A UTC timestamp for a local hour of a local date."""
    d = date.fromisoformat(day)
    return store.iso(datetime(d.year, d.month, d.day, hour, tzinfo=store.owner_tz()))


def _reading(owner, title):
    tag = secrets.token_hex(4)
    aid = documents.add(owner, text=(f'Rivers carve their valleys slowly {tag}. ' * 30) + f'\n\nThe sea waits {tag}.',
                        title=f'{title} {tag}')['id']
    _made.append(aid)
    return aid


def _read(client, device_headers, aid, day, seconds=600, highlight=None, note=None):
    ops = [{'id': f'b-sess-{aid}-{day}', 'op': 'event', 'data': {
        'type': 'session', 'article': aid, 'ts': _utc_at(day, 20),
        'data': {'seconds': seconds, 'words': 1500, 'pages': 6, 'local_day': day}}}]
    if highlight:
        hl = {'id': f'b-hl-{aid}-{day}', 'article': aid, 'start': 0, 'end': 4, 'para': 0, 'text': highlight,
              'created_at': _utc_at(day, 21)}
        if note:
            hl['note'] = {'type': 'text', 'text': note}
        ops.append({'id': hl['id'], 'op': 'add', 'highlight': hl})
    push(client, device_headers, ops)


FAKE = {'headline': 'You spent the day with rivers and what they wear away.',
        'themes': [{'name': 'Slow erosion', 'body': 'You highlighted how valleys are carved slowly.'},
                   {'name': 'Waiting', 'body': 'The sea appears as patience.'}],
        'insights': ['Slowness is a kind of force.'], 'questions': ['What in your work is a river?'],
        'connections': [], 'next': []}


def test_a_day_of_reading_becomes_a_document_and_a_card(app_module, client, device_headers):
    owner = principals.owner()
    day = _yesterday()
    a = _reading(owner, 'Rivers')
    b = _reading(owner, 'Seas')
    _read(client, device_headers, a, day, highlight='Rivers carve their valleys', note='like habits do')
    _read(client, device_headers, b, day, seconds=300)
    _read(client, device_headers, b, (date.fromisoformat(day) - timedelta(days=1)).isoformat())  # the day before
    prompts = []

    def ask(p):
        prompts.append(p)
        return FAKE, 'claude-opus-5-5'
    res = brief.make(day, force=True, ask=ask)
    assert res['made'], res
    assert 'Rivers carve their valleys' in prompts[0] and 'like habits do' in prompts[0]
    got = documents.get(owner, res['article_id'])
    assert got['added_by'] == 'curator' and got['title'].startswith('Reading brief: ')
    # archived at the end of the day after the brief's morning
    d = date.fromisoformat(day) + timedelta(days=3)
    assert got['expires_at'] == store.iso(datetime(d.year, d.month, d.day, tzinfo=store.owner_tz()))
    text = documents.text(owner, res['article_id'])['text']
    for s in ('Themes', 'Slow erosion', 'Worth keeping', 'Questions to sit with', 'What you read',
              'What you highlighted', 'like habits do', '15 min of reading'):
        assert s in text, s
    assert '20 min' not in text          # the day before is not counted
    # each quoted highlight is a link to its place in its own document
    got = client.get(f"/api/kobo/articles/{res['article_id']}", headers=device_headers).get_json()
    peeks = [b for b in got['blocks'] if b.get('link') and not b['link'].get('open')]
    assert len(peeks) == 1 and peeks[0]['t'] == 'quote' and peeks[0]['text'].startswith('Rivers carve')
    assert peeks[0]['link'] == {'article': a, 'block': 0, 'word': 0, 'end': 4, 'annotation': f'b-hl-{a}-{day}'}
    # every document it names opens to be read: the list of what was read, the headings over the highlights
    opens = [b for b in got['blocks'] if b.get('link', {}).get('open')]
    assert {b['link']['article'] for b in opens} == {a, b} and all('block' not in b['link'] for b in opens)
    plain = client.get(f'/api/kobo/articles/{a}', headers=device_headers).get_json()
    assert not any(b.get('link') for b in plain['blocks'])
    card = next(c for c in cards.feed() if c['key'] == brief.CARD_KEY)
    assert card['kind'] == 'document' and card['body']['article_id'] == res['article_id']
    assert card['body']['reason'].startswith('You spent the day with rivers')
    # made once: the scheduler does not make it again
    assert brief.make(day, ask=ask)['made'] is False
    assert brief.status()[0]['day'] >= day


def test_no_reading_no_brief(app_module):
    res = brief.make('2001-01-01', ask=lambda p: (FAKE, 'm'))
    assert res == {'made': False, 'why': 'no reading that day', 'day': '2001-01-01'}
    assert brief.make('2001-01-01')['why'] == 'already made or in hand'
    # reading that arrives late (the Kobo was asleep) is picked up on a later check
    later = store.now_dt() + timedelta(minutes=31)
    assert brief.make('2001-01-01', now=later)['why'] == 'no reading that day'


def test_without_a_model_the_facts_still_come(app_module, client, device_headers):
    owner = principals.owner()
    day = '2001-02-03'
    a = _reading(owner, 'Glaciers')
    _read(client, device_headers, a, day, highlight='Rivers carve')

    def broken(p):
        raise RuntimeError('overloaded')
    res = brief.make(day, force=True, ask=broken)
    assert res['made'] and res['error'] == 'overloaded'
    text = documents.text(owner, res['article_id'])['text']
    assert 'What you highlighted' in text and '## Themes' not in text and '10 min of reading' in text and 'could not reach the model' in text


def test_reading_the_brief_does_not_keep_it_but_writing_on_it_does(app_module, client, device_headers):
    owner = principals.owner()
    day = '2001-03-04'
    a = _reading(owner, 'Deltas')
    _read(client, device_headers, a, day, highlight='Rivers carve')
    first = brief.make(day, force=True, ask=lambda p: (FAKE, 'm'))['article_id']
    push(client, device_headers, [
        {'id': 'b-read-' + first, 'op': 'event', 'data': {'type': 'session', 'article': first, 'ts': store.now(),
                                                           'data': {'seconds': 900, 'words': 600}}},
        {'id': 'b-prog-' + first, 'op': 'progress', 'data': {'article': first, 'block': 9, 'pct': 1.0, 'ts': store.now()}},
        {'id': 'b-fin-' + first, 'op': 'event', 'data': {'type': 'finish', 'article': first, 'ts': store.now()}}])
    assert not documents.get(owner, first)['kept_at']
    later = store.iso(store.now_dt() + timedelta(days=4))
    assert first in documents.expire_due(now=later)['expired']

    second = brief.make(day, force=True, ask=lambda p: (FAKE, 'm'))['article_id']
    assert second != first
    push(client, device_headers, [{'id': 'b-hl-' + second, 'op': 'add', 'highlight': {
        'id': 'b-hl-' + second, 'article': second, 'start': 0, 'end': 3, 'text': 'Reading brief'}}])
    assert documents.get(owner, second)['kept_at']
    assert second not in documents.expire_due(now=later)['expired']


def test_notes_on_a_brief_reach_the_next_one_and_briefs_are_not_reading(app_module, client, device_headers):
    owner = principals.owner()
    day = '2001-04-05'
    a = _reading(owner, 'Estuaries')
    _read(client, device_headers, a, day, highlight='Rivers carve')
    b1 = brief.make(day, force=True, ask=lambda p: (FAKE, 'm'))['article_id']
    nxt = '2001-04-06'
    _read(client, device_headers, b1, nxt, seconds=200, highlight='Slowness is a kind of force',
          note='this is the one to keep')
    prompts = []
    res = brief.make(nxt, force=True, ask=lambda p: (prompts.append(p) or (FAKE, 'm')))
    assert res['made']
    assert 'this is the one to keep' in prompts[0].split('Their notes on the previous brief')[1]
    facts = brief.gather(nxt)
    assert b1 not in [d['id'] for d in facts['documents']]       # the brief is not "what you read"
    text = documents.text(owner, res['article_id'])['text']
    assert 'What you wrote on the last brief' in text and 'this is the one to keep' in text
    import curator
    _, prompt = curator._build_input(curator._library())
    assert 'Reading brief:' not in prompt


def test_due_from_the_morning(app_module):
    tz = store.owner_tz()
    early = datetime(2026, 12, 3, 4, 30, tzinfo=tz)
    late = datetime(2026, 12, 3, 6, 0, tzinfo=tz)
    assert brief.due_day(early) is None
    assert brief.due_day(late) == '2026-12-02'                    # at a sync
    assert brief.due_day(late, sync=False) is None                # the worker waits for the sync until 09:00
    assert brief.due_day(datetime(2026, 12, 3, 9, 5, tzinfo=tz), sync=False) == '2026-12-02'


def test_routes(app_module, client, device_headers):
    st = client.get('/api/kobo/brief', headers=device_headers).get_json()
    assert 'briefs' in st and st['hour'] == brief.BRIEF_HOUR
    r = client.post('/api/kobo/brief/run?day=nope', headers=device_headers)
    assert r.status_code == 400
    r = client.post('/api/kobo/brief/run?day=1999-01-01', headers=device_headers).get_json()
    assert r['made'] is False


def test_it_suggests_one_or_two_things_from_the_library_and_earlier_highlights(app_module, client, device_headers):
    import re
    owner = principals.owner()
    day = '2001-05-06'
    read = _reading(owner, 'Tributaries')
    unread = _reading(owner, 'Watersheds unread')
    old = _reading(owner, 'Floodplains')
    _read(client, device_headers, old, '2001-04-01', highlight='The sea waits', note='patience again')
    _read(client, device_headers, read, day, highlight='Rivers carve their valleys')
    prompts = []

    def ask(p):
        prompts.append(p)
        dn = int(re.search(r'^D(\d+) \| Watersheds unread', p, re.M).group(1))
        hn = int(re.search(r'^H(\d+) \| Floodplains.*patience again', p, re.M).group(1))
        nxt = [{'kind': 'read', 'doc': dn, 'highlight': 0, 'what': '', 'why': 'It takes the valley idea further.'},
               {'kind': 'revisit', 'doc': 0, 'highlight': hn, 'what': '', 'why': 'Yesterday reframes it.'},
               {'kind': 'think', 'doc': 0, 'highlight': 0, 'what': 'a third one', 'why': 'dropped: only two'}]
        return dict(FAKE, next=nxt), 'm'
    res = brief.make(day, force=True, ask=ask)
    assert res['made'], res
    assert 'Reading brief:' not in prompts[0].split('## Library documents')[1].split('## Earlier')[0]
    text = documents.text(owner, res['article_id'])['text']
    nxt = text.split('## Next')[1].split('## What you read')[0]
    assert 'Read: Watersheds unread' in nxt and 'It takes the valley idea further.' in nxt
    assert 'Revisit: Floodplains' in nxt and 'The sea waits' in nxt
    links = brief.links_of(res['article_id'])
    assert {l['article'] for l in links.values() if not l.get('open')} == {old, read}   # the revisited highlight and yesterday's
    assert unread in {l['article'] for l in links.values() if l.get('open')}           # "Read: Watersheds unread" opens it
    assert 'a third one' not in nxt
    card = next(c for c in cards.feed() if c['key'] == brief.CARD_KEY)
    assert 'Next: read Watersheds unread' in card['body']['reason']
    assert unread in [d['id'] for d in brief.candidates(day, set())['docs']]

    # numbers it was never given are dropped, not trusted
    bad = dict(FAKE, next=[{'kind': 'read', 'doc': 9999, 'highlight': 0, 'what': '', 'why': 'x'}])
    assert brief.suggestions({'candidates': {'docs': [], 'highlights': []}}, bad) == []


def test_codes_become_links_and_never_show(app_module, client, device_headers):
    import re
    owner = principals.owner()
    day = '2001-06-07'
    read = _reading(owner, 'Meanders')
    unread = _reading(owner, 'Oxbow lakes')
    old = _reading(owner, 'Levees')
    _read(client, device_headers, old, '2001-05-01', highlight='The sea waits', note='emoting and acting')
    _read(client, device_headers, read, day, highlight='Rivers carve their valleys')

    def ask(p):
        dn = re.search(r'^D(\d+) \| Oxbow lakes', p, re.M).group(1)
        hn = re.search(r'^H(\d+) \| Levees', p, re.M).group(1)
        rn = re.search(r'^- \[(R\d+)\] "Meanders', p, re.M).group(1)
        return dict(FAKE, themes=[{'name': 'Slow water', 'body': f'Meanders [{rn}] slows down; you said as much about '
                                                                  f'emoting and acting (H{hn}). Oxbow lakes [D{dn}] goes on.'}],
                    insights=[f'Patience is a force H{hn}.'], connections=[f'See [D{dn}, H{hn}].']), 'm'
    res = brief.make(day, force=True, ask=ask)
    text = documents.text(owner, res['article_id'])['text']
    assert not re.search(r'\b[RDH]\d+\b', text), text
    assert 'emoting and acting.' in text and 'Patience is a force.' in text
    got = client.get(f"/api/kobo/articles/{res['article_id']}", headers=device_headers).get_json()
    theme = next(i for i, b in enumerate(got['blocks']) if b['text'].startswith('Meanders'))
    after = got['blocks'][theme + 1:theme + 4]
    assert [b.get('link', {}).get('article') for b in after] == [read, old, unread]
    assert after[0]['text'].startswith('›') and after[0]['link'].get('open')
    assert after[1]['t'] == 'quote' and not after[1]['link'].get('open')       # an earlier highlight: a peek
    assert brief.resolve('see (D9, H9)', {'documents': [], 'candidates': {'docs': [], 'highlights': []}}) == ('see', [])
