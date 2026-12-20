"""Reactive instants: a decision document that runs natively on the e-reader.

A reactive instant is an ordinary instant (pkm.documents: ephemeral, on the
device's instants page, never in the reading list) that ALSO carries a
declarative spec: variables the owner scrubs or slides, choices they pick,
values computed from them by a small safe expression language, charts that
follow, tables, illustrations, callouts. The e-reader draws it natively; there
is no web renderer and no code is ever run: the spec is data, the expressions
are parsed to a tree and evaluated by a fixed interpreter (here for the
agent-facing read-back and the plain-text fallback, and, with the same
conformance vectors in tests/reactive_expr_cases.json, in kobo/app/rxexpr.go).

What this module owns
    * the spec format (version 1) and its validation, with clear errors
    * the expression language (parse + evaluate) and number formatting
    * the plain-text fallback body: ONE paragraph per spec block, so that
      paragraph N of the document is spec block N. An old device build, the
      web reader, ink anchoring, highlights and "note back to the sender" all
      work on that body unchanged
    * storage: `reactive_docs` (spec + the owner's current state) and
      `reactive_images` (illustrations, out of the spec so it stays small)
    * state: the device sends the owner's current inputs (op "reactive-state");
      the sender hears `instant.state` and reads them back (reactive_state)

Spec (version 1), a JSON object:

    {"v": 1, "title": "...",
     "vars":  [ number: {"name","label","value","min","max","step","prefix","suffix","decimals","commas"}
                choice: {"name","label","type":"choice","options":[{"id","label","value"?}],"value":<id>} ],
     "calcs": [ {"name","label","expr","prefix","suffix","decimals","commas"} ],   # in order; may use earlier ones
     "blocks":[ heading | prose | slider | options | chart | image | callout | table ]}

See docs/AGENT-NATIVE.md for each block and a complete example.
"""

import hashlib
import io
import json
import math
import re

from . import store
from .store import Invalid

SPEC_VERSION = 1

# ------------------------------------------------------------------ caps
MAX_SPEC_BYTES = 64 * 1024
MAX_BLOCKS = 60
MAX_VARS = 24
MAX_CALCS = 40
MAX_OPTIONS = 8
MAX_TABLE_ROWS, MAX_TABLE_COLS = 14, 6
MAX_BARS, MAX_LINES = 10, 4
MAX_TEXT = 1200            # one prose / callout block
MAX_LABEL = 80
MAX_EXPR = 400
MAX_EXPR_NODES = 120
MAX_EXPR_DEPTH = 24
MAX_IMAGES, MAX_IMAGE_BYTES, MAX_IMAGES_TOTAL = 6, 400 * 1024, 1200 * 1024
MAX_IMAGE_SIDE = 1100      # px; larger ones are scaled down on the way in
MAX_STATE_BYTES = 8 * 1024

NAME_RE = re.compile(r'^[a-z][a-z0-9_]{0,31}$')
ID_RE = re.compile(r'^[a-z0-9][a-z0-9_-]{0,31}$')
AFFIX_RE = re.compile(r'^[^\s{}]{0,8}$')   # no whitespace: a value is always ONE word of text
TOKEN_RE = re.compile(r'\{\{|\}\}|\{([a-z][a-z0-9_]*)\}')
_CTRL = re.compile(r'[\x00-\x08\x0b-\x1f\x7f]')

BLOCK_TYPES = ('heading', 'prose', 'slider', 'options', 'chart', 'image', 'callout', 'table')
FUNCS = {'min': (1, 8), 'max': (1, 8), 'clamp': (3, 3), 'round': (1, 2), 'floor': (1, 1), 'ceil': (1, 1),
         'abs': (1, 1), 'sqrt': (1, 1), 'pow': (2, 2), 'log': (1, 1), 'exp': (1, 1), 'if': (3, 3)}
RESERVED = set(FUNCS) | {'and', 'or', 'not', 'x', 'true', 'false'}


class SpecError(Invalid):
    pass


# ------------------------------------------------------------ expressions
#
# Grammar (all values are numbers; a comparison or logic result is 1 or 0):
#   or   := and (('or' | '||') and)*          and := not (('and' | '&&') not)*
#   not  := ('not' | '!') not | cmp           cmp := add (('<'|'<='|'>'|'>='|'=='|'!=') add)?
#   add  := mul (('+'|'-') mul)*              mul := unary (('*'|'/'|'%') unary)*
#   unary:= '-' unary | pow                   pow := atom ('^' unary)?
#   atom := number | name | name '(' args ')' | '(' or ')'
# Division by zero, sqrt/log of a bad number and overflow give NaN, which
# propagates and is shown as "—". Nothing else can happen: no attribute access,
# no strings, no assignment, no loops, no calls but the whitelist FUNCS.

_TOK = re.compile(r'\s*(?:(\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)|([A-Za-z_][A-Za-z0-9_]*)|(<=|>=|==|!=|&&|\|\||[-+*/%^()<>!,]))')


def tokenize(src):
    if not isinstance(src, str) or not src.strip():
        raise SpecError('an expression is empty')
    if len(src) > MAX_EXPR:
        raise SpecError(f'an expression is longer than {MAX_EXPR} characters')
    out, i = [], 0
    while i < len(src):
        if src[i:].strip() == '':
            break
        m = _TOK.match(src, i)
        if not m:
            raise SpecError(f'unexpected character {src[i:].lstrip()[0]!r} in expression {src!r}')
        i = m.end()
        if m.group(1) is not None:
            out.append(('num', float(m.group(1))))
        elif m.group(2) is not None:
            out.append(('name', m.group(2)))
        else:
            out.append(('op', m.group(3)))
    return out


