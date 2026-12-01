"""Every kind of document file, into the one shape the reading list keeps.

    kind_of(data, filename)  -> 'pdf' | 'epub' | 'mobi' | 'fb2' | 'docx' | 'odt' | 'rtf' | 'html' | 'md' | 'txt' | None
    to_html(data, filename)  -> {'title', 'author', 'html', 'book'}

PDF and EPUB have their own paths (pdf_converter, epub_import); everything
else is turned here into the same HTML an EPUB becomes — headings, paragraphs,
lists, quotes, pictures inline, and the document's own internal links kept
(epub_import.keep_links), so notes are linked whatever the file was.

What is not read, on purpose: files with copy protection (a Kindle or Adobe
DRM book) — the answer is a plain "this file is copy-protected", never an
attempt to remove it.
"""
import base64
import io
import os
import re
import shutil
import zipfile
from xml.etree import ElementTree as ET

from bs4 import BeautifulSoup

import epub_import


class Unreadable(ValueError):
    """The file was recognised but cannot be read; the message says why."""


EXT = {'.pdf': 'pdf', '.epub': 'epub', '.kepub': 'epub', '.mobi': 'mobi', '.azw': 'mobi', '.azw3': 'mobi',
       '.azw4': 'mobi', '.prc': 'mobi', '.kfx': 'kfx', '.fb2': 'fb2', '.docx': 'docx', '.odt': 'odt', '.rtf': 'rtf',
       '.html': 'html', '.htm': 'html', '.xhtml': 'html', '.md': 'md', '.markdown': 'md', '.txt': 'txt',
       '.text': 'txt', '.doc': 'doc', '.pages': 'pages', '.djvu': 'djvu', '.cbz': 'comic', '.cbr': 'comic',
       '.lit': 'lit', '.pdb': 'pdb'}

# recognised, and deliberately or necessarily not read: say why
NOT_READ = {
    'kfx': 'Kindle KFX files are copy-protected containers and cannot be read; send the EPUB, MOBI or AZW3 instead',
    'doc': 'old Word .doc files are not read; save it as .docx (or PDF) and send that',
    'pages': 'Pages files are not read; export it as Word (.docx), EPUB or PDF and send that',
    'djvu': 'DjVu files are scanned pictures, not text; convert it to PDF and send that',
    'comic': 'comic archives are pictures, not text, and are not read',
    'lit': 'Microsoft .lit files are not read; convert it to EPUB and send that',
    'pdb': 'Palm .pdb files are not read; convert it to EPUB and send that',
}


def kind_of(data, filename=''):
    """What a file is, from what is in it first and its name second."""
    head = data[:4096]
    name = (filename or '').lower()
    ext = os.path.splitext(name[:-4] if name.endswith('.zip') and name.count('.') > 1 else name)[1]
    if name.endswith('.kepub.epub'):
        ext = '.epub'
    if head.startswith(b'%PDF'):
        return 'pdf'
    if data[60:68] in (b'BOOKMOBI', b'TEXtREAd'):
        return 'mobi'
    if head.startswith(b'{\\rtf'):
        return 'rtf'
    if head.startswith(b'PK\x03\x04'):
        try:
            with zipfile.ZipFile(io.BytesIO(data)) as z:
                names = z.namelist()
                if 'META-INF/container.xml' in names:
                    return 'epub'
                if 'word/document.xml' in names:
                    return 'docx'
                if 'content.xml' in names and b'opendocument.text' in (z.read('mimetype') if 'mimetype' in names else b''):
                    return 'odt'
                if any(n.lower().endswith('.fb2') for n in names):
                    return 'fb2'
        except zipfile.BadZipFile:
            pass
        return EXT.get(ext)
    text = head.lstrip(b'\xef\xbb\xbf \t\r\n').lower()
    if b'<fictionbook' in text[:2000]:
        return 'fb2'
    if text.startswith((b'<!doctype html', b'<html')) or (text.startswith(b'<?xml') and b'<html' in text):
        return 'html'
    known = EXT.get(ext)
    if known:
        return known
    if b'\x00' not in head:  # no name to go by, and it reads as text
        try:
            head.decode('utf-8')
            return 'md' if re.search(rb'(?m)^#{1,3} \S', head) else 'txt'
        except UnicodeDecodeError:
            pass
    return None


