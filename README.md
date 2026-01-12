# Listen Later

A self-hosted "listen later" service for podcasts and web audio. Save URLs from anywhere, automatically extract and download audio files, and subscribe via RSS in your favorite podcast app.

## Features

- **Web interface** to submit URLs (YouTube videos, podcast episodes, web audio)
- **Auto-download** using yt-dlp (handles YouTube + many podcast sites)
- **RSS podcast feed** compatible with any podcast app
- **Queue management** - view saved items, track download status, delete items
- **Bookmarklet** for one-click saving from any webpage
- **Manual URL input** for failed downloads
- **Auto-cleanup** of files older than 30 days (configurable)
- **Health check** endpoint for monitoring
- **Docker support** for easy deployment

## Quick Start

### Using Docker (Recommended)

1. Clone the repository:
```bash
git clone <repository-url>
cd listen-later
```

2. Create a `.env` file (optional):
```bash
# Set your public URL
BASE_URL=https://your-domain.com

# Customize cleanup days (default: 30)
CLEANUP_DAYS=30

# Log level (default: INFO)
LOG_LEVEL=INFO
```

3. Start the service:
```bash
docker-compose up -d
```

4. Access the web interface at `http://localhost:5000`

5. Subscribe to the RSS feed in your podcast app: `http://localhost:5000/feed.xml`

### Running Locally

Requirements:
- Python 3.9+
- ffmpeg (for audio processing)

1. Install ffmpeg:
```bash
# macOS
brew install ffmpeg

# Ubuntu/Debian
sudo apt-get install ffmpeg

# Windows
# Download from https://ffmpeg.org/download.html
```

2. Run the startup script:
```bash
./run_local.sh
```

Or manually:
```bash
# Create virtual environment
python3 -m venv venv
source venv/bin/activate  # On Windows: venv\Scripts\activate

# Install dependencies
pip install -r requirements.txt

# Set environment variables (optional)
export BASE_URL=http://localhost:5000

# Start worker (in one terminal)
python worker.py

# Start web server (in another terminal)
python app.py
```

## Usage

### Web Interface

1. Open `http://localhost:5000` in your browser
2. Enter a URL in the input field and click "Add to Queue"
3. The service will automatically download the audio
4. View download status in the queue list
5. For failed downloads, you can provide a direct audio URL

### Bookmarklet

Drag the "Save to Listen Later" button from the web interface to your bookmarks bar. Click it on any webpage to instantly save that page's URL to your queue.

### RSS Feed

Subscribe to your personal feed in any podcast app:
```
http://your-server:5000/feed.xml
```

The feed automatically updates as new items are downloaded.

### API Endpoints

- `GET /` - Web interface
- `GET /api/items` - List all items
- `POST /api/save` - Add URL to queue
  ```json
  {"url": "https://example.com/video"}
  ```
- `DELETE /api/items/:id` - Delete item
- `POST /api/items/:id/manual-url` - Add manual audio URL for failed downloads
  ```json
  {"manual_url": "https://example.com/audio.mp3"}
  ```
- `GET /feed.xml` - RSS podcast feed
- `GET /audio/:filename` - Serve audio file
- `GET /health` - Health check

## Configuration

Environment variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | 5000 | Server port |
| `HOST` | 0.0.0.0 | Server host |
| `BASE_URL` | http://localhost:5000 | Public URL (used in RSS feed) |
| `AUDIO_DIR` | audio | Audio files directory |
| `DATABASE_PATH` | listen_later.db | SQLite database path |
| `CLEANUP_DAYS` | 30 | Delete files older than N days |
| `WORKER_INTERVAL` | 5 | Seconds between worker checks |
| `LOG_LEVEL` | INFO | Logging level |

## Deployment

### Docker Compose

The included `docker-compose.yml` runs three services:
- **web**: Flask app serving the web interface and API
- **worker**: Background worker processing downloads
- **cleanup**: Periodic cleanup of old files

Data is persisted in Docker volumes:
- `audio_data`: Downloaded audio files
- `db_data`: SQLite database

### Behind a Reverse Proxy

Example nginx configuration:

```nginx
server {
    listen 80;
    server_name listen-later.example.com;

    client_max_body_size 0;

    location / {
        proxy_pass http://localhost:5000;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

Remember to set `BASE_URL` to your public URL:
```bash
BASE_URL=https://listen-later.example.com docker-compose up -d
```

## Cleanup

The service automatically deletes files older than `CLEANUP_DAYS` (default: 30 days).

To manually run cleanup:
```bash
# Docker
docker-compose run cleanup python cleanup.py

# Local
python cleanup.py
```

## Supported Sites

yt-dlp supports hundreds of sites including:
- YouTube
- Vimeo
- SoundCloud
- Most podcast hosting platforms
- Many news sites with embedded audio/video
- And many more: https://github.com/yt-dlp/yt-dlp/blob/master/supportedsites.md

## Troubleshooting

### Downloads failing

1. Check worker logs:
```bash
# Docker
docker-compose logs -f worker

# Local
# Check console output from worker.py
```

2. Try providing a direct audio URL using the "Add Manual URL" feature

3. Test yt-dlp directly:
```bash
yt-dlp --extract-audio <url>
```

### RSS feed not updating in podcast app

Most podcast apps cache feeds. Try:
1. Manually refresh the feed in your app
2. Unsubscribe and resubscribe
3. Check that `BASE_URL` is set correctly

### Permission errors

If using Docker, ensure the audio directory has correct permissions:
```bash
docker-compose exec web chown -R nobody:nogroup /app/audio
```

## Development

Project structure:
```
listen-later/
├── app.py              # Flask web server
├── worker.py           # Background download worker
├── models.py           # Database models
├── feed_generator.py   # RSS feed generation
├── cleanup.py          # Cleanup script
├── config.py           # Configuration
├── requirements.txt    # Python dependencies
├── Dockerfile          # Docker image
├── docker-compose.yml  # Docker services
└── templates/
    └── index.html      # Web interface
```

## License

MIT License - feel free to modify and use as you wish.

## Contributing

Contributions welcome! Please open an issue or PR.

## Credits

Built with:
- [Flask](https://flask.palletsprojects.com/)
- [yt-dlp](https://github.com/yt-dlp/yt-dlp)
- [feedgen](https://github.com/lkiesow/python-feedgen)
- [mutagen](https://github.com/quodlibet/mutagen)