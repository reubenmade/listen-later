"""EPUB -> one HTML document, so a book rides the same pipeline as an article
(blocks, images, progress, annotations — see kobo_sync.py).

DRM-free EPUB 2/3 only: a zip with META-INF/container.xml pointing at an OPF
whose spine lists the XHTML chapters in reading order.
"""

import base64
import io
import posixpath
import re
import zipfile
from urllib.parse import unquote

from bs4 import BeautifulSoup

_MAX_IMG = 1400  # px; figures are stored inline, so keep them modest


def _inline_image(z, path):
    """data: URI for an image inside the zip, downscaled; None if unusable."""
    try:
        from PIL import Image
        img = Image.open(io.BytesIO(z.read(path)))
        img.load()
        if img.width < 80 or img.height < 40:
            return None
        if img.mode in ('RGBA', 'LA', 'P'):
            img = img.convert('RGBA')
            bg = Image.new('RGB', img.size, (255, 255, 255))
            bg.paste(img, mask=img.split()[-1])
            img = bg
        else:
            img = img.convert('RGB')
        if img.width > _MAX_IMG:
            img = img.resize((_MAX_IMG, max(1, round(img.height * _MAX_IMG / img.width))), Image.LANCZOS)
        out = io.BytesIO()
        img.save(out, 'JPEG', quality=80)
        return 'data:image/jpeg;base64,' + base64.b64encode(out.getvalue()).decode()
    except Exception:
        return None


def epub_to_html(data):
    """Returns (title, author, html)."""
    z = zipfile.ZipFile(io.BytesIO(data))
    names = set(z.namelist())
    container = BeautifulSoup(z.read('META-INF/container.xml'), 'xml')
    opf_path = container.find('rootfile')['full-path']
    opf_dir = posixpath.dirname(opf_path)
    opf = BeautifulSoup(z.read(opf_path), 'xml')

    def meta(tag):
        el = opf.find(tag) or opf.find('dc:' + tag)
        return el.get_text(strip=True) if el else ''

    title = meta('title') or 'Untitled book'
    author = meta('creator')

    manifest = {}
    for item in opf.find_all('item'):
        manifest[item.get('id')] = item
    spine = [manifest[ref.get('idref')] for ref in opf.find_all('itemref') if ref.get('idref') in manifest]

    def resolve(base, href):
        path = posixpath.normpath(posixpath.join(posixpath.dirname(base), unquote(href.split('#')[0])))
        return path if path in names else None

    # Skip the cover and the table of contents (they are navigation, not
    # text), and anything flagged as an EPUB3 nav document.
    skip = set()
    for ref in opf.find_all('reference'):
        if (ref.get('type') or '').lower() in ('cover', 'toc', 'title-page'):
            p = resolve(opf_path, ref.get('href') or '')
            if p:
                skip.add(p)

    # Publishers mark where the text proper begins (after praise pages,
    # copyright and dedication). Start there when they do — but only if that
    # still leaves most of the book, in case the marker is wrong.
    start_at = None
    for ref in opf.find_all('reference'):
        if (ref.get('type') or '').lower() in ('text', 'bodymatter', 'start'):
            start_at = resolve(opf_path, ref.get('href') or '')
            break
    if start_at:
        paths = [resolve(opf_path, it.get('href') or '') for it in spine]
        if start_at in paths and paths.index(start_at) <= len(paths) // 3:
            spine = spine[paths.index(start_at):]

    # Chapter titles. Many books (Calibre conversions especially) style their
    # chapter headings as ordinary paragraphs, so the text has no headings at
    # all; the table of contents (EPUB2 toc.ncx, EPUB3 nav document) is where
    # the publisher says what each file is called.
    labels = {}
    for item in manifest.values():
        mt = item.get('media-type') or ''
        ipath = resolve(opf_path, item.get('href') or '')
        if not ipath:
            continue
        try:
            if mt == 'application/x-dtbncx+xml':
                ncx = BeautifulSoup(z.read(ipath), 'xml')
                for pt in ncx.find_all('navPoint'):
                    text, content = pt.find('text'), pt.find('content')
                    target = resolve(ipath, content.get('src') or '') if content else None
                    if text and target:
                        labels.setdefault(target, text.get_text(' ', strip=True))
            elif 'nav' in (item.get('properties') or ''):
                nav = BeautifulSoup(z.read(ipath), 'lxml')
                for a in nav.find_all('a', href=True):
                    target = resolve(ipath, a['href'])
                    if target:
                        labels.setdefault(target, a.get_text(' ', strip=True))
        except Exception:
            pass  # a broken table of contents just means no added headings

    parts = []
    for item in spine:
        if 'nav' in (item.get('properties') or ''):
            continue
        path = resolve(opf_path, item.get('href') or '')
        if not path or path in skip:
            continue
        if not (item.get('media-type') or '').endswith(('html+xml', 'html')):
            continue
        doc = BeautifulSoup(z.read(path), 'lxml')
        body = doc.body
        if body is None:
            continue
        for img in body.find_all(['img', 'image']):
            href = img.get('src') or img.get('xlink:href') or img.get('href') or ''
            ipath = resolve(path, href) if href else None
            uri = _inline_image(z, ipath) if ipath else None
            if uri:
                new = doc.new_tag('img', src=uri, alt=img.get('alt') or '')
                img.replace_with(new)
            else:
                img.decompose()
        keep_notes(body)
        keep_links(body, path, lambda href: resolve(path, href))
        label = labels.get(path)
        if label and not body.find(['h1', 'h2', 'h3']):
            heading = doc.new_tag('h2')
            heading.string = label
            body.insert(0, heading)
        inner = body.decode_contents().strip()
        if re.sub(r'<[^>]+>|\s+', '', inner):  # has text or an image
            parts.append('<section>' + inner + '</section>')

    if not parts:
        raise ValueError('no readable chapters in spine')
    html = '<html><head><meta charset="utf-8"><title>%s</title></head><body>%s</body></html>' % (
        title.replace('<', '&lt;'), '\n'.join(parts))
    return title, author, html


