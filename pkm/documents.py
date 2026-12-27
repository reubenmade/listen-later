"""Documents: the existing `articles` rows, seen through one set of functions.

What this layer adds to an article row (all additive columns):

    added_by            the principal that sent it (NULL = the owner saved it)
    added_note          "why I'm sending you this", shown with it
    meta                agent metadata, a JSON object (<= 4 KB)
    reading_expires_at  when an agent-sent document leaves the reading list
                        (articles.expires_at is older and means "the public
                        HTML link stops working" — a different thing)
    kept_at             the owner engaged with it: expiry no longer applies
    expired_at          when expiry archived it (it happens once only)
    instant             1 = an *instant*: an ephemeral document an agent pushes
                        to the e-reader's own instants page (a recipe, a
                        pre-call card). Never in the reading list, the queue,
                        library search, suggestions or archive proposals. Its
                        life is reading_expires_at (default 1 day); the owner
                        extends it (1 hour / 1 day / 1 week) or keeps it
                        forever (instant_saved_at) from the device. Reading it
                        does not make it permanent: only writing on it does.

Expiry ("touch it and it stays"): an agent may send a document with an
expiry (>= 1 hour ahead, no maximum). Only that agent may later set, move or
clear it. When it passes, the document is soft-archived (restorable; its
annotations and progress stay) with a `document.expired` event addressed to
the agent. Before that, the first sign that the owner engaged cancels the
expiry for good and emits `document.kept`. Engagement is any one of:

    * an annotation of the owner's on it (highlight, note, ink, reply)
    * an explicit keep (the device's existing "keep" event)
    * finished, or progress >= ENGAGED_PCT, or >= ENGAGED_SECONDS of reading
      in recorded sessions — a brief open alone does not count. The curator's
      daily reading brief (pkm.brief) is the exception: only an annotation or
      a keep counts, since reading it is its whole purpose.
"""

import logging
import os
import secrets
import tempfile
import threading
import uuid
from datetime import timedelta

from . import audit, events, store
from .store import Forbidden, Invalid, NotFound

logger = logging.getLogger(__name__)

ENGAGED_PCT = 0.25        # a quarter of the way through
ENGAGED_SECONDS = 300     # or five minutes of active reading
MIN_TTL = timedelta(hours=1)
PUBLIC_LINK_DAYS = 36500  # articles.expires_at for documents kept in the library
KINDS = ('article', 'book')
INSTANT_TTL = timedelta(days=1)       # an instant's life when its sender gives none
# what the owner can choose at the end of an instant (device op "instant")
INSTANT_LIVES = {'hour': timedelta(hours=1), 'day': timedelta(days=1), 'week': timedelta(weeks=1)}
MAX_META = 4096

_COLS = '''id, title, author, kind, source_url, created_at, status, archived, added_by, added_note, meta,
           reading_expires_at, kept_at, expired_at, updated_at, quality_score,
           COALESCE(instant, 0) AS instant, instant_saved_at'''


def _row(cur, article_id):
    r = cur.execute(f'SELECT {_COLS} FROM articles WHERE id = ?', (article_id,)).fetchone()
    if not r:
        raise NotFound(f'no document {article_id!r}')
    return dict(r)


def _expiry_view(r):
    """The expiry an agent or device should act on: none once kept or expired."""
    if r.get('reading_expires_at') and not r.get('kept_at') and not r.get('expired_at'):
        return r['reading_expires_at']
    return None


# ------------------------------------------------------------------ reading

def _catalogue(cur, ids=None):
    out = {}
    try:
        for r in cur.execute('SELECT article_id, data FROM doc_enrichment WHERE data IS NOT NULL').fetchall():
            if ids is None or r['article_id'] in ids:
                d = store.loads(r['data'], {}) or {}
                out[r['article_id']] = {k: d.get(k) for k in ('summary', 'topics', 'doc_type', 'difficulty', 'garbled', 'question')}
    except Exception:
        pass  # table appears with enrich.init
    return out


def _cached_meta(cur, ids):
    out = {}
    for r in cur.execute('SELECT article_id, meta FROM kobo_cache').fetchall():
        if r['article_id'] in ids:
            out[r['article_id']] = store.loads(r['meta'], {}) or {}
    return out


def _progress(cur):
    return {r['article_id']: dict(r) for r in cur.execute('SELECT * FROM kobo_progress').fetchall()}


def _summary(r, cat, meta, prog):
    p = prog or {}
    m = meta or {}
    return {
        'id': r['id'], 'title': r['title'], 'author': r.get('author') or '', 'kind': r.get('kind') or 'article',
        'saved_at': r['created_at'], 'status': r.get('status') or 'ready', 'archived': bool(r.get('archived')),
        'words': m.get('words'), 'minutes': m.get('mins'), 'source': m.get('source'),
        'progress': round(p.get('pct') or 0, 3), 'finished': bool(p.get('finished')),
        'topics': (cat or {}).get('topics') or [], 'summary': (cat or {}).get('summary') or '',
        'added_by': r.get('added_by'), 'expires_at': _expiry_view(r),
        'instant': bool(r.get('instant')), 'saved_forever': bool(r.get('instant_saved_at')),
    }


