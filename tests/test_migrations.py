import os
import shutil
import sqlite3
import tempfile
import threading

from conftest import ROOT

BASE_TABLES = ('articles', 'kobo_annotations', 'kobo_events', 'kobo_progress', 'kobo_ops', 'agent_suggestions',
               'curator_threads', 'curator_state', 'doc_enrichment', 'kobo_settings', 'instapaper_items')


def _copy():
    d = tempfile.mkdtemp(prefix='pkm-mig-')
    p = os.path.join(d, 'copy.db')
    shutil.copy(os.path.join(ROOT, 'tests', 'snapshots', 'main_populated.sqlite'), p)
    return p


def _counts(path):
    c = sqlite3.connect(path)
    out = {t: c.execute(f'SELECT COUNT(*) FROM {t}').fetchone()[0] for t in BASE_TABLES}
    out['_rows'] = c.execute('SELECT id, title, archived, kind FROM articles ORDER BY id').fetchall()
    out['_ann'] = c.execute('SELECT id, data, deleted FROM kobo_annotations ORDER BY id').fetchall()
    c.close()
    return out


def _new(path):
    c = sqlite3.connect(path)
    out = {t: c.execute(f'SELECT COUNT(*) FROM {t}').fetchone()[0]
           for t in ('agents', 'events', 'collections', 'collection_items', 'archive_proposals', 'cards', 'audit')}
    c.close()
    return out


def test_migration_on_populated_copy_is_additive_and_idempotent(app_module):
    from models import Database
    from pkm import schema
    path = _copy()
    before = _counts(path)
    db = Database(path)
    schema.migrate(db)
    after_once = _counts(path)
    first = _new(path)
    schema.migrate(db)
    schema.migrate(db)
    assert _counts(path) == after_once == before          # nothing existing touched
    assert _new(path) == first                            # re-running adds nothing
    c = sqlite3.connect(path)
    c.row_factory = sqlite3.Row
    assert first['events'] == before['kobo_events']       # every device event mirrored once
    assert {r['id'] for r in c.execute('SELECT id FROM agents')} >= {'user', 'kobo', 'curator', 'legacy', 'system'}
    assert [r['id'] for r in c.execute("SELECT id FROM collections WHERE owner = 'curator' ORDER BY position")] == \
        ['wild-things', 'time-passing']
    assert c.execute("SELECT COUNT(*) FROM archive_proposals WHERE state = 'open'").fetchone()[0] == 1
    assert c.execute("SELECT text FROM cards WHERE key = 'curator-note'").fetchone()[0].startswith('You have been')
    cols = {r['name'] for r in c.execute('PRAGMA table_info(kobo_annotations)')}
    assert {'author', 'parent_id'} <= cols
    assert c.execute("SELECT COUNT(*) FROM agent_suggestions WHERE principal IS NULL").fetchone()[0] == 0
    # new device events after the migration are mirrored incrementally
    c.execute("INSERT INTO kobo_events (type, article_id, ts, data, device) VALUES ('open', 'x', '2026-12-01', '{}', 'k')")
    c.commit()
    c.close()
    schema.migrate(db)
    assert _new(path)['events'] == first['events'] + 1


def test_two_processes_migrating_at_once(app_module):
    from models import Database
    from pkm import schema
    path = _copy()
    errors = []

    def go():
        try:
            schema.migrate(Database(path))
        except Exception as e:  # pragma: no cover - the assertion reports it
            errors.append(e)
    ts = [threading.Thread(target=go) for _ in range(4)]
    for t in ts:
        t.start()
    for t in ts:
        t.join()
    assert not errors
    assert _new(path)['events'] == _counts(path)['kobo_events']
