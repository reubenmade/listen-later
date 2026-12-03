#!/usr/bin/env python3
"""
Cleanup script to remove old audio files and database entries.
Can be run as a cron job or scheduled task.
"""

import sys

if __name__ == '__main__':
    import live  # the builder's live tree, when newer than the image (live.py)
    live.exec_if_live('cleanup', 'cleanup.py')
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

        # Clean up expired videos
        audio_dir = Path(Config.AUDIO_DIR)
        expired_videos = db.get_expired_videos()
        for video in expired_videos:
            try:
                if video['file_path']:
                    video_file = audio_dir / video['file_path']
                    if video_file.exists():
                        video_file.unlink()
                        logger.info(f"Deleted expired video file: {video_file}")
                    info_json = video_file.with_suffix('.info.json')
                    if info_json.exists():
                        info_json.unlink()
                db.delete_video(video['id'])
                logger.info(f"Cleaned up expired video {video['id']}")
            except Exception as e:
                logger.error(f"Error cleaning up video {video['id']}: {e}")

        # Agent-sent documents whose expiry has passed and that the owner never
        # engaged with are archived (soft; restorable). Also runs at each sync.
        try:
            import pkm
            import pkm.documents
            pkm.init(db)
            result = pkm.documents.expire_due()
            if result['expired'] or result['kept']:
                logger.info(f"Expiry: {len(result['expired'])} archived, {len(result['kept'])} kept")
        except Exception as e:
            logger.error(f"Document expiry failed: {e}")

        # Stored source PDFs are only useful while their article can still be
        # reworked; drop the rest so the volume does not grow without bound.
        pdf_dir = Path(Config.PDF_DIR)
        if pdf_dir.is_dir():
            keep = db.get_live_pdf_paths()
            removed = 0
            for pdf_file in pdf_dir.glob('*.pdf'):
                if pdf_file.name in keep:
                    continue
                try:
                    pdf_file.unlink()
                    removed += 1
                except Exception as e:
                    logger.error(f"Error deleting stored PDF {pdf_file}: {e}")
            if removed:
                logger.info(f"Deleted {removed} stored source PDF(s) no longer needed")

        logger.info("Cleanup completed successfully")
        return 0

    except Exception as e:
        logger.error(f"Cleanup failed: {e}", exc_info=True)
        return 1


if __name__ == '__main__':
    sys.exit(main())
