#!/usr/bin/env python3
"""
Cleanup script to remove old audio files and database entries.
Can be run as a cron job or scheduled task.
"""

import sys
import time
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


def remove_orphaned_audio_files(db: Database, audio_dir: Path, max_age_hours: int) -> int:
    """
    Delete files in AUDIO_DIR that no item, video or transcript points at.

    These are leftovers: .info.json and thumbnails from before the worker
    cleaned up after itself, .part files from interrupted downloads, and extra
    entries from multi-video tweets. Only files older than max_age_hours go,
    so a download in progress (whose file isn't in the database yet) is safe.
    """
    if not audio_dir.is_dir():
        return 0
    keep = db.get_referenced_audio_files()
    cutoff = time.time() - max_age_hours * 3600
    removed = 0
    for path in audio_dir.iterdir():
        if not path.is_file() or path.name in keep or path.name.startswith('.'):
            continue
        try:
            # ctime as well as mtime: yt-dlp can backdate mtime to the upload date
            st = path.stat()
            if max(st.st_mtime, st.st_ctime) > cutoff:
                continue
            path.unlink()
            removed += 1
            logger.info(f"Deleted orphaned file: {path.name}")
        except Exception as e:
            logger.error(f"Error deleting orphaned file {path}: {e}")
    return removed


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

        removed = remove_orphaned_audio_files(db, audio_dir, Config.ORPHAN_FILE_MAX_AGE_HOURS)
        if removed:
            logger.info(f"Deleted {removed} orphaned file(s) from {audio_dir}")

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
