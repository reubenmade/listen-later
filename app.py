import os
import logging
from pathlib import Path
from flask import Flask, request, jsonify, render_template, send_from_directory, Response
from models import Database
from feed_generator import PodcastFeedGenerator
from config import Config

# Configure logging
logging.basicConfig(
    level=getattr(logging, Config.LOG_LEVEL),
    format='%(asctime)s - %(name)s - %(levelname)s - %(message)s'
)
logger = logging.getLogger(__name__)

# Initialize Flask app
app = Flask(__name__)
app.config['AUDIO_DIR'] = Config.AUDIO_DIR

# Initialize database
db = Database()

# Initialize feed generator
feed_gen = PodcastFeedGenerator(Config.BASE_URL)

# Ensure audio directory exists
Path(Config.AUDIO_DIR).mkdir(exist_ok=True)


@app.route('/')
def index():
    """Main web interface"""
    return render_template('index.html', base_url=Config.BASE_URL)


@app.route('/api/items', methods=['GET'])
def get_items():
    """Get all items"""
    try:
        items = db.get_all_items()
        return jsonify({'success': True, 'items': items})
    except Exception as e:
        logger.error(f"Error fetching items: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/save', methods=['POST'])
def save_url():
    """Save a new URL to the queue"""
    try:
        data = request.get_json() or {}
        url = data.get('url', '').strip()

        if not url:
            return jsonify({'success': False, 'error': 'URL is required'}), 400

        # Basic URL validation
        if not url.startswith(('http://', 'https://')):
            return jsonify({'success': False, 'error': 'Invalid URL'}), 400

        item_id = db.add_item(url)
        logger.info(f"Added item {item_id}: {url}")

        return jsonify({
            'success': True,
            'item_id': item_id,
            'message': 'URL added to queue'
        })

    except Exception as e:
        logger.error(f"Error saving URL: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/items/<int:item_id>', methods=['DELETE'])
def delete_item(item_id):
    """Delete an item"""
    try:
        item = db.get_item(item_id)
        if not item:
            return jsonify({'success': False, 'error': 'Item not found'}), 404

        # Delete audio file if it exists
        if item['file_path']:
            audio_file = Path(Config.AUDIO_DIR) / item['file_path']
            if audio_file.exists():
                audio_file.unlink()

            # Delete info.json if it exists
            info_json = audio_file.with_suffix('.info.json')
            if info_json.exists():
                info_json.unlink()

        # Delete from database
        db.delete_item(item_id)
        logger.info(f"Deleted item {item_id}")

        return jsonify({'success': True, 'message': 'Item deleted'})

    except Exception as e:
        logger.error(f"Error deleting item {item_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/api/items/<int:item_id>/manual-url', methods=['POST'])
def set_manual_url(item_id):
    """Set manual audio URL for failed downloads"""
    try:
        data = request.get_json() or {}
        manual_url = data.get('manual_url', '').strip()

        if not manual_url:
            return jsonify({'success': False, 'error': 'Manual URL is required'}), 400

        if not manual_url.startswith(('http://', 'https://')):
            return jsonify({'success': False, 'error': 'Invalid URL'}), 400

        item = db.get_item(item_id)
        if not item:
            return jsonify({'success': False, 'error': 'Item not found'}), 404

        db.update_manual_audio_url(item_id, manual_url)
        logger.info(f"Set manual URL for item {item_id}")

        return jsonify({
            'success': True,
            'message': 'Manual URL set, item requeued for download'
        })

    except Exception as e:
        logger.error(f"Error setting manual URL for item {item_id}: {e}")
        return jsonify({'success': False, 'error': str(e)}), 500


@app.route('/feed.xml')
def rss_feed():
    """Generate and serve RSS podcast feed"""
    try:
        items = db.get_completed_items()
        feed_xml = feed_gen.generate_feed(items)

        return Response(feed_xml, mimetype='application/rss+xml')

    except Exception as e:
        logger.error(f"Error generating RSS feed: {e}")
        return Response(
            '<?xml version="1.0"?><error>Failed to generate feed</error>',
            mimetype='application/xml'
        ), 500


@app.route('/audio/<path:filename>')
def serve_audio(filename):
    """Serve audio files"""
    try:
        return send_from_directory(Config.AUDIO_DIR, filename)
    except Exception as e:
        logger.error(f"Error serving audio file {filename}: {e}")
        return "File not found", 404


@app.route('/health')
def health():
    """Health check endpoint"""
    try:
        # Check database connectivity
        db.get_all_items()

        # Check audio directory
        audio_dir = Path(Config.AUDIO_DIR)
        if not audio_dir.exists():
            return jsonify({
                'status': 'unhealthy',
                'error': 'Audio directory not found'
            }), 500

        return jsonify({
            'status': 'healthy',
            'audio_dir': str(audio_dir),
            'base_url': Config.BASE_URL
        })

    except Exception as e:
        logger.error(f"Health check failed: {e}")
        return jsonify({
            'status': 'unhealthy',
            'error': str(e)
        }), 500


if __name__ == '__main__':
    logger.info(f"Starting Listen Later service on {Config.HOST}:{Config.PORT}")
    logger.info(f"Base URL: {Config.BASE_URL}")
    logger.info(f"Audio directory: {Config.AUDIO_DIR}")

    app.run(
        host=Config.HOST,
        port=Config.PORT,
        debug=False
    )
