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
