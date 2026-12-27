"""Links to X: the page itself has no text, so the words come from an API."""
import json

import pytest

import intake
import kobo_sync
from conftest import login
from pkm import documents, ingest, xposts

URL = 'https://x.com/ada/status/1000000000000000001?s=12&t=abc'
ADA = {'name': 'Ada Tidewater', 'screen_name': 'ada'}


def _style(offset, length, style='Bold'):
    return {'offset': offset, 'length': length, 'style': style}


def _block(kind, text, entities=(), styles=()):
    return {'type': kind, 'text': text, 'data': {}, 'key': 'k', 'inlineStyleRanges': list(styles),
            'entityRanges': [{'key': k, 'offset': o, 'length': n} for k, o, n in entities]}


def _entity(key, kind, **data):
    return {'key': str(key), 'value': {'type': kind, 'data': data, 'mutability': 'Mutable'}}


def _article(title='On Tides, Posted'):
    return {
        'title': title,
        'cover_media': {'media_id': '9', 'media_info': {'original_img_url': 'https://pbs.twimg.com/media/cover.jpg'}},
        'media_entities': [{'media_id': '7', 'media_info': {'original_img_url': 'https://pbs.twimg.com/media/boats.jpg',
                                                            'alt_text': 'Boats'}}],
        'content': {
            'entityMap': [_entity(0, 'LINK', url='https://tides.example/table'),
                          _entity(1, 'MEDIA', caption='The harbour at low water.', mediaItems=[{'mediaId': '7'}]),
                          _entity(2, 'DIVIDER'), _entity(3, 'TWEET', tweetId='55'),
                          _entity(4, 'MARKDOWN', markdown='```py\nif a < b:\n    ebb()\n```')],
            'blocks': [_block('unstyled', 'The 🌊 moon table explains it.', [(0, 12, 5)], [_style(7, 10)]),
                       _block('header-two', 'Springs & neaps'), _block('atomic', ' ', [(1, 0, 1)]),
                       _block('unordered-list-item', 'springs'), _block('unordered-list-item', 'neaps'),
                       _block('ordered-list-item', 'wait'), _block('unstyled', ''),
                       _block('blockquote', 'Time and tide.'), _block('atomic', ' ', [(2, 0, 1)]),
                       _block('atomic', ' ', [(3, 0, 1)]), _block('atomic', ' ', [(4, 0, 1)]),
                       _block('unstyled', 'The end.')]}}


def _status(number='1000000000000000001', text='', author=ADA, **more):
    return {'id': number, 'url': f'https://x.com/{author["screen_name"]}/status/{number}', 'text': text,
            'author': author, 'media': {}, **more}


@pytest.fixture
def x(monkeypatch):
    """The API, answering from a dict of path -> payload; X itself is never asked."""
    answers, asked = {}, []

    def get(url, **k):
        asked.append(url)
        assert url.startswith('https://api.fxtwitter.com/2/'), url
        path = url.split('/2/', 1)[1]
        if path not in answers:
            raise ingest.Invalid(f'fetching {url} failed: HTTP 404')
        return url, 'application/json', json.dumps(answers[path]).encode()
    monkeypatch.setattr(ingest, 'safe_get', get)
    answers['asked'] = asked
    return answers


def test_which_links_are_posts():
    for u in (URL, 'https://twitter.com/ada/status/1', 'https://mobile.twitter.com/ada/status/1/photo/1',
              'https://x.com/i/web/status/1', 'https://x.com/ada/article/1'):
        assert xposts.post_id(u), u
    for u in ('https://x.com/ada', 'https://x.com/', 'https://notx.com/ada/status/1', 'https://x.com.example.org/a/status/1',
              'https://tides.example/ada/status/1', None):
        assert xposts.post_id(u) is None, u
    assert xposts.canonical(URL) == 'https://x.com/ada/status/1000000000000000001'
    assert xposts.canonical('https://tides.example/a?s=12') == 'https://tides.example/a?s=12'


