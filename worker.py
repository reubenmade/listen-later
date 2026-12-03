import os
import sys

# Run the builder's live tree instead of this image's code when there is a
# newer one (live.py): before anything else is imported.
if __name__ == '__main__':
    import live
    live.exec_if_live('worker', 'worker.py')
import time
import logging
from logging.handlers import RotatingFileHandler
import subprocess
import json
from pathlib import Path
from typing import Optional, Dict, Any, Callable, List
from urllib.parse import urlparse
from mutagen.mp3 import MP3
from mutagen.mp4 import MP4
from mutagen.oggvorbis import OggVorbis
from models import Database
from config import Config

try:
    from faster_whisper import WhisperModel
    WHISPER_AVAILABLE = True
except ImportError:
    WhisperModel = None
    WHISPER_AVAILABLE = False

log_format = '%(asctime)s - %(name)s - %(levelname)s - %(message)s'
logging.basicConfig(
    level=getattr(logging, Config.LOG_LEVEL),
    format=log_format
)
logger = logging.getLogger(__name__)

if not WHISPER_AVAILABLE:
    logger.warning("faster-whisper not installed — transcription unavailable")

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


BROWSER_USER_AGENT = (
    'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 '
    '(KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36'
)

# Failure modes worth a second attempt with a different YouTube client. Anything
# else (private video, geo-block, deleted) will fail the same way twice.
RETRYABLE_YOUTUBE_ERRORS = (
    'http error 403',
    'forbidden',
    'sign in to confirm',
    'not a bot',
    'unable to download api page',
    'failed to extract any player response',
    'nsig extraction failed',
    'requested format is not available',
)


def is_youtube_url(url: str) -> bool:
    """True if the URL points at YouTube."""
    try:
        host = (urlparse(url).hostname or '').lower()
    except ValueError:
        return False
    if host.startswith('www.'):
        host = host[4:]
    return (
        host == 'youtu.be'
        or host == 'youtube.com'
        or host.endswith('.youtube.com')
        or host == 'youtube-nocookie.com'
        or host.endswith('.youtube-nocookie.com')
    )


def is_retryable_youtube_error(message: str) -> bool:
    """True if a yt-dlp failure looks like a YouTube client/bot-check problem."""
    lowered = (message or '').lower()
    return any(marker in lowered for marker in RETRYABLE_YOUTUBE_ERRORS)


def ytdlp_network_args(url: str, extractor_args: Optional[str] = None) -> List[str]:
    """
    Shared network arguments for yt-dlp.

    YouTube is deliberately excluded from the browser-spoofing headers. yt-dlp
    impersonates a specific InnerTube client, and the client's User-Agent, the
    headers it sends and the signed googlevideo URL it gets back all belong
    together. Overriding the User-Agent (or the Referer) makes the media fetch
    inconsistent with the client that minted the URL, and googlevideo answers
    403 Forbidden. Other sites still benefit from looking like a browser, so
    they keep the spoofed headers.
    """
    args: List[str] = []

    cookies = Config.YTDLP_COOKIES_FILE
    if cookies:
        if os.path.exists(cookies):
            args += ['--cookies', cookies]
        else:
            logger.warning(f"YTDLP_COOKIES_FILE is set but not found: {cookies}")

    if not is_youtube_url(url):
        args += [
            '--user-agent', BROWSER_USER_AGENT,
            '--referer', url,
            '--add-header', 'Accept-Language:en-US,en;q=0.9',
            '--add-header', 'Accept:text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8',
            '--add-header', 'DNT:1',
            '--no-check-certificates',  # some podcast hosts have broken chains
        ]

    if extractor_args:
        args += ['--extractor-args', extractor_args]

    return args


