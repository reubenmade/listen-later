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
- **🔒 Security**: Basic Auth for admin UI, API key for bookmarklet, rate limiting
- **🌐 IPv6 DDNS**: Built-in support for dynamic DNS providers (DuckDNS, Cloudflare, etc.)
- **📦 CI/CD**: Auto-builds and pushes to GitHub Container Registry

## Reading system and agents

The same server runs a reading library for a Kobo e-reader (`kobo_sync.py`)
that AI agents (Claude.ai, Claude Code, scripts) can use through one service
layer (`pkm/`): REST at `/api/agent/v1`, MCP at `/mcp` with OAuth, and an
owner's control page at `/agents`. See [docs/AGENT-NATIVE.md](docs/AGENT-NATIVE.md).
Tests: `pip install -r requirements-dev.txt && pytest tests`.

## Quick Start

### Using Docker (Recommended)

1. Clone the repository:
```bash
git clone <repository-url>
cd listen-later
```

2. **Generate secure credentials**:
```bash
python -c "from config import Config; import json; print(json.dumps(Config.generate_secure_credentials(), indent=2))"
```

Save the output - you'll need these credentials.

3. Create a `.env` file:
```bash
# REQUIRED: Set your public URL
BASE_URL=https://your-domain.com

# REQUIRED: Security credentials (from step 2)
ADMIN_USERNAME=admin
ADMIN_PASSWORD=<your-generated-password>
API_KEY=<your-generated-api-key>

# Optional: Customize settings
CLEANUP_DAYS=30
LOG_LEVEL=INFO
```

4. Start the service:
```bash
docker-compose up -d
```

5. Access the web interface at `http://localhost:5000`:
   - **Username**: `admin` (or your ADMIN_USERNAME)
   - **Password**: (your ADMIN_PASSWORD from .env)

6. Subscribe to the RSS feed in your podcast app: `http://localhost:5000/feed.xml`
   - ✅ RSS feed and audio files are **publicly accessible** (no auth required)
   - 🔒 Admin UI requires login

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

#### 🔓 Public Endpoints (No Authentication)
- `GET /feed.xml` - RSS podcast feed
- `GET /audio/:filename` - Serve audio file
- `GET /health` - Health check

#### 🔐 Authenticated Endpoints (Basic Auth Required)
- `GET /` - Web interface
- `GET /api/items` - List all items
- `DELETE /api/items/:id` - Delete item
- `POST /api/items/:id/manual-url` - Add manual audio URL for failed downloads
  ```json
  {"manual_url": "https://example.com/audio.mp3"}
  ```

#### 🔑 API Key Required
- `POST /api/save` - Add URL to queue
  ```json
  {
    "url": "https://example.com/video",
    "api_key": "your-api-key"
  }
  ```

## Configuration

### Basic Configuration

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

### 🔒 Security Configuration (Required)

| Variable | Default | Description |
|----------|---------|-------------|
| `ADMIN_USERNAME` | admin | Admin username for web UI |
| `ADMIN_PASSWORD` | *none* | **REQUIRED**: Admin password |
| `API_KEY` | *none* | **REQUIRED**: API key for /api/save |
| `RATE_LIMIT_ENABLED` | true | Enable rate limiting |
| `RATE_LIMIT_SAVE` | 10 per minute | Rate limit for /api/save |
| `RATE_LIMIT_GENERAL` | 100 per minute | General rate limit |

Generate secure credentials:
```bash
python -c "from config import Config; import json; print(json.dumps(Config.generate_secure_credentials(), indent=2))"
```

### 🌐 IPv6 Dynamic DNS Configuration (Optional)

If you're behind CGNAT without a static IPv4 address but have IPv6, use DDNS to keep your IPv6 address updated.

| Variable | Description |
|----------|-------------|
| `DDNS_ENABLED` | Set to `true` to enable DDNS updates |
| `DDNS_PROVIDER` | DNS provider: `duckdns`, `cloudflare`, `he`, `noip`, `dyndns`, `namecheap` |
| `DDNS_HOSTNAME` | Your hostname/subdomain |
| `DDNS_TOKEN` | API token/password (required for most providers) |
| `DDNS_USERNAME` | Username (required for: noip, dyndns) |
| `DDNS_PASSWORD` | Password (required for: noip, dyndns, namecheap) |
| `DDNS_ZONE` | Zone name (required for: cloudflare) |
| `DDNS_DOMAIN` | Domain name (required for: namecheap) |

#### Quick Setup with DuckDNS (Recommended)

DuckDNS is free, supports IPv6, and takes 2 minutes to set up:

