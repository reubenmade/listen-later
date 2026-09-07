"""Layout-aware PDF extraction.

Calibre's PDF input plugin reflows badly: it emits one paragraph per physical
line and, on multi-column pages, interleaves the columns line by line. This
module replaces it for the text path, using PyMuPDF to read the actual glyph
geometry and reconstruct reading order with a recursive XY-cut.

The pipeline is:

    lines_of()   -> text lines with position, size and inline span styling
    xy_cut()     -> reading order (columns before rows, so a gutter is never
                    crossed by a horizontal cut)
    reflow()     -> wrapped lines joined back into paragraphs
    render_html()-> a minimal, readable document

Page furniture (running heads, folios) and footnotes are separated out *before*
layout analysis: a running head that spans the gutter would otherwise block
every vertical cut and collapse the page back into interleaved text.
"""

import base64
import collections
import html as html_module
import io
import logging
import re
import statistics

logger = logging.getLogger(__name__)

try:
    # "pymupdf" is the supported import name; "fitz" is the legacy alias and is
    # slated for removal, so prefer the new one and fall back on older images.
    import pymupdf as fitz
    PYMUPDF_AVAILABLE = True
except ImportError:  # pragma: no cover - depends on deployment image
    try:
        import fitz
        PYMUPDF_AVAILABLE = True
    except ImportError:
        PYMUPDF_AVAILABLE = False

try:
    from PIL import Image
    PIL_AVAILABLE = True
except ImportError:  # pragma: no cover
    PIL_AVAILABLE = False


MIN_GAP_X = 10.0          # pt of clear vertical whitespace that counts as a gutter

# Word and Symbol-font bullets land in the Unicode private use area, where they
# render as tofu and read as nothing. Normalise them to a real bullet so list
# items can be recognised and marked up.
_PUA_BULLETS = "\uf0b7\uf0a7\uf06c\uf075\uf0d8\uf0fc\uf02d\uf0a8"
BULLET = "\u2022"
BULLET_CHARS = BULLET + "\u25cf\u25aa\u25e6\u2023\u2043\u00b7"
MAX_IMAGE_WIDTH = 1400    # px; larger images are downscaled before embedding
MAX_IMAGE_BYTES = 400_000 # re-encode anything bigger than this
MAX_TOTAL_IMAGE_BYTES = 8_000_000
MIN_IMAGE_AREA = 10_000   # px^2; below this it is a logo, rule or bullet


# ---------------------------------------------------------------- extraction

def _spans_of(line):
    """Inline runs of a line, carrying bold/italic so emphasis survives."""
    runs = []
    for s in line["spans"]:
        text = s["text"].replace("­", "-")
        for ch in _PUA_BULLETS:
            text = text.replace(ch, BULLET)
        if not text:
            continue
        font = s["font"]
        bold = "Bold" in font or "Black" in font or "Semibold" in font
        ital = "Italic" in font or "Oblique" in font
        if runs and runs[-1][1] == bold and runs[-1][2] == ital:
            runs[-1] = (runs[-1][0] + text, bold, ital)
        else:
            runs.append((text, bold, ital))
    return runs


def lines_of(page, pageno):
    out = []
    for b in page.get_text("dict")["blocks"]:
        if b["type"]:
            continue
        for l in b["lines"]:
            spans = [s for s in l["spans"] if s["text"].strip()]
            if not spans:
                continue
            runs = _spans_of(l)
            text = "".join(r[0] for r in runs).rstrip()
            if not text.strip():
                continue
            # Weight size and weight by character count, not by span count. A
            # line ending in a superscript footnote marker ("safeguard'.13") has
            # spans at 12pt and 8pt; a plain median calls the line 10pt, which
            # reads as a style change against the 12pt line above it and orphans
            # the paragraph's last line into a block of its own.
            weighted = []
            for span in spans:
                weighted.extend([span["size"]] * max(1, len(span["text"].strip())))
            bold_chars = sum(len(r[0]) for r in runs if r[1])
            ital_chars = sum(len(r[0]) for r in runs if r[2])
            total_chars = max(1, sum(len(r[0]) for r in runs))
            out.append({
                "kind": "text",
                "t": text,
                "runs": runs,
                "pg": pageno,
                "x0": l["bbox"][0], "x1": l["bbox"][2],
                "y": l["bbox"][1], "y1": l["bbox"][3],
                "sz": statistics.median(weighted),
                "bold": bold_chars > total_chars * 0.6,
                "ital": ital_chars > total_chars * 0.6,
            })
    return out


