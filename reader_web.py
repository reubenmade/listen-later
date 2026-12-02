"""Web reader — the phone/tablet client of the reading system.

    GET /read                       the single-page app (templates/reader.html)
    GET /read/manifest.webmanifest  so "Add to Home Screen" opens it standalone
    GET /read/icon-<size>.png       home-screen icon, drawn on the fly

The page holds no API of its own: it calls the same /api/kobo/* endpoints as
the Kobo (see kobo_sync.py), riding the admin login session, so progress,
highlights and layout follow you between the e-ink device and the browser.
"""

import io

from flask import Blueprint, Response, jsonify, render_template
from flask_login import login_required

bp = Blueprint('reader_web', __name__)

_BG = (30, 24, 18)       # the app's dark ink (base.html --text-1)
_FG = (247, 243, 238)    # its paper


@bp.route('/read')
@login_required
def read():
    resp = Response(render_template('reader.html'))
    # The shell is tiny and changes with deploys; the data comes from the API.
    resp.headers['Cache-Control'] = 'no-cache'
    # The app's policy, plus the two services the lookup card (LOOK-01, LOOK-02)
    # asks from the browser: the dictionary and Wikipedia. Nothing is sent to
    # them but the word looked up.
    resp.headers['Content-Security-Policy'] = (
        "default-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; "
        "connect-src 'self' " + ' '.join(LOOKUP_ORIGINS) + ';')
    return resp


LOOKUP_ORIGINS = ('https://api.dictionaryapi.dev', 'https://en.wikipedia.org')


@bp.route('/read/manifest.webmanifest')
def manifest():
    resp = jsonify({
        'name': 'Reader',
        'short_name': 'Reader',
        'start_url': '/read',
        'scope': '/read',
        'display': 'standalone',
        'background_color': '#F7F3EE',
        'theme_color': '#F7F3EE',
        'icons': [{'src': f'/read/icon-{s}.png', 'sizes': f'{s}x{s}', 'type': 'image/png'}
                  for s in (180, 192, 512)],
    })
    resp.headers['Content-Type'] = 'application/manifest+json'
    return resp


@bp.route('/read/icon-<int:size>.png')
def icon(size):
    """An open book, drawn with Pillow so no binary asset has to be checked in."""
    if size not in (180, 192, 512):
        return jsonify({'error': 'not found'}), 404
    from PIL import Image, ImageDraw
    img = Image.new('RGB', (size, size), _BG)
    d = ImageDraw.Draw(img)
    u = size / 20.0
    for x0, x1 in ((3.5, 9.6), (10.4, 16.5)):          # two pages
        d.rounded_rectangle([x0 * u, 5 * u, x1 * u, 15 * u], radius=0.6 * u, fill=_FG)
        for i in range(4):                              # text lines
            y = (7 + i * 1.8) * u
            d.rectangle([(x0 + 1) * u, y, (x1 - 1) * u, y + 0.5 * u], fill=_BG)
    out = io.BytesIO()
    img.save(out, 'PNG')
    resp = Response(out.getvalue(), mimetype='image/png')
    resp.headers['Cache-Control'] = 'public, max-age=604800'
    return resp
