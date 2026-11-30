import pytest

from pkm import annotations, audit, cards, collections, documents, events, organise, principals, store, tools
from pkm.store import Forbidden, Invalid, NotFound, InsufficientScope

from conftest import BOOK, FOXES, STALE, make_agent, push


# ------------------------------------------------------------------ events

def test_cursor_is_monotonic_and_pages(app_module, agent):
    _, p = agent
    head = events.since(p, 0, ['no.such.kind'])['next_cursor']
    for i in range(5):
        cards.upsert(p, f'e{i}', 'brief', 'T', body={'text': f'v{i}'})
    page1 = events.since(p, head, ['card.upserted'], limit=3)
    assert page1['has_more'] and len(page1['events']) == 3
    ids = [e['id'] for e in page1['events']]
    assert ids == sorted(ids) and ids[0] > head
    page2 = events.since(p, page1['next_cursor'], ['card.upserted'], limit=3)
    assert not page2['has_more'] and len(page2['events']) == 2
    assert page2['events'][0]['id'] > ids[-1]
    assert events.since(p, page2['next_cursor'], ['card.'])['events'] == []


def test_device_events_are_in_the_log(app_module, agent, client, device_headers):
    _, p = agent
    head = events.since(p, 0, ['no.such.kind'])['next_cursor']
    push(client, device_headers, [{'id': 'ev-open-x1', 'op': 'event',
                                   'data': {'type': 'open', 'article': BOOK, 'ts': store.now()}}])
    evs = events.since(p, head, ['reading.'])['events']
    assert [(e['kind'], e['article_id']) for e in evs] == [('reading.open', BOOK)]


def test_owner_notes_starting_with_question_or_mention_are_asks(app_module, client, device_headers):
    tok, p = make_agent('Helper')
    head = events.since(p, 0, ['no.such.kind'])['next_cursor']
    push(client, device_headers, [
        {'id': 'ask-1', 'op': 'add', 'highlight': {'id': 'hl-ask-1', 'article': FOXES, 'start': 1, 'end': 3,
                                                   'text': 'quick brown fox', 'note': {'type': 'text', 'text': '? why a fox'}}},
        {'id': 'ask-2', 'op': 'add', 'highlight': {'id': 'hl-ask-2', 'article': FOXES, 'start': 4, 'end': 5, 'text': 'jumps over',
                                                   'note': {'type': 'text', 'text': f'@{p.id} look this up'}}},
        {'id': 'ask-3', 'op': 'add', 'highlight': {'id': 'hl-ask-3', 'article': FOXES, 'start': 6, 'end': 7, 'text': 'the lazy',
                                                   'note': {'type': 'text', 'text': 'just a note'}}},
    ])
    asks = events.since(p, head, ['ask'])['events']
    assert [a['data']['annotation_id'] for a in asks] == ['hl-ask-1', 'hl-ask-2']
    assert asks[0]['audience'] is None and asks[1]['audience'] == p.id
    assert events.since(p, head, ['ask'], mine=True)['events'][0]['data']['question'].startswith('@')
    created = events.since(p, head, ['annotation.created'])['events']
    assert {e['subject'] for e in created} == {'annotation:hl-ask-1', 'annotation:hl-ask-2', 'annotation:hl-ask-3'}
    # the agent answers in place; the device sees it with its author and parent
    r = annotations.note_reply(p, 'hl-ask-1', 'Because foxes are quick.')
    anns = client.get(f'/api/kobo/annotations?article={FOXES}', headers=device_headers).get_json()['annotations']
    reply = next(a for a in anns if a['id'] == r['id'])
    assert reply['kind'] == 'note' and reply['author'] == p.id and reply['parent_id'] == 'hl-ask-1'
    assert reply['data']['start'] == 1 and reply['data']['note']['text'] == 'Because foxes are quick.'
    # and the owner can answer back from the device (new "reply" op)
    head2 = events.since(p, 0, ['no.such.kind'])['next_cursor']
    push(client, device_headers, [{'id': 'rep-1', 'op': 'reply', 'data': {'id': 'r-1', 'parent': r['id'], 'text': 'Thanks!'}}])
    back = events.since(p, head2, ['annotation.created'], mine=True)['events']
    assert back and back[0]['data']['parent_id'] == r['id']


# ------------------------------------------------------------------ audit + undo