def _images_of(doc, page, pageno, budget):
    """Raster images with their on-page rectangle, inlined as data: URIs.

    Calibre wrote images into the HTMLZ zip and we only ever read index.html,
    so every <img> in a converted PDF pointed at a file that was never saved.
    Embedding them in the document removes that whole class of breakage.
    """
    out = []
    seen = set()
    for info in page.get_images(full=True):
        xref = info[0]
        if xref in seen:
            continue
        seen.add(xref)
        try:
            rects = page.get_image_rects(xref)
        except Exception:
            rects = []
        if not rects:
            continue
        rect = rects[0]
        if rect.width < 40 or rect.height < 40:
            continue
        try:
            raw = doc.extract_image(xref)
        except Exception:
            continue
        data, ext = raw.get("image"), (raw.get("ext") or "png").lower()
        if not data:
            continue
        if raw.get("width", 0) * raw.get("height", 0) < MIN_IMAGE_AREA:
            continue
        data, ext = _shrink(data, ext)
        if data is None or len(data) > budget[0]:
            continue
        budget[0] -= len(data)
        mime = "image/jpeg" if ext in ("jpg", "jpeg") else f"image/{ext}"
        uri = f"data:{mime};base64,{base64.b64encode(data).decode('ascii')}"
        out.append({
            "kind": "image", "t": "", "runs": [], "pg": pageno,
            "x0": rect.x0, "x1": rect.x1, "y": rect.y0, "y1": rect.y1,
            "sz": 0, "bold": False, "ital": False, "src": uri,
        })
    return out


def _shrink(data, ext):
    """Downscale/re-encode oversized images so the document stays servable."""
    if len(data) <= MAX_IMAGE_BYTES and ext in ("jpg", "jpeg", "png", "gif", "webp"):
        return data, ext
    if not PIL_AVAILABLE:
        return (data, ext) if len(data) <= MAX_IMAGE_BYTES else (None, ext)
    try:
        img = Image.open(io.BytesIO(data))
        if img.width > MAX_IMAGE_WIDTH:
            h = int(img.height * MAX_IMAGE_WIDTH / img.width)
            img = img.resize((MAX_IMAGE_WIDTH, h), Image.LANCZOS)
        buf = io.BytesIO()
        if img.mode in ("RGBA", "LA", "P"):
            img.convert("RGBA").save(buf, format="PNG", optimize=True)
            return buf.getvalue(), "png"
        img.convert("RGB").save(buf, format="JPEG", quality=82, optimize=True)
        return buf.getvalue(), "jpg"
    except Exception as e:
        logger.debug(f"Could not re-encode embedded image: {e}")
        return None, ext


# ------------------------------------------------------------ reading order

def _gaps(intervals, min_w):
    """Clear runs of whitespace between a set of intervals, wider than min_w."""
    if not intervals:
        return []
    iv = sorted(intervals)
    out, cur = [], iv[0][1]
    for a, b in iv[1:]:
        if a - cur > min_w:
            out.append((cur, a))
        cur = max(cur, b)
    return out