1. **Get a free subdomain**:
   - Go to https://www.duckdns.org
   - Sign in with any social account (GitHub, Google, etc.)
   - Create a subdomain (e.g., `myname.duckdns.org`)
   - Copy your token

2. **Configure Listen Later**:
   ```bash
   # Add to your .env file
   DDNS_ENABLED=true
   DDNS_PROVIDER=duckdns
   DDNS_HOSTNAME=myname  # Just the subdomain part
   DDNS_TOKEN=your-duckdns-token

   BASE_URL=https://myname.duckdns.org  # Update this too
   ```

3. **Start with DDNS enabled**:
   ```bash
   docker-compose --profile ddns up -d
   ```

The DDNS updater will automatically keep your IPv6 address updated every 5 minutes.

#### Other Supported Providers

**Cloudflare** (requires API token with Zone:DNS:Edit permissions):
```bash
DDNS_PROVIDER=cloudflare
DDNS_HOSTNAME=subdomain.example.com
DDNS_TOKEN=your-api-token
DDNS_ZONE=example.com
```

**Hurricane Electric** (free DNS service):
```bash
DDNS_PROVIDER=he
DDNS_HOSTNAME=your.hostname.he.net
DDNS_TOKEN=your-password
```

See `.env.example` for more provider configurations.

## Deployment

### Docker Compose

The included `docker-compose.yml` runs multiple services:
- **web**: Flask app serving the web interface and API
- **worker**: Background worker processing downloads
- **cleanup**: Periodic cleanup of old files
- **ddns** (optional): IPv6 Dynamic DNS updater

Data is persisted in Docker volumes:
- `audio_data`: Downloaded audio files
- `db_data`: SQLite database

### Using Pre-built Images

Every push to main automatically builds and publishes Docker images to GitHub Container Registry:

```bash
# Pull the latest image
docker pull ghcr.io/iamareuben/listen-later:latest

# Or use in docker-compose.yml (already configured)
# The image is automatically pulled when you run docker-compose up
```

Available tags:
- `latest` - Latest build from main branch
- `<commit-sha>` - Specific commit
- `v*` - Version tags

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

## Security Best Practices

### HTTPS (Automatic with Caddy)

The service includes **Caddy** as a reverse proxy with automatic HTTPS:

- **Automatic Let's Encrypt certificates** - Just set your domain name
- **HTTP/2 and HTTP/3 support** - Modern protocol support
- **Automatic certificate renewal** - No manual intervention needed
- **Zero-configuration HTTPS** - Works out of the box with a real domain

Simply set `DOMAIN=your-domain.com` in your `.env` file and Caddy handles the rest!

### Authentication & Authorization

The service implements a layered security approach:

1. **Admin UI (Session-based Login)**
   - Beautiful login page at `/login`
   - Session-based authentication with secure cookies
   - Automatic redirect to login for protected pages
   - Queue management and manual URL input protected
   - Use strong, randomly generated passwords

2. **Bookmarklet (API Key)**
   - `/api/save` requires API key in request body
   - Allows one-click saving without re-entering credentials
   - Keep API key secret - it's like a password

3. **Public Endpoints**
   - RSS feed (`/feed.xml`) and audio files (`/audio/*`) are public
   - Required for podcast apps to work
   - No sensitive data exposed in these endpoints

### Rate Limiting

Built-in rate limiting protects against abuse:
- `/api/save`: 10 requests per minute (configurable)
- Other endpoints: 100 requests per minute (configurable)
- Adjust limits in `.env` based on your needs

### Security Headers

All responses include security headers:
- `X-Frame-Options: DENY` - Prevents clickjacking
- `X-Content-Type-Options: nosniff` - Prevents MIME sniffing
- `X-XSS-Protection: 1; mode=block` - XSS protection
- `Content-Security-Policy` - Restricts resource loading
- `Referrer-Policy` - Controls referrer information

### Recommendations for Public Deployment

1. **Use HTTPS**: Included! Just set your `DOMAIN` and Caddy handles automatic HTTPS
2. **Strong Credentials**: Use the credential generator, never use default passwords
3. **Firewall**: Only expose ports 80 and 443 (Caddy handles SSL termination)
4. **Updates**: Regularly pull latest images for security patches
5. **Monitoring**: Check logs regularly for suspicious activity
6. **Backups**: Backup the database and audio files regularly
7. **Domain Setup**: Point your domain's A/AAAA record to your server's IP

### Generate Secure Credentials

```bash
# Generate random secure credentials
python -c "from config import Config; import json; print(json.dumps(Config.generate_secure_credentials(), indent=2))"

# Example output:
# {
#   "secret_key": "random-session-key",
#   "admin_password": "super-long-random-string",
#   "api_key": "another-long-random-string"
# }
```

Add these to your `.env` file before deploying.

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