def search(principal, q=None, kind=None, status=None, archived=False, added_by=None, collection=None,
           limit=25, cursor=None, instant=None):
    """Find documents. q matches title, author, catalogue summary and topics
    (every word must match). status: unread | reading | finished. Instants
    are left out unless instant is true (only instants) or "any" (both)."""
    principal.need('read')
    try:
        limit = max(1, min(int(limit or 25), 100))
        offset = max(0, int(cursor or 0))
    except (TypeError, ValueError):
        raise Invalid('limit and cursor must be integers')
    where = ["(a.status IS NULL OR a.status IN ('ready', 'pending'))"]
    args = []
    if archived is not None and archived != 'any':
        where.append('COALESCE(a.archived, 0) = ?')
        args.append(1 if archived in (True, 'true', '1', 1) else 0)
    if instant in (True, 'true', '1', 1):
        where.append('COALESCE(a.instant, 0) = 1')
    elif instant != 'any':
        where.append('COALESCE(a.instant, 0) = 0')
    if kind:
        where.append("COALESCE(a.kind, 'article') = ?")
        args.append(kind)
    if added_by:
        if added_by in ('user', 'me', 'owner'):
            where.append("(a.added_by IS NULL OR a.added_by = 'user')")
        else:
            where.append('a.added_by = ?')
            args.append(added_by)
    if collection:
        where.append('a.id IN (SELECT article_id FROM collection_items WHERE collection_id = ?)')
        args.append(collection)
    if status == 'finished':
        where.append('COALESCE(p.finished, 0) = 1')
    elif status == 'reading':
        where.append('COALESCE(p.finished, 0) = 0 AND COALESCE(p.pct, 0) > 0')
    elif status == 'unread':
        where.append('COALESCE(p.finished, 0) = 0 AND COALESCE(p.pct, 0) = 0')
    elif status:
        raise Invalid('status must be unread, reading or finished')
    for term in (q or '').split()[:8]:
        like = f'%{term.lower()}%'
        where.append('(lower(a.title) LIKE ? OR lower(COALESCE(a.author, \'\')) LIKE ? OR lower(COALESCE(e.data, \'\')) LIKE ?)')
        args += [like, like, like]
    sql = f'''SELECT a.id FROM articles a LEFT JOIN kobo_progress p ON p.article_id = a.id
              LEFT JOIN doc_enrichment e ON e.article_id = a.id
              WHERE {' AND '.join(where)} ORDER BY a.created_at DESC, a.id LIMIT ? OFFSET ?'''
    with store.read() as cur:
        ids = [r['id'] for r in cur.execute(sql, args + [limit + 1, offset]).fetchall()]
        more = len(ids) > limit
        ids = ids[:limit]
        rows = {i: _row(cur, i) for i in ids}
        cat = _catalogue(cur, set(ids))
        meta = _cached_meta(cur, set(ids))
        prog = _progress(cur)
    docs = [_summary(rows[i], cat.get(i), meta.get(i), prog.get(i)) for i in ids]
    return {'documents': docs, 'next_cursor': str(offset + limit) if more else None}


def engagement_facts(cur, article_id):
    p = cur.execute('SELECT pct, finished FROM kobo_progress WHERE article_id = ?', (article_id,)).fetchone()
    secs = 0
    opens = 0
    keep = False
    finished_ev = False
    for r in cur.execute('SELECT type, data FROM kobo_events WHERE article_id = ?', (article_id,)).fetchall():
        if r['type'] == 'session':
            try:
                secs += int((store.loads(r['data'], {}) or {}).get('seconds') or 0)
            except (TypeError, ValueError):
                pass
        elif r['type'] == 'open':
            opens += 1
        elif r['type'] == 'keep':
            keep = True
        elif r['type'] == 'finish':
            finished_ev = True
    ann = cur.execute('''SELECT COUNT(*) FROM kobo_annotations WHERE article_id = ? AND deleted = 0
                         AND (author IS NULL OR author = 'user')''', (article_id,)).fetchone()[0]
    return {'progress': round((p['pct'] if p else 0) or 0, 3), 'finished': bool(p and p['finished']) or finished_ev,
            'active_seconds': secs, 'opens': opens, 'kept_by_owner': keep, 'owner_annotations': ann}


def engaged(cur, article_id):
    """The reason the owner counts as engaged with a document, or None."""
    f = engagement_facts(cur, article_id)
    if f['owner_annotations']:
        return 'annotated'
    if f['kept_by_owner']:
        return 'kept'
    from . import brief
    r = cur.execute('SELECT meta, instant FROM articles WHERE id = ?', (article_id,)).fetchone()
    if r and (brief.is_brief(r['meta']) or r['instant']):
        # a daily brief is meant to be read and let go: only writing on it keeps it.
        # So is an instant (a recipe, a card for a call): opening it and reading it
        # to the end must not make it permanent; the owner says "forever" explicitly.
        return None
    if f['finished']:
        return 'finished'
    if f['progress'] >= ENGAGED_PCT:
        return 'read'
    if f['active_seconds'] >= ENGAGED_SECONDS:
        return 'read'
    return None


