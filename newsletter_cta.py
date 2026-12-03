"""Strip newsletter furniture (Substack's subscribe and share prompts) from
an article's HTML before it is stored.

A Substack post arrives with "Thanks for reading X! Subscribe for free to
receive new posts and support my work.", a lone "Share" or "Subscribe"
button, and similar, often a few paragraphs in. On paper they are noise,
and read aloud they are worse.

This runs once, when an article is saved, never on an article already in the
library: annotations and reading positions address paragraphs by number, so
changing a stored article would move them.

It is deliberately narrow. An element is removed only when its *entire* text
is a known prompt (or it is Substack's own widget markup), so a sentence that
merely mentions subscribing, inside a real paragraph, is never touched.
"""
import re

# Substack's own markup, when the HTML still has its classes.
_WIDGET_CLASSES = re.compile(
    r'^(subscription-widget(-wrap(-editor)?)?|subscribe-widget|share-dialog|'
    r'captioned-button-wrap|post-ufi|subscribe-footer|paywall-cta|'
    r'install-substack-app-embed(-web)?)$')

# The whole text of an element, lower-cased and with whitespace collapsed.
_PROMPTS = [re.compile(p) for p in (
    # "Thanks for reading An Uncommon Land! Subscribe for free to receive new
    # posts and support my work." / "... This post is public so feel free to
    # share it." A bare "Thanks for reading!" is left: it can be the author's.
    r"thanks for reading [^.!?]{1,120}[!.] ?(subscribe|this post is public|share|"
    r"consider|leave a comment|upgrade)[^\n]{0,200}",
    # "X is a reader-supported publication. To receive new posts and support
    # my work, consider becoming a free or paid subscriber."
    r"[^.!?]{1,120} is a reader-supported publication\.[^\n]{0,200}",
    r"subscribe (for free )?to receive new posts and support my work\.?",
    r"this post is public so feel free to share it\.?",
    # Buttons and form furniture that come through as their own paragraph.
    r"(subscribe|subscribe now|subscribed|share|share this post|"
    r"leave a comment|restack|upgrade to paid|give a gift subscription|"
    r"get \d+ day free trial|start your free trial|pledge your support|"
    r"type your email(…|\.\.\.)?|already a paid subscriber\? ?sign in|"
    r"continue reading|read in app|listen now|share this|"
    r"share (on|to) (facebook|twitter|x|linkedin|email))[.!]?",
)]

# A link that is a whole block on its own and goes to a subscribe/share/comment
# action ("Share An Uncommon Land", "Subscribe to X").
_ACTION_HREF = re.compile(r'(/subscribe\b|[?&]action=share|utm_content=share|'
                          r'/comments\b|substack\.com/(subscribe|share|refer)|'
                          r'/p/[^?#]+/comments|[?&]r=[a-z0-9]+&utm_campaign=)', re.I)
_ACTION_TEXT = re.compile(r'(share|subscribe|leave a comment|restack|refer a friend)\b.{0,80}', re.I)

_INLINE = {'a', 'span', 'button', 'strong', 'em', 'b', 'i'}

_KEEP_CLIMBING = {'p', 'div', 'span', 'a', 'button', 'form', 'section', 'li', 'ul',
                  'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'strong', 'em', 'b', 'i', 'center'}


def _text(node):
    return re.sub(r'\s+', ' ', node.get_text(' ', strip=True)).strip().lower()


def _is_prompt(text):
    return 0 < len(text) <= 400 and any(p.fullmatch(text) for p in _PROMPTS)


def _outermost(node):
    """The largest wrapper around node whose text is node's text and nothing
    more (a <p> around a lone <a>, a <div> around that <p>)."""
    own = _text(node)
    while (node.parent is not None and node.parent.name in _KEEP_CLIMBING
           and not node.parent.find(['img', 'picture', 'video', 'audio', 'table'])
           and _text(node.parent) == own):
        node = node.parent
    return node


def strip_ctas(html):
    """html with newsletter prompts removed. Returns html unchanged when there
    is nothing to remove (or BeautifulSoup is missing), so the stored text of
    an ordinary article is byte-for-byte what it was."""
    if not html or not isinstance(html, str):
        return html
    low = html.lower()
    if not any(k in low for k in ('subscri', 'share', 'thanks for reading', 'reader-supported',
                                  'restack', 'comment', 'type your email', 'continue reading')):
        return html
    try:
        from bs4 import BeautifulSoup
    except ImportError:
        return html
    soup = BeautifulSoup(html, 'lxml')
    doomed = []

    for tag in soup.find_all(class_=_WIDGET_CLASSES):
        if not tag.find(['img', 'picture', 'video', 'audio', 'table']):
            doomed.append(tag)

    for tag in soup.find_all(['p', 'div', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'li',
                              'a', 'button', 'span', 'form', 'section', 'center']):
        if tag.find(['img', 'picture', 'video', 'audio', 'table', 'blockquote']):
            continue
        text = _text(tag)
        if _is_prompt(text) or (tag.name == 'a' and _ACTION_HREF.search(tag.get('href') or '')
                                and _ACTION_TEXT.fullmatch(text)):
            outer = _outermost(tag)
            # A word inside running text ("many of you <a>subscribe</a> for
            # the charts") is the author's; only a block on its own goes.
            if outer.name in _INLINE and outer.parent is not None and _text(outer.parent) != text:
                continue
            doomed.append(outer)

    removed = 0
    for tag in doomed:
        if getattr(tag, 'decomposed', False) or tag.name in ('body', 'html', 'article', 'main'):
            continue
        tag.decompose()
        removed += 1
    if not removed:
        return html
    body = soup.body
    if body is not None and not body.get_text(strip=True) and not body.find('img'):
        return html  # never empty an article
    return str(soup)