def _decode(data):
    for enc in ('utf-8-sig', 'utf-16', 'cp1252'):
        try:
            return data.decode(enc)
        except (UnicodeDecodeError, UnicodeError):
            continue
    return data.decode('utf-8', 'replace')


def _name_title(filename):
    base = os.path.splitext(os.path.basename(filename or ''))[0]
    base = re.sub(r'\s*--\s.*$', '', base)          # "Title -- Author -- 2019 -- <hash>"
    return re.sub(r'[_\s]+', ' ', base).strip() or 'Untitled'


def _data_uri(raw, name):
    """A picture inline, downscaled like an EPUB's (None if it is not one)."""
    try:
        from PIL import Image
        img = Image.open(io.BytesIO(raw))
        img.load()
        if img.width < 40 or img.height < 40:
            return None
        if img.mode not in ('RGB', 'L'):
            img = img.convert('RGB')
        img.thumbnail((1200, 1600))
        out = io.BytesIO()
        img.save(out, 'JPEG', quality=80)
        return 'data:image/jpeg;base64,' + base64.b64encode(out.getvalue()).decode()
    except Exception:
        return None


def _wrap(title, body_html):
    return '<html><head><meta charset="utf-8"><title>%s</title></head><body>%s</body></html>' % (
        (title or '').replace('<', '&lt;'), body_html)


# ------------------------------------------------------------------ Kindle

def _mobi(data, filename):
    try:
        import mobi
    except ImportError:
        raise Unreadable('Kindle files cannot be read on this server yet (the mobi library is missing)')
    import tempfile
    work = tempfile.mkdtemp(prefix='mobi-')
    try:
        src = os.path.join(work, 'book.mobi')
        with open(src, 'wb') as f:
            f.write(data)
        try:
            tmp, path = mobi.extract(src)
        except Exception as e:
            if 'drm' in str(e).lower() or 'encrypt' in str(e).lower():
                raise Unreadable('this Kindle file is copy-protected (DRM) and cannot be read')
            raise Unreadable(f'not a readable Kindle file: {e}')
        try:
            if path.lower().endswith('.epub'):     # KF8 (AZW3): it unpacks to an EPUB, links and all
                with open(path, 'rb') as f:
                    title, author, html = epub_import.epub_to_html(f.read())
                return {'title': title, 'author': author, 'html': html, 'book': True}
            if not path.lower().endswith(('.html', '.htm')):
                raise Unreadable('this Kindle file holds a PDF or pictures, not text')
            return _mobi7(path, filename)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)
    finally:
        shutil.rmtree(work, ignore_errors=True)