DIVIDER_BLOCKS = 3   # a heading followed this soon by another is a divider ("PART II")


def readable_chapters(toc, total=None):
    """The toc without dividers: an entry the next heading follows within
    DIVIDER_BLOCKS blocks (a part title over its first chapter's title)."""
    out = []
    for i, t in enumerate(toc):
        nxt = toc[i + 1]['block'] if i + 1 < len(toc) else total
        if nxt is not None and nxt - t['block'] <= DIVIDER_BLOCKS:
            continue
        out.append(t)
    return out


def get(principal, article_id):
    principal.need('read')
    with store.read() as cur:
        r = _row(cur, article_id)
        cat = _catalogue(cur, {article_id}).get(article_id) or {}
        meta = _cached_meta(cur, {article_id}).get(article_id) or {}
        facts = engagement_facts(cur, article_id)
        cols = [x['collection_id'] for x in cur.execute(
            '''SELECT i.collection_id FROM collection_items i JOIN collections c ON c.id = i.collection_id
               WHERE i.article_id = ? AND c.deleted_at IS NULL''', (article_id,)).fetchall()]
        n_ann = cur.execute('SELECT COUNT(*) FROM kobo_annotations WHERE article_id = ? AND deleted = 0',
                            (article_id,)).fetchone()[0]
        from . import device
        reflection = device.reflections(cur, article_id).get(article_id)
        pos = cur.execute('SELECT block FROM kobo_progress WHERE article_id = ?', (article_id,)).fetchone()
    # where the owner is, in block numbers (what the toc, document_text and
    # cards address), so an agent need not estimate it from progress
    toc = meta.get('toc') or []
    try:
        total = len(blocks_of(article_id))
    except Exception:
        total = None
    cb = pos['block'] if pos and pos['block'] is not None else None
    if cb is not None and total:
        cb = max(0, min(int(cb), total - 1))
    facts['current_block'] = cb
    facts['total_blocks'] = total
    chapters = readable_chapters(toc, total)
    here = [t for t in chapters if cb is not None and t['block'] <= cb]
    ch = here[-1] if here else None
    # the device keeps the block at the top of the page: sitting on a
    # chapter's heading means it has not been started, so it is the next one
    started = bool(ch) and cb > ch['block']
    facts['chapter'] = ch
    facts['chapter_started'] = started
    if ch and not started:
        facts['next_chapter'] = ch
    else:
        ahead = [t for t in chapters if t['block'] > (cb if cb is not None else -1)]
        facts['next_chapter'] = ahead[0] if ahead else None
    return {
        # what the owner left on finishing it: rating, an answer, what it connects to
        'reflection': reflection,
        'id': r['id'], 'title': r['title'], 'author': r.get('author') or '', 'kind': r.get('kind') or 'article',
        'source_url': r.get('source_url'), 'saved_at': r['created_at'], 'status': r.get('status') or 'ready',
        'archived': bool(r.get('archived')), 'words': meta.get('words'), 'minutes': meta.get('mins'),
        'toc': meta.get('toc') or [], 'catalogue': cat or None, 'engagement': facts,
        'added_by': r.get('added_by'), 'added_note': r.get('added_note'), 'meta': store.loads(r.get('meta'), {}) or {},
        'expires_at': _expiry_view(r), 'kept_at': r.get('kept_at'), 'expired_at': r.get('expired_at'),
        'instant': bool(r.get('instant')), 'saved_forever': bool(r.get('instant_saved_at')),
        'collections': cols, 'annotations': n_ann,
    }


def blocks_of(article_id):
    """The device's paragraph blocks for a document (parsed and cached by
    kobo_sync). Call outside any write transaction: it may write the cache."""
    import kobo_sync
    row = kobo_sync._row(article_id)
    if not row:
        raise NotFound(f'no document {article_id!r}')
    _, blocks, _ = kobo_sync._doc(row, need_blocks=True)
    return blocks


def text(principal, article_id, from_block=0, max_chars=20000):
    """The document as numbered blocks: "[12] text". Block numbers are what
    annotations and positions address."""
    principal.need('read')
    try:
        from_block = max(0, int(from_block or 0))
        max_chars = max(1000, min(int(max_chars or 20000), 100000))
    except (TypeError, ValueError):
        raise Invalid('from_block and max_chars must be integers')
    blocks = blocks_of(article_id)
    out, used, last = [], 0, from_block - 1
    for i in range(from_block, len(blocks)):
        b = blocks[i]
        if b['t'] == 'img':
            line = f'[{i}] (figure{": " + b["text"] if b.get("text") else ""})'
        else:
            prefix = {'h': '#' * min(b.get('level', 2), 3) + ' ', 'li': '- ', 'quote': '> '}.get(b['t'], '')
            line = f'[{i}] {prefix}{b["text"]}'
        if out and used + len(line) > max_chars:
            break
        out.append(line)
        used += len(line) + 2
        last = i
    nxt = last + 1 if last + 1 < len(blocks) else None
    return {'id': article_id, 'blocks': len(blocks), 'from_block': from_block, 'next_block': nxt,
            'text': '\n\n'.join(out)}


