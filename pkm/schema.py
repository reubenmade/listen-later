"""Migrations. Additive only, idempotent, safe to run at every start by every
process at once (two gunicorn workers start together):

  * new tables are CREATE TABLE IF NOT EXISTS
  * new columns are ALTER TABLE ADD COLUMN, a duplicate-column error ignored
  * one-time imports of older data are written so that running them again is
    a no-op (INSERT OR IGNORE against a unique key, or "only if nothing of
    that kind exists yet"), inside BEGIN IMMEDIATE so two processes serialise

Nothing is dropped, renamed or rewritten. The old tables (curator_threads,
curator_state, agent_suggestions, kobo_events) keep being written, so rolling
the code back to before this layer loses nothing.
"""

import logging
import sqlite3

from . import store

logger = logging.getLogger(__name__)

SCHEMA_VERSION = 2  # what /api/kobo/sync reports as "schema" (1 = before this layer)

TABLES = [
    # what agents say about this interface itself (pkm/feedback.py)
    '''CREATE TABLE IF NOT EXISTS agent_feedback (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        agent TEXT NOT NULL, via TEXT, kind TEXT NOT NULL, tool TEXT,
        message TEXT NOT NULL, detail TEXT, created_at TEXT, resolved_at TEXT)''',
    # every principal that can act: the owner, the device, built-in and
    # external agents. Tokens are stored only as sha256 hashes.
    '''CREATE TABLE IF NOT EXISTS agents (
        id TEXT PRIMARY KEY,
        name TEXT NOT NULL,
        kind TEXT NOT NULL,            -- builtin | token | oauth
        token_hash TEXT,
        token_hint TEXT,               -- last 4 characters, to tell tokens apart
        scopes TEXT NOT NULL DEFAULT '',
        client_id TEXT,                -- oauth: the client it was authorised for
        meta TEXT,
        created_at TEXT,
        last_seen_at TEXT,
        revoked_at TEXT)''',
    'CREATE UNIQUE INDEX IF NOT EXISTS idx_agents_token ON agents(token_hash) WHERE token_hash IS NOT NULL',
    '''CREATE TABLE IF NOT EXISTS oauth_clients (
        client_id TEXT PRIMARY KEY,
        name TEXT,
        kind TEXT,                     -- dcr | cimd
        redirect_uris TEXT NOT NULL,   -- JSON list
        meta TEXT,
        agent_id TEXT,                 -- set at first consent
        created_at TEXT,
        fetched_at TEXT)''',
    '''CREATE TABLE IF NOT EXISTS oauth_codes (
        code_hash TEXT PRIMARY KEY,
        client_id TEXT, agent_id TEXT, redirect_uri TEXT, challenge TEXT,
        scopes TEXT, resource TEXT, expires_at TEXT, used_at TEXT)''',
    '''CREATE TABLE IF NOT EXISTS oauth_tokens (
        token_hash TEXT PRIMARY KEY,
        kind TEXT NOT NULL,            -- access | refresh
        agent_id TEXT, client_id TEXT, scopes TEXT, resource TEXT,
        family TEXT,                   -- refresh rotation chain; reuse revokes the family
        created_at TEXT, expires_at TEXT, revoked_at TEXT, used_at TEXT)''',
    'CREATE INDEX IF NOT EXISTS idx_oauth_tokens_agent ON oauth_tokens(agent_id)',
    # the one append-only log agents poll; id is the cursor
    '''CREATE TABLE IF NOT EXISTS events (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        ts TEXT NOT NULL,
        kind TEXT NOT NULL,
        actor TEXT,
        article_id TEXT,
        subject TEXT,                  -- what it is about: card:<id>, annotation:<id>, collection:<id>
        audience TEXT,                 -- the agent this concerns most (card owner, document sender…)
        data TEXT,
        legacy_id INTEGER)''',         # kobo_events.id this mirrors
    'CREATE UNIQUE INDEX IF NOT EXISTS idx_events_legacy ON events(legacy_id) WHERE legacy_id IS NOT NULL',
    'CREATE INDEX IF NOT EXISTS idx_events_kind ON events(kind)',
    'CREATE INDEX IF NOT EXISTS idx_events_audience ON events(audience, id)',
    '''CREATE TABLE IF NOT EXISTS audit (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        ts TEXT NOT NULL,
        actor TEXT NOT NULL,
        via TEXT,                      -- rest | mcp | legacy | internal | system
        action TEXT NOT NULL,          -- the tool / service function
        target_type TEXT, target_id TEXT,
        before TEXT, after TEXT,
        event_id INTEGER,
        undone_at TEXT, undone_by TEXT)''',
    'CREATE INDEX IF NOT EXISTS idx_audit_actor ON audit(actor, id)',
    '''CREATE TABLE IF NOT EXISTS collections (
        id TEXT PRIMARY KEY,
        name TEXT NOT NULL,
        description TEXT DEFAULT '',
        kind TEXT NOT NULL DEFAULT 'list',   -- thread | list | project
        owner TEXT NOT NULL,
        pinned INTEGER DEFAULT 0,
        position INTEGER DEFAULT 0,
        created_at TEXT, updated_at TEXT, deleted_at TEXT)''',
    '''CREATE TABLE IF NOT EXISTS collection_items (
        collection_id TEXT NOT NULL,
        article_id TEXT NOT NULL,
        position INTEGER DEFAULT 0,
        note TEXT DEFAULT '',
        added_by TEXT, added_at TEXT,
        PRIMARY KEY (collection_id, article_id))''',
    '''CREATE TABLE IF NOT EXISTS cards (
        id TEXT PRIMARY KEY,
        agent TEXT NOT NULL,
        key TEXT NOT NULL,
        kind TEXT NOT NULL,
        title TEXT NOT NULL,
        text TEXT NOT NULL DEFAULT '',
        body TEXT NOT NULL DEFAULT '{}',
        priority INTEGER DEFAULT 50,
        pinned INTEGER DEFAULT 0,
        not_before TEXT, expires_at TEXT,
        state TEXT NOT NULL DEFAULT 'active',   -- active | done | dismissed
        actions TEXT,
        response TEXT,                          -- what the owner did: checks, answer
        created_at TEXT, updated_at TEXT, acted_at TEXT, removed_at TEXT)''',
    'CREATE UNIQUE INDEX IF NOT EXISTS idx_cards_agent_key ON cards(agent, key)',
    '''CREATE TABLE IF NOT EXISTS archive_proposals (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        article_id TEXT NOT NULL,
        agent TEXT NOT NULL,
        reason TEXT DEFAULT '',
        position INTEGER DEFAULT 0,
        state TEXT NOT NULL DEFAULT 'open',     -- open | kept | archived | withdrawn
        created_at TEXT, resolved_at TEXT)''',
    'CREATE INDEX IF NOT EXISTS idx_proposals_state ON archive_proposals(state)',
    # reactive instants (pkm/reactive.py): the declarative spec of an instant that
    # runs natively on the e-reader, and the owner's current inputs to it. The
    # document itself (articles row) carries a plain-text fallback body.
    '''CREATE TABLE IF NOT EXISTS reactive_docs (
        article_id TEXT PRIMARY KEY,
        spec TEXT NOT NULL,
        spec_hash TEXT NOT NULL,
        state TEXT NOT NULL DEFAULT '{}',      -- {"vars": {name: value}} as the owner last set them
        state_ts TEXT,                         -- the device's time of that write; newest wins
        state_device TEXT,
        state_rev INTEGER DEFAULT 0,           -- counts accepted changes
        created_at TEXT, updated_at TEXT)''',
    # illustrations, kept out of the spec so the spec stays small to sync; fetched by id
    '''CREATE TABLE IF NOT EXISTS reactive_images (
        article_id TEXT NOT NULL,
        image_id TEXT NOT NULL,
        sha TEXT NOT NULL, mime TEXT NOT NULL, w INTEGER, h INTEGER,
        data BLOB NOT NULL,
        PRIMARY KEY (article_id, image_id))''',
]

