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


def test_page_furniture_without_an_article_tag_is_left_out():
    """A WordPress blog with no <article> wrapper: the old extractor fell back
    to <body> and kept the sidebar, subscribe nudge, cookie banner and share bar
    (Seth Godin, sent by GrokBot, 2026-12-07)."""
    import os
    import kobo_sync
    raw = open(os.path.join(os.path.dirname(__file__), 'pages', 'blog_with_sidebar.html'), 'rb').read()
    title, html = ingest.extract_page(raw, 'https://seths.blog/2011/03/reject-the-tyranny-of-being-picked-pick-yourself/')
    assert title == 'Reject the tyranny of being picked: pick yourself'
    blocks, _ = kobo_sync.html_to_blocks(html, title, None)
    text = ' '.join(b.get('text', '') for b in blocks)
    assert text.startswith('Amanda Hocking') and text.endswith('Pick yourself.')
    for junk in ('unread updates', 'Udemy', 'Welcome back', 'Cookie', 'Mastodon', 'Random'):
        assert junk not in text


def test_images_survive_with_absolute_sources():
    body = '<p>' + 'A sentence about the harbour and its boats. ' * 30 + '</p>'
    raw = (f'<html><body><nav>Home</nav><article><h1>Harbour</h1>{body}<figure><img src="/i/boats.jpg" alt="Boats">'
           f'</figure>{body}</article></body></html>').encode()
    _, html = ingest.extract_page(raw, 'https://harbour.example/post')
    assert '<img' in html and 'https://harbour.example/i/boats.jpg' in html and 'graphic' not in html


def test_reprocess_re_extracts_a_saved_web_page(app_module, agent, client, monkeypatch):
    """A page added before the extractor improved is brought forward in place,
    unless the owner has marked it."""
    import os
    from conftest import login
    _, p = agent
    old = b'<html><head><title>Old</title></head><body><div>Menu Search Subscribe</div><p>' + b'Body text here. ' * 40 + b'</p></body></html>'
    monkeypatch.setattr(ingest, 'safe_get', lambda url, **k: (url, 'text/html', old))
    d = documents.add(p, url='https://seths.blog/2011/03/reject-the-tyranny-of-being-picked-pick-yourself/')
    raw = open(os.path.join(os.path.dirname(__file__), 'pages', 'blog_with_sidebar.html'), 'rb').read()
    monkeypatch.setattr(ingest, 'safe_get', lambda url, **k: (url, 'text/html', raw))
    login(client)
    r = client.post(f"/api/articles/{d['id']}/reprocess").get_json()
    assert r['success'] and r['method'] == 'web'
    text = documents.text(p, d['id'])['text']
    assert 'Amanda Hocking' in text[:200] and 'Udemy' not in text and 'Menu Search' not in text
