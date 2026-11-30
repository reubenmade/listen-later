from datetime import datetime, timezone


def test_end_of_day_is_local_midnight():
    from pkm import store
    # 1 Dec 2026 10:00 UTC is 23:00 on 1 Dec in Auckland (UTC+13 in summer)
    now = datetime(2026, 12, 1, 10, 0, tzinfo=timezone.utc)
    eod = store.named_time('end_of_day', now).astimezone(timezone.utc)
    assert (eod.month, eod.day, eod.hour) == (12, 1, 11)  # midnight 2 Dec NZDT = 11:00 UTC 1 Dec
    assert store.parse_time('end_of_day') > store.now()
    assert store.named_time('end_of_week', now).weekday() == 0  # the Monday after: Sunday's midnight
