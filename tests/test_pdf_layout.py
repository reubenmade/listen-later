"""pdf_layout on magazine layouts: three columns 8pt apart, a pull quote set
across two of them, a drop cap, and numbered footnotes. Policy Quarterly's
"Why the Commerce Act 1986 is Unfit for Purpose" (GrokBot, 2026-12-07) had all
four and came out with its columns interleaved line by line."""
import random

import pytest

fitz = pytest.importorskip('fitz')
import pdf_layout  # noqa: E402

WORDS = ('the of and a to in is that it for on with as was by be at this from or which an are not have has '
         'were but their its more than other also into could would these such about between').split()


def _para(rng, n):
    ws = [rng.choice(WORDS) for _ in range(n)]
    return ' '.join([ws[0].capitalize()] + ws[1:]) + '.'


def _box(page, rect, paras, size=10):
    html = ''.join(f'<p style="margin:0;text-indent:{14 if i else 0}pt;text-align:justify">{p}</p>'
                   for i, p in enumerate(paras))
    page.insert_htmlbox(rect, html, css=f'* {{font-family: serif; font-size:{size}pt; line-height:1.3}}')


@pytest.fixture
def magazine(tmp_path):
    rng = random.Random(7)
    doc = fitz.open()
    paras = []
    for pg in range(2):
        page = doc.new_page()
        ps = [_para(rng, rng.randint(60, 90)) for _ in range(8)]
        paras += ps
        _box(page, fitz.Rect(36, 50, 206, 700), ps[:3])
        _box(page, fitz.Rect(214, 50, 384, 300), ps[3:5])
        _box(page, fitz.Rect(392, 50, 562, 300), ps[5:6])
        quote = ' '.join(ps[4].split()[5:22])
        page.insert_htmlbox(fitz.Rect(250, 310, 560, 400), f'<p>... {quote} ...</p>',
                            css='p{font-size:17pt;font-family:serif}')
        _box(page, fitz.Rect(214, 410, 384, 700), ps[6:7])
        _box(page, fitz.Rect(392, 410, 562, 700), ps[7:])
        _box(page, fitz.Rect(36, 720, 562, 800), [f'{pg + 1} A note about ' + _para(rng, 30)], size=7.5)
    path = tmp_path / 'magazine.pdf'
    doc.save(path)
    return str(path), paras


def test_columns_are_read_in_order_and_pull_quotes_left_out(magazine):
    path, paras = magazine
    data = pdf_layout.extract_document(path)
    text = ' '.join(b['t'] for b in data['blocks'] if b['kind'] == 'text')
    squash = lambda s: ' '.join(s.split())                      # noqa: E731
    for p in paras:
        assert squash(p) in squash(text), p[:40]                  # each paragraph whole: no interleaving
    assert '...' not in text                                      # the pull quotes are gone
    assert len(data['footnotes']) == 2 and all(len(n.split()) > 25 for n in data['footnotes'])
