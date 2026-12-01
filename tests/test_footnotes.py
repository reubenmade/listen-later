"""Note numbers in the text are paired with the notes at the back."""
from pkm import footnotes


def _book():
    b = [{'t': 'h', 'text': 'One', 'level': 1},
         {'t': 'p', 'text': 'It cost $12 in 1929–33, about 3.5 percent.1 A second claim,”2 then H2O and a third in 1893.3'},
         {'t': 'h', 'text': 'Interlude', 'level': 1},
         {'t': 'p', 'text': 'No notes here, only the year 1912 and room 7.'},
         {'t': 'h', 'text': 'Two', 'level': 1},
         {'t': 'p', 'text': 'A new chapter starts again.1 And goes on.2'},
         {'t': 'h', 'text': 'Notes', 'level': 1},
         {'t': 'p', 'text': 'One'},
         {'t': 'li', 'text': '1. First source.'}, {'t': 'li', 'text': '2. Second source.'}, {'t': 'li', 'text': '3. Third.'},
         {'t': 'p', 'text': 'Two'},
         {'t': 'li', 'text': '1. Another.'}, {'t': 'li', 'text': '2. Last.'},
         {'t': 'h', 'text': 'Index', 'level': 1},
         {'t': 'p', 'text': 'antitrust, 12 banks.3'}]
    return b


def test_references_are_paired_by_chapter():
    b = _book()
    refs = footnotes.find(b)
    assert sorted(refs) == [1, 5]
    words = b[1]['text'].split()
    got = [(words[w][s:s + n], t) for w, s, n, t in refs[1]]
    assert got == [('1', 8), ('2', 9), ('3', 10)] and words[refs[1][2][0]] == '1893.3'          # "$12", "1929–33", "3.5" and "H2O" are not references
    assert [(b[5]['text'].split()[w][s:s + n], t) for w, s, n, t in refs[5]] == [('1', 12), ('2', 13)]


def test_nothing_without_a_notes_section():
    b = [x for x in _book() if x['text'] != 'Notes']
    assert footnotes.find(b) == {}
    assert footnotes.find([{'t': 'p', 'text': 'Just prose.1'}]) == {}


def test_sync_blocks_carry_refs(app_module, client, device_headers):
    html = ('<h1>One</h1><p>A claim.1 Another claim.2</p><h1>Notes</h1>'
            '<p>1. Where it came from.</p><p>2. And this one.</p>')
    with app_module.app.app_context():
        aid = app_module.db.add_article('Noted', html, ttl_days=30)['id']
    got = client.get(f'/api/kobo/articles/{aid}', headers=device_headers).get_json()
    blocks = got['blocks']
    src = next(b for b in blocks if b.get('refs'))
    assert [r[3] for r in src['refs']] == [i for i, b in enumerate(blocks) if b['text'][:2] in ('1.', '2.')]
