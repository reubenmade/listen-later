import os
import json
import logging
import secrets
import threading
from logging.handlers import RotatingFileHandler
from pathlib import Path
from functools import wraps
import requests
from html import escape as html_escape
from flask import Flask, request, jsonify, render_template, send_from_directory, Response, redirect, url_for, flash, session
from flask_login import LoginManager, UserMixin, login_user, logout_user, login_required, current_user
from flask_limiter import Limiter
from flask_limiter.util import get_remote_address
from werkzeug.security import check_password_hash, generate_password_hash
from models import Database
from feed_generator import PodcastFeedGenerator
from config import Config
from pdf_converter import (is_pdf_url, download_pdf, extract_pdf_title,
                           convert_pdf_to_html, clean_html, pdf_to_article_html,
                           sanitize_article_html)
import pdf_quality
import agent_brief

# Configure logging
log_format = '%(asctime)s - %(name)s - %(levelname)s - %(message)s'
logging.basicConfig(
    level=getattr(logging, Config.LOG_LEVEL),
    format=log_format
)
logger = logging.getLogger(__name__)

# Add file handler for log persistence (shared across services via volume)
if Config.LOG_FILE_PATH:
    try:
        log_dir = Path(Config.LOG_FILE_PATH).parent
        log_dir.mkdir(parents=True, exist_ok=True)
        file_handler = RotatingFileHandler(
            Config.LOG_FILE_PATH,
            maxBytes=5*1024*1024,  # 5MB per file
            backupCount=3
        )
        file_handler.setFormatter(logging.Formatter(log_format))
        file_handler.setLevel(getattr(logging, Config.LOG_LEVEL))
        logging.getLogger().addHandler(file_handler)
        logger.info(f"File logging enabled: {Config.LOG_FILE_PATH}")
    except Exception as e:
        logger.warning(f"Could not set up file logging: {e}")

# Validate configuration
config_errors = Config.validate_required_config()
if config_errors:
    logger.warning("Missing required configuration:")
    for error in config_errors:
        logger.warning(f"  - {error}")
    logger.warning("Service will start but authentication may not work properly.")
    logger.warning("Generate secure credentials with: python -c \"from config import Config; print(Config.generate_secure_credentials())\"")

# Initialize Flask app
app = Flask(__name__)
app.config['AUDIO_DIR'] = Config.AUDIO_DIR
app.config['SECRET_KEY'] = Config.SECRET_KEY
app.config['MAX_CONTENT_LENGTH'] = 50 * 1024 * 1024  # 50 MB upload limit

# Initialize Flask-Login
login_manager = LoginManager()
login_manager.init_app(app)
login_manager.login_view = 'login'
login_manager.login_message = 'Please log in to access this page.'

# Initialize rate limiter
limiter = Limiter(
    app=app,
    key_func=get_remote_address,
    default_limits=[Config.RATE_LIMIT_GENERAL] if Config.RATE_LIMIT_ENABLED else [],
    storage_uri="memory://"
)

# Initialize database
db = Database()

# Kobo (reubenOS) sync API: device-facing article queue + annotation sync.
# Exempt from the general rate limit — a sync is a burst of small requests
# from one authenticated device.
import kobo_sync
kobo_sync.init_app(app, db)
limiter.exempt(kobo_sync.bp)

# Instapaper <-> queue (see instapaper_sync.py). Manual until automatic runs
# are switched on with POST /api/kobo/instapaper/auto?on=1.
import instapaper_sync
instapaper_sync.init_app(app, db, kobo_sync.require_device)
limiter.exempt(instapaper_sync.bp)

# Ingest enrichment (dedupe, and a Claude-written catalogue entry when
# ANTHROPIC_API_KEY is set) and the read-only API an external reading agent
# pulls from. See enrich.py / agent_api.py.
import enrich
import agent_api
enrich.init(db)
agent_api.init_app(app, db)
import curator
curator.init_app(app, db)
limiter.exempt(agent_api.bp)

# Voice notes from the reader: chunked audio in, text out. See voice.py.
import voice
voice.init_app(app, kobo_sync.require_device)
limiter.exempt(voice.bp)
# The builder: brief Claude Code from the Kobo or /builder; the runner lives
# in the worker container (builder_runner.py, docs/BUILDER.md).
import builder
builder.init_app(app, db, kobo_sync.require_device)
limiter.exempt(builder.bp)
# The service layer every agent surface goes through (docs/AGENT-NATIVE.md):
# migrations, then REST /api/agent/v1, MCP /mcp, OAuth, and the /agents page.
import pkm
pkm.init_app(app, db, limiter)

# The Kobo's web browser (LINK-03): Chromium on the server, the page sent as a picture.
import browser
browser.init_app(app, kobo_sync.require_device)
limiter.exempt(browser.bp)

# Web reader (/read): the phone/tablet client of the same API.
import reader_web
app.register_blueprint(reader_web.bp)
limiter.exempt(reader_web.bp)

# Initialize feed generator
feed_gen = PodcastFeedGenerator(Config.BASE_URL)

# Ensure audio directory exists
Path(Config.AUDIO_DIR).mkdir(exist_ok=True)
Path(Config.PDF_DIR).mkdir(parents=True, exist_ok=True)


def store_source_pdf(article_id, pdf_bytes):
    """Keep the source PDF so a poor conversion can be reworked later.

    Returns the stored filename, or None if it could not be written -- the
    conversion itself should not fail just because the archive copy did.
    """
    try:
        filename = f"{article_id}.pdf"
        path = Path(Config.PDF_DIR) / filename
        path.write_bytes(pdf_bytes)
        return filename
    except Exception as e:
        logger.warning(f"Could not store source PDF for {article_id}: {e}")
        return None


