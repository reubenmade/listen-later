import html as html_module
import logging
import os
import subprocess
import tempfile
import zipfile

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


def _pdftotext_fallback(pdf_path: str, original_error: str) -> str:
    """Fallback extraction via poppler's pdftotext, used when Calibre's PDF
    reflow engine crashes (e.g. IndexError in find_header_footer on certain
    PDFs). Produces plain paragraphs rather than Calibre's richer HTML."""
    try:
        result = subprocess.run(
            ['pdftotext', '-layout', pdf_path, '-'],
            capture_output=True, text=True, timeout=60
        )
    except FileNotFoundError:
        raise RuntimeError(f"ebook-convert failed and pdftotext fallback is unavailable: {original_error}")

    if result.returncode != 0:
        raise RuntimeError(
            f"ebook-convert failed ({original_error}); pdftotext fallback also failed: {result.stderr.strip()}"
        )

    paragraphs = [p.strip() for p in result.stdout.split('\n\n') if p.strip()]
    if not paragraphs:
        raise RuntimeError(f"ebook-convert failed ({original_error}); pdftotext fallback produced no extractable text")

    body = ''.join(f'<p>{html_module.escape(p)}</p>' for p in paragraphs)
    return f'<body>{body}</body>'


def convert_pdf_to_html(pdf_path: str) -> str:
    """Convert a PDF to HTML string using Calibre (ebook-convert via HTMLZ).

    Falls back to pdftotext if ebook-convert fails, since Calibre's PDF
    reflow engine has known crashes (IndexError in find_header_footer) on
    certain PDFs.
    """
    with tempfile.TemporaryDirectory() as tmpdir:
        htmlz_path = os.path.join(tmpdir, 'output.htmlz')

        result = subprocess.run(
            ['ebook-convert', pdf_path, htmlz_path],
            capture_output=True, text=True, timeout=120
        )

        if result.returncode != 0:
            error = result.stderr.strip()
            logger.warning(f"ebook-convert failed, falling back to pdftotext: {error}")
            return _pdftotext_fallback(pdf_path, error)

        with zipfile.ZipFile(htmlz_path, 'r') as z:
            with z.open('index.html') as f:
                return f.read().decode('utf-8', errors='replace')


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
