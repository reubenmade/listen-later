"""Reading sessions rolled up by day and by document. A session is one
sitting in one document, reported by the client with its active seconds
(idle gaps already removed), and the pages and words it
actually read."""

from collections import defaultdict

from . import store

# The fastest pace that still counts as reading. The Kobo app only credits a
# page that stayed up long enough for its words at this pace
# (kobo/app/pager.go, readMaxWPM), so a session can never honestly report more
# than seconds * READ_MAX_WPM / 60 words. Sessions recorded before that rule
# counted the span from the first to the last word shown, and a jump through
# the contents of a book made a 95-second sitting report 137,000 words. Those
# rows are deleted (remove_implausible_sessions, below), the server refuses new
# ones (kobo_sync), and anything that slips through is still clamped when read.
READ_MAX_WPM = 600


def session_words(d):
    """The words a session's data may claim: what it reported, capped at
    the most its active seconds could have read."""
    try:
        words, secs = int(d.get('words') or 0), int(d.get('seconds') or 0)
    except (TypeError, ValueError):
        return 0
    return max(0, min(words, secs * READ_MAX_WPM // 60))


def stats(days=30, principal=None):
    if principal is not None:
        principal.need('read')
    days = max(1, min(int(days or 30), 3650))
    with store.read() as cur:
        rows = cur.execute('''SELECT e.article_id, e.ts, e.data, e.device, a.title, a.kind FROM kobo_events e
                              LEFT JOIN articles a ON a.id = e.article_id
                              WHERE e.type = 'session' AND substr(e.ts, 1, 10) >= date('now', ?)
                              AND COALESCE(a.instant, 0) = 0 ORDER BY e.ts''',
                           (f'-{days} days',)).fetchall()
    by_day = defaultdict(lambda: {'seconds': 0, 'words': 0, 'pages': 0, 'sessions': 0})
    by_doc = defaultdict(lambda: {'seconds': 0, 'words': 0, 'pages': 0, 'sessions': 0, 'title': '', 'kind': ''})
    sessions = []
    for r in rows:
        d = store.loads(r['data'], {}) or {}
        secs, words, pages = int(d.get('seconds') or 0), session_words(d), int(d.get('pages') or 0)
        if secs <= 0:
            continue
        day = (d.get('local_day') or (r['ts'] or '')[:10])
        for bucket in (by_day[day], by_doc[r['article_id']]):
            bucket['seconds'] += secs
            bucket['words'] += words
            bucket['pages'] += pages
            bucket['sessions'] += 1
        by_doc[r['article_id']]['title'] = r['title'] or '(removed)'
        by_doc[r['article_id']]['kind'] = r['kind'] or 'article'
        sessions.append({'article': r['article_id'], 'title': r['title'], 'ts': r['ts'], 'device': r['device'],
                         'seconds': secs, 'words': words, 'pages': pages,
                         'wpm': round(words * 60 / secs) if secs >= 30 and words else None})

    def finish(b):
        b['minutes'] = round(b['seconds'] / 60, 1)
        b['wpm'] = round(b['words'] * 60 / b['seconds']) if b['seconds'] >= 60 and b['words'] else None
        return b

    total = {'seconds': sum(b['seconds'] for b in by_day.values()),
             'words': sum(b['words'] for b in by_day.values()),
             'pages': sum(b['pages'] for b in by_day.values()),
             'sessions': sum(b['sessions'] for b in by_day.values())}
    return {
        'days': days,
        'total': finish(total),
        'by_day': [dict(day=k, **finish(v)) for k, v in sorted(by_day.items())],
        'by_doc': sorted([dict(article=k, **finish(v)) for k, v in by_doc.items()], key=lambda x: -x['seconds']),
        'recent': sessions[-50:][::-1],
        'habit': habit(),
    }


# ------------------------------------------------------------------ habit
#
# The numbers that make reading a habit: today against a daily goal, the
# streak, yesterday, this week day by day, the last five weeks, personal bests
# and a lifetime total with the next milestone. Both clients draw them (the
# Kobo's Today band and Stats screen, the web's Stats tab: FEATURES.md STAT-01
# to STAT-04) and agents read them through reading_stats.
#
# Days are the owner's days (local_day as the client recorded it, else the
# session's time in the owner's zone). The streak counts a day when at least
# STREAK_MINUTES were read, a deliberately low bar: showing up keeps it, the
# goal ring is the stretch. Today not read yet does not break it, so the
# streak is sent as the run up to yesterday and each client adds today
# itself, which lets the Kobo move it the moment a sitting ends, before any
# sync.

DEFAULT_GOAL_MINUTES = 20
GOAL_RANGE = (5, 240)
STREAK_MINUTES = 5
MILESTONES = [10_000, 25_000, 50_000, 100_000, 250_000, 500_000, 750_000, 1_000_000,
              1_500_000, 2_000_000, 3_000_000, 5_000_000, 7_500_000, 10_000_000]
NOVEL_WORDS = 90_000


def goal_minutes(cur):
    """The daily goal: the newest `goal` event from any client, else the default."""
    r = cur.execute("SELECT data FROM kobo_events WHERE type = 'goal' ORDER BY ts DESC, id DESC LIMIT 1").fetchone()
    if r:
        try:
            m = int((store.loads(r['data'], {}) or {}).get('minutes'))
            return max(GOAL_RANGE[0], min(GOAL_RANGE[1], m))
        except (TypeError, ValueError):
            pass
    return DEFAULT_GOAL_MINUTES


def _session_rows(cur):
    from datetime import datetime
    tz = store.owner_tz()
    out = []
    rows = cur.execute('''SELECT e.ts, e.data, a.title FROM kobo_events e LEFT JOIN articles a ON a.id = e.article_id
                          WHERE e.type = 'session' AND COALESCE(a.instant, 0) = 0 ORDER BY e.ts''').fetchall()
    for r in rows:
        d = store.loads(r['data'], {}) or {}
        try:
            secs = int(d.get('seconds') or 0)
        except (TypeError, ValueError):
            continue
        if secs <= 0:
            continue
        day = d.get('local_day')
        if not day:
            try:
                day = datetime.fromisoformat(str(r['ts']).replace('Z', '+00:00')).astimezone(tz).date().isoformat()
            except Exception:
                continue
        out.append({'day': str(day)[:10], 'seconds': secs, 'words': session_words(d), 'title': r['title'] or ''})
    return out


def habit(now=None):
    """The habit numbers as of now (see the block comment above)."""
    tz = store.owner_tz()
    now = now or store.now_dt()
    with store.read() as cur:
        goal = goal_minutes(cur)
        sessions = _session_rows(cur)
    out = habit_from(sessions, goal, now.astimezone(tz).date())
    out['as_of'] = store.iso(now)
    return out


def habit_from(sessions, goal, today):
    """Pure: sessions [{day: 'YYYY-MM-DD', seconds, words, title}] -> the habit block."""
    from datetime import date, timedelta
    days = {}
    for s in sessions:
        try:
            date.fromisoformat(s['day'])
        except ValueError:
            continue
        b = days.setdefault(s['day'], {'seconds': 0, 'words': 0, 'sessions': 0})
        b['seconds'] += s['seconds']
        b['words'] += s['words']
        b['sessions'] += 1

    def day(dt):
        b = days.get(dt.isoformat(), {'seconds': 0, 'words': 0, 'sessions': 0})
        return {'date': dt.isoformat(), 'day': dt.strftime('%a'), 'minutes': round(b['seconds'] / 60),
                'seconds': b['seconds'], 'words': b['words'], 'sessions': b['sessions']}

    def counts(dt):
        return days.get(dt.isoformat(), {}).get('seconds', 0) >= streak_secs

    streak_secs = min(STREAK_MINUTES, goal) * 60
    yesterday = today - timedelta(days=1)
    run = 0
    dt = yesterday
    while counts(dt):
        run += 1
        dt -= timedelta(days=1)
    best_run, cur_run, best_run_end = 0, 0, None
    if days:
        dt = date.fromisoformat(min(days))
        while dt <= today:
            cur_run = cur_run + 1 if counts(dt) else 0
            if cur_run > best_run:
                best_run, best_run_end = cur_run, dt
            dt += timedelta(days=1)

    monday = today - timedelta(days=today.weekday())
    week = []
    for k in range(7):
        dt = monday + timedelta(days=k)
        e = day(dt)
        e['today'] = dt == today
        e['future'] = dt > today
        e['goal_met'] = e['seconds'] >= goal * 60
        week.append(e)

    def span_total(a, b):  # inclusive dates
        t = {'seconds': 0, 'words': 0, 'sessions': 0}
        dt = a
        while dt <= b:
            for k in t:
                t[k] += days.get(dt.isoformat(), {}).get(k, 0)
            dt += timedelta(days=1)
        t['minutes'] = round(t['seconds'] / 60)
        return t

    this_week = span_total(monday, today)
    last_week_same = span_total(monday - timedelta(days=7), today - timedelta(days=7))
    last_week = span_total(monday - timedelta(days=7), monday - timedelta(days=1))

    # five weeks of days, Monday first, ending this Sunday
    first = monday - timedelta(days=28)
    calendar = []
    for k in range(35):
        dt = first + timedelta(days=k)
        e = day(dt)
        calendar.append({'date': e['date'], 'minutes': e['minutes'], 'today': dt == today, 'future': dt > today})

    four = span_total(today - timedelta(days=28), yesterday)
    avg = round(four['seconds'] / 60 / 28)

    # personal bests
    bests = {}
    if days:
        k, b = max(days.items(), key=lambda kv: (kv[1]['seconds'], kv[0]))
        bests['day'] = {'date': k, 'minutes': round(b['seconds'] / 60), 'words': b['words']}
        k, b = max(days.items(), key=lambda kv: (kv[1]['words'], kv[0]))
        bests['words_day'] = {'date': k, 'words': b['words'], 'minutes': round(b['seconds'] / 60)}
        s = max(sessions, key=lambda s: (s['seconds'], s['day']))
        bests['session'] = {'date': s['day'], 'minutes': round(s['seconds'] / 60), 'title': s['title']}
        weeks = {}
        for k, b in days.items():
            d = date.fromisoformat(k)
            wk = (d - timedelta(days=d.weekday())).isoformat()
            weeks[wk] = weeks.get(wk, 0) + b['seconds']
        k, secs = max(weeks.items(), key=lambda kv: (kv[1], kv[0]))
        bests['week'] = {'start': k, 'minutes': round(secs / 60)}
        if best_run:
            bests['streak'] = {'days': best_run, 'end': best_run_end.isoformat()}
        # a best set yesterday or today is news
        recent = {today.isoformat(), yesterday.isoformat()}
        for key in ('day', 'words_day', 'session'):
            bests[key]['new'] = bests[key]['date'] in recent
        bests['week']['new'] = bests['week']['start'] == monday.isoformat() and this_week['seconds'] > 0
        if 'streak' in bests:
            bests['streak']['new'] = best_run_end >= yesterday and best_run > 1

    words = sum(b['words'] for b in days.values())
    nxt = next((m for m in MILESTONES if m > words), None)
    prev = max([0] + [m for m in MILESTONES if m <= words])
    lifetime = {'words': words, 'minutes': round(sum(b['seconds'] for b in days.values()) / 60),
                'sessions': sum(b['sessions'] for b in days.values()), 'days': len(days),
                'since': min(days) if days else None, 'novels': round(words / NOVEL_WORDS, 1),
                'milestone': {'next': nxt, 'prev': prev, 'to_go': nxt - words} if nxt else None}

    t = day(today)
    t['goal_met'] = t['seconds'] >= goal * 60
    return {
        'goal_minutes': goal,
        'streak_minutes': streak_secs // 60,
        'today': t,
        'yesterday': day(yesterday),
        'streak': {'before_today': run, 'today_counts': counts(today), 'current': run + (1 if counts(today) else 0),
                   'best': best_run},
        'week': week,
        'week_total': this_week,
        'last_week_same_days': last_week_same,
        'last_week': last_week,
        'daily_average_4w': avg,
        'calendar': calendar,
        'bests': bests,
        'lifetime': lifetime,
    }


# ------------------------------------------------------------------ repair
#
# Sessions recorded before the Kobo and the web reader counted only pages read
# (2026-12-03) carry the span from the first to the last word shown: a jump
# through a book's contents became a 95-second sitting of 137,000 words. Until
# then they were only clamped when read (session_words), which left the stored
# rows, the event log agents read, and the clamp's own sittings ("Goliath, 9
# minutes, 8,000 words") all wrong.
#
# A sitting faster than READ_MAX_WPM was not reading (flicking, a contents
# jump, following links), so remove_implausible_sessions deletes it, once: the
# row is copied whole to kobo_events_session_backup (with its event-log mirror,
# events.legacy_id, under "mirror") and then removed from kobo_events and
# events. Reversible by copying the backup back. Runs at start, once (a marker
# in pkm_repairs), inside its own savepoint. kobo_sync refuses such sittings
# from now on, and both readers no longer record them.

REPAIR_KEY = 'sessions_removed_v1'
BACKUP_TABLE = '''CREATE TABLE IF NOT EXISTS kobo_events_session_backup (
    id INTEGER PRIMARY KEY, type TEXT, article_id TEXT, ts TEXT, data TEXT, device TEXT, backed_up_at TEXT,
    mirror TEXT)'''
REPAIRS_TABLE = 'CREATE TABLE IF NOT EXISTS pkm_repairs (key TEXT PRIMARY KEY, at TEXT, detail TEXT)'


def plausible(d):
    """Whether a session's data could be reading: no faster than READ_MAX_WPM.
    Data that does not parse is left to session_words to zero, not judged."""
    try:
        words, secs = int(d.get('words') or 0), int(d.get('seconds') or 0)
    except (TypeError, ValueError, AttributeError):
        return True
    return words * 60 <= max(0, secs) * READ_MAX_WPM


def remove_implausible_sessions(cur):
    cur.execute(BACKUP_TABLE)
    cur.execute(REPAIRS_TABLE)
    if cur.execute('SELECT 1 FROM pkm_repairs WHERE key = ?', (REPAIR_KEY,)).fetchone():
        return 0
    now = store.now()
    n = words = 0
    for r in cur.execute("SELECT id, type, article_id, ts, data, device FROM kobo_events WHERE type = 'session'").fetchall():
        d = store.loads(r['data'], {}) or {}
        if not isinstance(d, dict) or plausible(d):
            continue
        m = cur.execute('SELECT * FROM events WHERE legacy_id = ?', (r['id'],)).fetchone()
        cur.execute('INSERT OR IGNORE INTO kobo_events_session_backup '
                    '(id, type, article_id, ts, data, device, backed_up_at, mirror) VALUES (?, ?, ?, ?, ?, ?, ?, ?)',
                    (r['id'], r['type'], r['article_id'], r['ts'], r['data'], r['device'], now,
                     store.dumps(dict(m)) if m else None))
        cur.execute('DELETE FROM events WHERE legacy_id = ?', (r['id'],))
        cur.execute('DELETE FROM kobo_events WHERE id = ?', (r['id'],))
        n += 1
        words += int(d.get('words') or 0)
    cur.execute('INSERT OR REPLACE INTO pkm_repairs (key, at, detail) VALUES (?, ?, ?)',
                (REPAIR_KEY, now, store.dumps({'rows': n, 'words': words})))
    return n
