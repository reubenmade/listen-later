from feedgen.feed import FeedGenerator
from datetime import datetime
from typing import List, Dict, Any
from config import Config
import logging

logger = logging.getLogger(__name__)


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
        fg.description('Your personal listen later queue for podcasts and web audio')
        fg.subtitle('Save and listen to audio content from anywhere')

        # iTunes podcast tags
        fg.podcast.itunes_author('Listen Later Service')
        fg.podcast.itunes_category('Technology')
        fg.podcast.itunes_explicit('no')
        fg.podcast.itunes_owner(name='Listen Later', email='noreply@example.com')
        fg.podcast.itunes_summary('Your personal listen later queue for podcasts and web audio')

        # Add episodes
        for item in items:
            self.add_episode(fg, item)

        # Generate RSS feed
        return fg.rss_str(pretty=True).decode('utf-8')

    def add_episode(self, fg: FeedGenerator, item: Dict[str, Any]):
        """Add an episode to the feed"""
        fe = fg.add_entry()

        # Required fields
        episode_url = f"{self.base_url}/audio/{item['file_path']}"
        fe.id(episode_url)
        fe.title(item['title'] or f"Episode {item['id']}")
        fe.link(href=item['url'])

        # Description
        description = item.get('description') or f"From: {item['url']}"
        fe.description(description)
        fe.summary(description[:500])  # Limit summary length

        # Publication date
        pub_date = item.get('downloaded_at')
        if pub_date:
            try:
                # Parse SQLite datetime format
                dt = datetime.strptime(pub_date, '%Y-%m-%d %H:%M:%S')
                fe.published(dt)
            except ValueError:
                pass

        # Enclosure (audio file)
        mime_type = self.get_mime_type(item['file_path'])
        fe.enclosure(
            url=episode_url,
            length=str(item['file_size']),
            type=mime_type
        )

        # iTunes episode tags
        if item.get('duration'):
            fe.podcast.itunes_duration(item['duration'])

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
