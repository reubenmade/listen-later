"""Make the fixtures kobo/app's reactive tests and simulator read, from the
SERVER's own code, so the device is tested against exactly what the server
would send:

    kobo/app/testdata/reactive-cac.rx.json    GET /api/kobo/reactive/<id>   (spec, inputs, images)
    kobo/app/testdata/reactive-cac.body.json  GET /api/kobo/articles/<id>   (the plain-text body)
    kobo/app/testdata/reactive-cac-funnel.png the illustration
    kobo/app/testdata/reactive-popcorn.{rx,body}.json + reactive-popcorn-<image id>.png
                                              the showcase, docs/examples/reactive-popcorn.json as pushed

The spec is docs/examples/reactive-cac-whatif.json with an illustration block
added (the example itself has none, so it can be pushed as is). Run from the
repository root:  python3 tools/reactive_testdata.py
"""

import copy
import hashlib
import io
import json
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, ROOT)
os.environ.setdefault('DATABASE_PATH', '/tmp/reactive-testdata.sqlite')

from pkm import reactive  # noqa: E402

OUT = os.path.join(ROOT, 'kobo', 'app', 'testdata')


def funnel():
    from PIL import Image, ImageDraw, ImageFont
    w, h = 1000, 380
    im = Image.new('RGB', (w, h), (255, 255, 255))
    d = ImageDraw.Draw(im)
    font = ImageFont.load_default(size=30)
    rows = [('Saw an ad', 1.0, (222, 118, 22)), ('Clicked through', 0.62, (24, 138, 92)), ('Joined', 0.2, (184, 48, 128))]
    rh, gap = 100, 22
    for i, (label, share, col) in enumerate(rows):
        bw = int((w - 80) * share)
        x0, y0 = (w - bw) // 2, 14 + i * (rh + gap)
        d.rounded_rectangle([x0, y0, x0 + bw, y0 + rh], radius=18, fill=col)
        tw = d.textlength(label, font=font)
        d.text(((w - tw) / 2, y0 + rh / 2 - 17), label, font=font, fill=(255, 255, 255))
    buf = io.BytesIO()
    im.save(buf, 'PNG', optimize=True)
    return buf.getvalue(), w, h


def emit(name, spec, files):
    """Write the fixtures for one document. files: {image id: png bytes}."""
    import base64
    import kobo_sync
    spec = reactive.validate_spec(spec)
    imgs = reactive.prepare_images([{'id': i, 'data_base64': base64.b64encode(b).decode()} for i, b in files.items()], spec)
    listing = []
    for iid, (mime, data, iw, ih) in imgs.items():
        sha = hashlib.sha1(data).hexdigest()[:16]
        ext = 'png' if mime == 'image/png' else 'jpg'
        listing.append({'id': iid, 'sha': sha, 'w': iw, 'h': ih})
        with open(os.path.join(OUT, f'reactive-{name}-{iid}.{ext}'), 'wb') as f:
            f.write(data)
        print(f'  image {iid}: {iw}x{ih} {mime} {len(data)} bytes')
    payload = {'v': 1, 'hash': reactive.spec_hash(spec), 'spec': spec, 'state': {'vars': {}, 'ts': None, 'rev': 0},
               'images': listing}
    with open(os.path.join(OUT, f'reactive-{name}.rx.json'), 'w') as f:
        json.dump(payload, f, indent=1, ensure_ascii=False)
    blocks, _ = kobo_sync.html_to_blocks(reactive.fallback_html(spec), spec['title'], None)
    assert len(blocks) == len(spec['blocks']), (len(blocks), len(spec['blocks']))
    body = {'id': f'rx-{name}-test', 'title': spec['title'], 'kind': 'article', 'author': '', 'source': '', 'hash': 'rxtest',
            'words': sum(len(b['text'].split()) for b in blocks), 'mins': 3, 'dek': '', 'images': 0, 'lv': 1,
            'blocks': blocks, 'toc': []}
    with open(os.path.join(OUT, f'reactive-{name}.body.json'), 'w') as f:
        json.dump(body, f, indent=1, ensure_ascii=False)
    print(f'{name}: {len(spec["blocks"])} blocks, {len(listing)} images')


def main():
    os.makedirs(OUT, exist_ok=True)
    with open(os.path.join(ROOT, 'docs', 'examples', 'reactive-cac-whatif.json')) as f:
        raw = copy.deepcopy(json.load(f))
    raw['blocks'].insert(2, {'t': 'image', 'image': 'funnel', 'alt': 'A funnel: many see the ad, fewer click, fewest join',
                             'caption': 'Where the customers go between seeing an ad and joining.'})
    emit('cac', raw, {'funnel': funnel()[0]})

    # The showcase: the example exactly as an agent pushes it (spec + the PNGs beside it).
    ex = os.path.join(ROOT, 'docs', 'examples')
    with open(os.path.join(ex, 'reactive-popcorn.json')) as f:
        pop = json.load(f)
    files = {}
    for iid, fn in (('kernel', 'kernel-cross-section'), ('sequence', 'pop-sequence'), ('flakes', 'butterfly-mushroom')):
        with open(os.path.join(ex, 'reactive-popcorn-images', fn + '.png'), 'rb') as f:
            files[iid] = f.read()
    emit('popcorn', pop, files)


main()
