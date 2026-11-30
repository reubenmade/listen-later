"""Reading sessions rolled up by day and by document. A session is one
sitting in one document, reported by the client with its active seconds
(idle gaps already removed), pages turned and words covered."""

from collections import defaultdict

from . import store


def stats(days=30, principal=None):
    if principal is not None:
        principal.need('read')
    days = max(1, min(int(days or 30), 3650))
    with store.read() as cur:
        rows = cur.execute('''SELECT e.article_id, e.ts, e.data, e.device, a.title, a.kind FROM kobo_events e
                              LEFT JOIN articles a ON a.id = e.article_id
                              WHERE e.type = 'session' AND substr(e.ts, 1, 10) >= date('now', ?) ORDER BY e.ts''',
                           (f'-{days} days',)).fetchall()
    by_day = defaultdict(lambda: {'seconds': 0, 'words': 0, 'pages': 0, 'sessions': 0})
    by_doc = defaultdict(lambda: {'seconds': 0, 'words': 0, 'pages': 0, 'sessions': 0, 'title': '', 'kind': ''})
    sessions = []
    for r in rows:
        d = store.loads(r['data'], {}) or {}
        secs, words, pages = int(d.get('seconds') or 0), int(d.get('words') or 0), int(d.get('pages') or 0)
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
    }