class _Parser:
    def __init__(self, src, known):
        self.src, self.toks, self.i, self.known, self.nodes = src, tokenize(src), 0, known, 0

    def err(self, msg):
        raise SpecError(f'{msg} in expression {self.src!r}')

    def peek(self):
        return self.toks[self.i] if self.i < len(self.toks) else (None, None)

    def eat(self, kind=None, val=None):
        t = self.peek()
        if t[0] is None or (kind and t[0] != kind) or (val is not None and t[1] != val):
            return None
        self.i += 1
        return t

    def node(self, n, depth):
        self.nodes += 1
        if self.nodes > MAX_EXPR_NODES:
            self.err(f'more than {MAX_EXPR_NODES} terms')
        if depth > MAX_EXPR_DEPTH:
            self.err(f'nested more than {MAX_EXPR_DEPTH} levels deep (parentheses, function arguments, unary minus, ^); split it into two calcs')
        return n

    def parse(self):
        n = self.or_(0)
        if self.i != len(self.toks):
            self.err(f'unexpected {self.peek()[1]!r}')
        return n

    def or_(self, d):
        n = self.and_(d)
        while self.eat('op', '||') or self.eat('name', 'or'):
            n = self.node(('bin', 'or', n, self.and_(d)), d)
        return n

    def and_(self, d):
        n = self.not_(d)
        while self.eat('op', '&&') or self.eat('name', 'and'):
            n = self.node(('bin', 'and', n, self.not_(d)), d)
        return n

    def not_(self, d):
        if self.eat('op', '!') or self.eat('name', 'not'):
            return self.node(('un', '!', self.not_(d + 1)), d)
        return self.cmp(d)

    def cmp(self, d):
        n = self.add(d)
        t = self.peek()
        if t[0] == 'op' and t[1] in ('<', '<=', '>', '>=', '==', '!='):
            self.i += 1
            n = self.node(('bin', t[1], n, self.add(d)), d)
        return n

    def add(self, d):
        n = self.mul(d)
        while True:
            t = self.peek()
            if t[0] == 'op' and t[1] in ('+', '-'):
                self.i += 1
                n = self.node(('bin', t[1], n, self.mul(d)), d)
            else:
                return n

    def mul(self, d):
        n = self.unary(d)
        while True:
            t = self.peek()
            if t[0] == 'op' and t[1] in ('*', '/', '%'):
                self.i += 1
                n = self.node(('bin', t[1], n, self.unary(d)), d)
            else:
                return n

    def unary(self, d):
        if self.eat('op', '-'):
            return self.node(('un', '-', self.unary(d + 1)), d)
        return self.pow(d)

    def pow(self, d):
        n = self.atom(d)
        if self.eat('op', '^'):
            return self.node(('bin', '^', n, self.unary(d + 1)), d)
        return n

    def atom(self, d):
        t = self.peek()
        if t[0] == 'num':
            self.i += 1
            return self.node(('num', t[1]), d)
        if t[0] == 'name':
            self.i += 1
            name = t[1]
            if self.eat('op', '('):
                if name not in FUNCS:
                    self.err(f'unknown function {name!r} (allowed: {", ".join(sorted(FUNCS))})')
                args = []
                if not self.eat('op', ')'):
                    while True:
                        args.append(self.or_(d + 1))
                        if self.eat('op', ')'):
                            break
                        if not self.eat('op', ','):
                            self.err(f'expected "," or ")" in a call to {name}')
                lo, hi = FUNCS[name]
                if not lo <= len(args) <= hi:
                    self.err(f'{name} takes {lo if lo == hi else f"{lo} to {hi}"} argument(s), not {len(args)}')
                return self.node(('call', name, args), d)
            if name in FUNCS:
                self.err(f'{name} is a function: write {name}(...)')
            if name in ('true', 'false'):
                return self.node(('num', 1.0 if name == 'true' else 0.0), d)
            if name not in self.known:
                have = sorted(self.known)
                self.err(f'unknown name {name!r}: an expression may use only variables and calcs defined EARLIER'
                         f' (here: {", ".join(have[:12]) + (", ..." if len(have) > 12 else "") if have else "none"}), '
                         f'or x inside a curve line')
            return self.node(('var', name), d)
        if self.eat('op', '('):
            n = self.or_(d + 1)
            if not self.eat('op', ')'):
                self.err('missing ")"')
            return n
        self.err('an expression ended too soon' if t[0] is None else f'unexpected {t[1]!r}')


def parse(src, known, where=None):
    """Parse an expression to a tree. `known`: names it may use. `where` (e.g.
    "calc 'rate' expr") is put in front of any error so the author knows which
    expression to fix."""
    try:
        return _Parser(src, set(known)).parse()
    except SpecError as e:
        if where:
            raise SpecError(f'{where}: {e}') from None
        raise


def names_in(tree, acc=None):
    acc = set() if acc is None else acc
    if tree[0] == 'var':
        acc.add(tree[1])
    elif tree[0] in ('un',):
        names_in(tree[2], acc)
    elif tree[0] == 'bin':
        names_in(tree[2], acc), names_in(tree[3], acc)
    elif tree[0] == 'call':
        for a in tree[2]:
            names_in(a, acc)
    return acc


NAN = float('nan')


def _round_half_away(v, n):
    if not math.isfinite(v):
        return NAN
    f = 10.0 ** n
    r = math.floor(abs(v) * f + 0.5) / f
    return math.copysign(r, v) if r else 0.0


def _fin(v):
    return v if isinstance(v, float) and math.isfinite(v) else NAN


