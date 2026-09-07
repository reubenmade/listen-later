import base64
import html as html_module
import logging
import mimetypes
import os
import posixpath
import subprocess
import tempfile
import zipfile

import requests
from urllib.parse import urlparse

import pdf_layout
import pdf_quality

logger = logging.getLogger(__name__)

try:
    from bs4 import BeautifulSoup
    BS4_AVAILABLE = True
except ImportError:
    BS4_AVAILABLE = False

USER_AGENT = ('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 '
              '(KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36')


def is_pdf_url(url: str) -> bool:
    """Return True if the URL points to a PDF (by extension or Content-Type)."""
    parsed = urlparse(url)
    if parsed.path.lower().endswith('.pdf'):
        return True
    try:
        response = requests.head(url, allow_redirects=True, timeout=10,
                                 headers={'User-Agent': USER_AGENT})
        content_type = response.headers.get('Content-Type', '').lower()
        return 'application/pdf' in content_type
    except Exception:
        return False


def download_pdf(url: str, dest_path: str) -> None:
    """Stream-download a PDF from url to dest_path."""
    response = requests.get(url, stream=True, timeout=60, headers={'User-Agent': USER_AGENT})
    response.raise_for_status()
    with open(dest_path, 'wb') as f:
        for chunk in response.iter_content(chunk_size=8192):
            f.write(chunk)


def extract_pdf_title(pdf_path: str) -> str | None:
    """Best available title: PyMuPDF (metadata, else the display text on page
    one), falling back to Calibre's ebook-meta."""
    try:
        title = pdf_layout.extract_title(pdf_path)
        if title:
            return title
    except Exception as e:
        logger.debug(f"PyMuPDF title extraction failed: {e}")

    try:
        result = subprocess.run(['ebook-meta', pdf_path],
                                capture_output=True, text=True, timeout=30)
        for line in result.stdout.splitlines():
            if line.lower().startswith('title'):
                parts = line.split(':', 1)
                if len(parts) == 2:
                    title = parts[1].strip()
                    if title and title.lower() != 'unknown':
                        return title
    except Exception as e:
        logger.warning(f"Could not extract PDF title: {e}")
    return None


def _inline_htmlz_images(html: str, archive: zipfile.ZipFile) -> str:
    """Rewrite <img src="images/…"> to embedded data: URIs.

    Calibre's HTMLZ is a zip of index.html *plus* an images/ directory. Reading
    only index.html left every <img> pointing at a file that was never written,
    and articles are served as a single HTML string with no base path, so those
    references could never resolve.
    """
    if not BS4_AVAILABLE or '<img' not in html:
        return html

    names = {posixpath.normpath(n): n for n in archive.namelist()}
    soup = BeautifulSoup(html, 'lxml')
    for img in soup.find_all('img'):
        src = img.get('src') or ''
        if not src or src.startswith(('data:', 'http://', 'https://')):
            continue
        key = posixpath.normpath(src.split('?')[0].split('#')[0])
        member = names.get(key)
        if not member:
            img.decompose()
            continue
        try:
            data = archive.read(member)
        except Exception:
            img.decompose()
            continue
        data, ext = pdf_layout._shrink(data, os.path.splitext(member)[1].lstrip('.').lower())
        if data is None:
            img.decompose()
            continue
        mime = mimetypes.guess_type(member)[0] or f'image/{ext}'
        img['src'] = f"data:{mime};base64,{base64.b64encode(data).decode('ascii')}"
    return str(soup)


def _pdftotext_fallback(pdf_path: str, original_error: str) -> str:
    """Last-resort extraction via poppler's pdftotext, used when both the
    layout-aware path and Calibre fail. Produces plain paragraphs only."""
    try:
        result = subprocess.run(['pdftotext', '-layout', pdf_path, '-'],
                                capture_output=True, text=True, timeout=60)
    except FileNotFoundError:
        raise RuntimeError(f"conversion failed and pdftotext is unavailable: {original_error}")

    if result.returncode != 0:
        raise RuntimeError(
            f"conversion failed ({original_error}); pdftotext fallback also failed: {result.stderr.strip()}")

    paragraphs = [p.strip() for p in result.stdout.split('\n\n') if p.strip()]
    if not paragraphs:
        raise RuntimeError(
            f"conversion failed ({original_error}); pdftotext fallback produced no extractable text")

    body = ''.join(f'<p>{html_module.escape(p)}</p>' for p in paragraphs)
    return f'<body>{body}</body>'