# ------------------------------------------------------------------ writing

def _expiry_arg(expires_at=None, ttl=None, now=None):
    if expires_at not in (None, '') and ttl not in (None, ''):
        raise Invalid('give expires_at or ttl, not both')
    now = now or store.now_dt()
    if ttl not in (None, ''):
        delta = store.parse_duration(ttl)
        if delta < MIN_TTL:
            raise Invalid('the shortest expiry is 1 hour')
        return store.iso(now + delta)
    if expires_at not in (None, ''):
        at = store.parse_time(expires_at, 'expires_at')
        if at < store.iso(now + MIN_TTL):
            raise Invalid('expires_at must be at least 1 hour from now')
        return at
    return None


def _meta_arg(meta):
    if meta is None:
        return None
    if not isinstance(meta, dict):
        raise Invalid('meta must be a JSON object')
    s = store.dumps(meta)
    if len(s) > MAX_META:
        raise Invalid(f'meta is {len(s)} bytes; the limit is {MAX_META}')
    return meta


def _duplicate(cur, source_url=None, text_hash=None):
    if source_url:
        r = cur.execute('''SELECT id FROM articles WHERE source_url = ? AND COALESCE(archived, 0) = 0
                           AND COALESCE(instant, 0) = 0
                           AND (status IS NULL OR status IN ('ready', 'pending')) ORDER BY created_at LIMIT 1''',
                        (source_url,)).fetchone()
        if r:
            return r['id']
    if text_hash:
        r = cur.execute('''SELECT e.article_id FROM doc_enrichment e JOIN articles a ON a.id = e.article_id
                           WHERE e.text_hash = ? AND e.duplicate_of IS NULL AND COALESCE(a.archived, 0) = 0
                           AND COALESCE(a.instant, 0) = 0
                           ORDER BY a.created_at LIMIT 1''', (text_hash,)).fetchone()
        if r:
            return r['article_id']
    return None


