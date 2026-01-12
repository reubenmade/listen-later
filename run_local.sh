#!/bin/bash

# Script to run the Listen Later service locally (without Docker)

set -e

echo "Starting Listen Later service..."

# Check if virtual environment exists
if [ ! -d "venv" ]; then
    echo "Creating virtual environment..."
    python3 -m venv venv
fi

# Activate virtual environment
source venv/bin/activate

# Install dependencies
echo "Installing dependencies..."
pip install -r requirements.txt

# Set default environment variables
export PORT=${PORT:-5000}
export HOST=${HOST:-0.0.0.0}
export BASE_URL=${BASE_URL:-http://localhost:5000}
export AUDIO_DIR=${AUDIO_DIR:-audio}
export DATABASE_PATH=${DATABASE_PATH:-listen_later.db}
export CLEANUP_DAYS=${CLEANUP_DAYS:-30}
export LOG_LEVEL=${LOG_LEVEL:-INFO}

# Create audio directory
mkdir -p "$AUDIO_DIR"

echo ""
echo "Starting services..."
echo "Base URL: $BASE_URL"
echo "Audio directory: $AUDIO_DIR"
echo ""

# Start worker in background
echo "Starting download worker..."
python worker.py &
WORKER_PID=$!

# Start Flask app
echo "Starting web server on port $PORT..."
python app.py &
WEB_PID=$!

# Trap to cleanup on exit
trap "echo 'Shutting down...'; kill $WORKER_PID $WEB_PID 2>/dev/null; exit" INT TERM

echo ""
echo "Services started!"
echo "Web interface: $BASE_URL"
echo "RSS feed: $BASE_URL/feed.xml"
echo "Press Ctrl+C to stop"
echo ""

# Wait for processes
wait
