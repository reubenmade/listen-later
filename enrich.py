"""Ingest enrichment: the small amount of understanding the server adds to a
document when it arrives, so that everything downstream starts from something
sensible. Deliberately minimal — the reading agent (GrokBot or any other) does
the thinking; this only makes sure what it is handed is clean and described.

Per document, once (re-done if the content changes):

  deterministic, no model:
    * duplicate detection — the same text saved twice keeps the older copy
      and archives the newer one

  one Claude call (needs ANTHROPIC_API_KEY; skipped silently without it):
    * a real title when the stored one is a conversion artefact ("document",
      "Microsoft Word - …")
    * author, a two-sentence summary, topic tags, document type, difficulty
    * a flag for conversions that came out garbled

No embeddings here on purpose: vectors from one model are not comparable with
another's, and the agent that also holds the user's other bookmarks should
embed everything in its own space. /api/agent/documents/<id>/text serves the
plain text for exactly that.
"""

import hashlib
import json
import logging
import os
import re
import threading
from datetime import datetime

logger = logging.getLogger(__name__)

# Cataloguing is a simple, high-volume job: the small model does it well at a
# fraction of the cost. (The curator, which reasons over the whole library and
# the reading history, keeps the large one — see curator.MODEL.)
MODEL = 'claude-haiku-5-5'
FALLBACK_MODEL = 'claude-opus-5-5'
SAMPLE_WORDS = 3500   # the opening of the document is what describes it
# A book is described by its title, author and table of contents; only a short
# taste of the text is sent.
BOOK_SAMPLE_WORDS = 400
BOOK_HEADINGS = 80
PER_TRIGGER = 3       # documents enriched per client sync (they trickle through)

_db = None
_lock = threading.Lock()

SCHEMA = {
    'type': 'object',
    'properties': {
        'title': {'type': 'string', 'description': "The document's real title as a reader would cite it."},
        'author': {'type': 'string', 'description': 'Author or organisation; empty string if not stated.'},
        'summary': {'type': 'string', 'description': 'At most two plain sentences on what it says, not what it is.'},
        'topics': {'type': 'array', 'items': {'type': 'string'},
                   'description': '3 to 6 short lowercase topic tags, most specific first.'},
        'doc_type': {'type': 'string', 'enum': ['essay', 'news', 'research_paper', 'report', 'book', 'tutorial',
                                                 'reference', 'transcript', 'correspondence', 'other']},
        'difficulty': {'type': 'integer', 'description': '1 (light) to 5 (dense, technical).'},
        'language': {'type': 'string', 'description': 'ISO 639-1 code of the main language.'},
        'garbled': {'type': 'boolean',
                    'description': 'True if the text is badly damaged by conversion (interleaved columns, missing words).'},
        'question': {'type': 'string',
                     'description': 'One question to put to the reader when they finish it, about this piece in '
                                    'particular: its central claim, a choice it forces, or what it would change in '
                                    'practice. Answerable in a sentence, at most 22 words, second person, no '
                                    '"what did you think" and nothing a summary would answer.'},
    },
    'required': ['title', 'author', 'summary', 'topics', 'doc_type', 'difficulty', 'language', 'garbled', 'question'],
    'additionalProperties': False,
}

PROMPT = '''You are cataloguing a document for a personal reading library. Another agent will later use your catalogue entry, together with the reader's history, to suggest what to read next — so be accurate and specific rather than promotional.

The stored title is: {title!r}
Source: {source}
Total length: {words} words. Below is {what}{more}.

<document>
{text}
</document>

Return the catalogue entry. If the stored title is already a good title, return it unchanged. Base everything on the text; where the text does not say (for example the author), use an empty string rather than guessing.'''


def init(db):
    global _db
    _db = db
    conn = db.get_connection()
    conn.execute('''
        CREATE TABLE IF NOT EXISTS doc_enrichment (
            article_id TEXT PRIMARY KEY,
            fp TEXT,
            text_hash TEXT,
            data TEXT,
            model TEXT,
            duplicate_of TEXT,
            error TEXT,
            created_at TEXT
        )
    ''')
    conn.execute('CREATE INDEX IF NOT EXISTS idx_enrich_hash ON doc_enrichment(text_hash)')
    conn.commit()
    conn.close()


def configured():
    return bool(os.environ.get('ANTHROPIC_API_KEY'))


_JUNK_TITLE = re.compile(r'^(document|untitled|untitled book|microsoft word\b.*|.*\.(pdf|docx?|html?)|scan\w*|\d+)$', re.I)


def _is_junk_title(title):
    return bool(_JUNK_TITLE.match((title or '').strip()))


def _text_hash(blocks):
    """Identity of a text regardless of how it was saved: its first 4000
    characters with whitespace and case folded away."""
    text = ' '.join(b['text'] for b in blocks if b['t'] != 'img')
    norm = re.sub(r'\W+', '', text.lower())[:4000]
    return hashlib.sha1(norm.encode('utf-8', 'replace')).hexdigest() if len(norm) >= 400 else None