def evaluate(tree, env):
    k = tree[0]
    if k == 'num':
        return tree[1]
    if k == 'var':
        return env.get(tree[1], NAN)
    if k == 'un':
        v = evaluate(tree[2], env)
        return -v if tree[1] == '-' else (NAN if math.isnan(v) else (1.0 if v == 0 else 0.0))
    if k == 'bin':
        op = tree[1]
        a = evaluate(tree[2], env)
        b = evaluate(tree[3], env)
        if op in ('and', 'or'):
            if math.isnan(a) or math.isnan(b):
                return NAN
            return 1.0 if ((a != 0 and b != 0) if op == 'and' else (a != 0 or b != 0)) else 0.0
        if math.isnan(a) or math.isnan(b):
            return NAN
        if op == '+':
            return _fin(a + b)
        if op == '-':
            return _fin(a - b)
        if op == '*':
            return _fin(a * b)
        if op == '/':
            return NAN if b == 0 else _fin(a / b)
        if op == '%':
            return NAN if b == 0 else _fin(math.fmod(a, b))
        if op == '^':
            return _pow(a, b)
        return 1.0 if {'<': a < b, '<=': a <= b, '>': a > b, '>=': a >= b, '==': a == b, '!=': a != b}[op] else 0.0
    # call
    name, args = tree[1], [evaluate(a, env) for a in tree[2]]
    if name == 'if':
        c = args[0]
        return NAN if math.isnan(c) else (args[1] if c != 0 else args[2])
    if any(math.isnan(a) for a in args):
        return NAN
    if name == 'min':
        return min(args)
    if name == 'max':
        return max(args)
    if name == 'clamp':
        return NAN if args[1] > args[2] else min(max(args[0], args[1]), args[2])
    if name == 'round':
        return _round_half_away(args[0], int(args[1]) if len(args) > 1 and 0 <= args[1] <= 9 else 0)
    if name == 'floor':
        return float(math.floor(args[0]))
    if name == 'ceil':
        return float(math.ceil(args[0]))
    if name == 'abs':
        return abs(args[0])
    if name == 'sqrt':
        return NAN if args[0] < 0 else math.sqrt(args[0])
    if name == 'pow':
        return _pow(args[0], args[1])
    if name == 'log':
        return NAN if args[0] <= 0 else math.log(args[0])
    if name == 'exp':
        return NAN if args[0] > 700 else math.exp(args[0])
    return NAN


def _pow(a, b):
    try:
        if a == 0 and b < 0:
            return NAN
        r = math.pow(a, b)
    except (ValueError, OverflowError):
        return NAN
    return _fin(r)


def calc(src, env=None):
    """Parse and evaluate in one go (for tests and tools)."""
    env = env or {}
    return evaluate(parse(src, env.keys()), env)


# -------------------------------------------------------------- formatting

def fmt_num(v, prefix='', suffix='', decimals=0, commas=True):
    """One word of text: no whitespace, ever (the e-reader lays a value out as a
    single word and reserves its width, so a layout never reflows while it is
    scrubbed). NaN is an em dash."""
    if v is None or isinstance(v, float) and not math.isfinite(v):
        return '—'
    v = _round_half_away(float(v), decimals)
    neg = v < 0
    body = f'{abs(v):,.{decimals}f}' if commas else f'{abs(v):.{decimals}f}'
    return ('-' if neg and float(body.replace(',', '')) != 0 else '') + prefix + body + suffix


def _fmt_of(d):
    return dict(prefix=d.get('prefix', ''), suffix=d.get('suffix', ''), decimals=d.get('decimals', 0),
                commas=d.get('commas', True))


# -------------------------------------------------------------- validation

def _s(v, field, limit, required=True):
    if v is None or v == '':
        if required:
            raise SpecError(f'{field} is required')
        return ''
    if not isinstance(v, str):
        raise SpecError(f'{field} must be text')
    v = _CTRL.sub('', v).strip()
    if len(v) > limit:
        raise SpecError(f'{field} is longer than {limit} characters')
    if required and not v:
        raise SpecError(f'{field} is required')
    return v


def _num(v, field):
    if isinstance(v, bool) or not isinstance(v, (int, float)) or not math.isfinite(v):
        raise SpecError(f'{field} must be a number')
    return float(v)


def _fmt_fields(d, where, out):
    """prefix / suffix / decimals / commas, shared by vars, calcs and charts."""
    for k in ('prefix', 'suffix'):
        if k in d:
            if not isinstance(d[k], str) or not AFFIX_RE.match(d[k]):
                raise SpecError(f'{where}: {k} must be up to 8 characters with no spaces or braces')
            out[k] = d[k]
    if 'decimals' in d:
        if isinstance(d['decimals'], bool) or not isinstance(d['decimals'], int) or not 0 <= d['decimals'] <= 4:
            raise SpecError(f'{where}: decimals must be a whole number from 0 to 4')
        out['decimals'] = d['decimals']
    if 'commas' in d:
        if not isinstance(d['commas'], bool):
            raise SpecError(f'{where}: commas must be true or false')
        out['commas'] = d['commas']


def _name(v, where, taken):
    if not isinstance(v, str) or not NAME_RE.match(v):
        raise SpecError(f'{where}: name must be lower-case letters, digits and _ , starting with a letter (got {v!r})')
    if v in RESERVED:
        raise SpecError(f'{where}: {v!r} is reserved')
    if v in taken:
        raise SpecError(f'{where}: the name {v!r} is used twice')
    return v


def snap(v, var):
    """Clamp to the range and snap to the step grid (what the device does)."""
    lo, hi, st = var['min'], var['max'], var['step']
    v = min(max(v, lo), hi)
    return round(round((v - lo) / st) * st + lo, 10)