def convert_pdf_to_html(pdf_path: str) -> str:
    """Convert a PDF to HTML using Calibre (ebook-convert via HTMLZ).

    Retained as a fallback for pdf_to_article_html(); Calibre reflows badly on
    multi-column and academic layouts, so it is no longer the first choice.
    """
    with tempfile.TemporaryDirectory() as tmpdir:
        htmlz_path = os.path.join(tmpdir, 'output.htmlz')
        result = subprocess.run(['ebook-convert', pdf_path, htmlz_path],
                                capture_output=True, text=True, timeout=120)
        if result.returncode != 0:
            error = result.stderr.strip()
            logger.warning(f"ebook-convert failed, falling back to pdftotext: {error}")
            return _pdftotext_fallback(pdf_path, error)

        with zipfile.ZipFile(htmlz_path, 'r') as z:
            with z.open('index.html') as f:
                html = f.read().decode('utf-8', errors='replace')
            return _inline_htmlz_images(html, z)


def clean_html(html: str, title: str) -> str:
    """Clean Calibre HTML output and wrap in a minimal, readable document."""
    if not BS4_AVAILABLE:
        return html

    soup = BeautifulSoup(html, 'lxml')

    for tag in soup.find_all(['style', 'script', 'head', 'meta', 'link']):
        tag.decompose()

    for tag in soup.find_all(True):
        keep = ('src', 'alt', 'href')
        tag.attrs = {k: v for k, v in tag.attrs.items()
                     if k in keep or k not in ('class', 'id', 'style')}

    for span in soup.find_all('span'):
        span.unwrap()

    for tag in list(soup.find_all(True)):
        if (tag.parent and tag.name not in ('img', 'br', 'hr')
                and not tag.get_text(strip=True) and not tag.find('img')):
            tag.decompose()

    body = soup.find('body')
    body_html = str(body) if body else str(soup)
    safe_title = html_module.escape(title)

    return f"""<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>{safe_title}</title>
<style>
body {{ font-family: Georgia, serif; max-width: 800px; margin: 2em auto; padding: 0 1em; line-height: 1.7; color: #222; }}
h1, h2, h3 {{ margin-top: 1.5em; }}
p {{ margin: 0.8em 0; }}
img {{ max-width: 100%; height: auto; }}
</style>
</head>
{body_html}
</html>"""


def pdf_to_article_html(pdf_path: str, title: str) -> tuple[str, dict]:
    """Convert a PDF to article HTML and score the result.

    Tries the layout-aware extractor first, then Calibre, then pdftotext, and
    returns the best-scoring result along with metadata describing how it was
    produced and how good it looks.
    """
    attempts = []

    try:
        html, data = pdf_layout.convert(pdf_path, title)
        score = pdf_quality.score_html(html, pages=data.get('pages'))
        attempts.append(('layout', html, score, data.get('pages'), data.get('columns')))
        logger.info(f"Layout extraction scored {score['score']} for {title!r}")
    except Exception as e:
        logger.warning(f"Layout-aware extraction failed ({e}); trying Calibre")

    # Only fall back if the layout path is missing or looks poor: Calibre is
    # slower and reflows worse, so there is no point running it on a good result.
    if not attempts or attempts[0][2]['score'] < 55:
        try:
            raw = convert_pdf_to_html(pdf_path)
            html = clean_html(raw, title)
            pages = attempts[0][3] if attempts else None
            score = pdf_quality.score_html(html, pages=pages)
            attempts.append(('calibre', html, score, pages, None))
            logger.info(f"Calibre extraction scored {score['score']} for {title!r}")
        except Exception as e:
            logger.warning(f"Calibre conversion failed: {e}")

    if not attempts:
        raise RuntimeError("all PDF conversion methods failed")

    method, html, score, pages, columns = max(attempts, key=lambda a: a[2]['score'])
    meta = {
        'method': method,
        'score': score['score'],
        'issues': score['issues'],
        'metrics': score['metrics'],
        'pages': pages,
        'columns': columns,
    }
    return html, meta


SAFE_DROP_TAGS = ('script', 'iframe', 'object', 'embed', 'form', 'link', 'meta', 'base')


def sanitize_article_html(html: str) -> str:
    """Strip active content from HTML before hosting it.

    Agent-submitted documents are served from our own origin, so remove
    scripting and embedding vectors even though the submitter held a valid
    token — a token protects against strangers, not against a mistake.
    """
    if not BS4_AVAILABLE:
        return html

    soup = BeautifulSoup(html or '', 'lxml')
    for tag in soup.find_all(SAFE_DROP_TAGS):
        tag.decompose()
    for tag in soup.find_all(True):
        for attr in list(tag.attrs):
            value = tag.attrs[attr]
            if attr.lower().startswith('on'):
                del tag.attrs[attr]
            elif attr.lower() in ('href', 'src', 'action'):
                text = value if isinstance(value, str) else ' '.join(value)
                if text.strip().lower().startswith('javascript:'):
                    del tag.attrs[attr]
    return str(soup)
