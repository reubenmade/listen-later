# msbcscan.py CAPTURE.raw : check a /dev/btcvsd capture (32-byte records:
# 30 payload bytes + LE u16 valid flag) carrying mSBC (HFP wideband).
# For every 60-byte transparent frame (2-byte H2 header, 57-byte mSBC frame,
# 1 pad) it checks the H2 sync/sequence and the mSBC CRC-8, and compares that
# with the controller's valid flags, so "invalid" records can be told apart
# from real air losses. Also prints loss over time (per second).
import sys, struct
d = open(sys.argv[1], 'rb').read()
recs = [(d[i:i+30], struct.unpack('<H', d[i+30:i+32])[0]) for i in range(0, len(d) - 31, 32)]
SEQ = {0x08: 0, 0x38: 1, 0xc8: 2, 0xf8: 3}

def crc8(bits):  # SBC CRC: poly x^8+x^4+x^3+x^2+1 (0x1D), init 0x0F
    crc = 0x0F
    for b in bits:
        top = (crc >> 7) & 1
        crc = (crc << 1) & 0xFF
        if top ^ b: crc ^= 0x1D
    return crc

def bitsof(bs, n=None):
    out = []
    for x in bs:
        for k in range(7, -1, -1): out.append((x >> k) & 1)
    return out if n is None else out[:n]

def msbc_ok(f):  # f = 57-byte mSBC frame
    if len(f) < 57 or f[0] != 0xAD or f[1] != 0 or f[2] != 0: return False
    # CRC over bytes 1..2 and the 8 four-bit scale factors (bytes 4..7)
    return crc8(bitsof(f[1:3]) + bitsof(f[4:8])) == f[3]

stream = b''.join(r[0] for r in recs)
flags = [r[1] for r in recs]
# find alignment: offset where 01 x8 AD repeats every 60 bytes
best = max(range(60), key=lambda o: sum(1 for i in range(o, len(stream) - 3, 60)
                                         if stream[i] == 1 and stream[i+1] in SEQ and stream[i+2] == 0xAD))
print('records', len(recs), 'invalid-flagged', flags.count(0), '(%.1f%%)' % (100.0 * flags.count(0) / max(1, len(recs))),
      'frame alignment offset', best, '(record-aligned)' if best % 30 == 0 else '(NOT record aligned)')
rows = []
prev = None
for i in range(best, len(stream) - 59, 60):
    fr = stream[i:i+60]
    r0 = i // 30
    fl = (flags[r0], flags[min(r0 + 1, len(flags) - 1)])
    h2 = fr[0] == 1 and fr[1] in SEQ
    ok = h2 and msbc_ok(fr[2:59])
    seq = SEQ.get(fr[1]) if h2 else None
    gap = None
    if seq is not None and prev is not None: gap = (seq - prev - 1) % 4
    if seq is not None: prev = seq
    rows.append((i, fl, h2, ok, seq, gap))
n = len(rows)
both = sum(1 for r in rows if r[1] == (1, 1))
cat = {}
for r in rows:
    k = ('flag-valid' if r[1] == (1, 1) else 'flag-INVALID', 'crc-ok' if r[3] else ('h2-ok/crc-bad' if r[2] else 'no-h2'))
    cat[k] = cat.get(k, 0) + 1
print('frames', n)
for k in sorted(cat): print('  %-14s %-14s %5d' % (k[0], k[1], cat[k]))
seqgaps = sum(1 for r in rows if r[5])
print('H2 sequence discontinuities:', seqgaps)
# zero / repeated content in invalid frames?
inv = [stream[r[0]:r[0]+60] for r in rows if r[1] != (1, 1)]
zero = sum(1 for f in inv if f.count(0) > 55)
print('invalid frames that are all-zero:', zero)
# over time: 7.5 ms per frame
per = {}
for idx, r in enumerate(rows):
    s = int(idx * 0.0075)
    a = per.setdefault(s, [0, 0, 0])
    a[0] += 1; a[1] += r[1] != (1, 1); a[2] += not r[3]
print('second: frames flagged-invalid crc-bad')
for s in sorted(per): print('  %3d: %4d %4d %4d' % (s, *per[s]))
# run lengths of flagged-invalid frames
runs = []; c = 0
for r in rows:
    if r[1] != (1, 1): c += 1
    elif c: runs.append(c); c = 0
if c: runs.append(c)
from collections import Counter
print('invalid run lengths:', sorted(Counter(runs).items()))
# position within the 3-packet interrupt group (records come 6 per irq)
pos = Counter(((r[0] // 30) % 6) // 2 for r in rows if r[1] != (1, 1))
print('invalid by position in irq group (0..2):', dict(pos))
