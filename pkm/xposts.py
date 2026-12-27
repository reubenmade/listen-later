"""Posts, threads and Articles on X (x.com, twitter.com).

X serves a page with no text in it, only "JavaScript is not available", so the
ordinary extractor has nothing to find. The words come from FxTwitter's public
API instead (api.fxtwitter.com, no key; open source as FxEmbed): it is told the
post's number and nothing else. An Article arrives whole, as Draft.js blocks;
a post arrives with the thread its author wrote under it.

When it cannot be read this raises Invalid, never X's notice as an article.
"""

import html as htmlmod
import json
import logging
import re
from urllib.parse import urlparse

from .store import Invalid

logger = logging.getLogger(__name__)

API = 'https://api.fxtwitter.com/2'
_HOSTS = ('x.com', 'twitter.com', 'fxtwitter.com', 'vxtwitter.com', 'fixupx.com')
_POST = re.compile(r'^/(?:i/web|\w+)/(?:status|statuses|article)/(\d+)(?:/|$)')
MAX_EMBEDS = 6     # posts quoted inside an Article that are fetched for their words
_HEADS = {'header-one': 'h2', 'header-two': 'h2', 'header-three': 'h3', 'header-four': 'h4'}
_LISTS = {'unordered-list-item': 'ul', 'ordered-list-item': 'ol'}
_STYLES = {'bold': 'strong', 'italic': 'em', 'code': 'code'}


def post_id(url):
    """The number of the post an address names, or None when it is not one."""
    try:
        u = urlparse(url or '')
        host = (u.hostname or '').lower()
    except ValueError:
        return None
    if not any(host in (h, 'www.' + h, 'mobile.' + h) for h in _HOSTS):
        return None
    m = _POST.match(u.path)
    return m.group(1) if m else None


def canonical(url):
    """The post's plain address, without the share sheet's tracking (?s=12…),
    so the same post shared twice is one document. Other addresses unchanged."""
    if not post_id(url):
        return url
    return 'https://x.com' + urlparse(url).path.rstrip('/')


def _get(path, timeout=12):
    from . import ingest
    error = ''
    for _ in range(2):
        try:
            _, _, data = ingest.safe_get(f'{API}/{path}', timeout=timeout, accept='application/json')
            out = json.loads(data)
            if isinstance(out, dict) and isinstance(out.get('status'), dict):
                return out
            error = 'no post in the answer'
            break
        except Exception as e:
            error = str(e)
            if re.search(r'HTTP 4\d\d', error):
                break
    logger.warning('x: %s: %s', path, error)
    if 'HTTP 404' in error or 'HTTP 401' in error:
        raise Invalid('X has no public post at that link (deleted, private, or not a post)')
    raise Invalid(f'could not read that post from X just now ({error[:120]})')


def read(url):
    """{'title', 'author', 'html', 'video'} for a post's address. video: it is
    a clip with hardly a word round it, so something to hear or watch."""
    from pdf_converter import sanitize_article_html
    number = post_id(url)
    if not number:
        raise Invalid('that is not a link to a post on X')
    try:
        got = _get(f'thread/{number}')
    except Invalid:
        if '/i/article/' in url:   # the Article's own number, which the API does not know
            raise Invalid('that link names an X Article by itself; share the post it is attached to instead')
        raise
    post = got['status']
    who = post.get('author') or {}
    name = who.get('name') or who.get('screen_name') or 'X'
    article = post.get('article')
    if article:
        title = (article.get('title') or '').strip() or f'{name} on X'
        body, video = _article(article), False
        if not body:
            raise Invalid('X gave the title of that Article but not its text')
    else:
        posts = _thread(got, post)
        words = ' '.join(p.get('text') or '' for p in posts).split()
        title = _post_title(name, posts[0].get('text') or '')
        body = ''.join(_post(p) for p in posts)
        video = len(words) < 60 and any((p.get('media') or {}).get('videos') for p in posts)
    page = f'<html><body><h1>{_esc(title)}</h1>{body}</body></html>'
    return {'title': title[:300], 'author': name, 'html': sanitize_article_html(page), 'video': video}


def _esc(s):
    return htmlmod.escape(s or '', quote=True)


# --------------------------------------------------------------------- posts

def _thread(got, post):
    """The author's own posts in the thread, in order."""
    me = (post.get('author') or {}).get('screen_name')
    mine = [p for p in got.get('thread') or [] if isinstance(p, dict)
            and (p.get('author') or {}).get('screen_name') == me]
    return mine if any(p.get('id') == post.get('id') for p in mine) else [post]


def _post_title(name, text):
    line = re.sub(r'https?://\S+', '', text).strip().split('\n')[0].strip()
    if not line:
        return f'{name} on X'
    if len(line) > 80:
        line = line[:80].rsplit(' ', 1)[0].rstrip(' ,;:') + '…'
    return f'{name}: {line}'


def _plain(text):
    """A post's text as inline HTML, its web addresses made links."""
    out, pos = [], 0
    for m in re.finditer(r'https?://[^\s<>"]+', text):
        link = m.group(0).rstrip('.,;:!?)\'’”')
        out.append(_esc(text[pos:m.start()]))
        out.append(f'<a href="{_esc(link)}">{_esc(link)}</a>')
        pos = m.start() + len(link)
    out.append(_esc(text[pos:]))
    return ''.join(out).replace('\n', '<br>')