def validate_spec(spec):
    """Check a spec and return it normalised (only known keys, strings cleaned,
    numbers as floats, defaults filled in). Raises SpecError with a message that
    says which part is wrong."""
    if not isinstance(spec, dict):
        raise SpecError('spec must be an object')
    if len(json.dumps(spec, ensure_ascii=False)) > MAX_SPEC_BYTES:
        raise SpecError(f'spec is larger than {MAX_SPEC_BYTES // 1024} KB')
    if spec.get('v', SPEC_VERSION) != SPEC_VERSION:
        raise SpecError(f'spec version {spec.get("v")!r} is not supported (this server reads v{SPEC_VERSION})')
    out = {'v': SPEC_VERSION, 'title': _s(spec.get('title'), 'title', 300), 'vars': [], 'calcs': [], 'blocks': []}
    names, env, kinds = set(), {}, {}

    vars_ = spec.get('vars') or []
    if not isinstance(vars_, list) or len(vars_) > MAX_VARS:
        raise SpecError(f'vars must be a list of at most {MAX_VARS}')
    for i, v in enumerate(vars_):
        w = f'vars[{i}]'
        if not isinstance(v, dict):
            raise SpecError(f'{w} must be an object')
        name = _name(v.get('name'), w, names)
        names.add(name)
        w = f'var {name!r}'
        typ = v.get('type', 'number')
        n = {'name': name, 'label': _s(v.get('label') or name, f'{w} label', MAX_LABEL), 'type': typ}
        if typ == 'choice':
            opts = v.get('options')
            if not isinstance(opts, list) or not 2 <= len(opts) <= MAX_OPTIONS:
                raise SpecError(f'{w}: options must be a list of 2 to {MAX_OPTIONS}')
            seen, no = set(), []
            for j, o in enumerate(opts):
                if not isinstance(o, dict):
                    raise SpecError(f'{w}: option {j} must be an object')
                oid = o.get('id')
                if not isinstance(oid, str) or not ID_RE.match(oid) or oid in seen:
                    raise SpecError(f'{w}: option {j} needs a unique id (lower-case letters, digits, - or _)')
                seen.add(oid)
                item = {'id': oid, 'label': _s(o.get('label'), f'{w} option {oid} label', 40)}
                if o.get('detail'):
                    item['detail'] = _s(o['detail'], f'{w} option {oid} detail', 120, False)
                item['value'] = _num(o.get('value', j), f'{w} option {oid} value')
                no.append(item)
            n['options'] = no
            n['value'] = v.get('value', no[0]['id'])
            if n['value'] not in seen:
                raise SpecError(f'{w}: value {n["value"]!r} is not one of the option ids')
            env[name] = next(o['value'] for o in no if o['id'] == n['value'])
        elif typ == 'number':
            lo, hi, st = _num(v.get('min'), f'{w} min'), _num(v.get('max'), f'{w} max'), _num(v.get('step', 1), f'{w} step')
            if not lo < hi:
                raise SpecError(f'{w}: min must be below max')
            if st <= 0 or (hi - lo) / st > 20000:
                raise SpecError(f'{w}: step must be above 0 and fine enough for at most 20000 steps')
            n.update(min=lo, max=hi, step=st)
            val = _num(v.get('value', lo), f'{w} value')
            if not lo <= val <= hi:
                raise SpecError(f'{w}: value {val:g} is outside {lo:g} to {hi:g}')
            n['value'] = snap(val, n)
            _fmt_fields(v, w, n)
            env[name] = n['value']
        else:
            raise SpecError(f'{w}: type must be "number" or "choice" (got {typ!r})')
        kinds[name] = n
        out['vars'].append(n)

    calcs = spec.get('calcs') or []
    if not isinstance(calcs, list) or len(calcs) > MAX_CALCS:
        raise SpecError(f'calcs must be a list of at most {MAX_CALCS}')
    for i, c in enumerate(calcs):
        w = f'calcs[{i}]'
        if not isinstance(c, dict):
            raise SpecError(f'{w} must be an object')
        name = _name(c.get('name'), w, names)
        w = f'calc {name!r}'
        tree = parse(_s(c.get('expr'), f'{w} expr', MAX_EXPR), env.keys(), f'{w} expr')
        n = {'name': name, 'label': _s(c.get('label') or name, f'{w} label', MAX_LABEL), 'expr': c['expr'].strip()}
        _fmt_fields(c, w, n)
        names.add(name)
        env[name] = evaluate(tree, env)
        kinds[name] = n
        out['calcs'].append(n)

    blocks = spec.get('blocks')
    if not isinstance(blocks, list) or not blocks:
        raise SpecError('blocks must be a non-empty list')
    if len(blocks) > MAX_BLOCKS:
        raise SpecError(f'more than {MAX_BLOCKS} blocks')
    n_images = 0
    for i, b in enumerate(blocks):
        w = f'blocks[{i}]'
        if not isinstance(b, dict) or b.get('t') not in BLOCK_TYPES:
            raise SpecError(f'{w}: t must be one of {", ".join(BLOCK_TYPES)} (got {b.get("t") if isinstance(b, dict) else b!r})')
        t = b['t']
        w = f'blocks[{i}] ({t})'
        nb = {'t': t}
        if t == 'heading':
            nb['text'] = _s(b.get('text'), f'{w} text', 160)
            nb['level'] = b.get('level', 2)
            if nb['level'] not in (1, 2, 3):
                raise SpecError(f'{w}: level must be 1, 2 or 3')
        elif t in ('prose', 'callout'):
            nb['text'] = _s(b.get('text'), f'{w} text', MAX_TEXT)
            _check_template(nb['text'], w, kinds, in_prose=True)
            if t == 'callout':
                nb['tone'] = b.get('tone', 'note')
                if nb['tone'] not in ('note', 'warn', 'decision'):
                    raise SpecError(f'{w}: tone must be note, warn or decision')
        elif t in ('slider', 'options'):
            v = kinds.get(b.get('var'))
            want = 'number' if t == 'slider' else 'choice'
            if not v or v.get('type') != want:
                raise SpecError(f'{w}: var must name a {want} variable (got {b.get("var")!r})')
            nb['var'] = v['name']
            if b.get('prompt'):
                nb['prompt'] = _s(b['prompt'], f'{w} prompt', 200, False)
        elif t == 'chart':
            nb.update(_chart(b, w, kinds, env))
        elif t == 'image':
            iid = b.get('image')
            if not isinstance(iid, str) or not ID_RE.match(iid):
                raise SpecError(f'{w}: image must be the id of an uploaded image (images: [{{"id": ..., "data_base64": ...}}])')
            nb['image'] = iid
            nb['alt'] = _s(b.get('alt'), f'{w} alt', 200, False)
            nb['caption'] = _s(b.get('caption'), f'{w} caption', 200, False)
            if not nb['alt'] and not nb['caption']:
                raise SpecError(f'{w}: give alt or caption (it is what an old reader shows in its place)')
            n_images += 1
        elif t == 'table':
            nb.update(_table(b, w, kinds))
        out['blocks'].append(nb)
    if n_images > MAX_IMAGES:
        raise SpecError(f'more than {MAX_IMAGES} image blocks')
    if out['blocks'] and out['blocks'][0]['t'] == 'heading' and out['blocks'][0]['text'].lower() == out['title'].lower():
        # the reader's block parser drops a first heading that repeats the title (the title is shown above page one anyway)
        out['blocks'].pop(0)
        out['_dropped'] = 'the first heading repeated the title, so it was left out (the title is shown above the first page)'
    if not any(b['t'] in ('slider', 'options') for b in out['blocks']) and not any(
            _has_token_of_number_var(b, kinds) for b in out['blocks']):
        raise SpecError('nothing here is interactive: add a slider, options, or prose that uses a number variable ({name})')
    return out