COLUMNS = [
    # documents: who sent it and why; agent metadata; a reading-list expiry
    # (articles.expires_at already exists and means "public HTML link
    # expires" — a different thing — hence reading_expires_at)
    ('articles', 'added_by TEXT'),
    ('articles', 'added_note TEXT'),
    ('articles', 'meta TEXT'),
    ('articles', 'reading_expires_at TEXT'),
    ('articles', 'kept_at TEXT'),             # engagement made it permanent
    ('articles', 'expired_at TEXT'),          # archived by its expiry (once only)
    ('articles', 'updated_at TEXT'),
    # instants: an agent-pushed ephemeral document (a recipe, a pre-call card)
    # that lives on the device's own instants page, never in the reading list.
    # instant = 1 marks it; its life is reading_expires_at, as for any agent
    # document; instant_saved_at = the owner chose "forever" (no expiry, still
    # an instant, still off the reading list).
    ('articles', 'instant INTEGER DEFAULT 0'),
    ('articles', 'instant_saved_at TEXT'),
    ('kobo_annotations', 'author TEXT'),      # NULL = the owner
    ('kobo_annotations', 'parent_id TEXT'),
    ('cards', 'byline TEXT'),                 # the assistant that wrote it, when one connection speaks for several
    ('agent_suggestions', 'principal TEXT'),  # whose set this row belongs to
    ('doc_links', 'mode TEXT'),              # 'open': a link to read the document, not to peek (FEED-10)
]


