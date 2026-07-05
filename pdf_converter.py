import base64
import html as html_module
import logging
import mimetypes
import os
import re
import subprocess
import tempfile
import zipfile
from collections import Counter

import requests
from urllib.parse import urlparse

logger = logging.getLogger(__name__)

try:
    from bs4 import BeautifulSoup
    BS4_AVAILABLE = True
except ImportError:
    BS4_AVAILABLE = False


def is_pdf_url(url: str) -> bool:
    """Return True if the URL points to a PDF (by extension or Content-Type)."""
    parsed = urlparse(url)
    if parsed.path.lower().endswith('.pdf'):
        return True
    try:
        headers = {'User-Agent': 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36'}
        response = requests.head(url, allow_redirects=True, timeout=10, headers=headers)
        content_type = response.headers.get('Content-Type', '').lower()
        return 'application/pdf' in content_type
    except Exception:
        return False


def download_pdf(url: str, dest_path: str) -> None:
    """Stream-download a PDF from url to dest_path."""
    headers = {
        'User-Agent': 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
    }
    response = requests.get(url, stream=True, timeout=60, headers=headers)
    response.raise_for_status()
    with open(dest_path, 'wb') as f:
        for chunk in response.iter_content(chunk_size=8192):
            f.write(chunk)


def extract_pdf_title(pdf_path: str) -> str | None:
    """Extract the title from PDF metadata via ebook-meta. Returns None on failure."""
    try:
        result = subprocess.run(
            ['ebook-meta', pdf_path],
            capture_output=True, text=True, timeout=30
        )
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


def convert_pdf_to_html(pdf_path: str) -> str:
    """Convert a PDF to HTML string using Calibre (ebook-convert via HTMLZ).

    HTMLZ stores images as separate files alongside index.html, referenced by
    relative path. Since the served article is a standalone HTML blob with no
    route to serve those files, images are inlined as base64 data URIs so the
    document is self-contained.
    """
    with tempfile.TemporaryDirectory() as tmpdir:
        htmlz_path = os.path.join(tmpdir, 'output.htmlz')

        result = subprocess.run(
            ['ebook-convert', pdf_path, htmlz_path],
            capture_output=True, text=True, timeout=120
        )

        if result.returncode != 0:
            raise RuntimeError(f"ebook-convert failed: {result.stderr.strip()}")

        with zipfile.ZipFile(htmlz_path, 'r') as z:
            with z.open('index.html') as f:
                html = f.read().decode('utf-8', errors='replace')

            for name in z.namelist():
                if name == 'index.html' or name.endswith('/'):
                    continue
                mime, _ = mimetypes.guess_type(name)
                if not mime or not mime.startswith('image/'):
                    continue
                if name not in html:
                    continue
                data_uri = f"data:{mime};base64,{base64.b64encode(z.read(name)).decode('ascii')}"
                html = html.replace(name, data_uri)

        return html


_PAGE_STAMP_RE = re.compile(
    r'^\s*page\s+\d{1,4}(\s*(of|/)\s*\d{1,4})?\s*$|^\s*\d{1,4}\s*(of|/)\s*\d{1,4}\s*$',
    re.IGNORECASE,
)


def _leaf_text_tags(soup):
    """Innermost tags carrying their own text (no child element also has text)."""
    for tag in soup.find_all(True):
        if tag.name in ('img', 'br', 'hr'):
            continue
        if not tag.get_text(strip=True):
            continue
        if tag.find(lambda t: t.get_text(strip=True)):
            continue
        yield tag


def _strip_running_boilerplate(soup, min_repeats=5, max_len=250):
    """Drop running headers/footers/sidebars left over from PDF reflow.

    A sidebar or running header printed on every physical page (often
    rotated 90 degrees) sits outside Calibre's column-detection heuristics,
    so it gets interleaved into the main text flow once per page instead of
    being recognized as decoration. Genuine body paragraphs don't repeat
    verbatim across many pages, so any short leaf of text repeated often
    enough is treated as layout debris. Page-number stamps ("Page 12",
    "12 of 86") are matched by pattern since the number differs per page.
    """
    leaves = list(_leaf_text_tags(soup))

    counts = Counter()
    for tag in leaves:
        norm = re.sub(r'\s+', ' ', tag.get_text(strip=True)).strip().lower()
        counts[norm] += 1

    repeated = {norm for norm, n in counts.items() if n >= min_repeats and len(norm) <= max_len}

    for tag in leaves:
        text = tag.get_text(strip=True)
        norm = re.sub(r'\s+', ' ', text).strip().lower()
        if norm in repeated or _PAGE_STAMP_RE.match(text):
            tag.decompose()


def clean_html(html: str, title: str) -> str:
    """Clean Calibre HTML output and wrap in a minimal, readable document."""
    if not BS4_AVAILABLE:
        return html

    soup = BeautifulSoup(html, 'lxml')

    # Remove structural/presentational noise
    for tag in soup.find_all(['style', 'script', 'head', 'meta', 'link']):
        tag.decompose()

    # Strip class, id, style attributes
    for tag in soup.find_all(True):
        tag.attrs = {k: v for k, v in tag.attrs.items() if k not in ('class', 'id', 'style')}

    # Unwrap spans (inline noise from Calibre)
    for span in soup.find_all('span'):
        span.unwrap()

    # Remove running headers/footers/sidebars and page-number stamps
    _strip_running_boilerplate(soup)

    # Remove empty block elements
    for tag in list(soup.find_all(True)):
        if (tag.parent and
                tag.name not in ('img', 'br', 'hr') and
                not tag.get_text(strip=True) and
                not tag.find('img')):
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
