FROM python:3.11-alpine

# Install system dependencies (Alpine packages are much smaller and faster)
# ffmpeg includes ffprobe needed for audio codec detection
ENV QT_QPA_PLATFORM=offscreen

RUN apk add --no-cache \
    ffmpeg \
    libxml2 \
    libxslt \
    calibre \
    && apk add --no-cache --virtual .build-deps \
    gcc \
    musl-dev \
    libxml2-dev \
    libxslt-dev \
    && pip install --no-cache-dir --upgrade pip

# Set working directory
WORKDIR /app

# Copy requirements first for better caching
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt \
    && apk del .build-deps

# Copy application code
COPY . .

# Create audio directory
RUN mkdir -p /app/audio

# Expose port
EXPOSE 5000

# Health check
HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
    CMD python -c "import requests; requests.get('http://localhost:5000/health').raise_for_status()" || exit 1

# Default command (can be overridden in docker-compose)
CMD ["gunicorn", "--bind", "0.0.0.0:5000", "--workers", "2", "--timeout", "120", "app:app"]