def _has_token_of_number_var(b, kinds):
    for text in _texts_of(b):
        for m in TOKEN_RE.finditer(text):
            if m.group(1) and kinds.get(m.group(1), {}).get('type') == 'number' and 'expr' not in kinds[m.group(1)]:
                return True
    return False


def _texts_of(b):
    if b['t'] in ('prose', 'callout'):
        return [b['text']]
    if b['t'] == 'table':
        return [c for row in b['rows'] for c in row]
    return []


def _check_template(text, w, kinds, in_prose=False):
    for m in TOKEN_RE.finditer(text):
        name = m.group(1)
        if name is None:
            continue
        k = kinds.get(name)
        if not k:
            raise SpecError(f'{w}: {{{name}}} is not a variable or calc; defined: {", ".join(sorted(kinds)) or "none"} (write {{{{ for a literal brace)')
        if k.get('type') == 'choice':
            raise SpecError(f'{w}: {{{name}}} is a choice; show it with an options block, or use a calc that reads it')
    stripped = TOKEN_RE.sub('', text)
    if '{' in stripped or '}' in stripped:
        raise SpecError(f'{w}: a stray brace (write {{{{ and }}}} for literal braces)')


def _chart(b, w, kinds, env):
    kind = b.get('kind', 'bar')
    if kind not in ('bar', 'curve'):
        raise SpecError(f'{w}: kind must be "bar" or "curve"')
    out = {'kind': kind, 'title': _s(b.get('title'), f'{w} title', 120, False)}
    _fmt_fields(b, w, out)
    if kind == 'bar':
        items = b.get('items')
        if not isinstance(items, list) or not 1 <= len(items) <= MAX_BARS:
            raise SpecError(f'{w}: items must be a list of 1 to {MAX_BARS} bars')
        out['items'] = []
        for j, it in enumerate(items):
            if not isinstance(it, dict):
                raise SpecError(f'{w}: bar {j} must be an object')
            parse(_s(it.get('expr'), f'{w} bar {j} expr', MAX_EXPR), env.keys(), f'{w} bar {j} expr')
            s = it.get('series', 0)
            if s not in (0, 1, 2, 3):
                raise SpecError(f'{w}: bar {j} series must be 0 to 3 (it picks the colour)')
            out['items'].append({'label': _s(it.get('label'), f'{w} bar {j} label', 40), 'expr': it['expr'].strip(), 'series': s})
        if b.get('target') is not None:
            parse(_s(b['target'], f'{w} target', MAX_EXPR), env.keys(), f'{w} target')
            out['target'] = b['target'].strip()
            out['target_label'] = _s(b.get('target_label'), f'{w} target_label', 40, False)
    else:
        lines = b.get('lines')
        if not isinstance(lines, list) or not 1 <= len(lines) <= MAX_LINES:
            raise SpecError(f'{w}: lines must be a list of 1 to {MAX_LINES} curves')
        xs = dict(env, x=0.0)
        out['lines'] = []
        for j, ln in enumerate(lines):
            if not isinstance(ln, dict):
                raise SpecError(f'{w}: line {j} must be an object')
            parse(_s(ln.get('expr'), f'{w} line {j} expr', MAX_EXPR), xs.keys(), f'{w} line {j} expr')
            out['lines'].append({'label': _s(ln.get('label'), f'{w} line {j} label', 40), 'expr': ln['expr'].strip()})
        lo, hi = _num(b.get('xmin'), f'{w} xmin'), _num(b.get('xmax'), f'{w} xmax')
        if not lo < hi:
            raise SpecError(f'{w}: xmin must be below xmax')
        out.update(xmin=lo, xmax=hi, xlabel=_s(b.get('xlabel'), f'{w} xlabel', 40, False))
        if b.get('mark') is not None:   # a vertical marker, e.g. the variable being scrubbed
            parse(_s(b['mark'], f'{w} mark', MAX_EXPR), env.keys(), f'{w} mark')
            out['mark'] = b['mark'].strip()
    return out


