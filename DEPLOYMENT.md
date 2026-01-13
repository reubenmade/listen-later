# Listen Later - Deployment Guide

Complete guide to deploy Listen Later on your home server.

## Prerequisites

- Docker and Docker Compose installed
- Domain name (optional, but recommended for HTTPS)
- Ports 80 and 443 available (for HTTPS)
- IPv6 connectivity (optional, for DDNS)

## Quick Deployment (5 minutes)

### 1. Clone the Repository

```bash
git clone https://github.com/iamareuben/listen-later.git
cd listen-later
```

### 2. Generate Secure Credentials

Run this command to generate random secure credentials:

```bash
python3 -c "from config import Config; import json; print(json.dumps(Config.generate_secure_credentials(), indent=2))"
```

Save the output - you'll need these values in the next step.

Example output:
```json
{
  "secret_key": "long-random-string-1",
  "admin_password": "long-random-string-2",
  "api_key": "long-random-string-3"
}
```

### 3. Create Environment File

Create a `.env` file in the project root:

```bash
cp .env.example .env
nano .env  # or use your preferred editor
```

**Minimum required configuration:**

```bash
# Your domain (for HTTPS)
DOMAIN=listen.yourdomain.com
CADDY_EMAIL=your@email.com

# Public URL (must match DOMAIN)
BASE_URL=https://listen.yourdomain.com

# Security credentials (from step 2)
SECRET_KEY=your-generated-secret-key
ADMIN_USERNAME=admin
ADMIN_PASSWORD=your-generated-password
API_KEY=your-generated-api-key
```

### 4. DNS Configuration

Point your domain to your server:

**For IPv4:**
```
Type: A
Name: listen (or your subdomain)
Value: your.server.ipv4.address
TTL: 3600
```

**For IPv6 (if available):**
```
Type: AAAA
Name: listen (or your subdomain)
Value: your:server:ipv6::address
TTL: 3600
```

**For CGNAT with IPv6 only** - see "IPv6 Dynamic DNS Setup" section below.

### 5. Start the Service

```bash
docker-compose up -d
```

This will:
- Pull the latest images from GitHub Container Registry
- Start Caddy (reverse proxy with automatic HTTPS)
- Start Flask web server
- Start background worker
- Automatically obtain Let's Encrypt SSL certificate

### 6. Verify Deployment

**Check logs:**
```bash
docker-compose logs -f
```

**Check services are running:**
```bash
docker-compose ps
```

You should see:
- `caddy` - running
- `web` - running
- `worker` - running

**Test the service:**
1. Visit `https://listen.yourdomain.com/login`
2. Login with your `ADMIN_USERNAME` and `ADMIN_PASSWORD`
3. Add a test URL (e.g., a YouTube video)
4. Subscribe to the RSS feed in your podcast app: `https://listen.yourdomain.com/feed.xml`

## Advanced Configuration

### IPv6 Dynamic DNS Setup (for CGNAT)

If you're behind CGNAT without a static IPv4 address but have IPv6, use DuckDNS:

#### Option 1: DuckDNS (Recommended - Free & Easy)

1. **Get a free subdomain:**
   - Go to https://www.duckdns.org
   - Sign in (GitHub, Google, etc.)
   - Create a subdomain: `myname.duckdns.org`
   - Copy your token

2. **Add to `.env`:**
   ```bash
   # Update these lines
   DOMAIN=myname.duckdns.org
   BASE_URL=https://myname.duckdns.org

   # Add DDNS configuration
   DDNS_ENABLED=true
   DDNS_PROVIDER=duckdns
   DDNS_HOSTNAME=myname
   DDNS_TOKEN=your-duckdns-token
   ```

3. **Start with DDNS:**
   ```bash
   docker-compose --profile ddns up -d
   ```

#### Option 2: Cloudflare

If you have a Cloudflare account:

1. **Create API token:**
   - Go to Cloudflare dashboard
   - My Profile → API Tokens → Create Token
   - Use "Edit zone DNS" template
   - Select your zone
   - Copy the token

2. **Add to `.env`:**
   ```bash
   DDNS_ENABLED=true
   DDNS_PROVIDER=cloudflare
   DDNS_HOSTNAME=listen.yourdomain.com
   DDNS_TOKEN=your-cloudflare-api-token
   DDNS_ZONE=yourdomain.com
   ```

3. **Start with DDNS:**
   ```bash
   docker-compose --profile ddns up -d
   ```

See `.env.example` for more DNS provider options (Hurricane Electric, No-IP, DynDNS, Namecheap).

### Custom Configuration

Edit `.env` to customize:

```bash
# Cleanup old files (default: 30 days)
CLEANUP_DAYS=60

# Worker check interval (default: 5 seconds)
WORKER_INTERVAL=10

# Rate limiting
RATE_LIMIT_ENABLED=true
RATE_LIMIT_SAVE=20 per minute
RATE_LIMIT_GENERAL=200 per minute

# Logging level
LOG_LEVEL=INFO  # DEBUG, INFO, WARNING, ERROR, CRITICAL
```

