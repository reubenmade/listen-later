import os
import sys
import time
import logging
import subprocess
import json
from pathlib import Path
from typing import Optional, Dict, Any
from mutagen.mp3 import MP3
from mutagen.mp4 import MP4
from mutagen.oggvorbis import OggVorbis
from PIL import Image
from models import Database
from config import Config

logging.basicConfig(
    level=getattr(logging, Config.LOG_LEVEL),
    format='%(asctime)s - %(name)s - %(levelname)s - %(message)s'
)
logger = logging.getLogger(__name__)


class DownloadWorker:
    def __init__(self):
        self.db = Database()
        self.audio_dir = Path(Config.AUDIO_DIR)
        self.audio_dir.mkdir(exist_ok=True)
        logger.info(f"Download worker initialized. Audio directory: {self.audio_dir}")

    def run(self):
        """Main worker loop"""
        logger.info("Worker started")
        while True:
            try:
                item = self.db.get_next_queued_item()
                if item:
                    logger.info(f"Processing item {item['id']}: {item['url']}")
                    self.process_item(item)
                else:
                    time.sleep(Config.WORKER_INTERVAL)
            except KeyboardInterrupt:
                logger.info("Worker stopped by user")
                break
            except Exception as e:
                logger.error(f"Worker error: {e}", exc_info=True)
                time.sleep(Config.WORKER_INTERVAL)

    def process_item(self, item: Dict[str, Any]):
        """Process a single download item"""
        item_id = item['id']

        try:
            # Update status to downloading
            self.db.update_item_status(item_id, 'downloading')

            # Check if manual audio URL is provided
            if item.get('manual_audio_url'):
                self.download_manual_url(item)
            else:
                self.download_with_ytdlp(item)

        except Exception as e:
            error_msg = str(e)
            logger.error(f"Failed to process item {item_id}: {error_msg}")
            self.db.update_item_status(item_id, 'failed', error_msg)

    def download_with_ytdlp(self, item: Dict[str, Any]):
        """Download audio using yt-dlp, then convert to MP3"""
        item_id = item['id']
        url = item['url']

        # Output template for downloaded files
        output_template = str(self.audio_dir / f"{item_id}_%(title)s.%(ext)s")

        # yt-dlp command - download audio in whatever format works (no conversion)
        cmd = [
            'yt-dlp',
            # Audio extraction - accept any format
            '--extract-audio',
            '--audio-format', 'best',  # Don't convert, just extract whatever audio exists

            # Output and metadata
            '--output', output_template,
            '--write-info-json',  # save metadata for better extraction
            '--write-thumbnail',  # save thumbnail for podcast feed

            # Bypass restrictions
            '--user-agent', 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
            '--referer', url,  # Use source URL as referer
            '--add-header', 'Accept-Language:en-US,en;q=0.9',
            '--add-header', 'Accept:text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8',
            '--add-header', 'Accept-Encoding:gzip, deflate',
            '--add-header', 'DNT:1',

            # Additional options
            '--no-playlist',  # only download single video, not playlist
            '--no-warnings',
            '--no-progress',
            '--no-check-certificates',  # bypass certificate errors
            '--format', 'bestaudio/best',  # prefer audio-only formats

            # Retry options
            '--retries', '10',
            '--fragment-retries', '10',

            url
        ]

        logger.info(f"Running yt-dlp for item {item_id}")
        result = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            timeout=600  # 10 minute timeout
        )

        # Check if file was downloaded successfully
        downloaded_file = self.find_downloaded_file(item_id)

        if not downloaded_file:
            # Only fail if no file was created
            error_msg = result.stderr or result.stdout or "Unknown yt-dlp error"
            logger.error(f"yt-dlp failed for item {item_id}: {error_msg}")
            raise Exception(f"yt-dlp error: {error_msg[:500]}")

        # Log warnings but don't fail if file exists
        if result.returncode != 0:
            logger.warning(f"yt-dlp completed with warnings for item {item_id}: {result.stderr[:200]}")

        logger.info(f"Downloaded {downloaded_file.name}, converting to MP3...")

        # Convert to MP3 using ffmpeg (separate process after download)
        final_file = self.convert_to_mp3(item_id, downloaded_file)

        # Extract metadata
        metadata = self.extract_metadata(item_id, final_file)

        # Update database
        file_size = os.path.getsize(final_file)
        self.db.update_item_download_info(
            item_id,
            metadata['title'],
            metadata.get('description'),
            metadata.get('duration'),
            os.path.basename(final_file),
            file_size
        )

        logger.info(f"Successfully downloaded item {item_id}: {metadata['title']}")

    def convert_to_mp3(self, item_id: int, source_file: Path) -> Path:
        """Convert audio file to MP3 using ffmpeg"""
        # If already MP3, return as-is
        if source_file.suffix.lower() == '.mp3':
            logger.info(f"File {source_file.name} is already MP3")
            return source_file

        # Target MP3 file
        mp3_file = source_file.with_suffix('.mp3')

        logger.info(f"Converting {source_file.name} to MP3...")

        # Use ffmpeg to convert to MP3 with good quality
        cmd = [
            'ffmpeg',
            '-i', str(source_file),
            '-vn',  # no video
            '-ar', '44100',  # sample rate
            '-ac', '2',  # stereo
            '-b:a', '192k',  # bitrate
            '-y',  # overwrite if exists
            str(mp3_file)
        ]

        try:
            result = subprocess.run(
                cmd,
                capture_output=True,
                text=True,
                timeout=300  # 5 minute timeout for conversion
            )

            if result.returncode != 0:
                logger.warning(f"MP3 conversion failed for {source_file.name}: {result.stderr[:200]}")
                logger.warning(f"Keeping original file: {source_file.name}")
                return source_file  # Keep original if conversion fails

            # Conversion successful, delete original
            logger.info(f"MP3 conversion successful: {mp3_file.name}")
            if source_file.exists() and mp3_file.exists():
                source_file.unlink()  # Delete original

                # Also clean up .info.json and thumbnail if they exist
                info_json = source_file.with_suffix('.info.json')
                if info_json.exists():
                    # Rename to match new MP3 filename
                    info_json.rename(mp3_file.with_suffix('.info.json'))

                # Handle thumbnails - rename to match MP3 and convert webp to jpg
                for ext in ['.jpg', '.png', '.webp']:
                    thumbnail = source_file.with_suffix(ext)
                    if thumbnail.exists():
                        new_thumbnail = mp3_file.with_suffix(ext)
                        thumbnail.rename(new_thumbnail)

                        # Convert webp to jpg for feed compatibility
                        if ext == '.webp':
                            self.convert_webp_to_jpg(new_thumbnail)

            return mp3_file

        except subprocess.TimeoutExpired:
            logger.error(f"MP3 conversion timeout for {source_file.name}")
            return source_file  # Keep original on timeout
        except Exception as e:
            logger.error(f"MP3 conversion error for {source_file.name}: {e}")
            return source_file  # Keep original on error

    def download_manual_url(self, item: Dict[str, Any]):
        """Download from manual audio URL"""
        item_id = item['id']
        url = item['manual_audio_url']

        # Determine file extension from URL
        ext = 'mp3'  # default
        if '.mp4' in url.lower() or '.m4a' in url.lower():
            ext = 'm4a'
        elif '.ogg' in url.lower():
            ext = 'ogg'

        output_file = self.audio_dir / f"{item_id}_manual.{ext}"

        logger.info(f"Downloading manual URL for item {item_id}")

        # Use yt-dlp to download the direct URL (handles various edge cases better than wget/curl)
        cmd = [
            'yt-dlp',
            '--output', str(output_file),
            '--no-playlist',
            '--no-progress',
            url
        ]

        result = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            timeout=600
        )

        if result.returncode != 0:
            error_msg = result.stderr or result.stdout or "Failed to download manual URL"
            raise Exception(f"Manual download error: {error_msg[:500]}")

        if not output_file.exists():
            raise Exception("Manual download completed but file not found")

        # Extract basic metadata
        duration = self.get_audio_duration(output_file)
        file_size = os.path.getsize(output_file)

        # Use URL as title if no metadata available
        title = f"Manual Upload {item_id}"

        self.db.update_item_download_info(
            item_id,
            title,
            None,
            duration,
            output_file.name,
            file_size
        )

        logger.info(f"Successfully downloaded manual URL for item {item_id}")

    def find_downloaded_file(self, item_id: int) -> Optional[Path]:
        """Find the downloaded audio file for an item"""
        # Look for files starting with item_id
        for file in self.audio_dir.glob(f"{item_id}_*"):
            if file.suffix.lower() in ['.mp3', '.m4a', '.ogg', '.opus', '.webm']:
                return file
        return None

    def extract_metadata(self, item_id: int, audio_file: Path) -> Dict[str, Any]:
        """Extract metadata from downloaded file and info.json"""
        metadata = {
            'title': audio_file.stem.replace(f"{item_id}_", "", 1),
            'description': None,
            'duration': None
        }

        # Try to load info.json
        info_json_path = audio_file.with_suffix('.info.json')
        if info_json_path.exists():
            try:
                with open(info_json_path, 'r', encoding='utf-8') as f:
                    info = json.load(f)
                    metadata['title'] = info.get('title', metadata['title'])
                    metadata['description'] = info.get('description', '')
                    metadata['duration'] = info.get('duration')
            except Exception as e:
                logger.warning(f"Could not parse info.json for item {item_id}: {e}")

        # Get duration from audio file if not in metadata
        if not metadata['duration']:
            metadata['duration'] = self.get_audio_duration(audio_file)

        return metadata

    def get_audio_duration(self, audio_file: Path) -> Optional[int]:
        """Get duration of audio file in seconds"""
        try:
            if audio_file.suffix.lower() in ['.mp3']:
                audio = MP3(audio_file)
                return int(audio.info.length) if audio.info.length else None
            elif audio_file.suffix.lower() in ['.m4a', '.mp4']:
                audio = MP4(audio_file)
                return int(audio.info.length) if audio.info.length else None
            elif audio_file.suffix.lower() in ['.ogg', '.opus']:
                audio = OggVorbis(audio_file)
                return int(audio.info.length) if audio.info.length else None
        except Exception as e:
            logger.warning(f"Could not extract duration from {audio_file}: {e}")
        return None

    def convert_webp_to_jpg(self, webp_file: Path):
        """Convert webp thumbnail to jpg for podcast feed compatibility"""
        try:
            jpg_file = webp_file.with_suffix('.jpg')

            # Open webp and convert to RGB (removes alpha channel if present)
            img = Image.open(webp_file)
            if img.mode in ('RGBA', 'LA', 'P'):
                # Create white background for transparency
                background = Image.new('RGB', img.size, (255, 255, 255))
                if img.mode == 'P':
                    img = img.convert('RGBA')
                background.paste(img, mask=img.split()[-1] if img.mode in ('RGBA', 'LA') else None)
                img = background
            elif img.mode != 'RGB':
                img = img.convert('RGB')

            # Save as JPG with high quality
            img.save(jpg_file, 'JPEG', quality=90, optimize=True)
            logger.info(f"Converted {webp_file.name} to {jpg_file.name}")

            # Delete the webp file
            webp_file.unlink()

        except Exception as e:
            logger.warning(f"Could not convert webp to jpg for {webp_file}: {e}")


def cleanup_old_files(db: Database, days: int):
    """Cleanup files older than specified days"""
    logger.info(f"Running cleanup for files older than {days} days")

    audio_dir = Path(Config.AUDIO_DIR)
    old_items = db.get_old_items(days)

    for item in old_items:
        try:
            # Delete audio file
            if item['file_path']:
                audio_file = audio_dir / item['file_path']
                if audio_file.exists():
                    audio_file.unlink()
                    logger.info(f"Deleted old file: {audio_file}")

                # Delete associated info.json
                info_json = audio_file.with_suffix('.info.json')
                if info_json.exists():
                    info_json.unlink()

            # Delete database record
            db.delete_item(item['id'])
            logger.info(f"Deleted old item {item['id']}")

        except Exception as e:
            logger.error(f"Error cleaning up item {item['id']}: {e}")


if __name__ == '__main__':
    worker = DownloadWorker()
    worker.run()
