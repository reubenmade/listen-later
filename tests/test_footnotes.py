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


def _epub(chapters):
    import io
    import zipfile
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, 'w') as z:
        z.writestr('mimetype', 'application/epub+zip')
        z.writestr('META-INF/container.xml', '<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container">'
                   '<rootfiles><rootfile full-path="c.opf"/></rootfiles></container>')
        items = ''.join(f'<item id="i{i}" href="{n}" media-type="application/xhtml+xml"/>' for i, (n, _) in enumerate(chapters))
        spine = ''.join(f'<itemref idref="i{i}"/>' for i in range(len(chapters)))
        z.writestr('c.opf', '<package xmlns="http://www.idpf.org/2007/opf"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/">'
                   f'<dc:title>Linked</dc:title></metadata><manifest>{items}</manifest><spine>{spine}</spine></package>')
        for name, body in chapters:
            z.writestr(name, f'<html><body>{body}</body></html>')
    return buf.getvalue()


def test_a_books_own_links_become_refs():
    """The importer keeps a book's internal links; the blocks carry them as
    refs, and the text is what it would be without them."""
    import epub_import
    import kobo_sync
    text = ('<h1>One</h1><p>It began in 1912<a id="b1" href="notes.html#n1"><sup>1</sup></a> and a second,'
            '<a id="b2" href="notes.html#n2">2</a> with a site at <a href="https://example.org/9">9</a>.</p>')
    # the landing places are empty elements between the items, one item late — as converters leave them
    notes = ('<h1>Notes</h1><ol><li><a href="one.html#b1">1</a> First source.</li><p id="n1"></p>'
             '<li><a href="one.html#b2">2</a> Second source.</li><p id="n2"></p></ol>')
    title, _, html = epub_import.epub_to_html(_epub([('one.html', text), ('notes.html', notes)]))
    blocks, _ = kobo_sync.html_to_blocks(html, title)
    assert [b['text'] for b in blocks] == ['One', 'It began in 19121 and a second,2 with a site at 9.', 'Notes',
                                           '1 First source.', '2 Second source.']
    assert blocks[1]['refs'] == [[3, 4, 1, 3], [6, 7, 1, 4]]        # "19121" -> note 1 (the pairing would not dare), "second,2"
    assert 'refs' not in blocks[3] and 'refs' not in blocks[4]      # a note's link back into the text is not a reference
    plain, _ = kobo_sync.html_to_blocks(html.replace('data-ref', 'x-ref').replace('data-anchor', 'x-anchor'), title)
    assert [b['text'] for b in plain] == [b['text'] for b in blocks] and not any('refs' in b for b in plain)


def _print_book():
    """As a conversion from print leaves footnotes: no "Notes" heading; each
    note's number alone on its line and the note after it, gathered in the
    text after the chapters that refer to them; numbering that runs across
    chapters and starts again for the next cluster."""
    p = lambda t: {'t': 'p', 'text': t}
    return [{'t': 'h', 'text': 'Cuts', 'level': 2},
            p('It may spill some light on what “normal” is.1 Even on a “normal” film2—is not so much.'),  # 1
            p('A list: 1) emotion; 2) story; 3) rhythm, and the year 1995.'),                             # 2
            {'t': 'h', 'text': 'Why Do Cuts Work?', 'level': 2},
            p('Every film (except Rope3), the “cut” in American terminology 4—actually works.'),         # 4
            p('1'), p('And I had come on relatively late in the process.'),                               # 5, 6
            p('2'), p('By comparison, an average feature might cut eight a day.'),
            p('3'), p('A film of only ten shots, each ten minutes long.'),
            p('4'), p('1 was aware, talking to an Australian audience, of the bias.'),                    # 11, 12: OCR'd "I"
            {'t': 'h', 'text': 'Team Work', 'level': 2},
            p('Scenes were cut and recut by the same person.1 Stored digitally.2'),                       # 14
            p('1'), p('Two frames of Teresa (a caption beside a picture, after a page number).'),         # 15: not a note
            p('Further on, still more prose without notes.'),
            p('1'), p('The editors of Godfather, Part II.'),                                              # 18
            p('2'), p('For a more complete survey, see the Afterword.'),                                  # 20
            {'t': 'h', 'text': 'Afterword', 'level': 2},
            p('Nothing here refers back: 1) operation; 2) storage.')]


def test_footnotes_gathered_in_the_text_are_paired():
    b = _print_book()
    refs = footnotes.find(b)
    got = {bi: [(b[bi]['text'].split()[w][s:s + n], t) for w, s, n, t in r] for bi, r in refs.items()}
    assert got == {1: [('1', 5), ('2', 7)], 4: [('3', 9), ('4', 11)], 14: [('1', 18), ('2', 20)]}


def test_a_lone_number_is_not_a_cluster():
    p = lambda t: {'t': 'p', 'text': t}
    b = [p('A claim.1 And a page.'), p('1'), p('A caption under a figure here.'), p('More text.2')]
    assert footnotes.find(b) == {}


def test_epub3_footnote_asides_are_kept():
    """EPUB 3 notes in <aside epub:type="footnote"> were dropped with every
    other <aside>; they are kept, at the end of the chapter, and linked."""
    import epub_import
    import kobo_sync
    one = ('<h1>One</h1><p>A claim.<a epub:type="noteref" href="#fn1">1</a> Then more.</p>'
           '<aside epub:type="footnote" id="fn1"><p>1. Where it came from.</p></aside><p>The chapter goes on.</p>')
    title, _, html = epub_import.epub_to_html(_epub([('one.html', one)]))
    blocks, _ = kobo_sync.html_to_blocks(html, title)
    assert [x['text'] for x in blocks] == ['One', 'A claim.1 Then more.', 'The chapter goes on.', '1. Where it came from.']
    assert blocks[1]['refs'][0][3] == 3
