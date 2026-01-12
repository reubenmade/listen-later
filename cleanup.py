#!/usr/bin/env python3
"""
Cleanup script to remove old audio files and database entries.
Can be run as a cron job or scheduled task.
"""

import sys
import logging
from models import Database
from worker import cleanup_old_files
from config import Config

logging.basicConfig(
    level=getattr(logging, Config.LOG_LEVEL),
    format='%(asctime)s - %(name)s - %(levelname)s - %(message)s'
)
logger = logging.getLogger(__name__)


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
