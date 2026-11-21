import os
import secrets

class Config:
    # Server configuration
    PORT = int(os.environ.get('PORT', 5000))
    HOST = os.environ.get('HOST', '0.0.0.0')

    # Logs access token (UUID for security by obscurity)
    LOGS_ACCESS_TOKEN = os.environ.get('LOGS_ACCESS_TOKEN')
    LOG_FILE_PATH = os.environ.get('LOG_FILE_PATH', '/app/data/listen_later.log')

    # Base URL for the service (used in RSS feed)
    BASE_URL = os.environ.get('BASE_URL', 'http://localhost:5000')

    # Storage configuration
    AUDIO_DIR = os.environ.get('AUDIO_DIR', 'audio')
    DATABASE_PATH = os.environ.get('DATABASE_PATH', 'listen_later.db')

    # Source PDFs are kept after conversion so a poor conversion can be redone
    # (by an agent, via the brief) without re-uploading the document.
    PDF_DIR = os.environ.get('PDF_DIR', 'pdfs')

    # Conversions scoring below this (0-100) are flagged in the UI as needing
    # an agent to rework them. See pdf_quality.score_html().
    PDF_QUALITY_THRESHOLD = int(os.environ.get('PDF_QUALITY_THRESHOLD', 70))

    # Auto-cleanup configuration (days)
    CLEANUP_DAYS = int(os.environ.get('CLEANUP_DAYS', 30))

    # Worker configuration
    WORKER_INTERVAL = int(os.environ.get('WORKER_INTERVAL', 5))  # seconds between checks

    # Worker liveness. The worker touches this file on every loop iteration and
    # between long-running steps; healthcheck.py reports unhealthy once it is
    # older than WORKER_HEARTBEAT_MAX_AGE seconds. The longest single blocking
    # step is a 30-minute video download, so the default leaves headroom.
    WORKER_HEARTBEAT_FILE = os.environ.get('WORKER_HEARTBEAT_FILE', '/tmp/listen-later-worker.heartbeat')
    WORKER_HEARTBEAT_MAX_AGE = int(os.environ.get('WORKER_HEARTBEAT_MAX_AGE', 2400))

    # Files in AUDIO_DIR that no database row points at (yt-dlp sidecars,
    # abandoned .part downloads) are deleted by cleanup.py once older than this.
    ORPHAN_FILE_MAX_AGE_HOURS = int(os.environ.get('ORPHAN_FILE_MAX_AGE_HOURS', 24))

    # Logging
    LOG_LEVEL = os.environ.get('LOG_LEVEL', 'INFO')

    # Security configuration
    # Session secret key (for Flask sessions)
    SECRET_KEY = os.environ.get('SECRET_KEY')  # REQUIRED in production

    # Admin credentials for web UI login
    ADMIN_USERNAME = os.environ.get('ADMIN_USERNAME', 'admin')
    ADMIN_PASSWORD = os.environ.get('ADMIN_PASSWORD')  # REQUIRED in production

    # API key for /api/save endpoint (allows bookmarklet access)
    API_KEY = os.environ.get('API_KEY')  # REQUIRED in production

    # Instapaper credentials (optional)
    INSTAPAPER_USERNAME = os.environ.get('INSTAPAPER_USERNAME')
    INSTAPAPER_PASSWORD = os.environ.get('INSTAPAPER_PASSWORD')

    # Video download retention (days before auto-delete)
    VIDEO_RETENTION_DAYS = int(os.environ.get('VIDEO_RETENTION_DAYS', 7))

    # Transcription (faster-whisper)
    TRANSCRIPTION_ENABLED = os.environ.get('TRANSCRIPTION_ENABLED', 'true').lower() == 'true'
    WHISPER_MODEL = os.environ.get('WHISPER_MODEL', 'base')
    WHISPER_MODEL_DIR = os.environ.get('WHISPER_MODEL_DIR', '/app/data/whisper_models')
    WHISPER_LANGUAGE = os.environ.get('WHISPER_LANGUAGE')  # None = auto-detect

    # yt-dlp configuration
    # Netscape-format cookies file (mount it into the container). Needed when
    # YouTube asks to "confirm you're not a bot" or demands a signed-in session.
    YTDLP_COOKIES_FILE = os.environ.get('YTDLP_COOKIES_FILE')

    # Escape hatch passed straight to yt-dlp's --extractor-args. Set this when
    # YouTube changes again and a specific InnerTube client is needed, e.g.
    # "youtube:player_client=tv,web_safari" — no code change or rebuild required.
    YTDLP_EXTRACTOR_ARGS = os.environ.get('YTDLP_EXTRACTOR_ARGS')

    # Second attempt for YouTube when the first one 403s or trips a bot check.
    # Set to an empty string to disable the retry.
    YTDLP_FALLBACK_EXTRACTOR_ARGS = os.environ.get(
        'YTDLP_FALLBACK_EXTRACTOR_ARGS', 'youtube:player_client=tv'
    )

    # Rate limiting
    RATE_LIMIT_ENABLED = os.environ.get('RATE_LIMIT_ENABLED', 'true').lower() == 'true'
    RATE_LIMIT_SAVE = os.environ.get('RATE_LIMIT_SAVE', '10 per minute')  # /api/save rate limit
    RATE_LIMIT_GENERAL = os.environ.get('RATE_LIMIT_GENERAL', '100 per minute')  # General rate limit

    @staticmethod
    def validate_required_config():
        """Validate required security configuration in production"""
        errors = []

        if not Config.SECRET_KEY:
            errors.append("SECRET_KEY environment variable is required")

        if not Config.ADMIN_PASSWORD:
            errors.append("ADMIN_PASSWORD environment variable is required")

        if not Config.API_KEY:
            errors.append("API_KEY environment variable is required")

        return errors

    @staticmethod
    def generate_secure_credentials():
        """Generate secure random credentials for initial setup"""
        return {
            'secret_key': secrets.token_urlsafe(32),
            'admin_password': secrets.token_urlsafe(32),
            'api_key': secrets.token_urlsafe(32)
        }
