from pkm import reading, store

from conftest import FOXES, push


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
        assert sorted(r['words'] for r in mine) == [900, 95 * reading.READ_MAX_WPM // 60]
        assert all(r['wpm'] is None or r['wpm'] <= reading.READ_MAX_WPM for r in mine)
        with store.read() as cur:
            stored = [store.loads(r['data']) for r in cur.execute(
                "SELECT data FROM kobo_events WHERE device = 'test-stats'").fetchall()]
        assert sorted(d['words'] for d in stored) == [900, 137204]  # history is not rewritten
    finally:
        with store.tx() as cur:
            cur.execute("DELETE FROM kobo_events WHERE device = 'test-stats'")


def test_habit_from_streak_week_bests_and_milestone():
    from datetime import date
    today = date(2026, 12, 3)  # a Thursday
    S = lambda day, mins, words=0, title='Doc': {'day': day, 'seconds': mins * 60, 'words': words, 'title': title}
    sessions = [
        S('2026-11-20', 40, 9000),                       # an old run of one
        S('2026-11-28', 10), S('2026-11-29', 6), S('2026-11-30', 25, 5000),
        S('2026-12-01', 3), S('2026-12-01', 3),          # two short sittings make a day
        S('2026-12-02', 12, 3000), S('2026-12-02', 50, 11000, 'Goliath'),
        S('2026-12-03', 2),                              # today, not yet enough
    ]
    h = reading.habit_from(sessions, 20, today)
    assert h['goal_minutes'] == 20 and h['streak_minutes'] == 5
    assert h['streak'] == {'before_today': 5, 'today_counts': False, 'current': 5, 'best': 5}
    assert h['yesterday']['minutes'] == 62 and h['yesterday']['sessions'] == 2 and h['yesterday']['words'] == 14000
    assert [d['day'] for d in h['week']] == ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']
    assert [d['minutes'] for d in h['week'][:4]] == [25, 6, 62, 2]
    assert h['week'][3]['today'] and h['week'][4]['future'] and h['week'][2]['goal_met']
    assert h['week_total']['minutes'] == 95
    assert h['last_week_same_days']['minutes'] == 0
    assert len(h['calendar']) == 35 and h['calendar'][-4]['today']
    assert h['bests']['day'] == {'date': '2026-12-02', 'minutes': 62, 'words': 14000, 'new': True}
    assert h['bests']['session']['title'] == 'Goliath' and h['bests']['session']['new']
    assert h['bests']['streak']['days'] == 5 and h['bests']['streak']['new']
    assert h['bests']['week']['new']
    assert h['lifetime']['words'] == 28000
    assert h['lifetime']['milestone'] == {'next': 50000, 'prev': 25000, 'to_go': 22000}
    # today reaching the low bar extends the streak
    h2 = reading.habit_from(sessions + [S('2026-12-03', 4)], 20, today)
    assert h2['streak']['current'] == 6 and h2['streak']['today_counts']


def test_habit_empty_and_goal_bounds(app_module):
    from datetime import date
    h = reading.habit_from([], 20, date(2026, 12, 3))
    assert h['streak']['current'] == 0 and h['bests'] == {} and h['lifetime']['milestone']['next'] == 10000
    with store.tx() as cur:
        cur.execute("INSERT INTO kobo_events (type, ts, data, device) VALUES ('goal', '2999-01-01T00:00:00Z', ?, 'test-goal')",
                    (store.dumps({'minutes': 999}),))
    try:
        with store.read() as cur:
            assert reading.goal_minutes(cur) == reading.GOAL_RANGE[1]
        assert reading.habit()['goal_minutes'] == reading.GOAL_RANGE[1]
    finally:
        with store.tx() as cur:
            cur.execute("DELETE FROM kobo_events WHERE device = 'test-goal'")


def test_sessions_too_fast_to_be_reading_are_removed_once_with_a_backup(app_module):
    # what the pre-fix clients recorded: a contents jump, and an honest sitting
    assert reading.plausible({'seconds': 278, 'words': 867, 'pages': 3})
    assert not reading.plausible({'seconds': 95, 'words': 137204, 'pages': 15})
    assert not reading.plausible({'seconds': 540, 'words': 8000})   # the 1,000 wpm clamp's own sittings
    with store.tx() as cur:
        ins = "INSERT INTO kobo_events (type, article_id, ts, data, device) VALUES ('session', ?, ?, ?, 'test-repair')"
        cur.execute(ins, (FOXES, store.now(), store.dumps({'seconds': 204, 'words': 400000, 'pages': 138})))
        fast = cur.lastrowid
        cur.execute(ins, (FOXES, store.now(), store.dumps({'seconds': 300, 'words': 1200, 'pages': 4})))
        honest = cur.lastrowid
        for rid in (fast, honest):
            cur.execute("INSERT INTO events (ts, kind, article_id, data, legacy_id) VALUES (?, 'device.session', ?, '{}', ?)",
                        (store.now(), FOXES, rid))
        cur.execute('DELETE FROM pkm_repairs WHERE key = ?', (reading.REPAIR_KEY,))
    try:
        with store.tx() as cur:
            assert reading.remove_implausible_sessions(cur) >= 1
            assert reading.remove_implausible_sessions(cur) == 0     # the marker stops a second run
        with store.read() as cur:
            assert cur.execute('SELECT 1 FROM kobo_events WHERE id = ?', (fast,)).fetchone() is None
            assert cur.execute('SELECT 1 FROM events WHERE legacy_id = ?', (fast,)).fetchone() is None
            assert cur.execute('SELECT 1 FROM kobo_events WHERE id = ?', (honest,)).fetchone()
            assert cur.execute('SELECT 1 FROM events WHERE legacy_id = ?', (honest,)).fetchone()
            b = cur.execute('SELECT data, mirror FROM kobo_events_session_backup WHERE id = ?', (fast,)).fetchone()
        assert store.loads(b['data'])['words'] == 400000
        assert store.loads(b['mirror'])['legacy_id'] == fast
    finally:
        with store.tx() as cur:
            cur.execute("DELETE FROM events WHERE legacy_id IN (SELECT id FROM kobo_events WHERE device = 'test-repair')")
            cur.execute("DELETE FROM kobo_events WHERE device = 'test-repair'")
            cur.execute('DELETE FROM kobo_events_session_backup WHERE id IN (?, ?)', (fast, honest))


def test_push_refuses_sessions_too_fast_to_be_reading(client, device_headers):
    def sess(i, seconds, words):
        return {'id': f'fast-{i}', 'op': 'event', 'data': {'type': 'session', 'article': FOXES, 'ts': store.now(),
                                                           'data': {'seconds': seconds, 'words': words, 'pages': 1}}}
    try:
        out = push(client, device_headers, [sess(1, 95, 137204), sess(2, 300, 1200)], device='test-fast')
        assert set(out['stored']) == {'fast-1', 'fast-2'}           # both acknowledged, so the queue drains
        with store.read() as cur:
            kept = [store.loads(r['data'])['words'] for r in cur.execute(
                "SELECT data FROM kobo_events WHERE device = 'test-fast' AND type = 'session'").fetchall()]
        assert kept == [1200]
    finally:
        with store.tx() as cur:
            cur.execute("DELETE FROM events WHERE legacy_id IN (SELECT id FROM kobo_events WHERE device = 'test-fast')")
            cur.execute("DELETE FROM kobo_events WHERE device = 'test-fast'")