def _mobi7(path, filename):
    """The older Kindle format: one HTML file with no headings to speak of,
    links by position, and a separate contents table that says where the
    chapters start."""
    base = os.path.dirname(path)
    with open(path, 'rb') as f:
        soup = BeautifulSoup(f.read(), 'lxml')
    body = soup.body or soup
    title, author = _name_title(filename), ''
    try:
        opf = open(os.path.join(base, 'content.opf'), encoding='utf-8', errors='replace').read()
        m = re.search(r'<dc:title[^>]*>([^<]+)', opf)
        title = (m.group(1).strip() if m else '') or title
        m = re.search(r'<dc:creator[^>]*>([^<]+)', opf)
        author = m.group(1).strip() if m else ''
    except OSError:
        pass
    for tag in body.find_all(re.compile(r'^mbp:')):
        tag.decompose() if tag.name == 'mbp:pagebreak' else tag.unwrap()
    for img in body.find_all('img'):
        uri = None
        src = img.get('src') or ''
        if src and not src.startswith(('http:', 'https:', 'data:')):
            try:
                with open(os.path.join(base, src), 'rb') as f:
                    uri = _data_uri(f.read(), src)
            except OSError:
                pass
        if uri:
            img.attrs = {'src': uri, 'alt': img.get('alt') or ''}
        else:
            img.decompose()
    # chapters, from the contents table: make the paragraph at each start a heading
    if not body.find(['h1', 'h2', 'h3']):
        try:
            ncx = open(os.path.join(base, 'toc.ncx'), encoding='utf-8', errors='replace').read()
        except OSError:
            ncx = ''
        norm = lambda s: re.sub(r'\W+', ' ', s or '').strip().lower()
        for label, frag in re.findall(r'<navLabel>\s*<text>([^<]*)</text>\s*</navLabel>\s*<content src="[^"#]*#([^"]+)"', ncx):
            at = body.find(id=frag)
            label = label.strip()
            if at is None or not label:
                continue
            block = at if at.name in ('p', 'div', 'blockquote') else at.find_parent(['p', 'div', 'blockquote'])
            cand, done = (block if block is not None and norm(block.get_text()) else None), False
            node = at
            for _ in range(6):                      # the title is the first text at or just after the mark
                if cand is not None:
                    break
                node = node.find_next(['p', 'div', 'blockquote'])
                if node is None:
                    break
                if norm(node.get_text()):
                    cand = node
            if cand is not None and len(cand.get_text()) < 200 and (
                    norm(cand.get_text()) == norm(label) or norm(label).startswith(norm(cand.get_text()))
                    or norm(cand.get_text()).startswith(norm(label))):
                cand.name, done = 'h2', True
            if not done:
                h = soup.new_tag('h2')
                h.string = label
                (block if block is not None else at).insert_before(h)
    epub_import.keep_links(body, 'book')
    return {'title': title, 'author': author, 'html': _wrap(title, body.decode_contents()), 'book': True}


# ------------------------------------------------------------------ FictionBook

def _fb2(data, filename):
    if data[:2] == b'PK':
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            data = z.read(next(n for n in z.namelist() if n.lower().endswith('.fb2')))
    try:
        root = ET.fromstring(data)
    except ET.ParseError as e:
        raise Unreadable(f'not a readable FB2 file: {e}')
    tag = lambda el: el.tag.rsplit('}', 1)[-1]
    esc = lambda s: (s or '').replace('&', '&amp;').replace('<', '&lt;')
    binaries = {b.get('id'): b.text or '' for b in root.iter() if tag(b) == 'binary'}

    def inline(el):
        out = [esc(el.text)]
        for c in el:
            t = tag(c)
            if t == 'a':
                href = next((v for k, v in c.attrib.items() if k.endswith('href')), '')
                out.append('<a href="%s">%s</a>' % (esc(href), inline(c)))
            elif t == 'image':
                out.append(image(c))
            elif t in ('emphasis', 'strong', 'sup', 'sub', 'code', 'strikethrough', 'style'):
                out.append(inline(c))
            out.append(esc(c.tail))
        return ''.join(out)

    def image(el):
        ref = next((v for k, v in el.attrib.items() if k.endswith('href')), '').lstrip('#')
        try:
            uri = _data_uri(base64.b64decode(binaries.get(ref, '')), ref)
        except Exception:
            uri = None
        return '<img src="%s" alt="">' % uri if uri else ''

    def block(el, depth, notes=False):
        out = []
        for c in el:
            t, ident = tag(c), (' id="%s"' % esc(c.get('id')) if c.get('id') else '')
            if t == 'section' and notes:
                # one note: its number is the section's title, its text the
                # paragraphs — set as "12 text", the way a note reads
                num = ' '.join(inline(p).strip() for ti in c if tag(ti) == 'title' for p in ti if tag(p) == 'p')
                paras = [inline(p) for p in c if tag(p) == 'p']
                if paras:
                    paras[0] = (num + ' ' + paras[0]) if num and not paras[0].lstrip().startswith(num) else paras[0]
                    out.append('<p%s>%s</p>' % (ident, paras[0]))
                    out += ['<p>%s</p>' % x for x in paras[1:]]
            elif t == 'section':
                out.append('<div%s>%s</div>' % (ident, block(c, depth + 1)))
            elif t == 'title':
                text = ' '.join(inline(p).strip() for p in c if tag(p) == 'p')
                if text:
                    out.append('<h%d>%s</h%d>' % (min(depth, 3), text, min(depth, 3)))
            elif t in ('p', 'subtitle', 'v', 'text-author'):
                out.append('<p%s>%s</p>' % (ident, inline(c)))
            elif t in ('cite', 'epigraph'):
                out.append('<blockquote%s>%s</blockquote>' % (ident, block(c, depth)))
            elif t in ('poem', 'stanza', 'annotation'):
                out.append(block(c, depth))
            elif t == 'image':
                out.append(image(c))
        return ''.join(out)

    info = next((e for e in root.iter() if tag(e) == 'title-info'), None)
    title, author = '', ''
    if info is not None:
        for e in info:
            if tag(e) == 'book-title':
                title = (e.text or '').strip()
            elif tag(e) == 'author' and not author:
                author = ' '.join((x.text or '').strip() for x in e if tag(x) in ('first-name', 'middle-name', 'last-name')
                                  and (x.text or '').strip())
    parts = []
    for body in (e for e in root if tag(e) == 'body'):
        if body.get('name') == 'notes' and not any(tag(c) == 'title' for c in body):
            parts.append('<h1>Notes</h1>')
        parts.append(block(body, 1, notes=body.get('name') in ('notes', 'comments')))
    soup = BeautifulSoup(''.join(parts), 'lxml')
    epub_import.keep_links(soup.body or soup, 'book')
    title = title or _name_title(filename)
    return {'title': title, 'author': author, 'html': _wrap(title, (soup.body or soup).decode_contents()), 'book': True}