def test_article_structure(x):
    x['thread/1000000000000000001'] = {'status': _status(article=_article()), 'thread': None}
    x['status/55'] = {'status': _status('55', 'High water at noon.', {'name': 'Harbour Master', 'screen_name': 'hm'})}
    got = xposts.read(URL)
    assert (got['title'], got['author'], got['video']) == ('On Tides, Posted', 'Ada Tidewater', False)
    blocks, images = kobo_sync.html_to_blocks(got['html'], got['title'], URL)
    assert images == ['https://pbs.twimg.com/media/cover.jpg', 'https://pbs.twimg.com/media/boats.jpg']
    assert [(b['t'], b['text']) for b in blocks if b['t'] != 'img'] == [
        ('p', 'The 🌊 moon table explains it.'), ('h', 'Springs & neaps'), ('p', 'The harbour at low water.'),
        ('li', 'springs'), ('li', 'neaps'), ('li', 'wait'), ('quote', 'Time and tide.'),
        ('quote', 'High water at noon.'), ('p', 'Harbour Master on X'), ('p', 'if a < b:\n    ebb()'), ('p', 'The end.')]
    # an emoji counts as two before a link or a bold run
    assert '<strong>moon </strong><a href="https://tides.example/table"><strong>table</strong></a> explains' in got['html']


def test_an_embedded_post_that_is_gone_leaves_a_link(x):
    x['thread/1000000000000000001'] = {'status': _status(article=_article()), 'thread': None}
    assert 'https://x.com/i/status/55' in xposts.read(URL)['html']


def test_shared_twice_is_one_document(app_module, x):
    x['thread/1000000000000000001'] = {'status': _status(article=_article('Shared Twice')), 'thread': None}
    d = intake.add_link(None, URL)
    assert d['went'] == 'reading' and d['title'] == 'Shared Twice'
    assert intake.add_link(None, URL.replace('s=12', 's=46'))['duplicate_of'] == d['id']


def test_thread_is_the_authors_posts_in_order(x):
    first = _status('1', 'Why the tide is late.\n\nA thread: https://tides.example/late.')
    second = _status('2', 'Because of the moon.', quote=_status('3', 'Is it?', {'name': 'Bo', 'screen_name': 'bo'}))
    x['thread/2'] = {'status': second, 'thread': [first, _status('4', 'Spam', {'name': 'C', 'screen_name': 'c'}), second]}
    got = xposts.read('https://x.com/ada/status/2')
    assert got['title'] == 'Ada Tidewater: Why the tide is late.'
    blocks, _ = kobo_sync.html_to_blocks(got['html'], got['title'])
    assert [b['text'] for b in blocks] == ['Why the tide is late.', 'A thread: https://tides.example/late.',
                                           'Because of the moon.', 'Is it?', 'Bo on X']
    assert blocks[1]['links'][0]['u'] == 'https://tides.example/late'


def test_a_clip_goes_to_the_audio_queue(app_module, x):
    class Db:
        def add_item(self, url):
            return 5
    clip = {'videos': [{'thumbnail_url': 'https://pbs.twimg.com/t.jpg'}]}
    x['thread/8'] = {'status': _status('8', 'Watch this', media=clip), 'thread': None}
    assert intake.add_link(Db(), 'https://x.com/ada/status/8') == {'went': 'audio', 'item_id': 5}


def test_unreadable_is_an_error_not_a_document(app_module, x, monkeypatch):
    monkeypatch.setattr(intake, '_to_instapaper', lambda url: False)
    with pytest.raises(ingest.Invalid, match='no public post'):
        intake.add_link(None, 'https://x.com/ada/status/404')
    with pytest.raises(ingest.Invalid, match='share the post'):
        intake.add_link(None, 'https://x.com/i/article/405')
    x['thread/6'] = {'status': _status('6', article={'title': 'Only a title'}), 'thread': None}
    with pytest.raises(ingest.Invalid, match='not its text'):
        intake.add_link(None, 'https://x.com/ada/status/6')


def test_reprocess_mends_a_saved_javascript_notice(app_module, agent, client, x):
    _, p = agent
    d = documents.add(p, text='JavaScript is not available. Please enable it to continue using x.com.', title='X')
    from pkm import store
    with store.tx() as cur:
        cur.execute('UPDATE articles SET source_url = ? WHERE id = ?', (URL, d['id']))
    x['thread/1000000000000000001'] = {'status': _status(article=_article('Mended')), 'thread': None}
    login(client)
    r = client.post(f"/api/articles/{d['id']}/reprocess").get_json()
    assert r['success'], r
    text = documents.text(p, d['id'])['text']
    assert 'moon table' in text and 'JavaScript' not in text
    assert documents.get(p, d['id'])['title'] == 'Mended'
