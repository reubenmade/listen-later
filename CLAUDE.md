# Listen Later - Claude Code Context

## Project Overview

Listen Later is a self-hosted "listen later" service that downloads audio from various sources (YouTube, podcasts, web audio) and serves it as a personal podcast feed via RSS.

## Architecture

- **web**: Flask REST API and web UI (gunicorn)
- **worker**: Background download processor (yt-dlp + ffmpeg)
- **cleanup**: Periodic cleanup of old files
- **caddy**: Reverse proxy
- **cloudflared**: Cloudflare Tunnel for external access

## Logs Access

**Production logs URL**: `https://listen.iamareuben.xyz/logs/e62f9c10-c8a7-4809-9b60-b951ef11c54d?lines=500`

The logs endpoint serves the last N lines from the combined application log. Set `LOGS_ACCESS_TOKEN` in your `.env` file to enable this feature.

Example: `curl https://listen.iamareuben.xyz/logs/e62f9c10-c8a7-4809-9b60-b951ef11c54d?lines=500`

## Key Files

- `app.py` - Flask application with routes
- `worker.py` - Background download worker
- `feed_generator.py` - RSS podcast feed generation
- `models.py` - SQLite database layer
- `config.py` - Configuration management

## Common Issues

### "Invalid duration format" in RSS feed
- **Cause**: yt-dlp returns duration as float, but itunes_duration expects int
- **Fix**: Duration is now converted to int before being passed to itunes_duration

### yt-dlp extraction errors (BBC, etc.)
- **Cause**: Site extractors can break when sites change their structure
- **Workaround**: Use the manual URL feature to provide a direct audio link
- **Fix**: Rebuild the Docker image to get latest yt-dlp (pinned to `>=2025.1.7`)

### "PDF conversion failed: ebook-convert failed" (IndexError in find_header_footer)
- **Cause**: Calibre's PDF reflow engine (`ebook-convert`'s legacy input plugin) has a known bug where `find_header_footer()` in `reflow.py` crashes with `IndexError: list index out of range` on certain PDFs — the page-text list ends up shorter than the heuristic expects. Not fixable from app code; it's inside Calibre itself.
- **Fix**: `convert_pdf_to_html()` in `pdf_converter.py` now falls back to `pdftotext -layout` (poppler-utils) when `ebook-convert` fails, producing plain paragraph HTML instead. Requires `poppler-utils` in the Docker image (added alongside `calibre`).

### Audio file not found (404)
- **Cause**: File may have been cleaned up after CLEANUP_DAYS (default 30)
- **Check**: Look at the `items` table to see if the file was deleted

## Environment Variables

Required:
- `SECRET_KEY` - Flask session encryption
- `ADMIN_PASSWORD` - Web UI login
- `API_KEY` - Bookmarklet API authentication
- `BASE_URL` - Public URL for RSS feed

Optional:
- `LOGS_ACCESS_TOKEN` - UUID for accessing /logs endpoint
- `CLEANUP_DAYS` - Days before files are deleted (default: 30)
- `LOG_LEVEL` - Logging verbosity (default: INFO)
- `CLOUDFLARE_TUNNEL_TOKEN` - For cloudflared service

## Deployment

Auto-deployment is configured via GitHub Actions:
1. Push to `main` triggers Docker image build
2. After successful build, the `deploy.yml` workflow runs on self-hosted runner
3. Config files are synced from repo
4. `docker compose pull && docker compose up -d` is executed

Self-hosted runner is tagged: `reuben-homeserver`
Project directory on server: `~/listen-later`