def xy_cut(items, min_gap_y, depth=0):
    """Recursive XY-cut: split on the widest clear whitespace, preferring
    vertical cuts so column gutters are always honoured before row breaks."""
    if len(items) <= 1 or depth > 12:
        return [sorted(items, key=lambda l: (l["y"], l["x0"]))]

    x0 = min(l["x0"] for l in items)
    x1 = max(l["x1"] for l in items)
    for cuts in (_gaps([(l["x0"], l["x1"]) for l in items], MIN_GAP_X),):
        if not cuts:
            break
        bounds = [x0] + [(a + b) / 2 for a, b in cuts] + [x1 + 1]
        parts = []
        for i in range(len(bounds) - 1):
            sub = [l for l in items if bounds[i] <= (l["x0"] + l["x1"]) / 2 < bounds[i + 1]]
            if sub:
                parts += xy_cut(sub, min_gap_y, depth + 1)
        if len(parts) > 1:
            return parts

    y0 = min(l["y"] for l in items)
    y1 = max(l["y1"] for l in items)
    for cuts in (_gaps([(l["y"], l["y1"]) for l in items], min_gap_y),):
        if not cuts:
            break
        bounds = [y0] + [(a + b) / 2 for a, b in cuts] + [y1 + 1]
        parts = []
        for i in range(len(bounds) - 1):
            sub = [l for l in items if bounds[i] <= l["y"] < bounds[i + 1]]
            if sub:
                parts += xy_cut(sub, min_gap_y, depth + 1)
        if len(parts) > 1:
            return parts

    return [sorted(items, key=lambda l: (l["y"], l["x0"]))]


# ------------------------------------------------------------------ reflow

def _otsu(values):
    """Split a 1-D distribution into two classes. Continuation lines cluster at
    the right margin; paragraph-final lines trail off. The valley between them
    is the 'this line is short' threshold, learned per column instead of being
    a constant that only suits either justified or ragged-right text."""
    xs = sorted(values)
    if len(xs) < 12:
        return xs[-1] * 0.9
    lo, hi = xs[0], xs[-1]
    if hi - lo < 4:
        return lo - 1                      # fully justified: nothing is short
    best, best_t = None, lo
    for i in range(1, 200):
        t = lo + (hi - lo) * i / 200
        a = [x for x in xs if x <= t]
        b = [x for x in xs if x > t]
        if len(a) < 2 or len(b) < 2:
            continue
        wa, wb = len(a) / len(xs), len(b) / len(xs)
        v = wa * wb * (sum(a) / len(a) - sum(b) / len(b)) ** 2
        if best is None or v > best:
            best, best_t = v, t
    return best_t


