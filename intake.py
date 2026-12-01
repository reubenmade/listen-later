"""One way in. A link is either something to listen to (the audio queue that
feeds the podcast) or something to read (the reading list); a file is a book
or a PDF. The Shortcut (/api/save) and the web reader's Add sheet (/api/add)
both come through here, so they decide the same way."""
import base64
import logging
import os
from urllib.parse import urlparse

from pkm import documents, ingest, principals

logger = logging.getLogger(__name__)

AUDIO_HOSTS = ('youtube.com', 'youtu.be', 'youtube-nocookie.com', 'vimeo.com', 'soundcloud.com', 'twitch.tv',
               'podcasts.apple.com', 'overcast.fm', 'pca.st', 'pocketcasts.com', 'castro.fm', 'open.spotify.com',
               'bandcamp.com', 'mixcloud.com', 'dailymotion.com', 'tiktok.com', 'loom.com', 'rumble.com')
AUDIO_EXT = ('.mp3', '.m4a', '.m4b', '.aac', '.wav', '.flac', '.ogg', '.opus', '.mp4', '.m4v', '.mov', '.webm', '.mkv')


def known_audio(url):
    u = urlparse(url)
    host = (u.hostname or '').lower()
    return (any(host == h or host.endswith('.' + h) for h in AUDIO_HOSTS)
            or os.path.splitext(u.path.lower())[1] in AUDIO_EXT)


def add_link(db, url, want=None):
    """want: 'audio', 'text', or None to decide here. Returns
    {'went': 'audio', 'item_id'} or {'went': 'reading', 'id', 'title', ...}."""
    url = (url or '').strip()
    if not url.startswith(('http://', 'https://')):
        raise ingest.Invalid('that is not an http(s) link')
    if want not in (None, '', 'auto', 'audio', 'text'):
        raise ingest.Invalid('as must be audio, text or auto')
    if want == 'audio' or (want != 'text' and known_audio(url)):
        return {'went': 'audio', 'item_id': db.add_item(url)}
    try:
        d = documents.add(principals.owner('web'), url=url, media_gate=(want != 'text'))
    except ingest.NotText as e:
        logger.info(f'intake: {e}; queued as audio')
        return {'went': 'audio', 'item_id': db.add_item(url)}
    except ingest.Invalid as e:
        # our own fetch could not read it (blocked, paywalled, all script):
        # Instapaper's parser often can, and its sync brings the text back here
        if _to_instapaper(url):
            logger.info(f'intake: {e}; sent to Instapaper instead')
            return {'went': 'instapaper', 'reason': str(e)}
        raise
    return dict(d, went='reading')


def add_file(data, filename):
    """A book or document file (anything formats.py reads), into the reading list."""
    if not data:
        raise ingest.Invalid('the file is empty')
    d = documents.add(principals.owner('web'), file_base64=base64.b64encode(data).decode(), filename=filename or '')
    return dict(d, went='reading')


def _to_instapaper(url):
    from config import Config
    if not (Config.INSTAPAPER_USERNAME and Config.INSTAPAPER_PASSWORD):
        return False
    import requests
    try:
        r = requests.post('https://www.instapaper.com/api/add', timeout=30,
                          data={'username': Config.INSTAPAPER_USERNAME, 'password': Config.INSTAPAPER_PASSWORD, 'url': url})
        return r.status_code in (200, 201)
    except requests.RequestException:
        return False