def add(principal, url=None, text=None, markdown=None, file_base64=None, filename=None, title=None, author=None,
        kind=None, note=None, expires_at=None, ttl=None, meta=None, media_gate=False, instant=False):
    """Add a document. Exactly one of url, text, markdown or file_base64.
    instant: an ephemeral document for the e-reader's instants page; it lives
    for ttl / expires_at, or one day when neither is given."""
    principal.need('documents:write')
    given = [k for k, v in (('url', url), ('text', text), ('markdown', markdown), ('file_base64', file_base64)) if v]
    if len(given) != 1:
        raise Invalid('give exactly one of url, text, markdown or file_base64')
    title = store.text_arg(title, 'title', 300)
    author = store.text_arg(author, 'author', 200)
    note = store.text_arg(note, 'note', 500)
    meta = _meta_arg(meta)
    if kind is not None and kind not in KINDS:
        raise Invalid(f'kind must be one of {", ".join(KINDS)}')
    if instant not in (None, True, False):
        raise Invalid('instant must be true or false')
    instant = bool(instant)
    expiry = _expiry_arg(expires_at, ttl)
    if instant and not expiry:
        expiry = store.iso(store.now_dt() + INSTANT_TTL)

    from . import ingest, xposts
    source_url, html, pdf_bytes, book = None, None, None, False
    if text or markdown:
        body = text or markdown
        if len(body) > ingest.MAX_TEXT:
            raise Invalid(f'the text is longer than {ingest.MAX_TEXT} characters')
        if markdown:
            title = title or ingest.first_heading(markdown)
        if not title:
            first = next((ln.strip() for ln in body.splitlines() if ln.strip()), 'Untitled')
            title = (first.lstrip('# ')[:80]).strip() or 'Untitled'
        html = ingest.markdown_to_html(markdown) if markdown else ingest.text_to_html(text)
    else:
        if url:
            if not isinstance(url, str) or not url.startswith(('http://', 'https://')) or len(url) > 2000:
                raise Invalid('url must be an http(s) URL')
            url = source_url = xposts.canonical(url)
            with store.read() as cur:
                dup = None if instant else _duplicate(cur, source_url=url)   # an instant is its own thing
            if dup:
                return _duplicate_result(dup)
            if xposts.post_id(url):
                what = 'x'
            else:
                final, ctype, data = ingest.safe_get(url, refuse_media=True) if media_gate else ingest.safe_get(url)
                what = ingest.guess_kind(final, ctype, data)
            import formats
            if what == 'html' and formats.kind_of(data, final.split('?')[0]) in ('mobi', 'fb2', 'docx', 'odt', 'rtf'):
                what, filename = 'file', final.split('?')[0]     # a link straight to a book or document file
        else:
            import base64
            try:
                data = base64.b64decode(file_base64, validate=False)
            except Exception:
                raise Invalid('file_base64 is not base64')
            if not data:
                raise Invalid('the file is empty')
            import formats
            what = formats.kind_of(data, filename or '')
            if what not in ('pdf', 'epub'):
                what = 'file'                                    # every other kind: formats.py reads it or says why not
        if what == 'x':
            post = xposts.read(url)
            if media_gate and post['video']:
                raise ingest.NotText(f'{url} is a video')
            html, title, author = post['html'], title or post['title'], author or post['author']
        elif what == 'pdf':
            pdf_bytes = data
            title = title or (os.path.splitext(os.path.basename(filename or ''))[0].replace('_', ' ').replace('-', ' ')
                              if filename else None)
        elif what == 'epub':
            import epub_import
            try:
                t, a, html = epub_import.epub_to_html(data)
            except Exception as e:
                raise Invalid(f'not a readable EPUB: {e}')
            title, author, book = title or t, author or a, True
        elif what == 'file':
            try:
                out = formats.to_html(data, filename or '')
            except formats.Unreadable as e:
                raise Invalid(str(e))
            html, book = out['html'], out['book']
            title, author = title or out['title'], author or out['author']
        else:
            t, html = ingest.extract_page(data, url)
            if media_gate and ingest.looks_like_media(data, html):
                raise ingest.NotText(f'{url} is a page around audio or video')
            title = title or t or url
    kind = kind or ('book' if book else 'article')

    blocks, th = None, None
    if html is not None:
        import kobo_sync
        import enrich
        blocks, _ = kobo_sync.html_to_blocks(html, title or '', source_url)
        if not any(b['t'] != 'img' for b in blocks):
            raise Invalid('no readable text in what was sent')
        th = enrich._text_hash(blocks)
        with store.read() as cur:
            dup = None if instant else _duplicate(cur, text_hash=th)
        if dup:
            return _duplicate_result(dup)

    article_id = str(uuid.uuid4())
    now = store.now()
    with store.tx() as cur:
        cur.execute('''INSERT INTO articles (id, title, html, expires_at, source_url, status, kind, author, archived,
                                             added_by, added_note, meta, reading_expires_at, updated_at, instant)
                       VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?)''',
                    (article_id, title or 'Untitled', html or '', store.iso(store.now_dt() + timedelta(days=PUBLIC_LINK_DAYS)),
                     source_url, 'pending' if pdf_bytes else 'ready', kind, author or '', principal.id, note,
                     store.dumps(meta), expiry, now, 1 if instant else 0))
        after = {'title': title, 'kind': kind, 'source_url': source_url, 'expires_at': expiry, 'note': note}
        if instant:
            after['instant'] = True
        if blocks and th and not instant:
            # so a second copy sent before cataloguing runs is still recognised
            # (enrich.py fills in the rest of the row later; fp NULL = not done)
            cur.execute('''INSERT OR IGNORE INTO doc_enrichment (article_id, fp, text_hash, created_at)
                           VALUES (?, NULL, ?, ?)''', (article_id, th, now))
        ev = events.emit(cur, 'document.added', principal.id, article_id=article_id, subject=f'document:{article_id}',
                         audience=principal.id, data=after)
        audit.record(cur, principal, 'document.add', 'document', article_id, None, after, ev)
    if pdf_bytes:
        threading.Thread(target=_convert_pdf, args=(article_id, pdf_bytes, title), daemon=True,
                         name='pkm-pdf').start()
    words = sum(len(b['text'].split()) for b in blocks if b['t'] != 'img') if blocks else None
    return {'id': article_id, 'status': 'pending' if pdf_bytes else 'ready', 'title': title or 'Untitled',
            'kind': kind, 'words': words, 'blocks': len(blocks) if blocks else None, 'added_by': principal.id,
            'expires_at': expiry, 'duplicate_of': None, **({'instant': True} if instant else {})}