def _sample(blocks, book=False):
    """What the model is shown -> (total words, description of it, text)."""
    limit = BOOK_SAMPLE_WORDS if book else SAMPLE_WORDS
    words, shown, parts, heads = 0, 0, [], []
    for b in blocks:
        if b['t'] == 'img':
            continue
        n = len(b['text'].split())
        words += n
        if b['t'] == 'h' and len(heads) < BOOK_HEADINGS:
            heads.append(b['text'])
        if shown < limit:
            body = b['text']
            if book and shown + n > limit:  # a taste, not the first chapter
                body = ' '.join(body.split()[:limit - shown]) + ' …'
                n = limit - shown
            parts.append(('## ' if b['t'] == 'h' else '') + body)
            shown += n
    shown = min(shown, words)
    if book:
        text = 'Headings:\n' + '\n'.join(f'- {h}' for h in heads) + '\n\nOpening:\n' + '\n\n'.join(parts)
        return words, shown >= words, f'its headings and the opening {shown} words', text
    return words, shown >= words, f'the opening {shown} words', '\n\n'.join(parts)


def _describe(title, source, blocks, kind='article', author=''):
    """One Claude call -> the catalogue entry dict. Raises on any failure."""
    import anthropic
    book = kind == 'book'
    words, complete, what, text = _sample(blocks, book)
    more = '' if complete else ' (the rest is omitted: describe the document from this)'
    if book:
        more += f'. It is a book{" by " + author if author else ""}; if you know it, you may draw on that'
    client = anthropic.Anthropic()
    request = dict(
        max_tokens=2000,
        output_config={'effort': 'low', 'format': {'type': 'json_schema', 'schema': SCHEMA}},
        messages=[{'role': 'user', 'content': PROMPT.format(
            title=title, source=source or 'unknown', words=words, what=what, more=more, text=text)}],
    )
    try:
        response = client.messages.create(model=MODEL, **request)
    except anthropic.BadRequestError as e:
        # A failed description is not retried until the document changes, so a
        # request the small model rejects must not leave documents undescribed.
        logger.warning(f'enrich: {MODEL} rejected the request ({str(e)[:200]}); using {FALLBACK_MODEL}')
        response = client.messages.create(model=FALLBACK_MODEL, **request)
    if response.stop_reason == 'refusal':
        raise RuntimeError('declined by the model')
    text = next(b.text for b in response.content if b.type == 'text')
    data = json.loads(text)
    data['topics'] = [str(t).strip().lower() for t in data.get('topics', []) if str(t).strip()][:6]
    data['difficulty'] = max(1, min(5, int(data.get('difficulty') or 3)))
    return data, response.model


def enrich_one(row, meta, blocks):
    """Enrich one document. row: the articles list row; meta/blocks: parsed."""
    article_id = row['id']
    th = _text_hash(blocks)
    conn = _db.get_connection()
    cur = conn.cursor()

    # 1. duplicates: an older, live document with the same text wins
    duplicate_of = None
    if th:
        cur.execute('''SELECT e.article_id FROM doc_enrichment e JOIN articles a ON a.id = e.article_id
                       WHERE e.text_hash = ? AND e.article_id != ? AND e.duplicate_of IS NULL
                         AND (a.archived = 0 OR a.archived IS NULL) AND a.created_at <= ?
                       ORDER BY a.created_at LIMIT 1''', (th, article_id, row.get('created_at')))
        hit = cur.fetchone()
        if hit:
            duplicate_of = hit['article_id']

    data, model, error = None, None, None
    if duplicate_of:
        cur.execute('UPDATE articles SET archived = 1 WHERE id = ?', (article_id,))
        logger.info(f'enrich: {article_id} duplicates {duplicate_of}; archived the newer copy')
    elif configured():
        try:
            data, model = _describe(row.get('title') or '', meta.get('source'), blocks,
                                     row.get('kind') or 'article', row.get('author') or '')
        except Exception as e:
            error = str(e)[:300]
            logger.warning(f'enrich: describing {article_id} failed: {error}')
        if data and _is_junk_title(row.get('title')) and data.get('title') and not _is_junk_title(data['title']):
            cur.execute('UPDATE articles SET title = ? WHERE id = ?', (data['title'][:300], article_id))
            logger.info(f"enrich: retitled {article_id}: {row.get('title')!r} -> {data['title']!r}")
        if data and data.get('author') and not row.get('author'):
            cur.execute('UPDATE articles SET author = ? WHERE id = ?', (data['author'][:200], article_id))
    cur.execute('''INSERT OR REPLACE INTO doc_enrichment
                   (article_id, fp, text_hash, data, model, duplicate_of, error, created_at)
                   VALUES (?, ?, ?, ?, ?, ?, ?, ?)''',
                (article_id, meta['hash'], th, json.dumps(data) if data else None, model, duplicate_of, error,
                 datetime.utcnow().isoformat() + 'Z'))
    conn.commit()
    conn.close()


QUESTION_BATCH = 20   # catalogue entries given their question per client sync

