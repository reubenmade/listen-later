"""The agent brief: a self-contained plain-text work order for a low-scoring
PDF conversion.

The brief is fetched by URL and is meant to be the *only* thing an agent needs.
It names the document, says what is wrong with the current conversion, and
gives the exact URLs to download the source PDF and to submit a replacement —
each already carrying the per-article token, so the agent never needs a
credential it wasn't handed.
"""

import json


def brief_urls(base_url: str, article_id: str, token: str) -> dict:
    root = f"{base_url.rstrip('/')}/agent/{article_id}/{token}"
    return {
        "brief": root,
        "source_pdf": f"{root}/source.pdf",
        "current_html": f"{root}/current.html",
        "submit": f"{root}/html",
        "public_article": f"{base_url.rstrip('/')}/articles/{article_id}",
    }


def render_brief(article: dict, base_url: str) -> str:
    urls = brief_urls(base_url, article["id"], article["agent_token"])
    score = article.get("quality_score")
    try:
        issues = json.loads(article.get("quality_issues") or "[]")
    except Exception:
        issues = []

    issue_lines = "\n".join(f"  - {i}" for i in issues) or "  - (none recorded)"
    source = article.get("source_url") or "(uploaded file, not from a URL)"
    pages = article.get("source_pages") or "unknown"
    method = article.get("conversion_method") or "unknown"

    return f"""\
TASK: Re-convert a PDF into clean, readable HTML
================================================

You are being asked to fix a bad automatic PDF-to-HTML conversion. Everything
you need is in this document. Work through it top to bottom.

THE DOCUMENT
------------
Title            : {article.get('title')}
Original source  : {source}
Pages            : {pages}
Converted using  : {method}
Quality score    : {score}/100  (below {article.get('threshold', 70)} means it needs this rework)

WHAT IS WRONG WITH THE CURRENT VERSION
--------------------------------------
{issue_lines}

These were detected automatically by measuring the shape of the extracted
paragraphs, so treat them as a starting point, not a complete list. Read the
current output yourself and judge it.

STEP 1 — GET THE SOURCE PDF
---------------------------
Download the original PDF (no auth header needed, the token is in the URL):

    curl -L -o source.pdf "{urls['source_pdf']}"

If that returns 404 the source PDF was not retained; fall back to the original
source URL listed above, if there is one.

STEP 2 — LOOK AT THE CURRENT OUTPUT
-----------------------------------
See what the automatic conversion produced, so you know what to improve:

    curl -L -o current.html "{urls['current_html']}"

STEP 3 — PRODUCE BETTER HTML
----------------------------
Read the PDF and rebuild it as a single self-contained HTML document. The
result is read on a phone and fed to a text-to-speech reader, so correct
reading order and clean paragraphs matter far more than visual fidelity.

Requirements:

  * Correct reading order. If the PDF is multi-column, read each column fully
    before moving to the next. Never interleave columns.
  * Join wrapped lines back into real paragraphs. A paragraph should be a
    paragraph, not one <p> per physical line of the PDF.
  * Repair hyphenation split across line ends ("exam-" + "ple" -> "example"),
    but keep genuine hyphens ("first-hand").
  * Use semantic structure: <h1> for the title, <h2>/<h3> for sections,
    <p> for prose, <ul>/<ol> for lists, <blockquote> for block quotes,
    <table> for real tables.
  * Move footnotes and endnotes out of the body text into a "Notes" section at
    the end. Leave the reference markers in place inline.
  * Drop page furniture: running heads, running footers, page numbers.
  * Tables and figures: describe or transcribe them so they make sense read
    aloud. A table of numbers read cell by cell is useless; a one-sentence
    summary followed by the table is better.
  * Images: embed them as data: URIs, or omit them. Relative image paths will
    NOT work — the document is served as a single standalone HTML string.
  * No <script>, no external stylesheets, no tracking. These are stripped on
    submission anyway.
  * If the PDF is scanned images with no text layer, say so in your response
    rather than inventing content. OCR it if you can.

STEP 4 — SUBMIT IT
------------------
POST the finished HTML back. This replaces the article at its existing URL, so
any link already saved to it keeps working.

    curl -X POST "{urls['submit']}" \\
      -H "Content-Type: application/json" \\
      -d @- <<'JSON'
    {{"html": "<!DOCTYPE html><html>…your document…</html>",
     "title": "optional replacement title",
     "notes": "optional one-line note on what you changed"}}
    JSON

Sending a large document is easier from a file. For example, in Python:

    import json, urllib.request
    body = json.dumps({{"html": open("out.html").read()}}).encode()
    req = urllib.request.Request("{urls['submit']}", data=body,
                                 headers={{"Content-Type": "application/json"}})
    print(urllib.request.urlopen(req).read().decode())

The response tells you the new quality score, for example:

    {{"success": true, "score": 92, "previous_score": {score}, "issues": []}}

If the new score is not clearly better than {score}, look at what the score is
complaining about and try again before you stop.

STEP 5 — CONFIRM
----------------
The updated article is live here (this is the link that gets read):

    {urls['public_article']}

NOTES ON ACCESS
---------------
The token embedded in these URLs is scoped to this one article. It can read
this document's PDF and HTML and replace this document's HTML. It is not the
service API key and grants nothing else. Do not publish it.
"""