def add_reactive(principal, spec, images=None, note=None, expires_at=None, ttl=None, meta=None):
    """Send the owner a reactive instant (pkm.reactive): an instant whose body
    is a spec the e-reader draws natively. The document row carries the spec's
    plain-text fallback, one paragraph per block, so everything that reads
    documents (old device builds, ink, highlights, notes back) keeps working."""
    from . import reactive
    principal.need('documents:write')
    note = store.text_arg(note, 'note', 500)
    meta = _meta_arg(meta)
    spec = reactive.validate_spec(spec)
    dropped = spec.pop('_dropped', None)
    imgs = reactive.prepare_images(images, spec)
    expiry = _expiry_arg(expires_at, ttl) or store.iso(store.now_dt() + INSTANT_TTL)
    html = reactive.fallback_html(spec)
    import kobo_sync
    blocks, _ = kobo_sync.html_to_blocks(html, spec['title'], None)
    if len(blocks) != len(spec['blocks']):   # the one-paragraph-per-block promise
        raise Invalid(f'internal: the fallback text made {len(blocks)} paragraphs for {len(spec["blocks"])} blocks')
    article_id = str(uuid.uuid4())
    now = store.now()
    with store.tx() as cur:
        cur.execute('''INSERT INTO articles (id, title, html, expires_at, source_url, status, kind, author, archived,
                                             added_by, added_note, meta, reading_expires_at, updated_at, instant)
                       VALUES (?, ?, ?, ?, NULL, 'ready', 'article', '', 0, ?, ?, ?, ?, ?, 1)''',
                    (article_id, spec['title'], html, store.iso(store.now_dt() + timedelta(days=PUBLIC_LINK_DAYS)),
                     principal.id, note, store.dumps(meta), expiry, now))
        reactive.store_new(cur, article_id, spec, imgs)
        after = {'title': spec['title'], 'instant': True, 'reactive': True, 'expires_at': expiry, 'note': note,
                 'blocks': len(spec['blocks']), 'images': len(imgs)}
        ev = events.emit(cur, 'document.added', principal.id, article_id=article_id, subject=f'document:{article_id}',
                         audience=principal.id, data=after)
        audit.record(cur, principal, 'document.add_reactive', 'document', article_id, None, after, ev)
    return {'id': article_id, 'status': 'ready', 'title': spec['title'], 'instant': True, 'reactive': True,
            'blocks': len(spec['blocks']), 'vars': len(spec['vars']), 'calcs': len(spec['calcs']), 'images': len(imgs),
            'added_by': principal.id, 'expires_at': expiry,
            'fallback': 'plain text, one paragraph per block (what an old e-reader build shows)',
            **({'notes': [dropped]} if dropped else {})}


def reactive_state(principal, article_id):
    """The owner's current inputs to a reactive instant you sent (or any, for
    the owner), computed values included."""
    from . import reactive
    principal.need('read')
    with store.read() as cur:
        r = cur.execute('SELECT added_by, instant FROM articles WHERE id = ?', (article_id,)).fetchone()
        if not r or not reactive.load(cur, article_id):
            raise NotFound(f'no reactive instant {article_id!r}')
        if not principal.is_owner and r['added_by'] != principal.id:
            raise Forbidden('you can read the state of reactive instants you sent')
        return reactive.read_state(cur, article_id)


def _duplicate_result(existing):
    with store.read() as cur:
        r = _row(cur, existing)
    return {'id': existing, 'status': r.get('status') or 'ready', 'title': r['title'], 'kind': r.get('kind'),
            'added_by': r.get('added_by'), 'expires_at': _expiry_view(r), 'duplicate_of': existing,
            'note': 'already in the library; nothing was added'}


def _convert_pdf(article_id, pdf_bytes, title):
    """The upload pipeline (pdf_converter: layout, Calibre, pdftotext), run in
    the background like POST /api/articles/pdf."""
    from config import Config
    from pathlib import Path
    try:
        from pdf_converter import extract_pdf_title, pdf_to_article_html
        import json as _json
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, 'document.pdf')
            with open(path, 'wb') as f:
                f.write(pdf_bytes)
            title = title or extract_pdf_title(path) or 'Document'
            html, meta = pdf_to_article_html(path, title)
        stored = None
        try:
            Path(Config.PDF_DIR).mkdir(parents=True, exist_ok=True)
            (Path(Config.PDF_DIR) / f'{article_id}.pdf').write_bytes(pdf_bytes)
            stored = f'{article_id}.pdf'
        except Exception as e:
            logger.warning(f'pkm: could not keep source PDF for {article_id}: {e}')
        store.db().update_article(article_id, title=title, html=html, status='ready', quality_score=meta['score'],
                                  quality_issues=_json.dumps(meta['issues']), conversion_method=meta['method'],
                                  source_pages=meta.get('pages'), pdf_path=stored,
                                  agent_token=secrets.token_urlsafe(24))
        logger.info(f'pkm: converted agent PDF {article_id} ({meta["score"]}/100 via {meta["method"]})')
    except Exception as e:
        logger.error(f'pkm: PDF conversion failed for {article_id}: {e}')
        store.db().update_article(article_id, status='failed', error_message=str(e)[:500])


_EDITABLE = ('title', 'author', 'meta', 'added_note')