def _ensure_base(cur):
    """Tables older modules create in their own init. Created here too (same
    definitions) so migrations do not depend on import order."""
    cur.execute('''CREATE TABLE IF NOT EXISTS agent_suggestions (
        id INTEGER PRIMARY KEY AUTOINCREMENT, article_id TEXT, rank INTEGER, reason TEXT,
        note TEXT, agent TEXT, created_at TEXT)''')
    cur.execute('''CREATE TABLE IF NOT EXISTS curator_threads (
        id TEXT PRIMARY KEY, name TEXT, summary TEXT, members TEXT, position INTEGER, updated_at TEXT)''')
    cur.execute('CREATE TABLE IF NOT EXISTS curator_state (key TEXT PRIMARY KEY, value TEXT)')
    cur.execute('''CREATE TABLE IF NOT EXISTS kobo_annotations (
        id TEXT PRIMARY KEY, kind TEXT NOT NULL, article_id TEXT, data TEXT NOT NULL, device TEXT,
        deleted INTEGER DEFAULT 0, created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
        updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)''')
    cur.execute('''CREATE TABLE IF NOT EXISTS kobo_progress (
        article_id TEXT PRIMARY KEY, block INTEGER DEFAULT 0, word INTEGER DEFAULT 0, pct REAL DEFAULT 0,
        finished INTEGER DEFAULT 0, ts TEXT, device TEXT)''')
    cur.execute('''CREATE TABLE IF NOT EXISTS kobo_events (
        id INTEGER PRIMARY KEY AUTOINCREMENT, type TEXT NOT NULL, article_id TEXT, ts TEXT, data TEXT,
        device TEXT, received_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)''')


def migrate(db):
    conn = db.get_connection()
    conn.isolation_level = None
    cur = conn.cursor()
    try:
        cur.execute('BEGIN IMMEDIATE')
        _ensure_base(cur)
        for sql in TABLES:
            cur.execute(sql)
        from . import ink
        cur.execute(ink.TABLE)
        from . import brief
        cur.execute(brief.TABLE)
        cur.execute(brief.LINKS_TABLE)
        for table, col in COLUMNS:
            try:
                cur.execute(f'ALTER TABLE {table} ADD COLUMN {col}')
            except sqlite3.OperationalError as e:
                if 'duplicate column' not in str(e):
                    raise
        cur.execute('CREATE INDEX IF NOT EXISTS idx_kobo_ann_parent ON kobo_annotations(parent_id)')
        from . import principals
        principals.ensure_builtin(cur)
        # The imports of older data are a convenience; the schema is not. A
        # surprise in old rows must not stop the whole app (the podcast
        # service included) from starting: undo just the import and carry on.
        # It is retried at the next start.
        cur.execute('SAVEPOINT legacy_import')
        try:
            _import_legacy(cur)
            cur.execute('RELEASE legacy_import')
        except Exception:
            logger.exception('pkm: importing older data failed; continuing without it')
            cur.execute('ROLLBACK TO legacy_import')
            cur.execute('RELEASE legacy_import')
        # Session rows too fast to be reading (recorded before pages-read
        # counting): removed once, originals kept (pkm/reading.py
        # remove_implausible_sessions). Like the imports,
        # a failure here must not stop the app; it is retried at the next start.
        cur.execute('SAVEPOINT session_repair')
        try:
            from . import reading
            n = reading.remove_implausible_sessions(cur)
            if n:
                logger.info(f'pkm: removed {n} reading sessions too fast to be reading (originals in kobo_events_session_backup)')
            cur.execute('RELEASE session_repair')
        except Exception:
            logger.exception('pkm: removing implausible reading sessions failed; continuing')
            cur.execute('ROLLBACK TO session_repair')
            cur.execute('RELEASE session_repair')
        cur.execute('COMMIT')
    except BaseException:
        cur.execute('ROLLBACK')
        raise
    finally:
        conn.close()


