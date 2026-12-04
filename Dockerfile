FROM python:3.11-slim

# ffmpeg includes ffprobe needed for audio codec detection
# calibre provides ebook-convert and ebook-meta for PDF conversion
# poppler-utils provides pdftotext, used as a fallback when Calibre's PDF
# reflow engine crashes on certain malformed/edge-case PDFs
ENV QT_QPA_PLATFORM=offscreen

RUN apt-get update && apt-get install -y --no-install-recommends \
    ffmpeg \
    calibre \
    poppler-utils \
    git \
    curl \
    libxml2-dev \
    libxslt1-dev \
    gcc \
    && rm -rf /var/lib/apt/lists/*

# Set working directory
WORKDIR /app

# Copy requirements first for better caching
COPY requirements.txt .
RUN pip install --no-cache-dir --upgrade pip \
    && pip install --no-cache-dir -r requirements.txt pytest

# The Kobo's web browser (browser_daemon.py, LINK-03): Chromium's headless
# shell and the libraries it needs, somewhere every user can read it.
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright
RUN python -m playwright install --with-deps --only-shell chromium \
    && rm -rf /var/lib/apt/lists/*

# The builder (builder_runner.py, docs/BUILDER.md) runs Claude Code as this
# unprivileged user, which cannot read the database or retained PDFs.
RUN useradd --create-home --shell /bin/bash builder

# yt-dlp moves fast — YouTube breaks extraction every few weeks, so the image
# must not ship whatever version happened to be current when the layer above was
# first cached. CI passes CACHE_BUST (the workflow run id), which invalidates
# this layer on every build while leaving the expensive requirements layer
# cached, so every published image gets a current yt-dlp.
ARG CACHE_BUST=0
RUN echo "cache bust: ${CACHE_BUST}" \
    && pip install --no-cache-dir --upgrade yt-dlp \
    && yt-dlp --version
# Claude Code, current with every build like yt-dlp, in the builder's home
# (~/.local/bin/claude). A failed download must not block a server deploy:
# the builder then reports "not installed" and everything else ships.
RUN su builder -c 'curl -fsSL https://claude.ai/install.sh | bash' \
    && /home/builder/.local/bin/claude --version \
    || echo "WARNING: Claude Code did not install; the builder will be off"

# Copy application code
COPY . .

# Which commit this image is, and when it was made (CI passes both). live.py
# runs a tree the builder deployed on the server only while it is newer than
# this; the next image GitHub builds takes over by itself.
ARG IMAGE_SHA=
ARG IMAGE_TIME=0
ENV IMAGE_SHA=${IMAGE_SHA} IMAGE_TIME=${IMAGE_TIME}

# Create audio directory
RUN mkdir -p /app/audio

# Expose port
EXPOSE 5000

# Health check
HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
    CMD python -c "import requests; requests.get('http://localhost:5000/health').raise_for_status()" || exit 1

# Default command (can be overridden in docker-compose)
CMD ["gunicorn", "--bind", "0.0.0.0:5000", "--workers", "2", "--timeout", "120", "app:app"]