class DownloadWorker:
    def __init__(self):
        self.db = Database()
        self.audio_dir = Path(Config.AUDIO_DIR)
        self.audio_dir.mkdir(exist_ok=True)
        self._whisper_model = None
        logger.info(f"Download worker initialized. Audio directory: {self.audio_dir}")

    def _should_restart(self):
        try:
            import live
            if not live.moved():
                return False
            import builder_runner
            return not builder_runner.busy()
        except Exception:
            return False

    def run(self):
        """Main worker loop"""
        logger.info("Worker started")
        while True:
            try:
                # The builder deployed newer code (live.py): exit between jobs
                # and let Docker start this container again on it. Not while
                # the builder is mid-brief: it finishes first.
                if self._should_restart():
                    logger.info("Worker restarting onto newly deployed code")
                    sys.exit(0)

                # Check for queued audio items
                item = self.db.get_next_queued_item()
                if item:
                    logger.info(f"Processing item {item['id']}: {item['url']}")
                    self.process_item(item)
                    continue

                # Check for queued video downloads
                video = self.db.get_next_queued_video()
                if video:
                    logger.info(f"Processing video {video['id']}: {video['url']}")
                    self.process_video(video)
                    continue

                # Process queued transcription jobs
                if Config.TRANSCRIPTION_ENABLED and WHISPER_AVAILABLE:
                    transcript = self.db.get_next_queued_transcript()
                    if transcript:
                        logger.info(f"Processing transcript {transcript['id']} for item {transcript['item_id']}")
                        self.process_transcript(transcript)
                        continue

                # Clean up expired videos
                self.cleanup_expired_videos()

                # The reading system's clock: the morning brief, and expiring documents
                self.reading_chores()
                self.instapaper_chore()

                time.sleep(Config.WORKER_INTERVAL)
            except KeyboardInterrupt:
                logger.info("Worker stopped by user")
                break
            except Exception as e:
                logger.error(f"Worker error: {e}", exc_info=True)
                time.sleep(Config.WORKER_INTERVAL)

    CHORES_EVERY = 300  # seconds

    def reading_chores(self):
        """Every few minutes while idle: make yesterday's reading brief once
        it is due (pkm.brief), archive agent-sent documents whose expiry
        has passed (otherwise that waits for a device sync), and read
        handwriting that has no reading yet (pkm.ink). Never raises."""
        now = time.time()
        if now - getattr(self, '_chores_at', 0) < self.CHORES_EVERY:
            return
        self._chores_at = now
        try:
            import pkm
            import pkm.brief
            import pkm.documents
            if not getattr(self, '_pkm_ready', False):
                pkm.init(self.db)
                self._pkm_ready = True
            res = pkm.brief.run_due()
            if res:
                logger.info(f"Reading brief: {res}")
            pkm.documents.expire_due()
            # handwriting not read yet: a device sync reads a few, this clears the rest
            # (and so an evening's writing that arrived with the night sync)
            import pkm.ink
            pkm.ink.run_pending()
        except Exception as e:
            logger.error(f"Reading chores failed: {e}", exc_info=True)

    def instapaper_chore(self):
        """New Instapaper saves arrive within a few minutes, without waiting
        for a device to sync twice (instapaper_sync.poll keeps its own clock)."""
        try:
            import instapaper_sync
            instapaper_sync.bind(self.db)
            res = instapaper_sync.poll()
            if res and res.get('imported'):
                logger.info(f"Instapaper: imported {len(res['imported'])}")
        except Exception as e:
            logger.error(f"Instapaper poll failed: {e}", exc_info=True)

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

    def run_ytdlp(self, build_cmd: Callable[[Optional[str]], List[str]],
                  url: str, label: str, timeout: int):
        """
        Run yt-dlp, retrying once with a fallback YouTube client when the first
        attempt hits the 403 / bot-check failure mode.

        build_cmd takes the --extractor-args value for the attempt (or None) and
        returns the full argv.
        """
        attempts: List[Optional[str]] = [Config.YTDLP_EXTRACTOR_ARGS or None]
        fallback = Config.YTDLP_FALLBACK_EXTRACTOR_ARGS
        if is_youtube_url(url) and fallback and fallback not in attempts:
            attempts.append(fallback)

        result = None
        for attempt, extractor_args in enumerate(attempts, start=1):
            suffix = f" using --extractor-args {extractor_args}" if extractor_args else ""
            logger.info(
                f"Running yt-dlp for {label} (attempt {attempt}/{len(attempts)}){suffix}"
            )
            result = subprocess.run(
                build_cmd(extractor_args),
                capture_output=True,
                text=True,
                timeout=timeout
            )

            if result.returncode == 0:
                return result

            # Log the whole thing — yt-dlp puts the useful diagnosis (which
            # client failed, why the format was rejected) in its warnings.
            output = (result.stderr or result.stdout or "Unknown yt-dlp error").strip()
            logger.error(f"yt-dlp failed for {label} (attempt {attempt}): {output}")

            if not is_retryable_youtube_error(output):
                break

        return result

    def download_with_ytdlp(self, item: Dict[str, Any]):
        """Download audio using yt-dlp, then convert to MP3"""
        item_id = item['id']
        url = item['url']

        # Output template for downloaded files
        output_template = str(self.audio_dir / f"{item_id}_%(title)s.%(ext)s")

        def build_cmd(extractor_args: Optional[str]) -> List[str]:
            # Download audio in whatever format works (no conversion here)
            return [
                'yt-dlp',
                # Audio extraction - accept any format
                '--extract-audio',
                '--audio-format', 'best',  # Don't convert, just extract whatever audio exists

                # Output and metadata
                '--output', output_template,
                '--write-info-json',  # save metadata for better extraction
                '--write-thumbnail',  # save thumbnail for podcast feed

                # Headers / cookies / extractor args (YouTube-aware)
                *ytdlp_network_args(url, extractor_args),

                # Additional options
                '--no-playlist',  # only download single video, not playlist
                '--no-progress',
                '--format', 'bestaudio/best',  # prefer audio-only formats

                # Retry options
                '--retries', '10',
                '--fragment-retries', '10',

                url
            ]

        result = self.run_ytdlp(build_cmd, url, f"item {item_id}", timeout=600)

        # Check if file was downloaded successfully
        downloaded_file = self.find_downloaded_file(item_id)

        if not downloaded_file:
            # Only fail if no file was created
            error_msg = result.stderr or result.stdout or "Unknown yt-dlp error"
            raise Exception(f"yt-dlp error: {error_msg[:500]}")

        # Log warnings but don't fail if file exists
        if result.returncode != 0:
            logger.warning(f"yt-dlp completed with warnings for item {item_id}")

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

                thumbnail = source_file.with_suffix('.jpg')
                if thumbnail.exists():
                    thumbnail.rename(mp3_file.with_suffix('.jpg'))
                thumbnail = source_file.with_suffix('.png')
                if thumbnail.exists():
                    thumbnail.rename(mp3_file.with_suffix('.png'))
                thumbnail = source_file.with_suffix('.webp')
                if thumbnail.exists():
                    thumbnail.rename(mp3_file.with_suffix('.webp'))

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
                    # Ensure duration is stored as integer (yt-dlp returns float)
                    raw_duration = info.get('duration')
                    if raw_duration is not None:
                        metadata['duration'] = int(raw_duration)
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


    def process_video(self, video: Dict[str, Any]):
        """Process a video download (MP4 for iPad/iPhone)"""
        video_id = video['id']

        try:
            self.db.update_video_status(video_id, 'downloading')
            self.download_video_mp4(video)
        except Exception as e:
            error_msg = str(e)
            logger.error(f"Failed to process video {video_id}: {error_msg}")
            self.db.update_video_status(video_id, 'failed', error_msg)

    def download_video_mp4(self, video: Dict[str, Any]):
        """Download video as MP4 (H.264+AAC) for iPad/iPhone compatibility"""
        video_id = video['id']
        url = video['url']

        output_template = str(self.audio_dir / f"video_{video_id}_%(title)s.%(ext)s")

        def build_cmd(extractor_args: Optional[str]) -> List[str]:
            return [
                'yt-dlp',
                # Format: prefer H.264 video + AAC audio in MP4, fall back to best MP4
                '--format', 'bestvideo[ext=mp4][vcodec^=avc1]+bestaudio[ext=m4a]/bestvideo[ext=mp4]+bestaudio[ext=m4a]/best[ext=mp4]/best',
                '--merge-output-format', 'mp4',

                # Output and metadata
                '--output', output_template,
                '--write-info-json',

                # Headers / cookies / extractor args (YouTube-aware)
                *ytdlp_network_args(url, extractor_args),

                '--no-playlist',
                '--no-progress',

                '--retries', '10',
                '--fragment-retries', '10',

                url
            ]

        result = self.run_ytdlp(build_cmd, url, f"video {video_id}", timeout=1800)

        # Find the downloaded file
        downloaded_file = self.find_downloaded_video(video_id)

        if not downloaded_file:
            error_msg = result.stderr or result.stdout or "Unknown yt-dlp error"
            raise Exception(f"yt-dlp error: {error_msg[:500]}")

        if result.returncode != 0:
            logger.warning(f"yt-dlp completed with warnings for video {video_id}")

        # Extract metadata
        title = downloaded_file.stem.replace(f"video_{video_id}_", "", 1)
        duration = None

        info_json_path = downloaded_file.with_suffix('.info.json')
        if info_json_path.exists():
            try:
                with open(info_json_path, 'r', encoding='utf-8') as f:
                    info = json.load(f)
                    title = info.get('title', title)
                    raw_duration = info.get('duration')
                    if raw_duration is not None:
                        duration = int(raw_duration)
            except Exception as e:
                logger.warning(f"Could not parse info.json for video {video_id}: {e}")

        file_size = os.path.getsize(downloaded_file)
        self.db.update_video_download_info(
            video_id,
            title,
            duration,
            os.path.basename(downloaded_file),
            file_size
        )

        logger.info(f"Successfully downloaded video {video_id}: {title}")

    def find_downloaded_video(self, video_id: int) -> Optional[Path]:
        """Find the downloaded video file"""
        for file in self.audio_dir.glob(f"video_{video_id}_*"):
            if file.suffix.lower() in ['.mp4', '.mkv', '.webm'] and not file.suffix.lower().endswith('.json'):
                return file
        return None

    def get_whisper_model(self):
        """Lazy-load and cache the Whisper model"""
        if self._whisper_model is None:
            model_dir = Path(Config.WHISPER_MODEL_DIR)
            model_dir.mkdir(parents=True, exist_ok=True)
            logger.info(f"Loading Whisper model '{Config.WHISPER_MODEL}' (first use — may download)")
            self._whisper_model = WhisperModel(
                Config.WHISPER_MODEL,
                device="cpu",
                compute_type="int8",
                download_root=str(model_dir)
            )
            logger.info("Whisper model ready")
        return self._whisper_model

    def process_transcript(self, transcript: Dict[str, Any]):
        """Run Whisper transcription on a queued item's audio file"""
        transcript_id = transcript['id']
        item_id = transcript['item_id']

        try:
            self.db.update_transcript_status(transcript_id, 'processing')

            item = self.db.get_item(item_id)
            if not item or not item.get('file_path'):
                raise Exception("No audio file found for this item")

            audio_file = self.audio_dir / item['file_path']
            if not audio_file.exists():
                raise Exception(f"Audio file missing: {item['file_path']}")

            logger.info(f"Transcribing {audio_file.name}")

            model = self.get_whisper_model()
            kwargs = {'beam_size': 5}
            if Config.WHISPER_LANGUAGE:
                kwargs['language'] = Config.WHISPER_LANGUAGE

            segments, info = model.transcribe(str(audio_file), **kwargs)
            logger.info(f"Detected language: {info.language} ({info.language_probability:.0%})")

            text_parts = [seg.text.strip() for seg in segments if seg.text.strip()]
            full_text = "\n".join(text_parts)

            transcript_file = self.audio_dir / f"{item_id}_transcript.txt"
            with open(transcript_file, 'w', encoding='utf-8') as f:
                f.write(full_text)

            self.db.update_transcript_result(transcript_id, full_text, transcript_file.name)
            logger.info(f"Transcript complete for item {item_id}: {len(text_parts)} segments")

        except Exception as e:
            error_msg = str(e)
            logger.error(f"Transcript failed for item {item_id}: {error_msg}")
            self.db.update_transcript_status(transcript_id, 'failed', error_msg)

    def cleanup_expired_videos(self):
        """Remove expired video files"""
        expired = self.db.get_expired_videos()
        for video in expired:
            try:
                if video['file_path']:
                    video_file = self.audio_dir / video['file_path']
                    if video_file.exists():
                        video_file.unlink()
                        logger.info(f"Deleted expired video file: {video_file}")

                    info_json = video_file.with_suffix('.info.json')
                    if info_json.exists():
                        info_json.unlink()

                self.db.delete_video(video['id'])
                logger.info(f"Cleaned up expired video {video['id']}")
            except Exception as e:
                logger.error(f"Error cleaning up video {video['id']}: {e}")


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

    # Note: Articles are kept in DB even after expiration (for admin view/republishing)


if __name__ == '__main__':
    worker = DownloadWorker()
    # The builder's runner (Claude Code briefs, see docs/BUILDER.md) lives
    # in this container: one process, so one brief at a time.
    try:
        import builder_runner
        builder_runner.start(worker.db)
    except Exception:
        logger.exception('builder: runner did not start')
    worker.run()
