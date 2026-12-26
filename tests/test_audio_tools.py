"""Audio queue tools: agents queue podcast/YouTube links for the RSS feed."""
import secrets

import pytest

from conftest import make_agent
from pkm import store, tools
from pkm.store import InsufficientScope, Invalid, NotFound


def url():
    return f'https://www.youtube.com/watch?v={secrets.token_hex(6)}'


def row(item_id):
    return store.db().get_item(item_id)


def test_audio_add_queues_item(agent):
    _, p = agent
    u = url()
    r = tools.call(p, 'audio_add', {'url': f'  {u} '})
    assert r == {'item_id': r['item_id'], 'url': u, 'status': 'queued', 'went': 'audio'}
    assert row(r['item_id'])['url'] == u and row(r['item_id'])['status'] == 'queued'


@pytest.mark.parametrize('bad', ['ftp://x.org/a.mp3', 'not a url', 'javascript:alert(1)', 'https://'])
def test_audio_add_rejects_bad_url(agent, bad):
    with pytest.raises(Invalid, match='http'):
        tools.call(agent[1], 'audio_add', {'url': bad})


def test_audio_add_duplicate_returns_existing(agent):
    p = agent[1]
    u = url()
    first = tools.call(p, 'audio_add', {'url': u})
    again = tools.call(p, 'audio_add', {'url': u})
    assert again['duplicate_of'] == first['item_id'] == again['item_id']
    store.db().update_item_status(first['item_id'], 'failed', 'boom')
    third = tools.call(p, 'audio_add', {'url': u})
    assert third['item_id'] != first['item_id'] and 'duplicate_of' not in third


def test_scopes():
    _, reader = make_agent('Reader', ['read'])
    with pytest.raises(InsufficientScope):
        tools.call(reader, 'audio_add', {'url': url()})
    _, writer = make_agent('Writer', ['documents:write'])
    item = tools.call(writer, 'audio_add', {'url': url()})['item_id']
    assert tools.call(reader, 'audio_get', {'item_id': item})['item_id'] == item
    assert tools.call(reader, 'audio_list', {})['items']
    assert {'audio_list', 'audio_get'} <= {t.name for t in tools.visible(reader)}
    assert 'audio_add' not in {t.name for t in tools.visible(reader)}
    assert 'audio_add' in {t.name for t in tools.visible(writer)}
    assert tools.BY_NAME['audio_list'].read_only and tools.BY_NAME['audio_get'].read_only


def test_list_newest_first_filter_and_no_leak(agent):
    p = agent[1]
    ids = [tools.call(p, 'audio_add', {'url': url()})['item_id'] for _ in range(3)]
    db = store.db()
    db.update_item_status(ids[0], 'failed', 'no audio found')
    conn = db.get_connection()
    conn.execute("UPDATE items SET file_path='/secret/x.mp3', file_size=5, manual_audio_url='http://m' WHERE id=?", (ids[1],))
    conn.commit()
    conn.close()
    got = [i['item_id'] for i in tools.call(p, 'audio_list', {'limit': 100})['items']]
    assert got.index(ids[2]) < got.index(ids[1]) < got.index(ids[0])
    assert [i['item_id'] for i in tools.call(p, 'audio_list', {'limit': 1})['items']] == [got[0]]
    failed = tools.call(p, 'audio_list', {'status': 'failed', 'limit': 100})['items']
    assert ids[0] in [i['item_id'] for i in failed] and all(i['status'] == 'failed' for i in failed)
    assert next(i for i in failed if i['item_id'] == ids[0])['error_message'] == 'no audio found'
    one = tools.call(p, 'audio_get', {'item_id': ids[1]})
    assert set(one) == {'item_id', 'url', 'title', 'status', 'duration', 'created_at', 'downloaded_at', 'error_message'}
    assert 'secret' not in str(tools.call(p, 'audio_list', {'limit': 100}))
    with pytest.raises(Invalid):
        tools.call(p, 'audio_list', {'status': 'bogus'})


def test_audio_get_not_found(agent):
    with pytest.raises(NotFound):
        tools.call(agent[1], 'audio_get', {'item_id': 999999999})


def test_routing_text():
    assert 'audio_add' in tools.INSTRUCTIONS
    assert 'audio_add' in tools.BY_NAME['document_add'].description
    assert 'podcast' in tools.BY_NAME['audio_add'].description
