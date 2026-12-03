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


def test_old_inflated_sessions_are_rewritten_once_with_a_backup(app_module):
    # what the pre-fix clients recorded: a contents jump, and an honest sitting
    assert reading.repaired({'seconds': 278, 'words': 867, 'pages': 3}) is None
    fixed = reading.repaired({'seconds': 95, 'words': 137204, 'pages': 15, 'local_day': '2026-12-01'})
    assert fixed['words'] == 95 * reading.TYPICAL_WPM // 60 and fixed['estimated']
    assert fixed['recorded'] == {'words': 137204, 'pages': 15} and fixed['local_day'] == '2026-12-01'
    assert fixed['pages'] == 1
    assert reading.repaired(fixed) is None                       # never twice
    with store.tx() as cur:
        cur.execute("INSERT INTO kobo_events (type, article_id, ts, data, device) VALUES ('session', ?, ?, ?, 'test-repair')",
                    (FOXES, store.now(), store.dumps({'seconds': 204, 'words': 400000, 'pages': 138})))
        rid = cur.lastrowid
        cur.execute('DELETE FROM pkm_repairs WHERE key = ?', (reading.REPAIR_KEY,))
    try:
        with store.tx() as cur:
            assert reading.repair_sessions(cur) >= 1
            assert reading.repair_sessions(cur) == 0             # the marker stops a second run
        with store.read() as cur:
            d = store.loads(cur.execute('SELECT data FROM kobo_events WHERE id = ?', (rid,)).fetchone()['data'])
            b = store.loads(cur.execute('SELECT data FROM kobo_events_session_backup WHERE id = ?', (rid,)).fetchone()['data'])
        assert d['words'] == 204 * reading.TYPICAL_WPM // 60 and d['pages'] == 1 and d['recorded']['words'] == 400000
        assert b['words'] == 400000
    finally:
        with store.tx() as cur:
            cur.execute("DELETE FROM kobo_events WHERE device = 'test-repair'")
            cur.execute('DELETE FROM kobo_events_session_backup WHERE id = ?', (rid,))