QUESTIONS_SCHEMA = {
    'type': 'object',
    'properties': {'questions': {'type': 'array', 'items': {
        'type': 'object',
        'properties': {'n': {'type': 'integer'}, 'question': {'type': 'string'}},
        'required': ['n', 'question'], 'additionalProperties': False}}},
    'required': ['questions'], 'additionalProperties': False,
}

QUESTIONS_PROMPT = '''Each numbered entry below describes one document in a personal reading library. For each, write the one question to put to the reader when they finish it: about that piece in particular (its central claim, a choice it forces, or what it would change in practice), answerable in a sentence, at most 22 words, second person. Not "what did you think", and nothing the summary already answers.

{entries}

Return one question per entry, with the entry's number.'''


def _questions(entries):
    """[(title, catalogue dict)] -> {index: question}, in one call."""
    import anthropic
    listing = '\n'.join(f"{i}. {title[:120]} ({d.get('doc_type') or 'document'}; {', '.join((d.get('topics') or [])[:5])}): "
                        f"{(d.get('summary') or '')[:400]}" for i, (title, d) in enumerate(entries, 1))
    response = anthropic.Anthropic().messages.create(
        model=MODEL, max_tokens=4000,
        output_config={'effort': 'low', 'format': {'type': 'json_schema', 'schema': QUESTIONS_SCHEMA}},
        messages=[{'role': 'user', 'content': QUESTIONS_PROMPT.format(entries=listing)}])
    if response.stop_reason == 'refusal':
        raise RuntimeError('declined by the model')
    out = json.loads(next(b.text for b in response.content if b.type == 'text'))
    return {int(q['n']) - 1: ' '.join(str(q['question']).split())[:240] for q in out.get('questions', [])
            if str(q.get('question') or '').strip()}


def backfill_questions(rows, limit=QUESTION_BATCH):
    """Entries catalogued before the catalogue wrote a question get one, a
    batch at a time, from what the catalogue already says about them (the
    text is not sent again). An entry the model skips is marked so it is not
    asked for on every sync. Returns how many were filled."""
    if not configured():
        return 0
    titles = {r['id']: r.get('title') or '' for r in rows}
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT article_id, data FROM doc_enrichment WHERE data IS NOT NULL')
    todo = []
    for r in cur.fetchall():
        try:
            d = json.loads(r['data'])
        except (TypeError, ValueError):
            continue
        if r['article_id'] in titles and 'question' not in d and d.get('summary'):
            todo.append((r['article_id'], d))
            if len(todo) >= limit:
                break
    filled = 0
    if todo:
        try:
            got = _questions([(d.get('title') or titles[aid], d) for aid, d in todo])
        except Exception as e:
            logger.warning(f'enrich: writing questions failed: {str(e)[:200]}')
            got = None
        if got is not None:
            for i, (aid, d) in enumerate(todo):
                d['question'] = got.get(i, '')
                filled += bool(d['question'])
                cur.execute('UPDATE doc_enrichment SET data = ? WHERE article_id = ?', (json.dumps(d), aid))
            conn.commit()
    conn.close()
    return filled


def get_all():
    """article_id -> enrichment dict (may lack model fields if no API key)."""
    conn = _db.get_connection()
    cur = conn.cursor()
    cur.execute('SELECT article_id, data, model, duplicate_of, error FROM doc_enrichment')
    out = {}
    for r in cur.fetchall():
        d = json.loads(r['data']) if r['data'] else {}
        d['_model'], d['_duplicate_of'], d['_error'] = r['model'], r['duplicate_of'], r['error']
        out[r['article_id']] = d
    conn.close()
    return out


def run_pending(limit=PER_TRIGGER):
    """Enrich documents that have none yet (or whose content changed, or that
    were only de-duplicated before a key existed). Oldest first, so duplicate
    detection always has the original on file."""
    import kobo_sync
    if not _lock.acquire(blocking=False):
        return 0
    done = 0
    try:
        conn = _db.get_connection()
        cur = conn.cursor()
        cur.execute('SELECT article_id, fp, data, duplicate_of, error FROM doc_enrichment')
        have = {r['article_id']: dict(r) for r in cur.fetchall()}
        conn.close()
        rows = sorted(kobo_sync._queue_rows(), key=lambda r: r.get('created_at') or '')
        for row in rows:
            meta, _, _ = kobo_sync._doc(row)
            h = have.get(row['id'])
            fresh = h and h['fp'] == meta['hash']
            described = h and (h['data'] or h['duplicate_of'])
            if fresh and (described or not configured() or h['error']):
                continue
            meta, blocks, _ = kobo_sync._doc(row, need_blocks=True)
            if not blocks:
                continue
            enrich_one(row, meta, blocks)
            done += 1
            if done >= limit:
                break
        if not done:  # nothing new to describe: give older entries their question
            backfill_questions(rows)
    except Exception:
        logger.exception('enrich: run failed')
    finally:
        _lock.release()
    return done


def maybe_run_async():
    """Called on client syncs: enrich a few pending documents in the background."""
    if _db is None:
        return
    threading.Thread(target=run_pending, daemon=True, name='enrich').start()
