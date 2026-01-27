import sqlite3
import os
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
        """Get all items, ordered by creation date (newest first)"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('SELECT * FROM items ORDER BY created_at DESC')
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

    def add_article(self, title: str, html: str, ttl_days: int = 7) -> Dict[str, Any]:
        """Add a new article with temporary HTML content"""
        conn = self.get_connection()
        cursor = conn.cursor()

        article_id = str(uuid.uuid4())
        expires_at = datetime.utcnow() + timedelta(days=ttl_days)

        cursor.execute('''
            INSERT INTO articles (id, title, html, expires_at)
            VALUES (?, ?, ?, ?)
        ''', (article_id, title, html, expires_at.isoformat()))

        conn.commit()
        conn.close()

        return {
            'id': article_id,
            'expires_at': expires_at.isoformat() + 'Z'
        }

    def get_article(self, article_id: str) -> Optional[Dict[str, Any]]:
        """Get an article by ID if it exists and hasn't expired"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('''
            SELECT * FROM articles
            WHERE id = ? AND datetime(expires_at) > datetime('now')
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

    def get_all_articles(self) -> List[Dict[str, Any]]:
        """Get all articles for admin view, ordered by creation date (newest first)"""
        conn = self.get_connection()
        cursor = conn.cursor()

        cursor.execute('SELECT * FROM articles ORDER BY created_at DESC')
        rows = cursor.fetchall()
        conn.close()

        return [dict(row) for row in rows]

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
