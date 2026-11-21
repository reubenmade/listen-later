from feedgen.feed import FeedGenerator
from datetime import datetime, timezone
from typing import List, Dict, Any
from config import Config
from pathlib import Path
from urllib.parse import quote
import logging

logger = logging.getLogger(__name__)


def audio_url(base_url: str, filename: str) -> str:
    """Public URL for a file in AUDIO_DIR, percent-encoded.

    Filenames written before items were named by id contain raw titles, and a
    '#', '?' or '%' in one would otherwise be read as a fragment, query or
    escape — the podcast app requests a truncated path and gets a 404.
    """
    return f"{base_url.rstrip('/')}/audio/{quote(filename)}"


class PodcastFeedGenerator:
    def __init__(self, base_url: str = Config.BASE_URL):
        self.base_url = base_url.rstrip('/')

    def generate_feed(self, items: List[Dict[str, Any]]) -> str:
        """Generate RSS 2.0 podcast feed from completed items"""

        fg = FeedGenerator()

        # Podcast metadata
        fg.load_extension('podcast')
        fg.id(f"{self.base_url}/feed.xml")
        fg.title('Listen Later')
        fg.author({'name': 'Listen Later Service', 'email': 'noreply@example.com'})
        fg.link(href=self.base_url, rel='alternate')
        fg.link(href=f"{self.base_url}/feed.xml", rel='self')
        fg.language('en')

        # Better description (must be descriptive enough for Apple Podcasts)
        description = ('Listen Later is your personal audio queue. Save podcasts, YouTube videos, '
                      'and web audio content to listen to later. All content is automatically converted '
                      'and delivered as a podcast feed for easy listening on any podcast app.')
        fg.description(description)
        fg.subtitle('Your personal audio queue')

        # iTunes podcast tags
        fg.podcast.itunes_author('Listen Later Service')
        fg.podcast.itunes_category('Technology')
        fg.podcast.itunes_explicit('no')
        fg.podcast.itunes_owner(name='Listen Later', email='noreply@example.com')
        fg.podcast.itunes_summary(description)

        # Podcast cover art - only use iTunes image tag to avoid validation issues
        cover_art_url = f"{self.base_url}/static/podcast-cover.jpg"
        fg.podcast.itunes_image(cover_art_url)

        # Set last build date (when feed was generated)
        fg.lastBuildDate(datetime.now(timezone.utc))

        # Add episodes
        for item in items:
            self.add_episode(fg, item)

        # Generate RSS feed
        return fg.rss_str(pretty=True).decode('utf-8')

    def add_episode(self, fg: FeedGenerator, item: Dict[str, Any]):
        """Add an episode to the feed"""
        fe = fg.add_entry()

        # Required fields
        episode_url = audio_url(self.base_url, item['file_path'])

        # Use database ID for stable, unique GUID (prevents duplicate issues)
        # This ensures each episode has a permanent identifier that never changes
        guid = f"{self.base_url}/episode/{item['id']}"
        fe.id(guid)
        fe.guid(guid, permalink=False)  # Mark as non-permalink since it's not a web page

        fe.title(item['title'] or f"Episode {item['id']}")
        fe.link(href=item['url'])

        # Description - ensure it's descriptive enough
        description = item.get('description') or f"Audio content from: {item['url']}"
        if len(description) < 50:
            description = f"{description}\n\nSaved from: {item['url']}\nAdded to Listen Later queue."
        fe.description(description)
        fe.summary(description[:500])  # Limit summary length

        # Publication date - make timezone-aware for proper RSS formatting
        # Try downloaded_at first, then created_at, then current time
        pub_date = item.get('downloaded_at') or item.get('created_at')
        published_set = False

        if pub_date:
            try:
                # Parse SQLite datetime format (stored as UTC)
                # Try different formats since SQLite might include milliseconds
                for fmt in ['%Y-%m-%d %H:%M:%S.%f', '%Y-%m-%d %H:%M:%S']:
                    try:
                        dt = datetime.strptime(pub_date, fmt)
                        # Make timezone-aware as UTC (SQLite CURRENT_TIMESTAMP is UTC)
                        dt = dt.replace(tzinfo=timezone.utc)
                        fe.published(dt)
                        published_set = True
                        break
                    except ValueError:
                        continue
            except Exception as e:
                logger.warning(f"Failed to parse date '{pub_date}' for item {item['id']}: {e}")

        # Always ensure a pubDate is set (required for podcast apps)
        if not published_set:
            logger.warning(f"No valid date for item {item['id']}, using current time")
            fe.published(datetime.now(timezone.utc))

        # Enclosure (audio file)
        mime_type = self.get_mime_type(item['file_path'])
        fe.enclosure(
            url=episode_url,
            length=str(item['file_size']),
            type=mime_type
        )

        # iTunes episode tags
        fe.podcast.itunes_explicit('no')  # Required by PSP-1
        if item.get('duration'):
            # Ensure duration is an integer (yt-dlp may return float)
            try:
                duration = int(item['duration'])
                if duration > 0:
                    fe.podcast.itunes_duration(duration)
            except (ValueError, TypeError):
                logger.warning(f"Invalid duration for item {item['id']}: {item['duration']}")

        # Note: Episode-level iTunes images commented out due to feedgen validation issues
        # The thumbnails are still downloaded by yt-dlp and available in the audio directory
        # Channel-level artwork is sufficient for podcast apps
        # thumbnail_url = self.find_episode_thumbnail(item['file_path'])
        # if thumbnail_url:
        #     fe.podcast.itunes_image(thumbnail_url)

    def find_episode_thumbnail(self, file_path: str) -> str:
        """Find thumbnail for episode if it exists"""
        audio_file = Path(Config.AUDIO_DIR) / file_path
        base_path = audio_file.with_suffix('')

        # Check for various image formats
        for ext in ['.jpg', '.jpeg', '.png', '.webp']:
            thumbnail = base_path.with_suffix(ext)
            if thumbnail.exists():
                # Return URL to serve the thumbnail
                return audio_url(self.base_url, thumbnail.name)

        return None

    def get_mime_type(self, filename: str) -> str:
        """Get MIME type based on file extension"""
        ext = filename.lower().split('.')[-1]
        mime_types = {
            'mp3': 'audio/mpeg',
            'm4a': 'audio/mp4',
            'mp4': 'audio/mp4',
            'ogg': 'audio/ogg',
            'opus': 'audio/opus',
            'webm': 'audio/webm'
        }
        return mime_types.get(ext, 'audio/mpeg')
