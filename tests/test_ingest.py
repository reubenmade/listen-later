import pytest

from pkm import documents, ingest
from pkm.store import Invalid

PAGE = b'''<html><head><title>Ignored</title><meta property="og:title" content="On Tides"></head><body>
<nav>Home | About</nav><article><h1>On Tides</h1>
<p>The tide comes in twice a day, pulled by the moon and, less strongly, by the sun.</p>
<p>Spring tides happen when the two pull together; neap tides when they pull at right angles.</p>
<script>alert(1)</script></article><footer>Copyright</footer></body></html>'''


def test_url_page_is_extracted(app_module, agent, monkeypatch):
    _, p = agent
    monkeypatch.setattr(ingest, 'safe_get', lambda url, **k: (url, 'text/html; charset=utf-8', PAGE))
    d = documents.add(p, url='https://tides.example/article', note='background')
    assert d['status'] == 'ready' and d['title'] == 'On Tides'
    text = documents.text(p, d['id'])['text']
    assert text.startswith('[0] The tide comes in') and 'alert' not in text and 'Home' not in text
    again = documents.add(p, url='https://tides.example/article')
    assert again['duplicate_of'] == d['id']


def test_fetch_refuses_private_addresses():
    for url in ('http://127.0.0.1:5000/', 'http://localhost/', 'http://10.0.0.1/', 'http://169.254.169.254/latest',
                'file:///etc/passwd'):
        with pytest.raises(Invalid):
            ingest.safe_get(url)


def test_markdown_structure():
    html = ingest.markdown_to_html('Title line\n===\n\nA *para*\nwrapped [link](http://x).\n\n1. one\n2. two\n\n```\ncode <b>\n```')
    assert '<h1>Title line</h1>' in html and '<p>A para wrapped link.</p>' in html
    assert '<ol><li>one</li><li>two</li></ol>' in html and '<pre>code &lt;b&gt;</pre>' in html


def test_exactly_one_source(app_module, agent):
    _, p = agent
    with pytest.raises(Invalid):
        documents.add(p)
    with pytest.raises(Invalid):
        documents.add(p, text='a', markdown='b')
    with pytest.raises(Invalid):
        documents.add(p, file_base64='AAECAwQ=', filename='x.bin')     # not a kind of document anything reads