def _table(b, w, kinds):
    cols, rows = b.get('columns'), b.get('rows')
    if not isinstance(cols, list) or not 1 <= len(cols) <= MAX_TABLE_COLS:
        raise SpecError(f'{w}: columns must be a list of 1 to {MAX_TABLE_COLS}')
    if not isinstance(rows, list) or not 1 <= len(rows) <= MAX_TABLE_ROWS:
        raise SpecError(f'{w}: rows must be a list of 1 to {MAX_TABLE_ROWS}')
    out = {'columns': [], 'rows': [], 'edit': False}
    for j, c in enumerate(cols):
        c = {'label': c} if isinstance(c, str) else c
        if not isinstance(c, dict):
            raise SpecError(f'{w}: column {j} must be text or an object')
        out['columns'].append({'label': _s(c.get('label'), f'{w} column {j} label', 40, False),
                               'align': c.get('align', 'left' if j == 0 else 'right')})
        if out['columns'][-1]['align'] not in ('left', 'right'):
            raise SpecError(f'{w}: column {j} align must be left or right')
    for r, row in enumerate(rows):
        if not isinstance(row, list) or len(row) != len(cols):
            raise SpecError(f'{w}: row {r} must have {len(cols)} cells')
        cells = []
        for j, cell in enumerate(row):
            cell = str(cell) if isinstance(cell, (int, float)) and not isinstance(cell, bool) else cell
            cell = _s(cell, f'{w} row {r} cell {j}', 120, False)
            _check_template(cell, f'{w} row {r} cell {j}', kinds)
            cells.append(cell)
        out['rows'].append(cells)
    if b.get('title'):
        out['title'] = _s(b['title'], f'{w} title', 120, False)
    # Slice 1: a cell that is just {number_var} is scrubbed in place; typing into
    # a cell (edit: true, free text and numbers) is reserved for the next slice.
    return out


# ---------------------------------------------------------------- values

def env_of(spec, state_vars=None):
    """Names -> numbers, for the variables as set (defaults where unset) and
    every calc after them."""
    state_vars = state_vars or {}
    env = {}
    for v in spec['vars']:
        val = state_vars.get(v['name'], v['value'])
        if v.get('type') == 'choice':
            opt = next((o for o in v['options'] if o['id'] == val), v['options'][0])
            env[v['name']] = opt['value']
        else:
            env[v['name']] = float(val)
    for c in spec['calcs']:
        env[c['name']] = evaluate(parse(c['expr'], env.keys()), env)
    return env


def display(item, env):
    return fmt_num(env.get(item['name']), **_fmt_of(item))


def resolve(text, spec, env):
    """A template with {names} filled in (the fallback body's wording)."""
    items = {i['name']: i for i in spec['vars'] + spec['calcs']}

    def sub(m):
        if m.group(0) == '{{':
            return '{'
        if m.group(0) == '}}':
            return '}'
        return display(items[m.group(1)], env)
    return TOKEN_RE.sub(sub, text)


def fallback_paragraphs(spec):
    """One paragraph of plain text per spec block, in order, at the defaults:
    what an old device build, the web reader and ink anchoring see. Paragraph N
    is block N. A value is one word, so word counts match the device's layout."""
    env = env_of(spec)
    items = {i['name']: i for i in spec['vars'] + spec['calcs']}
    out = []
    for b in spec['blocks']:
        t = b['t']
        if t == 'heading':
            out.append(b['text'])
        elif t in ('prose', 'callout'):
            out.append(resolve(b['text'], spec, env))
        elif t == 'slider':
            v = items[b['var']]
            out.append(f'{v["label"]}: {display(v, env)} (slide from {fmt_num(v["min"], **_fmt_of(v))} to {fmt_num(v["max"], **_fmt_of(v))}).')
        elif t == 'options':
            v = items[b['var']]
            sel = next(o for o in v['options'] if o['id'] == v['value'])
            lead = b.get('prompt') or v['label']
            out.append(f'{lead} Options: ' + '; '.join(o['label'] for o in v['options']) + f'. Chosen: {sel["label"]}.')
        elif t == 'chart':
            f = _fmt_of(b)
            if b['kind'] == 'bar':
                bars = '; '.join(f'{i["label"]} {fmt_num(evaluate(parse(i["expr"], env.keys()), env), **f)}' for i in b['items'])
                out.append(f'Chart{": " + b["title"] if b.get("title") else ""}. {bars}.')
            else:
                out.append(f'Chart{": " + b["title"] if b.get("title") else ""}. Curves: ' + '; '.join(l['label'] for l in b['lines']) + '.')
        elif t == 'image':
            out.append(f'Illustration: {b["caption"] or b["alt"]}')
        elif t == 'table':
            head = ' | '.join(c['label'] for c in b['columns'])
            rows = '. '.join(' | '.join(resolve(c, spec, env) for c in r) for r in b['rows'])
            out.append(f'Table{": " + b["title"] if b.get("title") else ""}. {head}. {rows}.')
    return out


def fallback_html(spec):
    from html import escape
    parts = []
    for b, text in zip(spec['blocks'], fallback_paragraphs(spec)):
        text = escape(text)
        parts.append(f'<h{b["level"]}>{text}</h{b["level"]}>' if b['t'] == 'heading' else f'<p>{text}</p>')
    return '\n'.join(parts)


# ---------------------------------------------------------------- images

