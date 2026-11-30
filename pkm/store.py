"""Shared plumbing for the service layer: the database handle, transactions,
time, JSON, and the error types every surface (REST, MCP, device sync) maps
to its own wire format."""

import json
import sqlite3
from contextlib import contextmanager
import os
from datetime import datetime, timedelta, timezone

_db = None


def set_db(db):
    global _db
    _db = db


def db():
    if _db is None:
        raise RuntimeError('pkm not initialised')
    return _db


@contextmanager
def tx(immediate=True):
    """One connection, one transaction. Writers take the lock up front
    (BEGIN IMMEDIATE) so two processes never interleave a read-modify-write."""
    conn = db().get_connection()
    conn.isolation_level = None  # explicit BEGIN/COMMIT
    cur = conn.cursor()
    cur.execute('BEGIN IMMEDIATE' if immediate else 'BEGIN')
    try:
        yield cur
        cur.execute('COMMIT')
    except BaseException:
        try:
            cur.execute('ROLLBACK')
        except sqlite3.Error:
            pass
        raise
    finally:
        conn.close()


@contextmanager
def using(cur=None):
    """Run inside the caller's transaction when it passes a cursor (the device
    push applies many ops in one), otherwise in a fresh one."""
    if cur is not None:
        yield cur
    else:
        with tx() as c:
            yield c


@contextmanager
def read():
    conn = db().get_connection()
    try:
        yield conn.cursor()
    finally:
        conn.close()


# ------------------------------------------------------------------ time

def now_dt():
    return datetime.now(timezone.utc).replace(microsecond=0)


def iso(dt):
    """Canonical timestamp: UTC, seconds, 'Z'. Compared as strings everywhere."""
    if dt is None:
        return None
    if dt.tzinfo is not None:
        dt = dt.astimezone(timezone.utc).replace(tzinfo=None)
    return dt.strftime('%Y-%m-%dT%H:%M:%SZ')


def now():
    return iso(now_dt())


OWNER_TZ = os.environ.get('OWNER_TZ', 'Pacific/Auckland')

# Times an agent can name instead of working out the owner's local midnight
# in UTC by hand (which goes wrong around daylight-saving changes).
NAMED_TIMES = ('end_of_day', 'end_of_tomorrow', 'end_of_week')


def owner_tz():
    try:
        from zoneinfo import ZoneInfo
        return ZoneInfo(OWNER_TZ)
    except Exception:  # no zone database in this environment
        return timezone.utc


def named_time(name, now=None):
    """'end_of_day' and friends -> an aware datetime in the owner's zone."""
    tz = owner_tz()
    local = (now or now_dt()).astimezone(tz)
    days = {'end_of_day': 1, 'end_of_tomorrow': 2, 'end_of_week': 7 - local.weekday()}[name]
    target = (local + timedelta(days=days)).date()
    return datetime(target.year, target.month, target.day, tzinfo=tz)


def parse_time(value, field='time'):
    """ISO 8601 (any offset; naive = UTC), or one of NAMED_TIMES in the
    owner's time zone -> canonical string. Invalid -> Invalid."""
    if value in (None, ''):
        return None
    if isinstance(value, str) and value.strip().lower() in NAMED_TIMES:
        return iso(named_time(value.strip().lower()))
    try:
        d = datetime.fromisoformat(str(value).strip().replace('Z', '+00:00').replace(' ', 'T'))
    except ValueError:
        raise Invalid(f'{field}: not an ISO 8601 time (or one of {", ".join(NAMED_TIMES)}): {value!r}')
    if d.tzinfo is None:
        d = d.replace(tzinfo=timezone.utc)
    return iso(d)


_UNITS = {'s': 1, 'm': 60, 'h': 3600, 'd': 86400, 'w': 604800}


def parse_duration(value, field='ttl'):
    """'90m', '36h', '7d', '2w', 'PT6H', 'P3D', or a number of seconds -> timedelta."""
    import re
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        return timedelta(seconds=float(value))
    s = str(value or '').strip()
    m = re.fullmatch(r'(\d+(?:\.\d+)?)\s*([smhdw])', s, re.I)
    if m:
        return timedelta(seconds=float(m.group(1)) * _UNITS[m.group(2).lower()])
    m = re.fullmatch(r'P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?', s, re.I)
    if m and any(m.groups()):
        w, d, h, mi, se = (int(g or 0) for g in m.groups())
        return timedelta(weeks=w, days=d, hours=h, minutes=mi, seconds=se)
    if re.fullmatch(r'\d+', s):
        return timedelta(seconds=int(s))
    raise Invalid(f'{field}: not a duration (try "36h", "7d" or "PT6H"): {value!r}')


# ------------------------------------------------------------------ json

def dumps(v):
    return None if v is None else json.dumps(v, ensure_ascii=False, separators=(',', ':'))


def loads(s, default=None):
    if s in (None, ''):
        return default
    try:
        return json.loads(s)
    except (TypeError, ValueError):
        return default


# ------------------------------------------------------------------ errors

class PkmError(Exception):
    status = 400
    code = 'invalid'

    def __init__(self, message, **detail):
        super().__init__(message)
        self.message = message
        self.detail = detail

    def to_dict(self):
        return {'error': {'code': self.code, 'message': self.message, **self.detail}}


class Invalid(PkmError):
    status, code = 400, 'invalid'


class NotFound(PkmError):
    status, code = 404, 'not_found'


class Forbidden(PkmError):
    """A rule this system never bends for an agent (see pkm.policy)."""
    status, code = 403, 'forbidden'


class InsufficientScope(PkmError):
    status, code = 403, 'insufficient_scope'

    def __init__(self, scope):
        super().__init__(f'this needs the "{scope}" scope', scope=scope)
        self.scope = scope


class Conflict(PkmError):
    status, code = 409, 'conflict'


class Unauthorized(PkmError):
    status, code = 401, 'unauthorized'


def text_arg(value, field, limit, required=False):
    """A plain-text argument: stripped, bounded, never HTML-interpreted."""
    if value is None or (isinstance(value, str) and not value.strip()):
        if required:
            raise Invalid(f'{field} is required')
        return None if value is None else ''
    if not isinstance(value, str):
        raise Invalid(f'{field} must be a string')
    value = value.strip()
    if len(value) > limit:
        raise Invalid(f'{field} is {len(value)} characters; the limit is {limit}', field=field, limit=limit)
    return value


def row_dict(row):
    return dict(row) if row is not None else None