_NOTE_TYPES = re.compile(r'\b(foot|end|rear)?notes?\b|\bdoc-(foot|end)notes?\b', re.I)


def keep_notes(body):
    """EPUB 3 puts a note in an <aside epub:type="footnote"> (or role
    doc-footnote), which readers hide until its number is tapped. Readers of
    articles drop every <aside> as page furniture, so the note would be lost:
    make each one an ordinary block at the end of its chapter, where the
    note's number still links to it."""
    notes = [el for el in body.find_all('aside')
             if _NOTE_TYPES.search(' '.join([el.get('epub:type') or '', el.get('role') or '',
                                             ' '.join(el.get('class') or [])]))]
    for el in notes:
        el.extract()
        el.name = 'div'
        body.append(el)


def keep_links(body, path, resolve=None):
    """Keep a document's internal links through conversion. A note's number
    links to its note (and back); those links are kept as attributes that
    survive chapters being joined into one document: data-anchor="<file>#<id>"
    on every place a link can land, data-ref="<file>#<id>" on every link to
    one. kobo_sync.html_to_blocks turns them into block.refs. The text is
    exactly what it would be with the links removed. Links out of the
    document are dropped (unwrapped). `resolve` maps a relative href to the
    path of the file it names (None: everything is this one file)."""
    for el in body.find_all(id=True):
        el['data-anchor'] = path + '#' + el['id']
    for a in body.find_all('a'):
        if a.get('name') and not a.get('data-anchor'):
            a['data-anchor'] = path + '#' + a['name']
        href = (a.get('href') or '').strip()
        keep = {'data-anchor': a['data-anchor']} if a.get('data-anchor') else {}
        if '#' in href and not re.match(r'^[a-z][a-z0-9+.\-]*:', href, re.I):
            target = resolve(href) if (resolve and href.split('#')[0]) else path
            keep['data-ref'] = (target or path) + '#' + unquote(href.split('#', 1)[1])
        if keep:
            a.attrs = keep
        else:
            a.unwrap()
