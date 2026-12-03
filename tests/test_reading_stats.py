from pkm import reading, store

from conftest import FOXES


def test_session_words_capped_at_the_fastest_reading_pace():
    # a contents jump in a long book, recorded before the device counted only pages read
    assert reading.session_words({'seconds': 95, 'words': 137204}) == 95 * reading.READ_MAX_WPM // 60
    # honest sessions pass through untouched
    assert reading.session_words({'seconds': 278, 'words': 867}) == 867
    assert reading.session_words({'seconds': 0, 'words': 50}) == 0
    assert reading.session_words({}) == 0
    assert reading.session_words({'seconds': 'x', 'words': 5}) == 0


def test_stats_clamp_inflated_sessions_and_leave_the_rows(app_module):
    now = store.now_dt()
    rows = [{'seconds': 95, 'words': 137204, 'pages': 15}, {'seconds': 300, 'words': 900, 'pages': 3}]
    with store.tx() as cur:
        for d in rows:
            cur.execute("INSERT INTO kobo_events (type, article_id, ts, data, device) VALUES ('session', ?, ?, ?, 'test-stats')",
                        (FOXES, store.iso(now), store.dumps(d)))
    try:
        s = reading.stats(1)
        mine = [r for r in s['recent'] if r['device'] == 'test-stats']
        assert sorted(r['words'] for r in mine) == [900, 1583]
        assert all(r['wpm'] is None or r['wpm'] <= reading.READ_MAX_WPM for r in mine)
        with store.read() as cur:
            stored = [store.loads(r['data']) for r in cur.execute(
                "SELECT data FROM kobo_events WHERE device = 'test-stats'").fetchall()]
        assert sorted(d['words'] for d in stored) == [900, 137204]  # history is not rewritten
    finally:
        with store.tx() as cur:
            cur.execute("DELETE FROM kobo_events WHERE device = 'test-stats'")
