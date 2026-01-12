import os

class Config:
    # Server configuration
    PORT = int(os.environ.get('PORT', 5000))
    HOST = os.environ.get('HOST', '0.0.0.0')

    # Base URL for the service (used in RSS feed)
    BASE_URL = os.environ.get('BASE_URL', 'http://localhost:5000')

    # Storage configuration
    AUDIO_DIR = os.environ.get('AUDIO_DIR', 'audio')
    DATABASE_PATH = os.environ.get('DATABASE_PATH', 'listen_later.db')

    # Auto-cleanup configuration (days)
    CLEANUP_DAYS = int(os.environ.get('CLEANUP_DAYS', 30))

    # Worker configuration
    WORKER_INTERVAL = int(os.environ.get('WORKER_INTERVAL', 5))  # seconds between checks

    # Logging
    LOG_LEVEL = os.environ.get('LOG_LEVEL', 'INFO')
