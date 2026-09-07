"""Scoring for converted article HTML.

PDF conversion fails in characteristic, measurable ways: a scanned PDF yields
almost no text; a bad reflow yields one paragraph per physical line; a
multi-column page read in the wrong order yields paragraphs that start
mid-sentence. Each of those shows up in the shape of the extracted paragraphs,
so a cheap structural score can decide which documents are fine and which are
worth handing to an agent.

score_html() returns 0-100 plus the specific issues found, so the agent brief
can say what is actually wrong rather than just "low quality".
"""

import re
import statistics

try:
    from bs4 import BeautifulSoup
    BS4_AVAILABLE = True
except ImportError:  # pragma: no cover
    BS4_AVAILABLE = False

# A trailing superscript footnote marker still counts as a finished sentence:
# academic prose routinely ends "...worsened the growers' plight'.18"
TERMINAL = re.compile(r"""[.!?:;"'”’\)\]]\s*\d{0,3}\s*$""")
PROSE_MIN = 80          # chars; below this a block is a heading/caption, not prose


def _ramp(value, bad, good):
    """Linear 0..1 ramp between a bad and a good threshold (either direction)."""
    if good > bad:
        return max(0.0, min(1.0, (value - bad) / (good - bad)))
    return max(0.0, min(1.0, (bad - value) / (bad - good)))


def paragraphs_from_html(html):
    if BS4_AVAILABLE:
        soup = BeautifulSoup(html or "", "lxml")
        for tag in soup.find_all(["style", "script", "head"]):
            tag.decompose()
        notes = soup.find("section", class_="notes")
        if notes:
            notes.decompose()
        blocks = [t.get_text(" ", strip=True)
                  for t in soup.find_all(["p", "li", "h1", "h2", "h3", "blockquote"])]
    else:
        text = re.sub(r"<[^>]+>", "\n", html or "")
        blocks = [b.strip() for b in text.split("\n")]
    return [b for b in blocks if b]


def score_html(html, pages=None):
    """Structural quality score for converted article HTML."""
    blocks = paragraphs_from_html(html)
    words = sum(len(b.split()) for b in blocks)
    metrics = {"blocks": len(blocks), "words": words, "pages": pages}
    issues = []

    if words < 50:
        return {"score": 0, "issues": ["No extractable text — the PDF is probably scanned images and needs OCR."],
                "metrics": metrics}

    prose = [b for b in blocks if len(b) >= PROSE_MIN]
    metrics["prose_blocks"] = len(prose)

    if pages:
        per_page = words / max(pages, 1)
        metrics["words_per_page"] = round(per_page, 1)
        text_presence = _ramp(per_page, 40, 150)
        if per_page < 40:
            issues.append(f"Only {per_page:.0f} words per page — most of the document may not have been extracted.")
    else:
        text_presence = 1.0

    if prose:
        lengths = sorted(len(b) for b in prose)
        median_len = lengths[len(lengths) // 2]
    else:
        median_len = 0
    metrics["median_paragraph_chars"] = median_len
    fragmentation = _ramp(median_len, 70, 200)
    if median_len < 120:
        issues.append(
            f"Paragraphs average only {median_len} characters — lines are probably not being "
            "joined back into paragraphs.")

    if prose:
        terminal = sum(1 for b in prose if TERMINAL.search(b)) / len(prose)
    else:
        terminal = 0.0
    metrics["ends_in_punctuation"] = round(terminal, 2)
    integrity = _ramp(terminal, 0.25, 0.80)
    if terminal < 0.55:
        issues.append(
            f"Only {terminal:.0%} of paragraphs end on sentence-final punctuation — text is being "
            "cut mid-sentence.")

    lower_starts = sum(1 for b in prose if b[:1].islower()) / len(prose) if prose else 0
    metrics["starts_lowercase"] = round(lower_starts, 2)
    continuity = _ramp(lower_starts, 0.35, 0.05)
    if lower_starts > 0.15:
        issues.append(
            f"{lower_starts:.0%} of paragraphs begin mid-sentence — a sign of interleaved columns "
            "or broken reading order.")

    score = 100 * (0.25 * text_presence + 0.25 * fragmentation
                   + 0.30 * integrity + 0.20 * continuity)
    score = int(round(max(0, min(100, score))))
    return {"score": score, "issues": issues, "metrics": metrics}