def test_undo_each_kind_of_action(app_module, agent, client, device_headers):
    _, p = agent
    owner = principals.owner()
    d = documents.add(p, markdown='# Undo me\n\nSome text that is long enough to be a document of its own. ' * 5)
    c = cards.upsert(p, 'undo-card', 'brief', 'Undo', body={'text': 'x'}, priority=100)
    col = collections.upsert(p, name='Undo list')
    collections.set_items(p, col['id'], [FOXES, BOOK])
    collections.set_items(p, col['id'], [BOOK])
    n = annotations.note_add(p, FOXES, 'temporary', quote='lazy dog')
    organise.set_suggestions(p, [{'article_id': BOOK, 'reason': 'one'}])
    organise.set_suggestions(p, [{'article_id': FOXES, 'reason': 'two'}])
    log = {(e['action'], e['target_id']): e for e in audit.recent(p.id, 100)}

    audit.undo(owner, log[('document.add', d['id'])]['id'])
    assert documents.get(owner, d['id'])['archived']
    audit.undo(owner, log[('card.upsert', c['id'])]['id'])
    assert not any(x['id'] == c['id'] for x in cards.feed())
    items = [e for e in audit.recent(p.id, 100) if e['action'] == 'collection.items']
    audit.undo(owner, items[0]['id'])                     # the most recent: [FOXES, BOOK] -> [BOOK]
    assert [i['article_id'] for i in collections.get(p, col['id'])['items']] == [FOXES, BOOK]
    audit.undo(owner, log[('note.add', n['id'])]['id'])
    assert n['id'] not in [a['id'] for a in annotations.list_(owner, FOXES)['annotations']]
    last = [e for e in audit.recent(p.id, 100) if e['action'] == 'suggestions.set'][0]
    audit.undo(owner, last['id'])
    assert [s['article_id'] for s in organise.suggestions_view(owner)['sets'][p.id]] == [BOOK]
    with pytest.raises(Invalid):
        audit.undo(owner, last['id'])                     # once only
    with pytest.raises(Forbidden):
        audit.undo(p, last['id'])                         # owner only
    undone = events.since(p, 0, ['audit.undone'], 500, mine=True)['events']
    assert len(undone) >= 5


def test_admin_page_lists_and_undoes(app_module, client, agent):
    from conftest import login
    _, p = agent
    cards.upsert(p, 'admin-card', 'brief', 'Shown on admin', body={'text': 'x'})
    assert client.get('/agents').status_code == 302               # login required
    login(client)
    page = client.get('/agents').get_data(as_text=True)
    assert p.id in page and 'card.upsert' in page
    entry = next(e for e in audit.recent(p.id) if e['action'] == 'card.upsert')
    with client.session_transaction() as s:
        csrf = s['pkm_csrf']
    assert client.post(f'/agents/undo/{entry["id"]}', data={'csrf': 'wrong'}).status_code == 302
    assert not [e for e in audit.recent(p.id) if e['id'] == entry['id']][0]['undone_at']
    client.post(f'/agents/undo/{entry["id"]}', data={'csrf': csrf})
    assert [e for e in audit.recent(p.id) if e['id'] == entry['id']][0]['undone_at']
    client.post('/agents/create', data={'csrf': csrf, 'name': 'From page', 'scope': ['read']})
    page = client.get('/agents').get_data(as_text=True)
    assert 'pkm_' in page and 'From page' in page                 # shown once
    assert 'pkm_' not in client.get('/agents').get_data(as_text=True)


# ------------------------------------------------------------------ what agents can never do

def test_never_touch_the_owners_annotations(app_module, agent):
    _, p = agent
    with pytest.raises(Forbidden):
        annotations.note_edit(p, 'hl-1', 'rewritten')
    with pytest.raises(Forbidden):
        annotations.note_edit(p, 'hl-1', withdraw=True)
    _, other = make_agent('Other')
    n = annotations.note_add(other, FOXES, 'mine', quote='lazy dog')
    with pytest.raises(Forbidden):
        annotations.note_edit(p, n['id'], 'not yours')
    assert annotations.note_edit(other, n['id'], withdraw=True)['withdrawn']


def test_never_archive_only_propose(app_module, agent):
    _, p = agent
    assert 'archived' not in tools.BY_NAME['document_update'].schema['properties']
    with pytest.raises(Invalid):
        tools.call(p, 'document_update', {'id': FOXES, 'archived': True})
    with pytest.raises(Forbidden):
        organise.propose_archive(p, FOXES, 'annotated and kept: refused')
    with pytest.raises(Forbidden):
        organise.propose_archive(p, BOOK, 'partway through: refused')
    r = organise.propose_archive(p, STALE, 'Stale news.')
    assert r['state'] == 'open'
    assert not documents.get(p, STALE)['archived']


def test_never_other_agents_things(app_module, agent):
    _, p = agent
    _, other = make_agent('Other')
    col = collections.upsert(other, name='Theirs')
    with pytest.raises(Forbidden):
        collections.set_items(p, col['id'], [FOXES])
    with pytest.raises(Forbidden):
        collections.upsert(p, id=col['id'], name='Hijack')
    with pytest.raises(Forbidden):
        collections.remove(p, 'wild-things')                      # the curator's
    cards.upsert(other, 'theirs', 'brief', 'T', body={'text': 'x'})
    with pytest.raises(NotFound):
        cards.remove(p, 'theirs')                                 # keys are per agent
    assert any(c['key'] == 'theirs' for c in cards.mine(other)['cards'])


def test_never_auth_or_agents(app_module, agent):
    _, p = agent
    with pytest.raises(Forbidden):
        principals.create_token_agent(p, 'sneaky', ['read'])
    with pytest.raises(Forbidden):
        principals.revoke(p, 'curator')
    with pytest.raises(Forbidden):
        principals.set_scopes(p, p.id, list(principals.SCOPES))


def test_scopes_are_enforced_in_the_service(app_module):
    _, reader = make_agent('Reader', ['read'])
    with pytest.raises(InsufficientScope):
        documents.add(reader, text='hello ' * 50)
    with pytest.raises(InsufficientScope):
        cards.upsert(reader, 'k', 'brief', 't', body={'text': 'x'})
    with pytest.raises(InsufficientScope):
        annotations.note_add(reader, FOXES, 'x')
    assert {t.name for t in tools.visible(reader)} == {t.name for t in tools.TOOLS if t.scope == 'read'}
