"""Where the owner is in a document, in block numbers (agent feedback #8, #9)."""

from conftest import BOOK, make_agent
from test_surfaces import rpc


def _call(client, tok, name, args):
    r = rpc(client, tok, 'tools/call', {'name': name, 'arguments': args}).get_json()['result']
    assert r['isError'] is False, r
    return r['structuredContent']


def test_document_get_says_where_the_owner_is(client):
    tok, _ = make_agent('Position reader', ['read'])
    e = _call(client, tok, 'document_get', {'id': BOOK})['engagement']
    assert e['current_block'] == 5            # the device's last progress op
    assert e['total_blocks'] and e['total_blocks'] > 5
    assert e['progress'] == 0.4               # unchanged
    for k in ('chapter', 'next_chapter'):
        assert k in e and (e[k] is None or {'block', 'title'} <= set(e[k]))
    if e['next_chapter']:
        assert e['next_chapter']['block'] > 5


def test_device_highlights_carry_their_block(client):
    tok, _ = make_agent('Position annotations', ['read'])
    out = _call(client, tok, 'annotations_list', {'article_id': BOOK, 'author': 'user', 'context': 'none'})
    hl = [a for a in out['annotations'] if a['id'] == 'hl-2']   # the device's: words 0..1, no paragraph
    assert hl and hl[0]['block'] == 0


def test_next_chapter_skips_dividers_and_counts_an_unstarted_chapter():
    from pkm.documents import readable_chapters
    toc = [{'block': 365, 'title': 'THINK DIFFERENTLY'}, {'block': 386, 'title': 'FINDING THE OPPORTUNITY'},
           {'block': 434, 'title': 'PREPARE TO ACT'}, {'block': 446, 'title': 'PART II'},
           {'block': 449, 'title': 'THE DISCIPLINE OF ACTION'}, {'block': 490, 'title': 'GET MOVING'}]
    assert [t['title'] for t in readable_chapters(toc, 600)] == [
        'THINK DIFFERENTLY', 'FINDING THE OPPORTUNITY', 'PREPARE TO ACT', 'THE DISCIPLINE OF ACTION', 'GET MOVING']


def test_next_chapter_from_the_place(client):
    from pkm import store
    tok, _ = make_agent('Next chapter', ['read'])
    toc = _call(client, tok, 'document_get', {'id': BOOK})['toc']
    assert len(toc) >= 2, toc
    first = toc[1]['block']
    with store.tx() as cur:
        cur.execute('UPDATE kobo_progress SET block = ? WHERE article_id = ?', (first, BOOK))
    e = _call(client, tok, 'document_get', {'id': BOOK})['engagement']
    assert e['chapter_started'] is False and e['next_chapter']['block'] == first
    with store.tx() as cur:
        cur.execute('UPDATE kobo_progress SET block = ? WHERE article_id = ?', (first + 1, BOOK))
    e = _call(client, tok, 'document_get', {'id': BOOK})['engagement']
    assert e['chapter_started'] is True and (e['next_chapter'] is None or e['next_chapter']['block'] > first + 1)
    with store.tx() as cur:
        cur.execute('UPDATE kobo_progress SET block = 5 WHERE article_id = ?', (BOOK,))
