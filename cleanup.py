#!/usr/bin/env python3
"""
Cleanup script to remove old audio files and database entries.
Can be run as a cron job or scheduled task.
"""

import sys
import logging
from logging.handlers import RotatingFileHandler
from pathlib import Path
from models import Database
from worker import cleanup_old_files
from config import Config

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
    except Exception as e:
        logger.warning(f"Could not set up file logging: {e}")


def main():
    """Run cleanup"""
    logger.info(f"Starting cleanup of files older than {Config.CLEANUP_DAYS} days")

    try:
        db = Database()
        cleanup_old_files(db, Config.CLEANUP_DAYS)
        logger.info("Cleanup completed successfully")
        return 0

    except Exception as e:
        logger.error(f"Cleanup failed: {e}", exc_info=True)
        return 1


if __name__ == '__main__':
    sys.exit(main())
