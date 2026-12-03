"""Substack's subscribe and share prompts are dropped when an article is
saved, and nothing that is the author's own writing goes with them."""
from newsletter_cta import strip_ctas


def _paras(html):
    from bs4 import BeautifulSoup
    return [p.get_text(' ', strip=True) for p in BeautifulSoup(html, 'lxml').find_all(['p', 'h3', 'li'])]


# What Instapaper hands over for a Substack post: the prompts are plain
# paragraphs, their classes gone.
INSTAPAPER = '''<html><body>
<p>The question stabs the heart of the historical moment.</p>
<p>Thanks for reading An Uncommon Land! This post is public so feel free to share it.</p>
<p><a href="https://anuncommonland.substack.com/p/a-brief-history-of-now?utm_source=substack&amp;utm_medium=email&amp;utm_content=share&amp;action=share">Share</a></p>
<p>By "institutions" and "laws" I mean the core Acts of Parliament.</p>
<p>System change is the challenge before the legacy parties.</p>
<p>Thanks for reading An Uncommon Land! Subscribe for free to receive new posts and support my work.</p>
<p>Subscribe</p>
</body></html>'''


def test_instapaper_substack_prompts_go():
    out = _paras(strip_ctas(INSTAPAPER))
    assert out == ['The question stabs the heart of the historical moment.',
                   'By "institutions" and "laws" I mean the core Acts of Parliament.',
                   'System change is the challenge before the legacy parties.']


# Substack's own page markup, as a direct save sees it.
SUBSTACK = '''<html><body><article>
<p>First real paragraph about wage-price freezes.</p>
<div class="subscription-widget-wrap-editor" data-attrs="{}"><div class="subscription-widget show-subscribe">
<div class="preamble"><p class="cta-caption">Slow Boring is a reader-supported publication. To receive new posts and support my work, consider becoming a free or paid subscriber.</p></div>
<form class="subscription-widget-subscribe"><input type="email" placeholder="Type your email…"><input type="submit" value="Subscribe"></form>
</div></div>
<p class="button-wrapper" data-attrs="{}"><a class="button primary" href="https://www.slowboring.com/subscribe?"><span>Subscribe now</span></a></p>
<p class="button-wrapper"><a class="button primary" href="https://www.slowboring.com/p/x/comments"><span>Leave a comment</span></a></p>
<p class="button-wrapper"><a class="button primary" href="https://www.slowboring.com/p/x?utm_source=substack&amp;utm_content=share&amp;action=share"><span>Share Slow Boring</span></a></p>
<p>Second real paragraph.</p>
</article></body></html>'''


def test_substack_markup_goes():
    out = _paras(strip_ctas(SUBSTACK))
    assert out == ['First real paragraph about wage-price freezes.', 'Second real paragraph.']


def test_real_writing_stays():
    html = '''<html><body>
<p>Thanks for reading!</p>
<p>I asked readers to share their stories, and to subscribe to the idea that change is possible.</p>
<p>Thanks for reading this far; the next part is harder.</p>
<p>Many of you <a href="https://x.substack.com/subscribe">subscribe</a> for the charts.</p>
<p>Share prices fell sharply that year.</p>
<ul><li>Share</li><li>Subscribe to the newsletter for weekly updates on the inquiry, which runs until March.</li></ul>
</body></html>'''
    out = strip_ctas(html)
    paras = _paras(out)
    assert 'Thanks for reading!' in paras
    assert any(p.startswith('I asked readers to share') for p in paras)
    assert 'Thanks for reading this far; the next part is harder.' in paras
    assert any('subscribe for the charts' in p for p in paras)
    assert 'Share prices fell sharply that year.' in paras
    assert any(p.startswith('Subscribe to the newsletter for weekly') for p in paras)
    assert 'Share' not in paras  # a lone button-word list item is furniture


def test_untouched_article_is_byte_identical():
    html = '<p>An essay about the 1984 reforms.</p><p>No prompts here, and no share prices.</p>'
    assert strip_ctas(html) is html
    assert strip_ctas('') == ''
    assert strip_ctas(None) is None


def test_add_article_strips(tmp_path):
    from models import Database
    db = Database(str(tmp_path / 'a.db'))
    art = db.add_article('A brief history of now', INSTAPAPER, ttl_days=30)
    stored = db.get_article(art['id'])['html']
    assert 'feel free to share it' not in stored
    assert 'stabs the heart' in stored