def reflow(items):
    """Join wrapped lines into paragraphs, using whichever paragraph marker the
    document actually uses (first-line indent, or vertical gap)."""
    text = [l for l in items if l["kind"] == "text"]
    if not text:
        return list(items)

    by_col = collections.defaultdict(list)
    for l in text:
        by_col[l.get("col", 0)].append(l)
    edges, shortcut = {}, {}
    for c, ls in by_col.items():
        x0s = sorted(x["x0"] for x in ls)
        x1s = sorted(x["x1"] for x in ls)
        edges[c] = x0s[max(0, len(x0s) // 20)]
        shortcut[c] = _otsu([x["x1"] for x in ls])

    def indent(l):
        return l["x0"] - edges.get(l.get("col", 0), l["x0"])

    # Paragraph marking differs per region. Body text usually indents the FIRST
    # line of a paragraph (a minority of lines are indented); reference lists use
    # a hanging indent, where the continuation lines are indented instead and the
    # flush lines are the paragraph starts. Detect which per column, or fall back
    # to vertical gaps when neither applies.
    def classify(ls):
        frac = sum(1 for l in ls if 2 < indent(l) < 30) / len(ls)
        if 0.03 < frac < 0.35:
            return "leading"
        if frac > 0.55:
            return "hanging"
        return "gap"

    by_region = collections.defaultdict(list)
    for l in text:
        by_region[l.get("region", 0)].append(l)

    # In a bulleted region only a bullet starts a new item, so the indent
    # heuristics must not fire: a wrapped continuation line sits flush left and
    # would otherwise be read as a hanging indent and split off its own item.
    bullet_regions = {r for r, ls in by_region.items()
                      if any(l["t"].lstrip()[:1] in BULLET_CHARS for l in ls)}
    col_mode = {c: classify(ls) for c, ls in by_col.items()}
    region_mode = {r: (classify(ls) if len(ls) >= 8 else None)
                   for r, ls in by_region.items()}

    def starts_paragraph(l):
        if l.get("region", 0) in bullet_regions:
            return False
        m = region_mode.get(l.get("region", 0)) or col_mode.get(l.get("col", 0), "gap")
        if m == "leading":
            return 2 < indent(l) < 30
        if m == "hanging":
            return indent(l) <= 2
        return None

    gaps = [b["y"] - a["y"] for a, b in zip(text, text[1:]) if 0 < b["y"] - a["y"] < 40]
    med_gap = statistics.median(gaps) if gaps else 12

    out = []
    for l in items:
        if l["kind"] != "text":
            out.append(dict(l))
            continue
        join = False
        prev = out[-1] if out else None
        if prev is not None and prev["kind"] == "text":
            gap = l["y"] - prev["y"]
            style = abs(prev["sz"] - l["sz"]) > 0.6 or prev["bold"] != l["bold"]
            jump = gap < -5 or prev.get("col") != l.get("col") or prev["pg"] != l["pg"]
            if jump:
                # Across a column or page break there is no vertical gap to read,
                # so the only evidence is the text itself. A finished sentence
                # followed by a fresh capitalised one is a paragraph boundary;
                # anything else is assumed to be a paragraph continuing over the
                # break, which is the far more common case.
                closed = re.search(r"[.!?][\"'”’\)\]]?\s*\d{0,3}\s*$", prev["t"])
                opens = re.match(r"\s*[\"'“‘\(]?[A-Z0-9]", l["t"])
                if closed and opens:
                    jump = False
            short = prev["x1"] < shortcut.get(prev.get("col", 0), prev["x1"])
            hyphen = prev["t"].endswith("-")
            if l["t"].lstrip()[:1] in BULLET_CHARS:
                out.append(dict(l))      # a bullet always begins a new item
                continue
            starts = starts_paragraph(l)
            if starts is None:
                join = (not style
                        and (hyphen or (not short and (jump or gap <= med_gap * 1.4))))
            else:
                join = (not style and not starts
                        and (hyphen or jump or gap <= med_gap * 1.8))
        if not join:
            out.append(dict(l))
            continue

        prev = out[-1]
        runs = list(l["runs"])
        if prev["t"].endswith("-"):
            # De-hyphenate only where the break split a lowercase word; keep
            # real hyphens in compounds like "first-hand".
            tail = l["t"].lstrip()
            if tail[:1].islower():
                prev["t"] = prev["t"][:-1] + tail
                prev["runs"] = _merge_runs(prev["runs"], runs, drop_hyphen=True)
            else:
                prev["t"] = prev["t"] + tail
                prev["runs"] = _merge_runs(prev["runs"], runs)
        else:
            prev["t"] = prev["t"] + " " + l["t"].lstrip()
            prev["runs"] = _merge_runs(prev["runs"], runs, space=True)
        prev["x1"] = l["x1"]
        prev["y"] = l["y"]
        prev["bold"] = l["bold"]
        prev["col"] = l.get("col")
    return out


def _merge_runs(a, b, space=False, drop_hyphen=False):
    a = [list(r) for r in a]
    b = [list(r) for r in b]
    if drop_hyphen and a and a[-1][0].endswith("-"):
        a[-1][0] = a[-1][0][:-1]
    if b:
        b[0][0] = b[0][0].lstrip()
    if space and a:
        a[-1][0] = a[-1][0].rstrip() + " "
    merged = a + b
    out = []
    for text, bold, ital in merged:
        if not text:
            continue
        if out and out[-1][1] == bold and out[-1][2] == ital:
            out[-1] = (out[-1][0] + text, bold, ital)
        else:
            out.append((text, bold, ital))
    return out


# ------------------------------------------------------------------ extract

def extract_document(pdf_path):
    """Return ordered blocks, separated footnotes and document statistics."""
    if not PYMUPDF_AVAILABLE:
        raise RuntimeError("PyMuPDF is not installed")

    doc = fitz.open(pdf_path)
    try:
        sizes = collections.Counter()
        heights = []
        for i, page in enumerate(doc):
            for l in lines_of(page, i):
                sizes[round(l["sz"], 1)] += len(l["t"])
                heights.append(l["y1"] - l["y"])
        if not sizes:
            return {"blocks": [], "footnotes": [], "body_size": 0,
                    "pages": len(doc), "columns": []}
        body_size = sizes.most_common(1)[0][0]
        min_gap_y = (statistics.median(heights) * 0.8) if heights else 8

        # Running heads and folios repeat in the top/bottom band of most pages.
        band = collections.Counter()
        for i, page in enumerate(doc):
            h = page.rect.height
            for l in lines_of(page, i):
                if l["y"] < h * 0.06 or l["y"] > h * 0.94:
                    band[re.sub(r"\d+", "#", l["t"]).strip()] += 1
        furniture = {t for t, c in band.items() if c >= max(2, len(doc) * 0.3)}

        budget = [MAX_TOTAL_IMAGE_BYTES]
        blocks, footnotes, columns = [], [], []
        for i, page in enumerate(doc):
            h = page.rect.height
            keep = []
            for l in lines_of(page, i):
                t = l["t"]
                if re.sub(r"\d+", "#", t).strip() in furniture:
                    continue
                if re.fullmatch(r"\s*[\divxlcdm]{1,5}\s*", t.strip(), re.I):
                    continue
                if l["sz"] < body_size - 0.7 and l["y"] > h * 0.6:
                    footnotes.append(t.strip())
                    continue
                keep.append(l)
            keep += _images_of(doc, page, i, budget)
            if not keep:
                continue
            groups = xy_cut(keep, min_gap_y)
            seen_cols = set()
            for gi, g in enumerate(groups):
                # Column identity comes from the LEFT edge only. A group's right
                # edge is ragged in unjustified text, so keying on the full extent
                # would make the column appear to change at every paragraph and
                # defeat the discontinuity test in reflow().
                key = round(min(l["x0"] for l in g) / 12)
                seen_cols.add(key)
                for l in g:
                    # "col" pools margin statistics across pages for the same
                    # column; "region" identifies this one block of layout, so a
                    # hanging-indent reference list is not averaged together with
                    # the body column sitting at the same coordinates.
                    l["col"] = key
                    l["region"] = (i, gi)
                blocks.extend(g)
            columns.append(len(seen_cols))

        return {"blocks": reflow(blocks), "footnotes": footnotes,
                "body_size": body_size, "pages": len(doc), "columns": columns}
    finally:
        doc.close()


def extract_title(pdf_path):
    """Title from PDF metadata, else the largest text on page one."""
    if not PYMUPDF_AVAILABLE:
        return None
    try:
        doc = fitz.open(pdf_path)
    except Exception:
        return None
    try:
        meta = (doc.metadata or {}).get("title") or ""
        meta = meta.strip()
        if meta and meta.lower() not in ("unknown", "untitled") and len(meta) > 3:
            return meta
        if not len(doc):
            return None
        lines = lines_of(doc[0], 0)
        if not lines:
            return None
        # Body size across the whole document, so "large text" is meaningful.
        sizes = collections.Counter()
        for i, page in enumerate(doc):
            for l in lines_of(page, i):
                sizes[round(l["sz"], 1)] += len(l["t"])
        body = sizes.most_common(1)[0][0] if sizes else 10

        # Among the display-sized text on page one, the title is the cluster
        # carrying the most text - not simply the largest glyphs, which on a
        # journal article is the masthead sitting above the title.
        big = [l for l in lines if l["sz"] >= body * 1.25]
        if not big:
            big = [l for l in lines if l["sz"] >= max(l2["sz"] for l2 in lines) - 0.3]
        by_size = collections.defaultdict(list)
        for l in big:
            by_size[round(l["sz"], 1)].append(l)
        best = max(by_size.values(), key=lambda ls: sum(len(l["t"]) for l in ls))
        title = " ".join(l["t"].strip() for l in sorted(best, key=lambda l: l["y"])).strip()
        title = re.sub(r"\s+", " ", title)
        return title[:300] or None
    finally:
        doc.close()


# ------------------------------------------------------------------- render

def _runs_html(runs):
    parts = []
    for text, bold, ital in runs:
        esc = html_module.escape(text)
        if bold and ital:
            esc = f"<strong><em>{esc}</em></strong>"
        elif bold:
            esc = f"<strong>{esc}</strong>"
        elif ital:
            esc = f"<em>{esc}</em>"
        parts.append(esc)
    return "".join(parts).strip()


def render_html(data, title):
    """Render extracted blocks as a minimal, readable HTML document."""
    body_size = data.get("body_size") or 0
    parts = []
    in_list = False

    def close_list():
        nonlocal in_list
        if in_list:
            parts.append("</ul>")
            in_list = False

    for b in data["blocks"]:
        if b["kind"] == "image":
            close_list()
            parts.append(f'<figure><img src="{b["src"]}" alt=""></figure>')
            continue
        inner = _runs_html(b["runs"])
        if not inner:
            continue
        text = b["t"].strip()

        if text[:1] in BULLET_CHARS:
            item = _runs_html([(r[0], r[1], r[2]) for r in b["runs"]]).lstrip()
            item = item.lstrip("".join(BULLET_CHARS)).strip()
            if not in_list:
                parts.append("<ul>")
                in_list = True
            parts.append(f"<li>{item}</li>")
            continue
        close_list()

        big = b["sz"] >= body_size + 1.5
        heading = (len(text) < 140 and (big or (b["bold"] and len(text) < 90))
                   and not text.endswith("."))
        if heading:
            level = "h2" if big else "h3"
            parts.append(f"<{level}>{inner}</{level}>")
        else:
            parts.append(f"<p>{inner}</p>")

    close_list()

    if data.get("footnotes"):
        notes = "".join(f"<li>{html_module.escape(n)}</li>" for n in data["footnotes"])
        parts.append(f"<hr><section class=\"notes\"><h2>Notes</h2><ol>{notes}</ol></section>")

    safe_title = html_module.escape(title or "Document")
    body = "\n".join(parts)
    return f"""<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>{safe_title}</title>
<style>
body {{ font-family: Georgia, serif; max-width: 800px; margin: 2em auto; padding: 0 1em; line-height: 1.7; color: #222; }}
h1, h2, h3 {{ margin-top: 1.6em; line-height: 1.3; }}
p {{ margin: 0.9em 0; }}
figure {{ margin: 1.5em 0; text-align: center; }}
img {{ max-width: 100%; height: auto; }}
hr {{ margin: 2.5em 0 1em; border: 0; border-top: 1px solid #ddd; }}
.notes {{ font-size: 0.85em; color: #555; }}
.notes li {{ margin: 0.4em 0; }}
</style>
</head>
<body>
<h1>{safe_title}</h1>
{body}
</body>
</html>"""


def convert(pdf_path, title):
    """Full layout-aware conversion. Raises if PyMuPDF is unavailable."""
    data = extract_document(pdf_path)
    if not data["blocks"]:
        raise RuntimeError("no extractable text (the PDF may be scanned images)")
    return render_html(data, title), data