def _unconverted_placeholder(title, reason):
    """Stand-in article for a PDF nothing could extract.

    A conversion that fails outright — a scanned document with no text layer,
    typically — is precisely the case an agent with OCR should pick up, so it
    is recorded as a live article scoring zero rather than a dead 'failed' row.
    That keeps the source PDF, the token and the brief button available.
    """
    safe = html_escape(title or 'Document')
    return (f'<!DOCTYPE html><html lang="en"><head><meta charset="UTF-8">'
            f'<meta name="viewport" content="width=device-width, initial-scale=1.0">'
            f'<title>{safe}</title></head><body><h1>{safe}</h1>'
            f'<p><em>This PDF could not be converted automatically: '
            f'{html_escape(reason)}</em></p>'
            f'<p>The source document has been kept. Use the agent brief for this '
            f'article to have it re-converted.</p></body></html>')


def convert_and_record(article_id, pdf_path, title, source_url=None, pdf_bytes=None):
    """Convert a PDF, score it, and persist the result plus everything an
    agent would need to redo it. Returns (html, title, meta)."""
    try:
        html, meta = pdf_to_article_html(pdf_path, title)
    except Exception as e:
        logger.warning(f"No usable conversion for {title!r} [{article_id}]: {e}")
        html = _unconverted_placeholder(title, str(e))
        meta = {
            'method': 'none',
            'score': 0,
            'issues': [f'Automatic conversion produced nothing usable: {e}',
                       'If the PDF is scanned images, it needs OCR.'],
            'metrics': {},
            'pages': None,
            'columns': None,
        }

    stored = store_source_pdf(article_id, pdf_bytes) if pdf_bytes is not None else None

    # Reuse the existing token on a reprocess: a brief already handed to an
    # agent should not stop working just because the document was re-converted.
    existing = db.get_article_admin(article_id) or {}
    token = existing.get('agent_token') or secrets.token_urlsafe(24)

    db.update_article(
        article_id,
        title=title,
        html=html,
        status='ready',
        quality_score=meta['score'],
        quality_issues=json.dumps(meta['issues']),
        conversion_method=meta['method'],
        source_pages=meta.get('pages'),
        pdf_path=stored,
        agent_token=token,
    )
    if meta['score'] < Config.PDF_QUALITY_THRESHOLD:
        logger.warning(
            f"Low-quality conversion ({meta['score']}/100) for {title!r} "
            f"[{article_id}]: {'; '.join(meta['issues'])}")
    return html, title, meta

# Pre-hash admin password for comparison
_admin_password_hash = generate_password_hash(Config.ADMIN_PASSWORD) if Config.ADMIN_PASSWORD else None


# User class for Flask-Login
class User(UserMixin):
    def __init__(self, id):
        self.id = id


@login_manager.user_loader
def load_user(user_id):
    """Load user for Flask-Login"""
    if user_id == Config.ADMIN_USERNAME:
        return User(user_id)
    return None


def require_api_key(f):
    """Decorator to require API key in request"""
    @wraps(f)
    def decorated_function(*args, **kwargs):
        if not Config.API_KEY:
            logger.error("API key not configured")
            return jsonify({'success': False, 'error': 'API key not configured'}), 500

        data = request.get_json(silent=True) or {}
        provided_key = data.get('api_key') or request.form.get('api_key', '')

        if provided_key != Config.API_KEY:
            logger.warning(f"Invalid API key attempt from {get_remote_address()}")
            return jsonify({'success': False, 'error': 'Invalid API key'}), 401

        return f(*args, **kwargs)
    return decorated_function


@app.after_request
def add_security_headers(response):
    """Add security headers to all responses"""
    # Prevent clickjacking (allow override by individual routes, e.g. article preview iframes)
    if 'X-Frame-Options' not in response.headers:
        response.headers['X-Frame-Options'] = 'DENY'

    # Prevent MIME sniffing
    response.headers['X-Content-Type-Options'] = 'nosniff'

    # XSS protection
    response.headers['X-XSS-Protection'] = '1; mode=block'

    # Referrer policy
    response.headers['Referrer-Policy'] = 'strict-origin-when-cross-origin'

    # Content Security Policy (relaxed for web UI); a route may set its own
    # (the web reader adds the two lookup services to connect-src)
    if 'Content-Security-Policy' not in response.headers:
        response.headers['Content-Security-Policy'] = "default-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline';"

    return response


@app.route('/login', methods=['GET', 'POST'])
def login():
    """Login page"""
    if current_user.is_authenticated:
        return redirect(url_for('index'))

    if request.method == 'POST':
        username = request.form.get('username', '').strip()
        password = request.form.get('password', '')

        if not _admin_password_hash:
            flash('Authentication not configured. Please set ADMIN_PASSWORD.', 'error')
            return render_template('login.html')

        if username == Config.ADMIN_USERNAME and check_password_hash(_admin_password_hash, password):
            user = User(username)
            login_user(user, remember=True)
            logger.info(f"User {username} logged in from {get_remote_address()}")

            next_page = request.args.get('next')
            return redirect(next_page if next_page else url_for('index'))
        else:
            logger.warning(f"Failed login attempt for user '{username}' from {get_remote_address()}")
            flash('Invalid username or password', 'error')

    return render_template('login.html')


@app.route('/logout')
@login_required
def logout():
    """Logout"""
    logger.info(f"User {current_user.id} logged out")
    logout_user()
    flash('You have been logged out successfully.', 'success')
    return redirect(url_for('login'))