def prepare_images(images, spec):
    """Validate uploads and return {id: (mime, bytes, w, h)}; every image block
    must have its upload, every upload a block."""
    import base64
    images = images or []
    if not isinstance(images, list):
        raise SpecError('images must be a list of {"id", "data_base64"}')
    if len(images) > MAX_IMAGES:
        raise SpecError(f'more than {MAX_IMAGES} images')
    out, total = {}, 0
    for i, im in enumerate(images):
        if not isinstance(im, dict) or not isinstance(im.get('id'), str) or not ID_RE.match(im['id']):
            raise SpecError(f'images[{i}] needs an id (lower-case letters, digits, - or _)')
        if im['id'] in out:
            raise SpecError(f'image id {im["id"]!r} is used twice')
        try:
            raw = base64.b64decode(im.get('data_base64') or '', validate=False)
        except Exception:
            raise SpecError(f'image {im["id"]!r}: data_base64 is not base64')
        if not raw:
            raise SpecError(f'image {im["id"]!r} is empty')
        if len(raw) > MAX_IMAGE_BYTES * 4:
            raise SpecError(f'image {im["id"]!r} is larger than {MAX_IMAGE_BYTES * 4 // 1024} KB before scaling')
        out[im['id']] = _normalise_image(im['id'], raw)
        total += len(out[im['id']][1])
    if total > MAX_IMAGES_TOTAL:
        raise SpecError(f'images add up to {total // 1024} KB after scaling; the limit is {MAX_IMAGES_TOTAL // 1024} KB')
    used = {b['image'] for b in spec['blocks'] if b['t'] == 'image'}
    if used - set(out):
        raise SpecError(f'image block(s) name an image that was not uploaded: {", ".join(sorted(used - set(out)))}')
    if set(out) - used:
        raise SpecError(f'uploaded image(s) no block uses: {", ".join(sorted(set(out) - used))}')
    return out


def _normalise_image(iid, raw):
    """PNG or JPEG in; scaled to MAX_IMAGE_SIDE wide at most; PNG if it has
    transparency or few colours (a diagram), else JPEG; bounded in bytes."""
    try:
        from PIL import Image
        im = Image.open(io.BytesIO(raw))
        im.load()
    except Exception:
        raise SpecError(f'image {iid!r} is not a readable PNG or JPEG')
    if im.format not in ('PNG', 'JPEG'):
        raise SpecError(f'image {iid!r} must be PNG or JPEG, not {im.format}')
    if im.width * im.height > 24_000_000:
        raise SpecError(f'image {iid!r} is too large ({im.width}x{im.height})')
    if im.width > MAX_IMAGE_SIDE:
        im = im.resize((MAX_IMAGE_SIDE, max(1, round(im.height * MAX_IMAGE_SIDE / im.width))), Image.LANCZOS)
    flat = im.convert('RGBA')
    has_alpha = flat.getchannel('A').getextrema()[0] < 255
    if has_alpha:
        bg = Image.new('RGB', flat.size, (255, 255, 255))
        bg.paste(flat, mask=flat.getchannel('A'))
        im = bg
    else:
        im = im.convert('RGB')
    best = None
    for fmt, kw in (('PNG', {'optimize': True}), ('JPEG', {'quality': 88, 'optimize': True}),
                    ('JPEG', {'quality': 72, 'optimize': True})):
        buf = io.BytesIO()
        im.save(buf, fmt, **kw)
        data = buf.getvalue()
        if best is None or len(data) < len(best[1]):
            best = ('image/png' if fmt == 'PNG' else 'image/jpeg', data)
        if len(data) <= MAX_IMAGE_BYTES and fmt == 'PNG':
            break          # a PNG that fits is kept: diagrams stay crisp
    if len(best[1]) > MAX_IMAGE_BYTES:
        raise SpecError(f'image {iid!r} is {len(best[1]) // 1024} KB after scaling; the limit is {MAX_IMAGE_BYTES // 1024} KB each')
    return best[0], best[1], im.width, im.height


# ------------------------------------------------------------- storage

def spec_hash(spec):
    return hashlib.sha1(json.dumps(spec, sort_keys=True, ensure_ascii=False).encode()).hexdigest()[:16]


def store_new(cur, article_id, spec, images):
    now = store.now()
    cur.execute('''INSERT INTO reactive_docs (article_id, spec, spec_hash, state, state_rev, created_at, updated_at)
                   VALUES (?, ?, ?, '{}', 0, ?, ?)''', (article_id, store.dumps(spec), spec_hash(spec), now, now))
    for iid, (mime, data, w, h) in images.items():
        cur.execute('''INSERT INTO reactive_images (article_id, image_id, sha, mime, w, h, data)
                       VALUES (?, ?, ?, ?, ?, ?, ?)''',
                    (article_id, iid, hashlib.sha1(data).hexdigest()[:16], mime, w, h, data))


def load(cur, article_id):
    r = cur.execute('SELECT * FROM reactive_docs WHERE article_id = ?', (article_id,)).fetchone()
    if not r:
        return None
    d = dict(r)
    d['spec'] = store.loads(d['spec'], {})
    d['state'] = store.loads(d['state'], {}) or {}
    return d


def images_of(cur, article_id):
    return [dict(r) for r in cur.execute('SELECT image_id, sha, mime, w, h FROM reactive_images WHERE article_id = ? '
                                         'ORDER BY image_id', (article_id,)).fetchall()]


def image_data(cur, article_id, image_id):
    r = cur.execute('SELECT mime, data FROM reactive_images WHERE article_id = ? AND image_id = ?',
                    (article_id, image_id)).fetchone()
    return (r['mime'], bytes(r['data'])) if r else None


def meta_for(cur, article_id):
    """What /api/kobo/sync lists with a reactive instant (the "reactive" key):
    enough for the device to know whether its copy is current."""
    r = cur.execute('SELECT spec_hash, state_rev, state_ts FROM reactive_docs WHERE article_id = ?', (article_id,)).fetchone()
    if not r:
        return None
    return {'v': SPEC_VERSION, 'hash': r['spec_hash'], 'rev': r['state_rev'] or 0, 'state_ts': r['state_ts']}


def device_payload(cur, article_id):
    d = load(cur, article_id)
    if not d:
        return None
    return {'v': SPEC_VERSION, 'hash': d['spec_hash'], 'spec': d['spec'], 'state': {'vars': d['state'].get('vars', {}),
            'ts': d['state_ts'], 'rev': d['state_rev'] or 0},
            'images': [{'id': i['image_id'], 'sha': i['sha'], 'w': i['w'], 'h': i['h']} for i in images_of(cur, article_id)]}


