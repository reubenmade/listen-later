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
    libxml2-dev \
    libxslt1-dev \
    gcc \
    && rm -rf /var/lib/apt/lists/*

# Set working directory
WORKDIR /app

# Copy requirements first for better caching
COPY requirements.txt .
RUN pip install --no-cache-dir --upgrade pip \
    && pip install --no-cache-dir -r requirements.txt

# yt-dlp moves fast — YouTube breaks extraction every few weeks, so the image
# must not ship whatever version happened to be current when the layer above was
# first cached. CI passes CACHE_BUST (the workflow run id), which invalidates
# this layer on every build while leaving the expensive requirements layer
# cached, so every published image gets a current yt-dlp.
ARG CACHE_BUST=0
RUN echo "cache bust: ${CACHE_BUST}" \
    && pip install --no-cache-dir --upgrade yt-dlp \
    && yt-dlp --version

# Copy application code
COPY . .

# Create audio directory
RUN mkdir -p /app/audio

# Expose port
EXPOSE 5000

# Health check. healthcheck.py picks the check from SERVICE_ROLE: the web
# container answers /health, the worker serves no HTTP and is judged by its
# heartbeat file instead (compose sets SERVICE_ROLE=worker for it).
HEALTHCHECK --interval=30s --timeout=10s --start-period=30s --retries=3 \
    CMD python healthcheck.py || exit 1

# Default command (can be overridden in docker-compose)
CMD ["gunicorn", "--bind", "0.0.0.0:5000", "--workers", "2", "--timeout", "120", "app:app"]