def update(principal, article_id, title=None, author=None, meta=None, note=None):
    """Change a document's title, author, agent metadata (merged; a key set to
    null is removed) or the note it was sent with (sender only)."""
    principal.need('documents:write')
    title = store.text_arg(title, 'title', 300)
    author = store.text_arg(author, 'author', 200)
    note = store.text_arg(note, 'note', 500)
    meta = _meta_arg(meta)
    with store.tx() as cur:
        r = _row(cur, article_id)
        before = {k: r.get(k) for k in _EDITABLE}
        changes = {}
        if title:
            changes['title'] = title
        if author is not None:
            changes['author'] = author
        if note is not None:
            if r.get('added_by') != principal.id:
                raise Forbidden('only the agent that sent a document can change its note')
            changes['added_note'] = note
        if meta is not None:
            merged = dict(store.loads(r.get('meta'), {}) or {})
            for k, v in meta.items():
                if v is None:
                    merged.pop(k, None)
                else:
                    merged[k] = v
            _meta_arg(merged)
            changes['meta'] = store.dumps(merged)
        if not changes:
            raise Invalid('nothing to change (title, author, meta or note)')
        sets = ', '.join(f'{k} = ?' for k in changes)
        cur.execute(f'UPDATE articles SET {sets}, updated_at = ? WHERE id = ?',
                    list(changes.values()) + [store.now(), article_id])
        after = {k: changes.get(k, before[k]) for k in _EDITABLE}
        ev = events.emit(cur, 'document.updated', principal.id, article_id=article_id,
                         subject=f'document:{article_id}', data={k: v for k, v in changes.items() if k != 'meta'})
        audit.record(cur, principal, 'document.update', 'document', article_id, before, after, ev)
    return get(principal, article_id) if 'read' in principal.scopes else {'id': article_id, **changes}


def set_expiry(principal, article_id, expires_at=None, ttl=None, clear=False):
    """Set, move or clear the expiry of a document this agent sent."""
    principal.need('documents:write')
    new = None if clear else _expiry_arg(expires_at, ttl)
    if not clear and new is None:
        raise Invalid('give expires_at or ttl, or clear: true')
    with store.tx() as cur:
        r = _row(cur, article_id)
        if r.get('added_by') != principal.id:
            raise Forbidden('only the agent that sent a document can change its expiry')
        if r.get('instant_saved_at'):
            raise Forbidden('the owner saved this instant forever; it is theirs now')
        if r.get('instant') and clear:
            raise Invalid('an instant always has an expiry; move it with ttl or expires_at')
        if r.get('kept_at'):
            raise Forbidden('the owner has engaged with this document; it is permanent now')
        if r.get('expired_at'):
            raise Forbidden('this document has already expired; only the owner can bring it back')
        before = {'reading_expires_at': r.get('reading_expires_at')}
        cur.execute('UPDATE articles SET reading_expires_at = ?, updated_at = ? WHERE id = ?',
                    (new, store.now(), article_id))
        ev = events.emit(cur, 'document.expiry_set', principal.id, article_id=article_id,
                         subject=f'document:{article_id}', audience=principal.id, data={'expires_at': new})
        audit.record(cur, principal, 'document.expiry', 'document', article_id, before, {'reading_expires_at': new}, ev)
    return {'id': article_id, 'expires_at': new}


def keep(cur, article_id, reason, actor='user'):
    """The owner engaged: expiry no longer applies (idempotent)."""
    r = cur.execute('SELECT added_by, reading_expires_at, kept_at, expired_at FROM articles WHERE id = ?',
                    (article_id,)).fetchone()
    if not r or r['kept_at'] or not r['reading_expires_at'] or r['expired_at']:
        return False
    cur.execute('UPDATE articles SET kept_at = ?, updated_at = ? WHERE id = ?', (store.now(), store.now(), article_id))
    events.emit(cur, 'document.kept', actor, article_id=article_id, subject=f'document:{article_id}',
                audience=r['added_by'], data={'reason': reason, 'was_expiring_at': r['reading_expires_at']})
    return True


def instant_life(cur, article_id, life, actor='user', device=None):
    """The owner's choice at the end of an instant (the device's "instant" op):
    life = hour | day | week (it expires that long from now), forever (kept on
    the instants page for good), or archive (gone now). Raises ValueError for
    a document that is not an instant or a life that is not one of those, so a
    bad op is parked on the device instead of retried. Returns what happened."""
    r = cur.execute('''SELECT added_by, instant, archived, reading_expires_at, instant_saved_at FROM articles
                       WHERE id = ?''', (article_id,)).fetchone()
    if not r:
        raise ValueError(f'no document {article_id!r}')
    if not r['instant']:
        raise ValueError('not an instant')
    now, agent = store.now(), r['added_by']
    subject = f'document:{article_id}'
    if life == 'archive':
        cur.execute('UPDATE articles SET archived = 1, updated_at = ? WHERE id = ?', (now, article_id))
        events.emit(cur, 'instant.archived', actor, article_id=article_id, subject=subject, audience=agent,
                    data={'device': device})
        return {'life': 'archive'}
    if life == 'forever':
        # no expiry any more; kept_at stops the sweep exactly as it does for any kept document
        cur.execute('''UPDATE articles SET reading_expires_at = NULL, instant_saved_at = ?, kept_at = COALESCE(kept_at, ?),
                       archived = 0, updated_at = ? WHERE id = ?''', (now, now, now, article_id))
        events.emit(cur, 'instant.saved', actor, article_id=article_id, subject=subject, audience=agent,
                    data={'device': device, 'was_expiring_at': r['reading_expires_at']})
        return {'life': 'forever'}
    if life not in INSTANT_LIVES:
        raise ValueError(f'instant life must be hour, day, week, forever or archive, not {life!r}')
    at = store.iso(store.now_dt() + INSTANT_LIVES[life])
    # a fresh expiry replaces "forever" too (the owner changed their mind); kept_at goes so
    # the sweep applies again. Reading never keeps an instant, writing on it still does.
    cur.execute('''UPDATE articles SET reading_expires_at = ?, instant_saved_at = NULL, kept_at = NULL,
                   expired_at = NULL, archived = 0, updated_at = ? WHERE id = ?''', (at, now, article_id))
    events.emit(cur, 'instant.extended', actor, article_id=article_id, subject=subject, audience=agent,
                data={'device': device, 'life': life, 'expires_at': at, 'was_expiring_at': r['reading_expires_at']})
    return {'life': life, 'expires_at': at}


