// Package store is the SQLite persistence layer.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	DB *sql.DB
}

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dataDir, "feedreader.db")
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetConnMaxIdleTime(5 * time.Minute)
	s := &Store{DB: db}
	if err := s.migrate(context.Background()); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.DB.Close() }

var migrations = []string{
	// 1: initial schema
	`
CREATE TABLE users (
	id               INTEGER PRIMARY KEY AUTOINCREMENT,
	username         TEXT NOT NULL UNIQUE COLLATE NOCASE,
	password_hash    TEXT NOT NULL,
	email            TEXT NOT NULL DEFAULT '',
	is_admin         INTEGER NOT NULL DEFAULT 0,
	disabled         INTEGER NOT NULL DEFAULT 0,
	created_at       INTEGER NOT NULL,
	last_login_at    INTEGER NOT NULL DEFAULT 0,
	prefs            TEXT NOT NULL DEFAULT '{}',
	digest_frequency TEXT NOT NULL DEFAULT 'off',
	digest_hour      INTEGER NOT NULL DEFAULT 7,
	digest_weekday   INTEGER NOT NULL DEFAULT 1,
	timezone         TEXT NOT NULL DEFAULT 'UTC',
	digest_unread_only INTEGER NOT NULL DEFAULT 1,
	digest_max_per_feed INTEGER NOT NULL DEFAULT 8,
	last_digest_at   INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE sessions (
	token      TEXT PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions(user_id);

CREATE TABLE settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE folders (
	id        INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	parent_id INTEGER REFERENCES folders(id) ON DELETE CASCADE,
	name      TEXT NOT NULL,
	position  INTEGER NOT NULL DEFAULT 0,
	collapsed INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX folders_user ON folders(user_id);

CREATE TABLE feeds (
	id               INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	folder_id        INTEGER REFERENCES folders(id) ON DELETE SET NULL,
	kind             TEXT NOT NULL DEFAULT 'rss',
	url              TEXT NOT NULL,
	config           TEXT NOT NULL DEFAULT '{}',
	title            TEXT NOT NULL DEFAULT '',
	custom_title     TEXT NOT NULL DEFAULT '',
	site_url         TEXT NOT NULL DEFAULT '',
	description      TEXT NOT NULL DEFAULT '',
	icon_url         TEXT NOT NULL DEFAULT '',
	etag             TEXT NOT NULL DEFAULT '',
	last_modified    TEXT NOT NULL DEFAULT '',
	last_fetched_at  INTEGER NOT NULL DEFAULT 0,
	next_fetch_at    INTEGER NOT NULL DEFAULT 0,
	last_error       TEXT NOT NULL DEFAULT '',
	error_count      INTEGER NOT NULL DEFAULT 0,
	full_content     INTEGER NOT NULL DEFAULT 0,
	include_in_digest INTEGER NOT NULL DEFAULT 1,
	paused           INTEGER NOT NULL DEFAULT 0,
	filter_exclude   TEXT NOT NULL DEFAULT '',
	position         INTEGER NOT NULL DEFAULT 0,
	created_at       INTEGER NOT NULL
);
CREATE INDEX feeds_user ON feeds(user_id);
CREATE INDEX feeds_due ON feeds(next_fetch_at);
CREATE UNIQUE INDEX feeds_user_url ON feeds(user_id, kind, url);

CREATE TABLE items (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	feed_id        INTEGER NOT NULL REFERENCES feeds(id) ON DELETE CASCADE,
	user_id        INTEGER NOT NULL,
	guid           TEXT NOT NULL,
	url            TEXT NOT NULL DEFAULT '',
	title          TEXT NOT NULL DEFAULT '',
	author         TEXT NOT NULL DEFAULT '',
	content        TEXT NOT NULL DEFAULT '',
	full_content   TEXT NOT NULL DEFAULT '',
	extract_source TEXT NOT NULL DEFAULT '',
	extract_error  TEXT NOT NULL DEFAULT '',
	summary        TEXT NOT NULL DEFAULT '',
	image_url      TEXT NOT NULL DEFAULT '',
	comments_url   TEXT NOT NULL DEFAULT '',
	meta           TEXT NOT NULL DEFAULT '{}',
	published_at   INTEGER NOT NULL,
	fetched_at     INTEGER NOT NULL,
	read           INTEGER NOT NULL DEFAULT 0,
	read_at        INTEGER NOT NULL DEFAULT 0,
	starred        INTEGER NOT NULL DEFAULT 0,
	starred_at     INTEGER NOT NULL DEFAULT 0,
	UNIQUE(feed_id, guid)
);
CREATE INDEX items_user_pub ON items(user_id, published_at DESC);
CREATE INDEX items_feed_pub ON items(feed_id, published_at DESC);
CREATE INDEX items_user_unread ON items(user_id, read, published_at DESC);
CREATE INDEX items_user_starred ON items(user_id, starred, starred_at DESC);

CREATE VIRTUAL TABLE items_fts USING fts5(title, summary, author, content='items', content_rowid='id', tokenize='porter unicode61');
CREATE TRIGGER items_ai AFTER INSERT ON items BEGIN
	INSERT INTO items_fts(rowid, title, summary, author) VALUES (new.id, new.title, new.summary, new.author);
END;
CREATE TRIGGER items_ad AFTER DELETE ON items BEGIN
	INSERT INTO items_fts(items_fts, rowid, title, summary, author) VALUES ('delete', old.id, old.title, old.summary, old.author);
END;
CREATE TRIGGER items_au AFTER UPDATE OF title, summary, author ON items BEGIN
	INSERT INTO items_fts(items_fts, rowid, title, summary, author) VALUES ('delete', old.id, old.title, old.summary, old.author);
	INSERT INTO items_fts(rowid, title, summary, author) VALUES (new.id, new.title, new.summary, new.author);
END;

CREATE TABLE digest_log (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	sent_at    INTEGER NOT NULL,
	item_count INTEGER NOT NULL,
	status     TEXT NOT NULL,
	error      TEXT NOT NULL DEFAULT ''
);
`,
	// 2: read-later queue
	`
ALTER TABLE items ADD COLUMN later INTEGER NOT NULL DEFAULT 0;
ALTER TABLE items ADD COLUMN later_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX items_user_later ON items(user_id, later, later_at DESC);
`,
	// 3: archive — items cleared out of the feeds but kept
	`
ALTER TABLE items ADD COLUMN archived INTEGER NOT NULL DEFAULT 0;
ALTER TABLE items ADD COLUMN archived_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX items_user_archived ON items(user_id, archived, archived_at DESC);
`,
	// 4: drop cached validators so every feed is downloaded once more, which
	// lets InsertItem fix dates that older versions couldn't parse.
	`UPDATE feeds SET etag = '', last_modified = '';`,
	// 5: arXiv papers fetched before formulas were kept: fetch them again.
	`UPDATE items SET full_content = '', extract_source = '', extract_error = ''
WHERE CASE WHEN json_valid(meta) THEN json_extract(meta, '$.type') END = 'paper' AND (full_content != '' OR extract_error != '');`,
	// 6: again, for the cleaner list, heading and table formatting.
	`UPDATE items SET full_content = '', extract_source = '', extract_error = ''
WHERE CASE WHEN json_valid(meta) THEN json_extract(meta, '$.type') END = 'paper' AND full_content != '';`,
	// 7: highlights and comments on articles, and share links. A note is
	// anchored to the text it quotes (with a little context either side);
	// guests who comment through a share link have no account, only a
	// name and a hashed key their browser keeps.
	`
CREATE TABLE notes (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	owner_id   INTEGER NOT NULL,
	parent_id  INTEGER REFERENCES notes(id) ON DELETE CASCADE,
	user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
	guest_name TEXT NOT NULL DEFAULT '',
	guest_key  TEXT NOT NULL DEFAULT '',
	quote      TEXT NOT NULL DEFAULT '',
	prefix     TEXT NOT NULL DEFAULT '',
	suffix     TEXT NOT NULL DEFAULT '',
	pos        INTEGER NOT NULL DEFAULT -1,
	color      TEXT NOT NULL DEFAULT '',
	body       TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX notes_item ON notes(item_id, created_at);
CREATE INDEX notes_owner ON notes(owner_id, item_id);
CREATE INDEX notes_parent ON notes(parent_id);

CREATE TABLE shares (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	token          TEXT NOT NULL UNIQUE,
	item_id        INTEGER NOT NULL UNIQUE REFERENCES items(id) ON DELETE CASCADE,
	user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	allow_comments INTEGER NOT NULL DEFAULT 1,
	created_at     INTEGER NOT NULL
);
CREATE INDEX shares_user ON shares(user_id);
`,
	// 8: arXiv papers again, now that vector figures (SVG plots, TikZ
	// diagrams) and LaTeX text boxes are kept.
	`UPDATE items SET full_content = '', extract_source = '', extract_error = ''
WHERE full_content != '' AND (CASE WHEN json_valid(meta) THEN json_extract(meta, '$.type') END = 'paper'
	OR url LIKE 'https://arxiv.org/abs/%' OR url LIKE 'https://arxiv.org/pdf/%' OR url LIKE 'https://www.arxiv.org/abs/%');`,
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return err
	}
	var v int
	err := s.DB.QueryRowContext(ctx, `SELECT version FROM schema_version LIMIT 1`).Scan(&v)
	if err == sql.ErrNoRows {
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO schema_version(version) VALUES (0)`); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE schema_version SET version = ?`, i+1); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func now() int64 { return time.Now().Unix() }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