## Maintenance

### View Logs

```bash
# All services
docker-compose logs -f

# Specific service
docker-compose logs -f web
docker-compose logs -f worker
docker-compose logs -f caddy
```

### Update to Latest Version

```bash
docker-compose pull
docker-compose up -d
```

### Restart Services

```bash
docker-compose restart
```

### Stop Services

```bash
docker-compose down
```

### Backup Data

```bash
# Backup database and audio files
docker run --rm -v listen-later_db_data:/data -v $(pwd):/backup alpine tar czf /backup/listen-later-backup.tar.gz /data

# Or use Docker volume backup
docker-compose down
sudo tar czf listen-later-backup.tar.gz /var/lib/docker/volumes/listen-later_*
docker-compose up -d
```

### Manual Cleanup

```bash
docker-compose run --rm cleanup python cleanup.py
```

## Troubleshooting

### SSL Certificate Issues

**Problem:** Can't access via HTTPS

**Solution:**
1. Check DNS is pointing to your server:
   ```bash
   dig listen.yourdomain.com
   ```
2. Ensure ports 80 and 443 are open:
   ```bash
   sudo netstat -tulpn | grep :80
   sudo netstat -tulpn | grep :443
   ```
3. Check Caddy logs:
   ```bash
   docker-compose logs caddy
   ```

### Worker Not Processing Downloads

**Problem:** URLs stay in "queued" status

**Solution:**
1. Check worker is running:
   ```bash
   docker-compose ps worker
   ```
2. Check worker logs:
   ```bash
   docker-compose logs -f worker
   ```
3. Restart worker:
   ```bash
   docker-compose restart worker
   ```

### Login Not Working

**Problem:** Can't login to web interface

**Solution:**
1. Verify credentials are set in `.env`:
   ```bash
   grep -E "SECRET_KEY|ADMIN_PASSWORD|API_KEY" .env
   ```
2. Ensure credentials are not empty
3. Restart web service:
   ```bash
   docker-compose restart web
   ```

### Download Failures

**Problem:** Items marked as "failed"

**Solutions:**
1. Check worker logs for error details:
   ```bash
   docker-compose logs worker | grep ERROR
   ```
2. Try manual URL input (if yt-dlp can't extract audio)
3. Update yt-dlp (rebuild container):
   ```bash
   docker-compose build --no-cache web worker
   docker-compose up -d
   ```

### IPv6 DDNS Not Updating

**Problem:** DDNS service not updating your IPv6 address

**Solution:**
1. Check DDNS service is running:
   ```bash
   docker-compose --profile ddns ps
   ```
2. Check DDNS logs:
   ```bash
   docker-compose logs ddns
   ```
3. Verify credentials are correct in `.env`
4. Test DNS resolution:
   ```bash
   dig AAAA myname.duckdns.org
   ```

## Security Best Practices

1. **Use strong credentials** - Always use the credential generator
2. **Keep updated** - Regularly pull latest images
3. **Monitor logs** - Check for suspicious activity
4. **Firewall** - Only expose ports 80 and 443
5. **Backups** - Regular backups of database and audio files
6. **HTTPS only** - Always use HTTPS (Caddy handles this automatically)

## Performance Tuning

### For High Volume Usage

Increase worker count in `docker-compose.yml`:

```yaml
web:
  command: gunicorn --bind 0.0.0.0:5000 --workers 4 --timeout 120 app:app
```

### For Limited Resources

Reduce worker interval to save CPU:

```bash
WORKER_INTERVAL=30  # Check queue every 30 seconds instead of 5
```

## Getting Help

- **Documentation:** See README.md
- **Issues:** https://github.com/iamareuben/listen-later/issues
- **Logs:** Always check `docker-compose logs` for errors

## Quick Reference Commands

```bash
# Start services
docker-compose up -d

# Start with IPv6 DDNS
docker-compose --profile ddns up -d

# Stop services
docker-compose down

# View logs
docker-compose logs -f

# Update images
docker-compose pull && docker-compose up -d

# Restart service
docker-compose restart web

# Rebuild after code changes
docker-compose build && docker-compose up -d

# Manual cleanup
docker-compose run --rm cleanup python cleanup.py
```

## Production Checklist

Before going live, ensure:

- [ ] Domain DNS points to your server
- [ ] `.env` file configured with secure credentials
- [ ] Ports 80 and 443 are accessible
- [ ] Services start without errors (`docker-compose ps`)
- [ ] Can login at `https://yourdomain.com/login`
- [ ] Can add a test URL and download works
- [ ] RSS feed accessible at `https://yourdomain.com/feed.xml`
- [ ] Podcast app can subscribe to feed
- [ ] HTTPS certificate obtained (check Caddy logs)
- [ ] DDNS updating (if using IPv6 CGNAT)

## Support

For issues or questions:
1. Check the logs first: `docker-compose logs`
2. Review this guide and README.md
3. Open an issue on GitHub with logs and error messages