# ------------------------------------------------------------------ Word, OpenDocument, RTF

def _docx(data, filename):
    try:
        import mammoth
    except ImportError:
        raise Unreadable('Word files cannot be read on this server yet (the mammoth library is missing)')
    try:
        res = mammoth.convert_to_html(io.BytesIO(data))
    except Exception as e:
        raise Unreadable(f'not a readable Word file: {e}')
    soup = BeautifulSoup(res.value, 'lxml')
    body = soup.body or soup
    for img in body.find_all('img'):
        src = img.get('src') or ''
        uri = None
        if src.startswith('data:') and ',' in src:
            try:
                uri = _data_uri(base64.b64decode(src.split(',', 1)[1]), 'image')
            except Exception:
                pass
        if uri:
            img.attrs = {'src': uri, 'alt': img.get('alt') or ''}
        else:
            img.decompose()
    title = ''
    try:
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            core = z.read('docProps/core.xml').decode('utf-8', 'replace')
            m = re.search(r'<dc:title[^>]*>([^<]+)', core)
            title = m.group(1).strip() if m else ''
            m = re.search(r'<dc:creator[^>]*>([^<]+)', core)
            author = m.group(1).strip() if m else ''
    except (KeyError, zipfile.BadZipFile):
        author = ''
    first = body.find(['h1', 'h2'])
    title = title or (first.get_text().strip()[:120] if first else '') or _name_title(filename)
    epub_import.keep_links(body, 'doc')            # footnotes and endnotes come through as links
    return {'title': title, 'author': author, 'html': _wrap(title, body.decode_contents()), 'book': False}


