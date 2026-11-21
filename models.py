import sqlite3
import os
import secrets
import uuid
from datetime import datetime, timedelta
from typing import List, Optional, Dict, Any
from config import Config

class Database:
    def __init__(self, db_path: str = Config.DATABASE_PATH):
        self.db_path = db_path
        self.init_db()

    def get_connection(self):
        conn = sqlite3.connect(self.db_path)
        conn.row_factory = sqlite3.Row
        return conn

    def init_db(self):
        """Initialize database schema"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            CREATE TABLE IF NOT EXISTS items (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                url TEXT NOT NULL,
                title TEXT,
                description TEXT,
                duration INTEGER,
                file_path TEXT,
                file_size INTEGER,
                status TEXT DEFAULT 'queued',
                error_message TEXT,
                manual_audio_url TEXT,
                created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
                downloaded_at TIMESTAMP,
                last_error_at TIMESTAMP
            )
        ''')

        # Create index on status for faster queue queries
        cursor.execute('''
            CREATE INDEX IF NOT EXISTS idx_status ON items(status)
        ''')

        # Create index on created_at for cleanup queries
        cursor.execute('''
            CREATE INDEX IF NOT EXISTS idx_created_at ON items(created_at)
        ''')

        # Create articles table for temporary HTML hosting
        cursor.execute('''
            CREATE TABLE IF NOT EXISTS articles (
                id TEXT PRIMARY KEY,
                title TEXT NOT NULL,
                html TEXT NOT NULL,
                created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
                expires_at TIMESTAMP NOT NULL
            )
        ''')

        # Create index on expires_at for cleanup queries
        cursor.execute('''
            CREATE INDEX IF NOT EXISTS idx_articles_expires_at ON articles(expires_at)
        ''')

        # Add source_url column if it doesn't exist (migration for existing DBs)
        try:
            cursor.execute('ALTER TABLE articles ADD COLUMN source_url TEXT')
        except Exception:
            pass  # Column already exists

        try:
            cursor.execute("ALTER TABLE articles ADD COLUMN status TEXT DEFAULT 'ready'")
        except Exception:
            pass

        try:
            cursor.execute('ALTER TABLE articles ADD COLUMN error_message TEXT')
        except Exception:
            pass

        try:
            cursor.execute("ALTER TABLE articles ADD COLUMN archived INTEGER DEFAULT 0")
        except Exception:
            pass

        # Conversion quality tracking, and the material an agent needs to redo a
        # poor conversion: the stored source PDF and a per-article bearer token.
        for column in (
            'quality_score INTEGER',
            'quality_issues TEXT',
            'conversion_method TEXT',
            'source_pages INTEGER',
            'pdf_path TEXT',
            'agent_token TEXT',
        ):
            try:
                cursor.execute(f'ALTER TABLE articles ADD COLUMN {column}')
            except Exception:
                pass  # Column already exists

        # Create videos table for temporary MP4 downloads
        cursor.execute('''
            CREATE TABLE IF NOT EXISTS videos (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                url TEXT NOT NULL,
                title TEXT,
                file_path TEXT,
                file_size INTEGER,
                duration INTEGER,
                status TEXT DEFAULT 'queued',
                error_message TEXT,
                created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
                downloaded_at TIMESTAMP,
                expires_at TIMESTAMP
            )
        ''')

        cursor.execute('''
            CREATE INDEX IF NOT EXISTS idx_videos_status ON videos(status)
        ''')

        cursor.execute('''
            CREATE INDEX IF NOT EXISTS idx_videos_expires_at ON videos(expires_at)
        ''')

        # Create transcripts table for Whisper transcription jobs
        cursor.execute('''
            CREATE TABLE IF NOT EXISTS transcripts (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                item_id INTEGER NOT NULL UNIQUE,
                status TEXT DEFAULT 'queued',
                text_content TEXT,
                file_path TEXT,
                created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
                completed_at TIMESTAMP,
                error_message TEXT
            )
        ''')

        cursor.execute('''
            CREATE INDEX IF NOT EXISTS idx_transcripts_status ON transcripts(status)
        ''')

        conn.commit()
        conn.close()

    def add_item(self, url: str) -> int:
        """Add a new item to the queue"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute(
            'INSERT INTO items (url, status) VALUES (?, ?)',
            (url, 'queued')
        )

        item_id = cursor.lastrowid
        conn.commit()
        conn.close()

        return item_id

    def get_item(self, item_id: int) -> Optional[Dict[str, Any]]:
        """Get a single item by ID"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('SELECT * FROM items WHERE id = ?', (item_id,))
        row = cursor.fetchone()
        conn.close()

        return dict(row) if row else None

    def get_all_items(self) -> List[Dict[str, Any]]:
        """Get all items with transcript status, ordered by creation date (newest first)"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            SELECT items.*,
                   transcripts.id as transcript_id,
                   transcripts.status as transcript_status
            FROM items
            LEFT JOIN transcripts ON items.id = transcripts.item_id
            ORDER BY items.created_at DESC
        ''')
        rows = cursor.fetchall()
        conn.close()

        return [dict(row) for row in rows]

    def get_completed_items(self) -> List[Dict[str, Any]]:
        """Get all successfully downloaded items for RSS feed"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            SELECT * FROM items
            WHERE status = 'completed' AND file_path IS NOT NULL
            ORDER BY downloaded_at DESC
        ''')
        rows = cursor.fetchall()
        conn.close()

        return [dict(row) for row in rows]

    def get_next_queued_item(self) -> Optional[Dict[str, Any]]:
        """Get the next item in the queue to process"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            SELECT * FROM items
            WHERE status = 'queued'
            ORDER BY created_at ASC
            LIMIT 1
        ''')
        row = cursor.fetchone()
        conn.close()

        return dict(row) if row else None

    def update_item_status(self, item_id: int, status: str, error_message: Optional[str] = None):
        """Update item status"""
        conn = self.get_connection()
        cursor = conn.cursor()

        if status == 'failed' and error_message:
            cursor.execute('''
                UPDATE items
                SET status = ?, error_message = ?, last_error_at = CURRENT_TIMESTAMP
                WHERE id = ?
            ''', (status, error_message, item_id))
        else:
            cursor.execute(
                'UPDATE items SET status = ? WHERE id = ?',
                (status, item_id)
            )

        conn.commit()
        conn.close()

    def update_item_download_info(self, item_id: int, title: str, description: Optional[str],
                                    duration: Optional[int], file_path: str, file_size: int):
        """Update item with download information"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            UPDATE items
            SET title = ?, description = ?, duration = ?, file_path = ?,
                file_size = ?, status = 'completed', downloaded_at = CURRENT_TIMESTAMP
            WHERE id = ?
        ''', (title, description, duration, file_path, file_size, item_id))

        conn.commit()
        conn.close()

    def update_manual_audio_url(self, item_id: int, manual_url: str):
        """Set manual audio URL for failed downloads"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            UPDATE items
            SET manual_audio_url = ?, status = 'queued'
            WHERE id = ?
        ''', (manual_url, item_id))

        conn.commit()
        conn.close()

    def delete_item(self, item_id: int) -> bool:
        """Delete an item"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('DELETE FROM items WHERE id = ?', (item_id,))
        deleted = cursor.rowcount > 0

        conn.commit()
        conn.close()

        return deleted

    def get_old_items(self, days: int) -> List[Dict[str, Any]]:
        """Get items older than specified days"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            SELECT * FROM items
            WHERE datetime(created_at) < datetime('now', '-' || ? || ' days')
            AND status = 'completed'
        ''', (days,))
        rows = cursor.fetchall()
        conn.close()

        return [dict(row) for row in rows]

    # Article methods for temporary HTML hosting

    def add_article(self, title: str, html: str, ttl_days: int = 7, source_url: str = None, status: str = 'ready') -> Dict[str, Any]:
        """Add a new article with temporary HTML content"""
        conn = self.get_connection()
        cursor = conn.cursor()

        article_id = str(uuid.uuid4())
        expires_at = datetime.utcnow() + timedelta(days=ttl_days)

        cursor.execute('''
            INSERT INTO articles (id, title, html, expires_at, source_url, status)
            VALUES (?, ?, ?, ?, ?, ?)
        ''', (article_id, title, html, expires_at.isoformat(), source_url, status))

        conn.commit()
        conn.close()

        return {
            'id': article_id,
            'expires_at': expires_at.isoformat() + 'Z'
        }

    def update_article(self, article_id: str, title: str = None, html: str = None,
                       status: str = None, error_message: str = None,
                       quality_score: int = None, quality_issues: str = None,
                       conversion_method: str = None, source_pages: int = None,
                       pdf_path: str = None, agent_token: str = None):
        """Update article fields after background processing"""
        conn = self.get_connection()
        cursor = conn.cursor()

        updates, params = [], []
        if title is not None:
            updates.append('title = ?'); params.append(title)
        if html is not None:
            updates.append('html = ?'); params.append(html)
        if status is not None:
            updates.append('status = ?'); params.append(status)
        if error_message is not None:
            updates.append('error_message = ?'); params.append(error_message)
        if quality_score is not None:
            updates.append('quality_score = ?'); params.append(quality_score)
        if quality_issues is not None:
            updates.append('quality_issues = ?'); params.append(quality_issues)
        if conversion_method is not None:
            updates.append('conversion_method = ?'); params.append(conversion_method)
        if source_pages is not None:
            updates.append('source_pages = ?'); params.append(source_pages)
        if pdf_path is not None:
            updates.append('pdf_path = ?'); params.append(pdf_path)
        if agent_token is not None:
            updates.append('agent_token = ?'); params.append(agent_token)

        if updates:
            params.append(article_id)
            cursor.execute(f'UPDATE articles SET {", ".join(updates)} WHERE id = ?', params)
            conn.commit()
        conn.close()

    def get_article(self, article_id: str) -> Optional[Dict[str, Any]]:
        """Get an article by ID if it exists and hasn't expired"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            SELECT * FROM articles
            WHERE id = ? AND datetime(expires_at) > datetime('now') AND (status IS NULL OR status = 'ready')
        ''', (article_id,))
        row = cursor.fetchone()
        conn.close()

        return dict(row) if row else None

    def get_article_admin(self, article_id: str) -> Optional[Dict[str, Any]]:
        """Get an article by ID for admin view (regardless of expiration)"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('SELECT * FROM articles WHERE id = ?', (article_id,))
        row = cursor.fetchone()
        conn.close()

        return dict(row) if row else None

    def get_article_for_agent(self, article_id: str, token: str) -> Optional[Dict[str, Any]]:
        """Look up an article by id and its agent token.

        The token is per-article and grants only: read the stored source PDF,
        read the current HTML, and replace the HTML of this one article. It is
        deliberately not the global API key, so a brief can be handed to an
        agent without giving it the whole service.
        """
        if not token:
            return None
        conn = self.get_connection()
        cursor = conn.cursor()
        cursor.execute('SELECT * FROM articles WHERE id = ?', (article_id,))
        row = cursor.fetchone()
        conn.close()
        if not row:
            return None
        article = dict(row)
        stored = article.get('agent_token')
        if not stored or not secrets.compare_digest(str(stored), str(token)):
            return None
        return article

    def get_all_articles(self) -> List[Dict[str, Any]]:
        """Get all non-archived articles for admin view, ordered by creation date (newest first)"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('SELECT * FROM articles WHERE archived = 0 OR archived IS NULL ORDER BY created_at DESC')
        rows = cursor.fetchall()
        conn.close()

        return [dict(row) for row in rows]

    def archive_article(self, article_id: str) -> bool:
        conn = self.get_connection()
        cursor = conn.cursor()
        cursor.execute('UPDATE articles SET archived = 1 WHERE id = ?', (article_id,))
        archived = cursor.rowcount > 0
        conn.commit()
        conn.close()
        return archived

    def republish_article(self, article_id: str, ttl_days: int = 14) -> Optional[Dict[str, Any]]:
        """Republish an article by extending its expiration date"""
        conn = self.get_connection()
        cursor = conn.cursor()

        new_expires_at = datetime.utcnow() + timedelta(days=ttl_days)

        cursor.execute('''
            UPDATE articles
            SET expires_at = ?
            WHERE id = ?
        ''', (new_expires_at.isoformat(), article_id))

        if cursor.rowcount == 0:
            conn.close()
            return None

        conn.commit()
        conn.close()

        return {
            'id': article_id,
            'expires_at': new_expires_at.isoformat() + 'Z'
        }

    # Video methods for temporary MP4 hosting

    def add_video(self, url: str, ttl_days: int = 1) -> int:
        """Add a new video to the download queue"""
        conn = self.get_connection()
        cursor = conn.cursor()

        expires_at = datetime.utcnow() + timedelta(days=ttl_days)

        cursor.execute(
            'INSERT INTO videos (url, status, expires_at) VALUES (?, ?, ?)',
            (url, 'queued', expires_at.isoformat())
        )

        video_id = cursor.lastrowid
        conn.commit()
        conn.close()

        return video_id

    def get_video(self, video_id: int) -> Optional[Dict[str, Any]]:
        """Get a single video by ID"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('SELECT * FROM videos WHERE id = ?', (video_id,))
        row = cursor.fetchone()
        conn.close()

        return dict(row) if row else None

    def get_all_videos(self) -> List[Dict[str, Any]]:
        """Get all videos, ordered by creation date (newest first)"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('SELECT * FROM videos ORDER BY created_at DESC')
        rows = cursor.fetchall()
        conn.close()

        return [dict(row) for row in rows]

    def get_next_queued_video(self) -> Optional[Dict[str, Any]]:
        """Get the next video in the queue to process"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            SELECT * FROM videos
            WHERE status = 'queued'
            ORDER BY created_at ASC
            LIMIT 1
        ''')
        row = cursor.fetchone()
        conn.close()

        return dict(row) if row else None

    def update_video_status(self, video_id: int, status: str, error_message: Optional[str] = None):
        """Update video status"""
        conn = self.get_connection()
        cursor = conn.cursor()

        if status == 'failed' and error_message:
            cursor.execute('''
                UPDATE videos
                SET status = ?, error_message = ?
                WHERE id = ?
            ''', (status, error_message, video_id))
        else:
            cursor.execute(
                'UPDATE videos SET status = ? WHERE id = ?',
                (status, video_id)
            )

        conn.commit()
        conn.close()

    def update_video_download_info(self, video_id: int, title: str,
                                   duration: Optional[int], file_path: str, file_size: int):
        """Update video with download information"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            UPDATE videos
            SET title = ?, duration = ?, file_path = ?,
                file_size = ?, status = 'completed', downloaded_at = CURRENT_TIMESTAMP
            WHERE id = ?
        ''', (title, duration, file_path, file_size, video_id))

        conn.commit()
        conn.close()

    def delete_video(self, video_id: int) -> bool:
        """Delete a video"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('DELETE FROM videos WHERE id = ?', (video_id,))
        deleted = cursor.rowcount > 0

        conn.commit()
        conn.close()

        return deleted

    def get_expired_videos(self) -> List[Dict[str, Any]]:
        """Get videos that have expired"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            SELECT * FROM videos
            WHERE datetime(expires_at) <= datetime('now')
            AND status = 'completed'
        ''')
        rows = cursor.fetchall()
        conn.close()

        return [dict(row) for row in rows]

    # Transcript methods for Whisper transcription

    def get_transcript_by_item(self, item_id: int) -> Optional[Dict[str, Any]]:
        """Get transcript for an item (if any)"""
        conn = self.get_connection()
        cursor = conn.cursor()
        cursor.execute('SELECT * FROM transcripts WHERE item_id = ?', (item_id,))
        row = cursor.fetchone()
        conn.close()
        return dict(row) if row else None

    def add_or_requeue_transcript(self, item_id: int) -> int:
        """Create a transcript request, or reset an existing one back to queued"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('SELECT id FROM transcripts WHERE item_id = ?', (item_id,))
        row = cursor.fetchone()

        if row:
            transcript_id = row['id']
            cursor.execute('''
                UPDATE transcripts
                SET status = 'queued', error_message = NULL, text_content = NULL,
                    file_path = NULL, completed_at = NULL, created_at = CURRENT_TIMESTAMP
                WHERE id = ?
            ''', (transcript_id,))
        else:
            cursor.execute(
                'INSERT INTO transcripts (item_id, status) VALUES (?, ?)',
                (item_id, 'queued')
            )
            transcript_id = cursor.lastrowid

        conn.commit()
        conn.close()
        return transcript_id

    def get_next_queued_transcript(self) -> Optional[Dict[str, Any]]:
        """Get the next transcript job to process"""
        conn = self.get_connection()
        cursor = conn.cursor()
        cursor.execute('''
            SELECT * FROM transcripts
            WHERE status = 'queued'
            ORDER BY created_at ASC
            LIMIT 1
        ''')
        row = cursor.fetchone()
        conn.close()
        return dict(row) if row else None

    def update_transcript_status(self, transcript_id: int, status: str, error_message: Optional[str] = None):
        """Update transcript status"""
        conn = self.get_connection()
        cursor = conn.cursor()

        if status == 'failed' and error_message:
            cursor.execute('''
                UPDATE transcripts SET status = ?, error_message = ? WHERE id = ?
            ''', (status, error_message, transcript_id))
        else:
            cursor.execute(
                'UPDATE transcripts SET status = ? WHERE id = ?',
                (status, transcript_id)
            )

        conn.commit()
        conn.close()

    def update_transcript_result(self, transcript_id: int, text_content: str, file_path: str):
        """Save completed transcript text and file path"""
        conn = self.get_connection()
        cursor = conn.cursor()
        cursor.execute('''
            UPDATE transcripts
            SET status = 'completed', text_content = ?, file_path = ?,
                completed_at = CURRENT_TIMESTAMP
            WHERE id = ?
        ''', (text_content, file_path, transcript_id))
        conn.commit()
        conn.close()

    def delete_transcript_by_item(self, item_id: int):
        """Delete transcript for an item"""
        conn = self.get_connection()
        cursor = conn.cursor()
        cursor.execute('DELETE FROM transcripts WHERE item_id = ?', (item_id,))
        conn.commit()
        conn.close()

    def get_referenced_audio_files(self) -> set:
        """Every filename in AUDIO_DIR that a database row still points at:
        item audio, video downloads and transcripts. Anything else in the
        directory is a leftover (yt-dlp sidecar, abandoned .part download)."""
        conn = self.get_connection()
        cursor = conn.cursor()
        names = set()
        for table in ('items', 'videos', 'transcripts'):
            cursor.execute(f'SELECT file_path FROM {table} WHERE file_path IS NOT NULL')
            names.update(row['file_path'] for row in cursor.fetchall() if row['file_path'])
        conn.close()
        return names

    def get_live_pdf_paths(self) -> set:
        """Stored source PDFs still worth keeping: those belonging to an
        article that is neither archived nor expired, and so could still be
        handed to an agent for rework."""
        conn = self.get_connection()
        cursor = conn.cursor()
        cursor.execute('''
            SELECT pdf_path FROM articles
            WHERE pdf_path IS NOT NULL
              AND (archived = 0 OR archived IS NULL)
              AND datetime(expires_at) > datetime('now')
        ''')
        rows = cursor.fetchall()
        conn.close()
        return {row['pdf_path'] for row in rows if row['pdf_path']}

    def delete_expired_articles(self) -> int:
        """Delete expired articles, returns count of deleted articles"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            DELETE FROM articles
            WHERE datetime(expires_at) <= datetime('now')
        ''')
        deleted_count = cursor.rowcount

        conn.commit()
        conn.close()

        return deleted_count
