"""Files that are neither PDF nor EPUB become the same kind of document."""
import io
import zipfile

import pytest

import formats
import kobo_sync


def _blocks(out):
    return kobo_sync.html_to_blocks(out['html'], out['title'])[0]


def _docx(body_xml, footnotes_xml=None):
    buf = io.BytesIO()
    w = 'xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"'
    with zipfile.ZipFile(buf, 'w') as z:
        types = ('<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">'
                 '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
                 '<Default Extension="xml" ContentType="application/xml"/>'
                 '<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>')
        rels = ''
        if footnotes_xml:
            types += ('<Override PartName="/word/footnotes.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.footnotes+xml"/>')
            rels = ('<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footnotes" Target="footnotes.xml"/>')
            z.writestr('word/footnotes.xml', f'<w:footnotes {w}>{footnotes_xml}</w:footnotes>')
        z.writestr('[Content_Types].xml', types + '</Types>')
        z.writestr('_rels/.rels', '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">'
                   '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>')
        z.writestr('word/_rels/document.xml.rels', f'<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">{rels}</Relationships>')
        z.writestr('word/document.xml', f'<w:document {w}><w:body>{body_xml}</w:body></w:document>')
    return buf.getvalue()


def test_kinds_are_told_from_content_first():
    assert formats.kind_of(b'%PDF-1.7 ...', 'book.epub') == 'pdf'
    assert formats.kind_of(b'\x00' * 60 + b'BOOKMOBI' + b'\x00' * 20, 'x') == 'mobi'
    assert formats.kind_of(b'{\\rtf1 hello}', '') == 'rtf'
    assert formats.kind_of(b'<?xml version="1.0"?><FictionBook>', 'a.xml') == 'fb2'
    assert formats.kind_of(b'# Title\n\nwords', '') == 'md' and formats.kind_of(b'just words', '') == 'txt'
    assert formats.kind_of(b'x', 'notes.MD') == 'md' and formats.kind_of(b'\x00\x01', 'thing.bin') is None
    for name, why in (('a.kfx', 'copy-protected'), ('a.doc', '.docx'), ('a.cbz', 'pictures')):
        with pytest.raises(formats.Unreadable, match=why):
            formats.to_html(b'\x00\x01\x02', name)
    with pytest.raises(formats.Unreadable, match='EPUB, PDF, Kindle'):
        formats.to_html(b'\x00\x01\x02', 'thing.bin')


def test_fb2_with_notes():
    fb2 = ('<?xml version="1.0" encoding="utf-8"?><FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0" '
           'xmlns:l="http://www.w3.org/1999/xlink"><description><title-info><author><first-name>Ada</first-name>'
           '<last-name>Writer</last-name></author><book-title>A Small Book</book-title></title-info></description>'
           '<body><section><title><p>One</p></title><p>It began<a l:href="#n1" type="note">1</a> quietly.</p>'
           '<cite><p>Quoted words.</p></cite></section></body>'
           '<body name="notes"><section id="n1"><title><p>1</p></title><p>Where it began.</p></section></body></FictionBook>')
    out = formats.to_html(fb2.encode(), 'small.fb2')
    assert (out['title'], out['author'], out['book']) == ('A Small Book', 'Ada Writer', True)
    b = _blocks(out)
    assert [x['t'] for x in b][:3] == ['h', 'p', 'quote'] and b[1]['text'] == 'It began1 quietly.'
    note = next(i for i, x in enumerate(b) if x['text'] == '1 Where it began.')
    assert b[1]['refs'] == [[1, 5, 1, note]]


def test_docx_headings_and_footnotes():
    p = lambda text, style='': (f'<w:p>{"<w:pPr><w:pStyle w:val=%r/></w:pPr>" % style if style else ""}'
                                f'<w:r><w:t xml:space="preserve">{text}</w:t></w:r></w:p>')
    body = (p('The Report', 'Heading1') + '<w:p><w:r><w:t xml:space="preserve">A claim</w:t></w:r>'
            '<w:r><w:footnoteReference w:id="2"/></w:r><w:r><w:t xml:space="preserve"> and more.</w:t></w:r></w:p>')
    notes = '<w:footnote w:id="2"><w:p><w:r><w:t>Where the claim comes from.</w:t></w:r></w:p></w:footnote>'
    out = formats.to_html(_docx(body, notes), 'report.docx')
    b = _blocks(out)
    texts = [x['text'] for x in b]
    assert out['title'] == 'The Report' and any(t.startswith('A claim') and t.endswith('and more.') for t in texts)
    assert any('Where the claim comes from.' in t for t in texts)


def test_rtf_text_markdown_and_upload_route(app_module, client, device_headers):
    out = formats.to_html(rb'{\rtf1\ansi First paragraph.\par Second paragraph.\par}', 'memo.rtf')
    assert [x['text'] for x in _blocks(out)] == ['First paragraph.', 'Second paragraph.'] and out['title'] == 'memo'
    out = formats.to_html(b'# A Title\n\nSome *words* here.\n\n- one\n- two\n', 'x.md')
    assert out['title'] == 'A Title' and [x['t'] for x in _blocks(out)][-2:] == ['li', 'li']
    r = client.post('/api/kobo/upload?name=story.txt', data=b'A first paragraph of a story.\n\nAnd a second one.',
                    headers=device_headers)
    assert r.status_code == 200 and r.get_json()['words'] == 10
    r = client.post('/api/kobo/upload?name=book.kfx', data=b'\x00\x01\x02\x03', headers=device_headers)
    assert r.status_code == 400 and 'copy-protected' in r.get_json()['error']