@app.route('/')
@login_required
def index():
    """Main web interface (requires authentication)"""
    return render_template(
        'index.html',
        base_url=Config.BASE_URL,
        api_key=Config.API_KEY,
        video_retention_days=Config.VIDEO_RETENTION_DAYS,
        transcription_enabled=Config.TRANSCRIPTION_ENABLED,
    )


@app.route('/api/items', methods=['GET'])
@login_required
def get_items():
    """Get all items (requires authentication)"""
    try:
        items = db.get_all_items()
        return jsonify({'success': True, 'items': items})
    except Exception as e:
        logger.error(f"Error fetching items: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/save', methods=['POST'])
@require_api_key
@limiter.limit(Config.RATE_LIMIT_SAVE)
def save_url():
    """Save a new URL to the queue (requires API key)"""
    try:
        data = request.get_json() or {}
        url = data.get('url', '').strip()

        if not url:
            return jsonify({'success': False, 'error': 'URL is required'}), 400

        # Basic URL validation
        if not url.startswith(('http://', 'https://')):
            return jsonify({'success': False, 'error': 'Invalid URL'}), 400

        # audio goes to the podcast queue, anything to read goes to the reading
        # list; "as": "audio" | "text" overrides the decision
        import intake
        from pkm.store import PkmError
        try:
            out = intake.add_link(db, url, data.get('as'))
        except PkmError as e:
            return jsonify({'success': False, 'error': str(e)}), 400
        logger.info(f"Saved {url} -> {out['went']}")
        if out['went'] == 'audio':
            return jsonify({'success': True, 'went': 'audio', 'item_id': out['item_id'], 'message': 'URL added to queue'})
        if out['went'] == 'instapaper':
            return jsonify({'success': True, 'went': 'instapaper', 'message': 'Sent to Instapaper; it will reach your reading list on the next sync'})
        dup = out.get('duplicate_of')
        return jsonify({'success': True, 'went': 'reading', 'id': dup or out.get('id'), 'title': out.get('title'),
                        'message': ('Already in your reading list: ' if dup else 'Added to your reading list: ')
                                   + (out.get('title') or url)})

    except Exception as e:
        logger.error(f"Error saving URL: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/add', methods=['POST'])
@login_required
def add_anything():
    """The web reader's Add sheet: JSON {"url", "as"?} or a multipart "file"
    (EPUB or PDF)."""
    import intake
    from pkm.store import PkmError
    try:
        f = request.files.get('file')
        if f:
            out = intake.add_file(f.read(), f.filename)
        else:
            data = request.get_json(silent=True) or {}
            out = intake.add_link(db, data.get('url'), data.get('as'))
    except PkmError as e:
        return jsonify({'error': str(e)}), 400
    except Exception as e:
        logger.error(f"Error adding: {e}")
        return jsonify({'error': 'that could not be added'}), 500
    return jsonify(out)


@app.route('/api/items/<int:item_id>', methods=['DELETE'])
@login_required
def delete_item(item_id):
    """Delete an item (requires authentication)"""
    try:
        item = db.get_item(item_id)
        if not item:
            return jsonify({'success': False, 'error': 'Item not found'}), 404

        # Delete audio file if it exists
        if item['file_path']:
            audio_file = Path(Config.AUDIO_DIR) / item['file_path']
            if audio_file.exists():
                audio_file.unlink()

            # Delete info.json if it exists
            info_json = audio_file.with_suffix('.info.json')
            if info_json.exists():
                info_json.unlink()

        # Delete transcript file and record if present
        transcript = db.get_transcript_by_item(item_id)
        if transcript and transcript.get('file_path'):
            txt_file = Path(Config.AUDIO_DIR) / transcript['file_path']
            if txt_file.exists():
                txt_file.unlink()
        db.delete_transcript_by_item(item_id)

        # Delete from database
        db.delete_item(item_id)
        logger.info(f"Deleted item {item_id}")

        return jsonify({'success': True, 'message': 'Item deleted'})

    except Exception as e:
        logger.error(f"Error deleting item {item_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/items/<int:item_id>/manual-url', methods=['POST'])
@login_required
def set_manual_url(item_id):
    """Set manual audio URL for failed downloads (requires authentication)"""
    try:
        data = request.get_json() or {}
        manual_url = data.get('manual_url', '').strip()

        if not manual_url:
            return jsonify({'success': False, 'error': 'Manual URL is required'}), 400

        if not manual_url.startswith(('http://', 'https://')):
            return jsonify({'success': False, 'error': 'Invalid URL'}), 400

        item = db.get_item(item_id)
        if not item:
            return jsonify({'success': False, 'error': 'Item not found'}), 404

        db.update_manual_audio_url(item_id, manual_url)
        logger.info(f"Set manual URL for item {item_id}")

        return jsonify({
            'success': True,
            'message': 'Manual URL set, item requeued for download'
        })

    except Exception as e:
        logger.error(f"Error setting manual URL for item {item_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/items/<int:item_id>/transcribe', methods=['POST'])
@login_required
def request_transcript(item_id):
    """Queue a transcription job for an audio item"""
    try:
        item = db.get_item(item_id)
        if not item:
            return jsonify({'success': False, 'error': 'Item not found'}), 404

        if item['status'] != 'completed' or not item.get('file_path'):
            return jsonify({'success': False, 'error': 'Item must be fully downloaded before transcribing'}), 400

        transcript_id = db.add_or_requeue_transcript(item_id)
        logger.info(f"Queued transcript {transcript_id} for item {item_id}")

        return jsonify({'success': True, 'transcript_id': transcript_id, 'message': 'Queued for transcription'})

    except Exception as e:
        logger.error(f"Error queuing transcript for item {item_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/items/<int:item_id>/transcript', methods=['GET'])
@login_required
def get_transcript(item_id):
    """Get transcript status and text for an item"""
    try:
        transcript = db.get_transcript_by_item(item_id)
        if not transcript:
            return jsonify({'success': False, 'error': 'No transcript found'}), 404

        return jsonify({
            'success': True,
            'transcript': {
                'id': transcript['id'],
                'status': transcript['status'],
                'text': transcript.get('text_content'),
                'error_message': transcript.get('error_message'),
                'completed_at': transcript.get('completed_at'),
            }
        })

    except Exception as e:
        logger.error(f"Error fetching transcript for item {item_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/items/<int:item_id>/transcript', methods=['DELETE'])
@login_required
def delete_transcript(item_id):
    """Delete the transcript for an item"""
    try:
        transcript = db.get_transcript_by_item(item_id)
        if transcript and transcript.get('file_path'):
            txt_file = Path(Config.AUDIO_DIR) / transcript['file_path']
            if txt_file.exists():
                txt_file.unlink()

        db.delete_transcript_by_item(item_id)
        return jsonify({'success': True, 'message': 'Transcript deleted'})

    except Exception as e:
        logger.error(f"Error deleting transcript for item {item_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/feed.xml')
def rss_feed():
    """Generate and serve RSS podcast feed"""
    try:
        items = db.get_completed_items()
        feed_xml = feed_gen.generate_feed(items)

        return Response(feed_xml, mimetype='application/rss+xml')

    except Exception as e:
        logger.error(f"Error generating RSS feed: {e}")
        return Response(
            '<?xml version="1.0"?><error>Failed to generate feed</error>',
            mimetype='application/xml'
        ), 500


@app.route('/audio/<path:filename>')
def serve_audio(filename):
    """Serve audio files and thumbnails"""
    try:
        return send_from_directory(Config.AUDIO_DIR, filename)
    except Exception as e:
        logger.error(f"Error serving audio file {filename}: {e}")
        return "File not found", 404


@app.route('/static/<path:filename>')
def serve_static(filename):
    """Serve static files (cover art, etc)"""
    try:
        static_dir = Path(__file__).parent / 'static'
        return send_from_directory(static_dir, filename)
    except Exception as e:
        logger.error(f"Error serving static file {filename}: {e}")
        return "File not found", 404


@app.route('/videos')
@login_required
def videos_page():
    """Video download page (requires authentication)"""
    return render_template('videos.html', base_url=Config.BASE_URL)


@app.route('/api/videos', methods=['GET'])
@login_required
def get_videos():
    """Get all videos (requires authentication)"""
    try:
        videos = db.get_all_videos()
        return jsonify({'success': True, 'videos': videos})
    except Exception as e:
        logger.error(f"Error fetching videos: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/videos', methods=['POST'])
@login_required
@limiter.limit(Config.RATE_LIMIT_SAVE)
def add_video():
    """Add a YouTube URL to the video download queue"""
    try:
        data = request.get_json() or {}
        url = data.get('url', '').strip()

        if not url:
            return jsonify({'success': False, 'error': 'URL is required'}), 400

        if not url.startswith(('http://', 'https://')):
            return jsonify({'success': False, 'error': 'Invalid URL'}), 400

        ttl_days = data.get('ttl_days', Config.VIDEO_RETENTION_DAYS)
        if not isinstance(ttl_days, int) or ttl_days < 1 or ttl_days > 365:
            ttl_days = Config.VIDEO_RETENTION_DAYS
        video_id = db.add_video(url, ttl_days=ttl_days)
        logger.info(f"Added video {video_id}: {url}")

        return jsonify({
            'success': True,
            'video_id': video_id,
            'message': 'Video added to download queue'
        })

    except Exception as e:
        logger.error(f"Error adding video: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/videos/<int:video_id>', methods=['DELETE'])
@login_required
def delete_video(video_id):
    """Delete a video (requires authentication)"""
    try:
        video = db.get_video(video_id)
        if not video:
            return jsonify({'success': False, 'error': 'Video not found'}), 404

        # Delete video file if it exists
        if video['file_path']:
            video_file = Path(Config.AUDIO_DIR) / video['file_path']
            if video_file.exists():
                video_file.unlink()

            info_json = video_file.with_suffix('.info.json')
            if info_json.exists():
                info_json.unlink()

        db.delete_video(video_id)
        logger.info(f"Deleted video {video_id}")

        return jsonify({'success': True, 'message': 'Video deleted'})

    except Exception as e:
        logger.error(f"Error deleting video {video_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


def _reader_stamp():
    """A short hash of the web reader's page, so a deploy can be confirmed."""
    import hashlib
    try:
        return hashlib.sha1((Path(app.root_path) / 'templates' / 'reader.html').read_bytes()).hexdigest()[:10]
    except OSError:
        return None


@app.route('/health')
def health():
    """Health check endpoint"""
    try:
        # Check database connectivity
        db.get_all_items()

        # Check audio directory
        audio_dir = Path(Config.AUDIO_DIR)
        if not audio_dir.exists():
            return jsonify({
                'status': 'unhealthy',
                'error': 'Audio directory not found'
            }), 500

        return jsonify({
            'status': 'healthy',
            'reader': _reader_stamp(),
            # which code is serving: the builder's live tree (its commit), or
            # "image" (live.py); the builder waits for this after a deploy
            'code': os.path.basename(os.environ.get('LIVE_RUNNING') or '') or 'image',
            'audio_dir': str(audio_dir),
            'base_url': Config.BASE_URL
        })

    except Exception as e:
        logger.error(f"Health check failed: {e}")
        return jsonify({
            'status': 'unhealthy',
            'error': str(e)
        }), 500


@app.route('/api/articles', methods=['POST'])
@require_api_key
@limiter.limit(Config.RATE_LIMIT_SAVE)
def create_article():
    """Create a new temporary HTML article (requires API key)"""
    try:
        data = request.get_json() or {}
        title = data.get('title', '').strip()
        html = data.get('html', '')
        ttl_days = data.get('ttl_days', 7)

        if not title:
            return jsonify({'success': False, 'error': 'Title is required'}), 400

        if not html:
            return jsonify({'success': False, 'error': 'HTML content is required'}), 400

        # Validate ttl_days
        if not isinstance(ttl_days, int) or ttl_days < 1 or ttl_days > 365:
            return jsonify({'success': False, 'error': 'ttl_days must be between 1 and 365'}), 400

        result = db.add_article(title, html, ttl_days)
        article_url = f"{Config.BASE_URL}/articles/{result['id']}"

        logger.info(f"Created article {result['id']}: {title}")

        return jsonify({
            'id': result['id'],
            'url': article_url,
            'expires_at': result['expires_at']
        })

    except Exception as e:
        logger.error(f"Error creating article: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/articles', methods=['GET'])
@login_required
def list_articles():
    """List all articles for admin view (requires authentication)"""
    try:
        articles = db.get_all_articles()
        # Add computed fields for the frontend
        from datetime import datetime
        now = datetime.utcnow()
        for article in articles:
            expires_at = datetime.fromisoformat(article['expires_at'].replace('Z', ''))
            article['is_published'] = expires_at > now
            article['url'] = f"{Config.BASE_URL}/articles/{article['id']}"
            score = article.get('quality_score')
            article['needs_agent'] = (
                score is not None and score < Config.PDF_QUALITY_THRESHOLD)
            # The brief URL carries the token, so only hand it to an
            # authenticated admin — this endpoint is @login_required.
            if article.get('agent_token'):
                article['brief_url'] = agent_brief.brief_urls(
                    Config.BASE_URL, article['id'], article['agent_token'])['brief']
            else:
                article['brief_url'] = None
            article['can_reprocess'] = bool(
                article.get('pdf_path') or article.get('source_url'))
            article.pop('agent_token', None)
            article.pop('html', None)
            article.pop('quality_issues', None)
        return jsonify({'success': True, 'articles': articles})
    except Exception as e:
        logger.error(f"Error fetching articles: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/articles/<article_id>/archive', methods=['POST'])
@login_required
def archive_article(article_id):
    try:
        if db.archive_article(article_id):
            return jsonify({'success': True})
        return jsonify({'success': False, 'error': 'Not found'}), 404
    except Exception as e:
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/articles/<article_id>/republish', methods=['POST'])
@login_required
def republish_article(article_id):
    """Republish an article for another 14 days (requires authentication)"""
    try:
        result = db.republish_article(article_id, ttl_days=14)

        if not result:
            return jsonify({'success': False, 'error': 'Article not found'}), 404

        article_url = f"{Config.BASE_URL}/articles/{result['id']}"
        logger.info(f"Republished article {article_id}")

        return jsonify({
            'success': True,
            'id': result['id'],
            'url': article_url,
            'expires_at': result['expires_at']
        })

    except Exception as e:
        logger.error(f"Error republishing article {article_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/articles/<article_id>/reprocess', methods=['POST'])
@login_required
def reprocess_article(article_id):
    """Re-run PDF conversion for an existing article (requires authentication).

    Runs synchronously and swaps the HTML only once the new conversion is in
    hand, so the article stays readable at its URL throughout. Useful after the
    extractor improves: everything converted by an older version can be brought
    forward without re-uploading.
    """
    import tempfile

    article = db.get_article_admin(article_id)
    if not article:
        return jsonify({'success': False, 'error': 'Not found'}), 404

    previous = article.get('quality_score')
    previous_method = article.get('conversion_method')
    title = article['title']
    stored = article.get('pdf_path')
    stored_path = Path(Config.PDF_DIR) / stored if stored else None

    try:
        with tempfile.TemporaryDirectory() as tmpdir:
            if stored_path and stored_path.exists():
                pdf_path = str(stored_path)
                pdf_bytes = None          # already retained; don't rewrite it
            elif article.get('source_url') and is_pdf_url(article['source_url']):
                pdf_path = os.path.join(tmpdir, 'document.pdf')
                download_pdf(article['source_url'], pdf_path)
                with open(pdf_path, 'rb') as fh:
                    pdf_bytes = fh.read()
            elif (article.get('source_url') or '').startswith(('http://', 'https://')):
                return _reprocess_web_page(article, previous, previous_method)
            else:
                return jsonify({
                    'success': False,
                    'error': 'No source available to reprocess — the PDF was not '
                             'retained and there is no source URL.'
                }), 400

            _, title, meta = convert_and_record(
                article_id, pdf_path, title, pdf_bytes=pdf_bytes)
    except Exception as e:
        logger.error(f"Reprocess failed for {article_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500

    logger.info(f"Reprocessed article {article_id} ({title!r}): "
                f"score {previous} -> {meta['score']} "
                f"({previous_method} -> {meta['method']})")
    return jsonify({
        'success': True,
        'score': meta['score'],
        'previous_score': previous,
        'method': meta['method'],
        'previous_method': previous_method,
        'needs_agent': meta['score'] < Config.PDF_QUALITY_THRESHOLD,
        'issues': meta['issues'],
    })


def _reprocess_web_page(article, previous, previous_method):
    """Fetch a saved web page again and keep only the article, with the
    current extractor (pkm.ingest.extract_page). Refused once the owner has
    marked the document: their highlights address its paragraphs."""
    from pkm import ingest, xposts
    import kobo_sync
    article_id = article['id']
    conn = db.get_connection()
    try:
        marks = conn.execute('SELECT COUNT(*) FROM kobo_annotations WHERE article_id = ? AND deleted = 0',
                             (article_id,)).fetchone()[0]
    except Exception:
        marks = 0
    finally:
        conn.close()
    if marks:
        return jsonify({'success': False, 'error': f'It has {marks} highlight(s) or note(s) on it; re-extracting '
                                                   'would move the paragraphs they point at.'}), 409
    try:
        title = None
        if xposts.post_id(article['source_url']):
            final, post = article['source_url'], xposts.read(article['source_url'])
            html = post['html']
            if article['title'] in ('X', article['source_url']):   # saved as X's "JavaScript is not available"
                title = post['title']
        else:
            final, ctype, data = ingest.safe_get(article['source_url'])
            if ingest.guess_kind(final, ctype, data) != 'html':
                return jsonify({'success': False, 'error': 'The source is not a web page.'}), 400
            _, html = ingest.extract_page(data, final)
        blocks, _ = kobo_sync.html_to_blocks(html, title or article['title'], final)
        if not any(b['t'] != 'img' for b in blocks):
            return jsonify({'success': False, 'error': 'No readable text on the page now.'}), 422
    except Exception as e:
        logger.error(f"Reprocess failed for {article_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500
    db.update_article(article_id, title=title, html=html, conversion_method='web')
    words = sum(len(b['text'].split()) for b in blocks if b['t'] != 'img')
    logger.info(f"Re-extracted web article {article_id} ({article['title']!r}): {len(blocks)} blocks, {words} words")
    return jsonify({'success': True, 'score': previous, 'previous_score': previous, 'method': 'web',
                    'previous_method': previous_method, 'needs_agent': False, 'issues': [],
                    'blocks': len(blocks), 'words': words})


@app.route('/articles-admin')
@login_required
def articles_admin():
    """Admin page for managing articles (requires authentication)"""
    return render_template('articles.html', base_url=Config.BASE_URL, api_key=Config.API_KEY)


@app.route('/articles/<article_id>')
def get_article(article_id):
    """Serve article HTML content (public, no auth required)"""
    try:
        article = db.get_article(article_id)

        if not article:
            return "Article not found or has expired", 404

        # Return HTML with proper content-type
        response = Response(article['html'], mimetype='text/html')
        # Allow embedding in same-origin iframes (admin preview) and relax CSP for article content
        response.headers['X-Frame-Options'] = 'SAMEORIGIN'
        response.headers['Content-Security-Policy'] = "default-src 'self' 'unsafe-inline' 'unsafe-eval' data: blob: https:; img-src * data: blob:;"
        return response

    except Exception as e:
        logger.error(f"Error serving article {article_id}: {e}")
        return "Internal server error", 500


@app.route('/logs/<token>')
def get_logs(token):
    """Serve application logs (protected by token)"""
    # Check if logs access is configured
    if not Config.LOGS_ACCESS_TOKEN:
        return "Logs access not configured", 404

    # Validate token
    if token != Config.LOGS_ACCESS_TOKEN:
        return "Not found", 404

    # Get optional query parameters
    lines = request.args.get('lines', default=500, type=int)
    lines = min(lines, 5000)  # Cap at 5000 lines

    try:
        log_path = Path(Config.LOG_FILE_PATH)
        if not log_path.exists():
            return Response("No logs available yet\n", mimetype='text/plain')

        # Read last N lines from log file
        with open(log_path, 'r') as f:
            all_lines = f.readlines()
            recent_lines = all_lines[-lines:] if len(all_lines) > lines else all_lines

        log_content = ''.join(recent_lines)
        return Response(log_content, mimetype='text/plain')

    except Exception as e:
        logger.error(f"Error serving logs: {e}")
        return "Error reading logs", 500


@app.route('/api/instapaper', methods=['POST'])
@require_api_key
@limiter.limit(Config.RATE_LIMIT_SAVE)
def send_to_instapaper():
    """Send a URL to Instapaper. PDF URLs are auto-converted to hosted articles first. (Requires API key)"""
    import tempfile

    try:
        data = request.get_json() or {}
        url = data.get('url', '').strip()
        title = data.get('title', '').strip()

        if not url:
            return jsonify({'success': False, 'error': 'URL is required'}), 400

        if not url.startswith(('http://', 'https://')):
            return jsonify({'success': False, 'error': 'URL must start with http:// or https://'}), 400

        if not Config.INSTAPAPER_USERNAME or not Config.INSTAPAPER_PASSWORD:
            return jsonify({'success': False, 'error': 'Instapaper credentials not configured'}), 503

        if is_pdf_url(url):
            with tempfile.TemporaryDirectory() as tmpdir:
                pdf_path = os.path.join(tmpdir, 'document.pdf')

                try:
                    download_pdf(url, pdf_path)
                except Exception as e:
                    logger.error(f"Failed to download PDF from {url}: {e}")
                    return jsonify({'success': False, 'error': f'Failed to download PDF: {str(e)}'}), 502

                if not title:
                    title = extract_pdf_title(pdf_path)
                if not title:
                    title = Path(url).stem.replace('-', ' ').replace('_', ' ')

                result = db.add_article(title, '', ttl_days=30,
                                        source_url=url, status='pending')
                article_url = f"{Config.BASE_URL}/articles/{result['id']}"

                try:
                    with open(pdf_path, 'rb') as fh:
                        pdf_bytes = fh.read()
                    _, title, meta = convert_and_record(
                        result['id'], pdf_path, title, source_url=url, pdf_bytes=pdf_bytes)
                except Exception as e:
                    logger.error(f"Failed to convert PDF: {e}")
                    db.update_article(result['id'], status='failed', error_message=str(e))
                    return jsonify({'success': False, 'error': f'PDF conversion failed: {str(e)}'}), 500

                instapaper_data = {
                    'username': Config.INSTAPAPER_USERNAME,
                    'password': Config.INSTAPAPER_PASSWORD,
                    'url': article_url,
                    'title': title,
                }
                ip_response = requests.post(
                    'https://www.instapaper.com/api/add',
                    data=instapaper_data,
                    timeout=30
                )

                if ip_response.status_code not in (200, 201):
                    logger.error(f"Instapaper API returned {ip_response.status_code}: {ip_response.text}")
                    return jsonify({'success': False, 'error': f'Instapaper API error: HTTP {ip_response.status_code}'}), 502

                logger.info(f"Sent PDF article to Instapaper: {title} -> {article_url} "
                            f"(quality {meta['score']}/100 via {meta['method']})")
                return jsonify({
                    'success': True,
                    'title': title,
                    'article_url': article_url,
                    'expires_at': result['expires_at'],
                    'quality_score': meta['score'],
                    'needs_agent': meta['score'] < Config.PDF_QUALITY_THRESHOLD,
                })

        else:
            instapaper_data = {
                'username': Config.INSTAPAPER_USERNAME,
                'password': Config.INSTAPAPER_PASSWORD,
                'url': url,
            }
            if title:
                instapaper_data['title'] = title

            ip_response = requests.post(
                'https://www.instapaper.com/api/add',
                data=instapaper_data,
                timeout=30
            )

            if ip_response.status_code not in (200, 201):
                logger.error(f"Instapaper API returned {ip_response.status_code}: {ip_response.text}")
                return jsonify({'success': False, 'error': f'Instapaper API error: HTTP {ip_response.status_code}'}), 502

            logger.info(f"Sent URL to Instapaper: {url}")
            return jsonify({
                'success': True,
                'title': title or url,
                'url': url,
            })

    except Exception as e:
        logger.error(f"Error in send_to_instapaper: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/articles/pdf', methods=['POST'])
@require_api_key
@limiter.limit(Config.RATE_LIMIT_SAVE)
def upload_pdf_article():
    """Upload a PDF file and convert it to a hosted article in the background. (Requires API key)"""
    import tempfile

    if 'file' not in request.files:
        return jsonify({'success': False, 'error': 'No file provided'}), 400

    file = request.files['file']
    if not file.filename:
        return jsonify({'success': False, 'error': 'No file selected'}), 400

    if not file.filename.lower().endswith('.pdf'):
        return jsonify({'success': False, 'error': 'Only PDF files are supported'}), 400

    title = request.form.get('title', '').strip()
    filename = file.filename
    pdf_bytes = file.read()

    # Create a pending placeholder so we can return immediately
    result = db.add_article(title or Path(filename).stem, '', ttl_days=30, status='pending')
    article_id = result['id']

    def convert_in_background(article_id, pdf_bytes, title, filename):
        try:
            with tempfile.TemporaryDirectory() as tmpdir:
                pdf_path = os.path.join(tmpdir, 'document.pdf')
                with open(pdf_path, 'wb') as f:
                    f.write(pdf_bytes)

                if not title:
                    title = extract_pdf_title(pdf_path)
                if not title:
                    title = Path(filename).stem.replace('-', ' ').replace('_', ' ')

                _, title, meta = convert_and_record(
                    article_id, pdf_path, title, pdf_bytes=pdf_bytes)
                article_url = f"{Config.BASE_URL}/articles/{article_id}"
                logger.info(f"PDF conversion complete: {title} -> {article_id} "
                            f"(quality {meta['score']}/100 via {meta['method']})")

                if Config.INSTAPAPER_USERNAME and Config.INSTAPAPER_PASSWORD:
                    try:
                        ip_response = requests.post(
                            'https://www.instapaper.com/api/add',
                            data={
                                'username': Config.INSTAPAPER_USERNAME,
                                'password': Config.INSTAPAPER_PASSWORD,
                                'url': article_url,
                                'title': title,
                            },
                            timeout=30
                        )
                        if ip_response.status_code in (200, 201):
                            logger.info(f"Sent uploaded PDF to Instapaper: {title}")
                        else:
                            logger.error(f"Instapaper API returned {ip_response.status_code} for uploaded PDF: {title}")
                    except Exception as ip_err:
                        logger.error(f"Failed to send uploaded PDF to Instapaper: {ip_err}")
        except Exception as e:
            logger.error(f"Background PDF conversion failed for {article_id}: {e}")
            db.update_article(article_id, status='failed', error_message=str(e))

    threading.Thread(
        target=convert_in_background,
        args=(article_id, pdf_bytes, title, filename),
        daemon=True
    ).start()

    return jsonify({
        'success': True,
        'article_id': article_id,
        'status': 'pending',
    })


# ---------------------------------------------------------------------------
# Agent handoff
#
# When a conversion scores badly, the admin UI copies a single brief URL. That
# URL serves a plain-text work order which itself contains the URLs for the
# source PDF, the current HTML and the submission endpoint — each carrying the
# same per-article token. An agent that is handed only the brief link therefore
# has everything it needs and nothing it doesn't: the token is scoped to this
# one article and is not the service API key.
# ---------------------------------------------------------------------------

def _agent_article(article_id, token):
    article = db.get_article_for_agent(article_id, token)
    if not article:
        return None
    article['threshold'] = Config.PDF_QUALITY_THRESHOLD
    return article


@app.route('/agent/<article_id>/<token>', methods=['GET'])
@limiter.limit(Config.RATE_LIMIT_GENERAL)
def agent_brief_doc(article_id, token):
    """The work order. Plain text so any agent can read it without parsing."""
    article = _agent_article(article_id, token)
    if not article:
        return Response('Not found\n', status=404, mimetype='text/plain')
    body = agent_brief.render_brief(article, Config.BASE_URL)
    resp = Response(body, mimetype='text/plain; charset=utf-8')
    resp.headers['X-Robots-Tag'] = 'noindex, nofollow'
    resp.headers['Cache-Control'] = 'no-store'
    return resp


@app.route('/agent/<article_id>/<token>/source.pdf', methods=['GET'])
@limiter.limit(Config.RATE_LIMIT_GENERAL)
def agent_source_pdf(article_id, token):
    """The original PDF, so the agent works from the source rather than from
    the bad conversion."""
    article = _agent_article(article_id, token)
    if not article:
        return Response('Not found\n', status=404, mimetype='text/plain')
    stored = article.get('pdf_path')
    if not stored:
        return Response('Source PDF was not retained for this article\n',
                        status=404, mimetype='text/plain')
    path = Path(Config.PDF_DIR) / stored
    if not path.exists():
        return Response('Source PDF is no longer on disk\n',
                        status=404, mimetype='text/plain')
    return send_from_directory(Config.PDF_DIR, stored, mimetype='application/pdf')


@app.route('/agent/<article_id>/<token>/current.html', methods=['GET'])
@limiter.limit(Config.RATE_LIMIT_GENERAL)
def agent_current_html(article_id, token):
    """The conversion as it stands, so the agent can see what to improve."""
    article = _agent_article(article_id, token)
    if not article:
        return Response('Not found\n', status=404, mimetype='text/plain')
    resp = Response(article['html'] or '', mimetype='text/html; charset=utf-8')
    resp.headers['X-Robots-Tag'] = 'noindex, nofollow'
    return resp


@app.route('/agent/<article_id>/<token>/html', methods=['POST', 'PUT'])
@limiter.limit(Config.RATE_LIMIT_SAVE)
def agent_submit_html(article_id, token):
    """Replace an article's HTML with an agent's rework, and re-score it.

    The article keeps its existing URL, so anything already saved to Instapaper
    or shared elsewhere picks up the improved version.
    """
    article = _agent_article(article_id, token)
    if not article:
        return jsonify({'success': False, 'error': 'Not found'}), 404

    data = request.get_json(silent=True) or {}
    html = data.get('html') or ''
    if not isinstance(html, str) or not html.strip():
        return jsonify({'success': False, 'error': 'html is required'}), 400
    if len(html) > 20 * 1024 * 1024:
        return jsonify({'success': False, 'error': 'html exceeds 20MB'}), 413

    html = sanitize_article_html(html)
    title = (data.get('title') or '').strip() or article['title']
    notes = (data.get('notes') or '').strip()

    previous = article.get('quality_score')
    score = pdf_quality.score_html(html, pages=article.get('source_pages'))

    db.update_article(
        article_id,
        title=title,
        html=html,
        status='ready',
        quality_score=score['score'],
        quality_issues=json.dumps(score['issues']),
        conversion_method='agent',
    )

    article_url = f"{Config.BASE_URL}/articles/{article_id}"
    logger.info(f"Agent replaced article {article_id} ({title!r}): "
                f"score {previous} -> {score['score']}"
                + (f" — {notes}" if notes else ""))

    resent = False
    if data.get('resend_instapaper', True) and Config.INSTAPAPER_USERNAME and Config.INSTAPAPER_PASSWORD:
        try:
            ip = requests.post(
                'https://www.instapaper.com/api/add',
                data={
                    'username': Config.INSTAPAPER_USERNAME,
                    'password': Config.INSTAPAPER_PASSWORD,
                    'url': article_url,
                    'title': title,
                },
                timeout=30)
            resent = ip.status_code in (200, 201)
            if not resent:
                logger.error(f"Instapaper returned {ip.status_code} re-sending {article_id}")
        except Exception as e:
            logger.error(f"Failed to re-send agent article to Instapaper: {e}")

    return jsonify({
        'success': True,
        'score': score['score'],
        'previous_score': previous,
        'issues': score['issues'],
        'metrics': score['metrics'],
        'article_url': article_url,
        'resent_to_instapaper': resent,
    })


@app.route('/api/articles/<article_id>/status', methods=['GET'])
def get_article_status(article_id):
    """Poll article conversion status (public — article_id is already a secret UUID)"""
    article = db.get_article_admin(article_id)
    if not article:
        return jsonify({'success': False, 'error': 'Not found'}), 404

    status = article.get('status') or 'ready'
    article_url = f"{Config.BASE_URL}/articles/{article_id}" if status == 'ready' else None
    return jsonify({
        'success': True,
        'status': status,
        'title': article['title'],
        'article_url': article_url,
        'error': article.get('error_message'),
    })


if __name__ == '__main__':
    logger.info(f"Starting Listen Later service on {Config.HOST}:{Config.PORT}")
    logger.info(f"Base URL: {Config.BASE_URL}")
    logger.info(f"Audio directory: {Config.AUDIO_DIR}")

    app.run(
        host=Config.HOST,
        port=Config.PORT,
        debug=False
    )