def _import_legacy(cur):
    now = store.now()
    # 0. the principals that always exist
    from . import events, principals
    principals.ensure_builtin(cur)

    # 1. every device event so far becomes part of the one event log
    events.mirror_device(cur)

    # 2. suggestions: whose set is each row
    cur.execute("UPDATE agent_suggestions SET principal = CASE WHEN agent = 'curator' THEN 'curator' ELSE 'legacy' END "
                'WHERE principal IS NULL')

    # 3. the curator's threads become collections (once: only while the
    #    curator owns no collection at all, deleted ones included)
    cur.execute("SELECT COUNT(*) FROM collections WHERE owner = 'curator'")
    if cur.fetchone()[0] == 0:
        cur.execute('SELECT id, name, summary, members, position, updated_at FROM curator_threads ORDER BY position')
        for tid, name, summary, members, pos, updated in cur.fetchall():
            cur.execute('''INSERT OR IGNORE INTO collections (id, name, description, kind, owner, position, created_at, updated_at)
                           VALUES (?, ?, ?, 'thread', 'curator', ?, ?, ?)''',
                        (tid, name or tid, summary or '', pos or 0, _canon(updated) or now, _canon(updated) or now))
            for i, aid in enumerate(store.loads(members, []) or []):
                cur.execute('''INSERT OR IGNORE INTO collection_items (collection_id, article_id, position, added_by, added_at)
                               VALUES (?, ?, ?, 'curator', ?)''', (tid, aid, i, now))

    # 4. the curator's prune proposals (once, the same way)
    cur.execute("SELECT COUNT(*) FROM archive_proposals WHERE agent = 'curator'")
    if cur.fetchone()[0] == 0:
        cur.execute("SELECT value FROM curator_state WHERE key = 'prune'")
        row = cur.fetchone()
        for i, p in enumerate(store.loads(row[0], []) if row else []):
            if isinstance(p, dict) and p.get('id'):
                answered = cur.execute("""SELECT 1 FROM articles WHERE id = ? AND archived = 1 UNION
                                          SELECT 1 FROM kobo_events WHERE article_id = ? AND type = 'keep'""",
                                       (p['id'], p['id'])).fetchone()
                if answered:
                    continue  # the owner already answered it
                cur.execute('''INSERT INTO archive_proposals (article_id, agent, reason, position, state, created_at)
                               VALUES (?, 'curator', ?, ?, 'open', ?)''', (p['id'], p.get('reason') or '', i, now))

    # 5. the curator's note becomes its brief card (once)
    cur.execute("SELECT COUNT(*) FROM cards WHERE agent = 'curator' AND key = 'curator-note'")
    if cur.fetchone()[0] == 0:
        cur.execute("SELECT value FROM curator_state WHERE key = 'note'")
        row = cur.fetchone()
        note = (store.loads(row[0], '') if row else '') or ''
        if isinstance(note, str) and note.strip():
            text = note.strip()
            text = text if len(text) <= 600 else text[:597].rsplit(' ', 1)[0] + '…'
            import uuid
            cur.execute('''INSERT INTO cards (id, agent, key, kind, title, text, body, priority, pinned, state, actions,
                                              created_at, updated_at)
                           VALUES (?, 'curator', 'curator-note', 'brief', 'From the curator', ?, ?, 40, 0, 'active',
                                   '["dismiss"]', ?, ?)''',
                        ('c-' + uuid.uuid4().hex[:12], text[:280], store.dumps({'text': text}), now, now))


def _canon(ts):
    if not ts:
        return None
    try:
        return store.parse_time(ts)
    except store.Invalid:
        return None