def _post(post):
    out = [f'<p>{_plain(p.strip())}</p>' for p in re.split(r'\n\s*\n', post.get('text') or '') if p.strip()]
    media = post.get('media') or {}
    for photo in media.get('photos') or []:
        out.append(_img(photo.get('url'), photo.get('altText') or photo.get('alt_text')))
    for clip in media.get('videos') or []:
        out.append(_img(clip.get('thumbnail_url'), 'Video'))
    article = post.get('article') or {}
    if article.get('title'):
        out.append(f'<p><a href="{_esc(post.get("url"))}">{_esc(article["title"])}</a></p>')
    if isinstance(post.get('quote'), dict):
        out.append(_quoted(post['quote']))
    return ''.join(out)


def _quoted(post):
    """Someone's post inside another piece: a quotation, with whose it is."""
    name = (post.get('author') or {}).get('name') or 'A post'
    text = (post.get('text') or (post.get('article') or {}).get('title') or '').strip()
    link = f'<a href="{_esc(post.get("url"))}">{_esc(name)} on X</a>'
    return f'<blockquote>{_plain(text)}</blockquote><p>{link}</p>' if text else f'<p>{link}</p>'


def _img(src, alt=''):
    if not (src or '').startswith('https://'):
        return ''
    return f'<img src="{_esc(src)}" alt="{_esc(alt)}">'


# ------------------------------------------------------------------ Articles

def _article(article):
    """An Article's Draft.js content as HTML: '' when it has no text."""
    content = article.get('content') or {}
    entities = content.get('entityMap') or {}
    if isinstance(entities, list):
        entities = {str(e.get('key')): e.get('value') or {} for e in entities}
    pictures = {str(m.get('media_id')): _picture(m) for m in article.get('media_entities') or []}
    out, text, open_list, embeds = [], False, None, 0
    for block in content.get('blocks') or []:
        kind = block.get('type')
        tag = _LISTS.get(kind)
        if open_list and tag != open_list:
            out.append(f'</{open_list}>')
            open_list = None
        if kind == 'atomic':
            for r in block.get('entityRanges') or []:
                e = entities.get(str(r.get('key'))) or {}
                out.append(_atomic(e, pictures, embeds < MAX_EMBEDS))
                embeds += e.get('type') == 'TWEET'
            continue
        if not (block.get('text') or '').strip():
            continue
        text = True
        inline = _inline(block, entities)
        if tag:
            if not open_list:
                out.append(f'<{tag}>')
                open_list = tag
            out.append(f'<li>{inline}</li>')
        elif kind == 'blockquote':
            out.append(f'<blockquote>{inline}</blockquote>')
        elif kind == 'code-block':
            out.append(f'<pre>{_esc(block["text"])}</pre>')
        else:
            h = _HEADS.get(kind, 'p')
            out.append(f'<{h}>{inline}</{h}>')
    if open_list:
        out.append(f'</{open_list}>')
    if not text:
        return ''
    return _img(*_picture(article.get('cover_media') or {})) + ''.join(out)


def _picture(media):
    """(address, alt text) of a picture, or of a video's still."""
    info = media.get('media_info') or {}
    still = info.get('preview_image') or {}
    return info.get('original_img_url') or still.get('original_img_url'), info.get('alt_text') or ''


def _atomic(entity, pictures, fetch):
    """What stands between paragraphs: pictures, an embedded post, code."""
    data = entity.get('data') or {}
    kind = entity.get('type')
    if kind == 'MEDIA':
        caption = (data.get('caption') or '').strip()
        imgs = ''.join(_img(*pictures.get(str(i.get('mediaId')), ('', ''))) for i in data.get('mediaItems') or [])
        return imgs + (f'<figcaption>{_esc(caption)}</figcaption>' if caption else '')
    if kind == 'TWEET':
        number = str(data.get('tweetId') or '')
        if not number.isdigit():
            return ''
        if fetch:
            try:
                return _quoted(_get(f'status/{number}', timeout=6)['status'])
            except Invalid:
                pass
        return f'<p><a href="https://x.com/i/status/{number}">A post on X</a></p>'
    if kind == 'MARKDOWN':       # a code block or a table, as it was typed
        code = re.sub(r'^\s*```[^\n]*\n|\n?```\s*$', '', data.get('markdown') or '')
        return f'<pre>{_esc(code)}</pre>' if code.strip() else ''
    return ''                    # a divider


def _inline(block, entities):
    """A block's text with its links, bold and italic. Draft.js counts in
    UTF-16 units, so an emoji before a link is two."""
    raw = block['text'].encode('utf-16-le')
    size = len(raw) // 2
    links, styles = [], []
    for r in block.get('entityRanges') or []:
        e = entities.get(str(r.get('key'))) or {}
        href = (e.get('data') or {}).get('url') or ''
        if e.get('type') == 'LINK' and href.startswith(('http://', 'https://')):
            links.append((r['offset'], min(size, r['offset'] + r['length']), href))
    for r in block.get('inlineStyleRanges') or []:
        tag = _STYLES.get((r.get('style') or '').lower())
        if tag:
            styles.append((r['offset'], min(size, r['offset'] + r['length']), tag))
    out = []

    def run(start, end):
        """Text with its styles, each stretch closed before the next opens."""
        cuts = sorted({start, end, *(p for s in styles for p in s[:2] if start < p < end)})
        for a, b in zip(cuts, cuts[1:]):
            on = [tag for s, e, tag in styles if s <= a and e >= b]
            part = _esc(raw[2 * a:2 * b].decode('utf-16-le', 'ignore')).replace('\n', '<br>')
            out.append(''.join(f'<{t}>' for t in on) + part + ''.join(f'</{t}>' for t in reversed(on)))

    pos = 0
    for start, end, href in sorted(links):
        if start < pos or end <= start:
            continue
        run(pos, start)
        out.append(f'<a href="{_esc(href)}">')
        run(start, end)
        out.append('</a>')
        pos = end
    run(pos, size)
    return ''.join(out)