def _odt(data, filename):
    try:
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            root = ET.fromstring(z.read('content.xml'))
            meta = z.read('meta.xml').decode('utf-8', 'replace') if 'meta.xml' in z.namelist() else ''
    except (KeyError, zipfile.BadZipFile, ET.ParseError) as e:
        raise Unreadable(f'not a readable OpenDocument file: {e}')
    tag = lambda el: el.tag.rsplit('}', 1)[-1]
    esc = lambda s: (s or '').replace('&', '&amp;').replace('<', '&lt;')

    def inline(el):
        out = [esc(el.text)]
        for c in el:
            t = tag(c)
            if t == 's':
                out.append(' ')
            elif t in ('tab', 'line-break'):
                out.append(' ' if t == 'tab' else '<br>')
            elif t == 'note':                       # a footnote, in place: keep its number, drop its body here
                cit = next((x for x in c if tag(x) == 'note-citation'), None)
                out.append(esc(cit.text if cit is not None else ''))
            elif t not in ('annotation', 'frame'):
                out.append(inline(c))
            out.append(esc(c.tail))
        return ''.join(out)

    def walk(el, out):
        for c in el:
            t = tag(c)
            if t == 'h':
                lvl = min(int(next((v for k, v in c.attrib.items() if k.endswith('outline-level')), '2') or 2), 3)
                out.append('<h%d>%s</h%d>' % (lvl, inline(c), lvl))
            elif t == 'p':
                out.append('<p>%s</p>' % inline(c))
            elif t == 'list':
                out.append('<ul>')
                for item in c:
                    out.append('<li>%s</li>' % ' '.join(inline(p) for p in item if tag(p) in ('p', 'h')))
                out.append('</ul>')
            elif t in ('section', 'text', 'body', 'table', 'table-row', 'table-cell', 'index-body', 'table-of-content'):
                walk(c, out)
        return out
    notes = []
    for n in root.iter():
        if tag(n) == 'note':
            cit = next((x for x in n if tag(x) == 'note-citation'), None)
            nb = next((x for x in n if tag(x) == 'note-body'), None)
            if nb is not None:
                notes.append('<p>%s. %s</p>' % (esc(cit.text if cit is not None else ''),
                                               ' '.join(inline(p) for p in nb if tag(p) == 'p')))
    out = walk(next((e for e in root.iter() if tag(e) == 'body'), root), [])
    if notes:
        out += ['<h2>Notes</h2>'] + notes
    m = re.search(r'<dc:title[^>]*>([^<]+)', meta)
    title = (m.group(1).strip() if m else '') or _name_title(filename)
    m = re.search(r'<(?:dc:creator|meta:initial-creator)[^>]*>([^<]+)', meta)
    return {'title': title, 'author': m.group(1).strip() if m else '', 'html': _wrap(title, ''.join(out)), 'book': False}


def _paragraphs(text):
    esc = lambda s: s.replace('&', '&amp;').replace('<', '&lt;')
    return ''.join('<p>%s</p>' % esc(re.sub(r'\s*\n\s*', ' ', p).strip())
                   for p in re.split(r'\n\s*\n', text.replace('\r\n', '\n').replace('\r', '\n')) if p.strip())


def _rtf(data, filename):
    try:
        from striprtf.striprtf import rtf_to_text
    except ImportError:
        raise Unreadable('RTF files cannot be read on this server yet (the striprtf library is missing)')
    try:
        text = rtf_to_text(_decode(data), errors='ignore')
    except Exception as e:
        raise Unreadable(f'not a readable RTF file: {e}')
    title = _name_title(filename)
    # RTF ends every paragraph with one newline
    return {'title': title, 'author': '', 'html': _wrap(title, _paragraphs(re.sub(r'\n+', '\n\n', text))), 'book': False}


def _html(data, filename):
    from pkm import ingest
    title, html = ingest.extract_page(data, None)
    return {'title': title or _name_title(filename), 'author': '', 'html': html, 'book': False}


def _text(data, filename, markdown):
    from pkm import ingest
    text = _decode(data)
    first = next((ln.strip() for ln in text.splitlines() if ln.strip()), '')
    title = _name_title(filename)
    if markdown and first.startswith('#'):
        title = first.lstrip('# ').strip()[:120] or title
    html = ingest.markdown_to_html(text) if markdown else ingest.text_to_html(text)
    return {'title': title, 'author': '', 'html': html, 'book': len(text) > 150_000}


def to_html(data, filename=''):
    """Convert a file that is neither PDF nor EPUB. Raises Unreadable with a
    sentence the owner can act on."""
    kind = kind_of(data, filename)
    if kind in NOT_READ:
        raise Unreadable(NOT_READ[kind])
    conv = {'mobi': _mobi, 'fb2': _fb2, 'docx': _docx, 'odt': _odt, 'rtf': _rtf, 'html': _html,
            'md': lambda d, f: _text(d, f, True), 'txt': lambda d, f: _text(d, f, False)}.get(kind)
    if conv is None:
        raise Unreadable('this kind of file is not one that can be read (EPUB, PDF, Kindle MOBI/AZW3, FB2, Word .docx, '
                         'OpenDocument .odt, RTF, HTML, Markdown and plain text are)')
    out = conv(data, filename)
    if not re.sub(r'<[^>]+>|\s+', '', out.get('html') or ''):
        raise Unreadable('there is no text in this file')
    return out