# --------------------------------------------------------------- state

def clean_state_vars(spec, given):
    """The device's inputs, checked against the spec: unknown names are an
    error (a stale op for another spec), numbers are clamped and snapped, a
    choice must be one of its options."""
    if not isinstance(given, dict) or len(json.dumps(given)) > MAX_STATE_BYTES:
        raise ValueError('reactive-state needs vars (an object)')
    by = {v['name']: v for v in spec['vars']}
    out = {}
    for name, val in given.items():
        v = by.get(name)
        if not v:
            raise ValueError(f'no variable {name!r} in this document')
        if v['type'] == 'choice':
            if val not in {o['id'] for o in v['options']}:
                raise ValueError(f'{val!r} is not an option of {name!r}')
            out[name] = val
        else:
            if isinstance(val, bool) or not isinstance(val, (int, float)) or not math.isfinite(val):
                raise ValueError(f'{name!r} must be a number')
            out[name] = snap(float(val), v)
    return out


def apply_state(cur, article_id, given, ts=None, device=None, actor='user'):
    """The owner's inputs from the device (op "reactive-state"). The newest
    write wins as a whole set; an older one (a retry after a newer) changes
    nothing. Emits instant.state to the sender with what changed. Returns
    {"changed": {...}, "rev": n} or {"stale": True}."""
    from . import events
    r = cur.execute('SELECT added_by, instant FROM articles WHERE id = ?', (article_id,)).fetchone()
    d = load(cur, article_id)
    if not r or not d:
        raise ValueError(f'no reactive document {article_id!r}')
    ts = store.parse_time(ts, 'ts') if ts else store.now()
    if d['state_ts'] and ts < d['state_ts']:
        return {'stale': True}
    spec = d['spec']
    new = clean_state_vars(spec, given)
    old = d['state'].get('vars', {})
    base = {v['name']: v['value'] for v in spec['vars']}
    merged = {**old, **new}
    changed = {}
    for name, val in new.items():
        before = old.get(name, base[name])
        if before != val:
            changed[name] = {'from': before, 'to': val}
    if not changed and old:
        cur.execute('UPDATE reactive_docs SET state_ts = ? WHERE article_id = ?', (ts, article_id))
        return {'changed': {}, 'rev': d['state_rev'] or 0}
    rev = (d['state_rev'] or 0) + 1
    cur.execute('''UPDATE reactive_docs SET state = ?, state_ts = ?, state_device = ?, state_rev = ?, updated_at = ?
                   WHERE article_id = ?''', (store.dumps({'vars': merged}), ts, device, rev, store.now(), article_id))
    if changed:
        labels = {v['name']: v['label'] for v in spec['vars']}
        events.emit(cur, 'instant.state', actor, article_id=article_id, subject=f'document:{article_id}',
                    audience=r['added_by'],
                    data={'device': device, 'rev': rev, 'changed': {k: dict(v, label=labels[k]) for k, v in changed.items()}})
    return {'changed': changed, 'rev': rev}


def read_state(cur, article_id):
    """The document as the owner has it set now: every input (with what it was
    sent as and whether the owner moved it), every computed value, a one-line
    summary an agent can quote, and where it all came from."""
    d = load(cur, article_id)
    a = cur.execute('SELECT title, added_by, created_at, reading_expires_at, instant_saved_at, archived FROM articles WHERE id = ?',
                    (article_id,)).fetchone()
    if not d or not a:
        raise store.NotFound(f'no reactive document {article_id!r}')
    spec, set_ = d['spec'], d['state'].get('vars', {})
    env = env_of(spec, set_)
    inputs, lines = [], []
    for v in spec['vars']:
        cur_val = set_.get(v['name'], v['value'])
        moved = cur_val != v['value']
        if v['type'] == 'choice':
            opt = next(o for o in v['options'] if o['id'] == cur_val)
            was = next(o for o in v['options'] if o['id'] == v['value'])
            item = {'name': v['name'], 'label': v['label'], 'type': 'choice', 'value': cur_val, 'display': opt['label'],
                    'option_value': opt['value'], 'sent_as': v['value'], 'changed': moved,
                    'options': [o['id'] for o in v['options']]}
            lines.append(f'{v["label"]}: {opt["label"]}' + (f' (sent as {was["label"]})' if moved else ''))
        else:
            f = _fmt_of(v)
            item = {'name': v['name'], 'label': v['label'], 'type': 'number', 'value': cur_val,
                    'display': fmt_num(cur_val, **f), 'sent_as': v['value'], 'min': v['min'], 'max': v['max'], 'changed': moved}
            lines.append(f'{v["label"]}: {item["display"]}' + (f' (sent as {fmt_num(v["value"], **f)})' if moved else ''))
        inputs.append(item)
    computed = [{'name': c['name'], 'label': c['label'], 'value': None if math.isnan(env[c['name']]) else env[c['name']],
                 'display': display(c, env)} for c in spec['calcs']]
    lines += [f'{c["label"]}: {c["display"]}' for c in computed]
    return {
        'id': article_id, 'title': a['title'], 'sender': a['added_by'], 'sent_at': a['created_at'],
        'expires_at': None if a['instant_saved_at'] else a['reading_expires_at'], 'kept_forever': bool(a['instant_saved_at']),
        'archived': bool(a['archived']),
        'owner_has_set_inputs': d['state_ts'] is not None,
        'state': {'rev': d['state_rev'] or 0, 'updated_at': d['state_ts'], 'device': d['state_device'],
                  'set_by': 'owner, on the e-reader' if d['state_ts'] else None},
        'inputs': inputs, 'computed': computed, 'summary': '; '.join(lines),
        'spec_hash': d['spec_hash'],
    }