def check_engagement(cur, article_ids):
    """After device activity: documents still set to expire that the owner
    has now engaged with become permanent."""
    kept = []
    for aid in set(a for a in article_ids if a):
        r = cur.execute('SELECT reading_expires_at, kept_at, expired_at FROM articles WHERE id = ?', (aid,)).fetchone()
        if r and r['reading_expires_at'] and not r['kept_at'] and not r['expired_at']:
            why = engaged(cur, aid)
            if why and keep(cur, aid, why):
                kept.append(aid)
    return kept


def expire_due(now=None):
    """Archive agent-sent documents whose expiry has passed and that the owner
    has not engaged with. Idempotent; cheap when nothing is due. Runs at
    device sync and from cleanup.py."""
    now = now or store.now()
    with store.read() as cur:
        due = [r['id'] for r in cur.execute(
            '''SELECT id FROM articles WHERE reading_expires_at IS NOT NULL AND reading_expires_at <= ?
               AND kept_at IS NULL AND expired_at IS NULL AND COALESCE(archived, 0) = 0''', (now,)).fetchall()]
    if not due:
        return {'expired': [], 'kept': []}
    from . import principals
    expired, kept = [], []
    with store.tx() as cur:
        for aid in due:
            r = cur.execute('''SELECT added_by, reading_expires_at, kept_at, expired_at, archived FROM articles
                               WHERE id = ?''', (aid,)).fetchone()
            if not r or r['kept_at'] or r['expired_at'] or r['archived']:
                continue
            why = engaged(cur, aid)
            if why:
                keep(cur, aid, why)
                kept.append(aid)
                continue
            cur.execute('UPDATE articles SET archived = 1, expired_at = ?, updated_at = ? WHERE id = ?',
                        (now, now, aid))
            agent = r['added_by']
            ev = events.emit(cur, 'document.expired', agent, article_id=aid, subject=f'document:{aid}',
                             audience=agent, data={'expires_at': r['reading_expires_at']})
            try:
                p = principals.get(agent, 'system')
            except NotFound:
                p = principals.system()
            p.via = 'system'
            audit.record(cur, p, 'document.expire', 'document', aid, {'archived': 0}, {'archived': 1, 'expired_at': now}, ev)
            expired.append(aid)
    if expired or kept:
        logger.info(f'pkm: expiry: {len(expired)} archived, {len(kept)} kept')
    return {'expired': expired, 'kept': kept}


def restore(principal, article_id):
    """The owner brings back an archived document (an expired one becomes permanent)."""
    if not principal.is_owner:
        raise Forbidden('only the owner can restore a document')
    with store.tx() as cur:
        _restore(cur, article_id, principal.id)
    return {'id': article_id, 'archived': False}


def _restore(cur, article_id, actor):
    r = _row(cur, article_id)
    cur.execute('UPDATE articles SET archived = 0, kept_at = COALESCE(kept_at, ?), updated_at = ? WHERE id = ?',
                (store.now() if r.get('reading_expires_at') else None, store.now(), article_id))
    events.emit(cur, 'document.restored', actor, article_id=article_id, subject=f'document:{article_id}',
                audience=r.get('added_by'))


# ------------------------------------------------------------------ undo

@audit.undoable('document.add')
def _undo_add(cur, entry):
    aid = entry['target_id']
    cur.execute('UPDATE articles SET archived = 1, updated_at = ? WHERE id = ?', (store.now(), aid))
    events.emit(cur, 'document.archived', 'user', article_id=aid, subject=f'document:{aid}',
                audience=entry['actor'], data={'by': 'undo'})
    return {'archived': aid}


@audit.undoable('document.update')
def _undo_update(cur, entry):
    b = entry['before'] or {}
    cur.execute('UPDATE articles SET title = ?, author = ?, meta = ?, added_note = ?, updated_at = ? WHERE id = ?',
                (b.get('title'), b.get('author'), b.get('meta'), b.get('added_note'), store.now(), entry['target_id']))
    return {'restored': list(b)}


@audit.undoable('document.expiry')
def _undo_expiry(cur, entry):
    cur.execute('UPDATE articles SET reading_expires_at = ? WHERE id = ?',
                ((entry['before'] or {}).get('reading_expires_at'), entry['target_id']))
    return {}


@audit.undoable('document.expire')
def _undo_expire(cur, entry):
    _restore(cur, entry['target_id'], 'user')
    return {'restored': entry['target_id']}
