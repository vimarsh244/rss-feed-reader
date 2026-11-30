package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

type Item struct {
	ID            int64  `json:"id"`
	FeedID        int64  `json:"feed_id"`
	UserID        int64  `json:"-"`
	GUID          string `json:"-"`
	URL           string `json:"url"`
	Title         string `json:"title"`
	Author        string `json:"author"`
	Content       string `json:"content,omitempty"`
	FullContent   string `json:"full_content,omitempty"`
	ExtractSource string `json:"extract_source"`
	ExtractError  string `json:"extract_error,omitempty"`
	Summary       string `json:"summary"`
	ImageURL      string `json:"image_url"`
	CommentsURL   string `json:"comments_url"`
	Meta          string `json:"meta"`
	PublishedAt   int64  `json:"published_at"`
	FetchedAt     int64  `json:"fetched_at"`
	Read          bool   `json:"read"`
	Starred       bool   `json:"starred"`
	Later         bool   `json:"later"`
	Archived      bool   `json:"archived"`
	Notes         int    `json:"notes,omitempty"`  // highlights and comments
	Shared        bool   `json:"shared,omitempty"` // has a share link

	// joined
	FeedTitle string `json:"feed_title,omitempty"`
	FeedKind  string `json:"feed_kind,omitempty"`
	FeedSite  string `json:"feed_site,omitempty"`
	FeedIcon  string `json:"feed_icon,omitempty"`
}

// InsertItem stores a new item; it returns (id, true) if inserted or (0, false) if it already existed.
// If updateMeta is true, an existing item's meta column is refreshed (used for HN points etc).
func (s *Store) InsertItem(ctx context.Context, it *Item, updateMeta bool) (int64, bool, error) {
	if it.Meta == "" {
		it.Meta = "{}"
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO items(feed_id, user_id, guid, url, title, author, content, summary, image_url, comments_url, meta, published_at, fetched_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(feed_id, guid) DO NOTHING`,
		it.FeedID, it.UserID, it.GUID, it.URL, it.Title, it.Author, it.Content, it.Summary, it.ImageURL, it.CommentsURL, it.Meta, it.PublishedAt, now())
	if err != nil {
		return 0, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if updateMeta {
			s.DB.ExecContext(ctx, `UPDATE items SET meta = ? WHERE feed_id = ? AND guid = ?`, it.Meta, it.FeedID, it.GUID)
		}
		s.FixPublished(ctx, it.FeedID, it.GUID, it.PublishedAt)
		return 0, false, nil
	}
	id, _ := res.LastInsertId()
	return id, true, nil
}

// FixPublished corrects an item that was stored before its date could be
// parsed (and so was stamped with the fetch time) once a real, older date is known.
func (s *Store) FixPublished(ctx context.Context, feedID int64, guid string, published int64) {
	s.DB.ExecContext(ctx, `UPDATE items SET published_at = ? WHERE feed_id = ? AND guid = ?
		AND abs(published_at - fetched_at) < 300 AND ? < published_at - 3600`, published, feedID, guid, published)
}

func (s *Store) SetFullContent(ctx context.Context, itemID int64, html, source, errMsg, image, summary string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE items SET full_content = ?, extract_source = ?, extract_error = ?,
		image_url = CASE WHEN image_url = '' THEN ? ELSE image_url END,
		summary = CASE WHEN length(summary) < 40 AND ? != '' THEN ? ELSE summary END
		WHERE id = ?`, html, source, errMsg, image, summary, summary, itemID)
	return err
}

// Query describes a list of items to show.
type Query struct {
	UserID     int64
	View       string // all | unread | starred | later | archive | today
	FeedID     int64
	FolderID   int64
	Search     string
	UnreadOnly bool
	Oldest     bool
	Before     int64 // cursor: published_at
	BeforeID   int64 // cursor: id
	Limit      int
	Since      int64 // published/fetched after (digest)
	DigestOnly bool
}

func (s *Store) where(ctx context.Context, q Query) (string, []any, error) {
	conds := []string{"i.user_id = ?"}
	args := []any{q.UserID}
	switch q.View {
	case "starred":
		conds = append(conds, "i.starred = 1")
	case "later":
		conds = append(conds, "i.later = 1")
	case "archive":
		conds = append(conds, "i.archived = 1")
	case "notes":
		conds = append(conds, "(i.id IN (SELECT item_id FROM notes WHERE owner_id = ?) OR i.id IN (SELECT item_id FROM shares WHERE user_id = ?))")
		args = append(args, q.UserID, q.UserID)
	case "unread":
		conds = append(conds, "i.read = 0")
	case "today":
		conds = append(conds, "i.published_at >= ?")
		args = append(args, time.Now().Add(-24*time.Hour).Unix())
	}
	// Archived items leave the feeds; they stay visible in Starred, Read later,
	// the Archive itself and search results.
	if q.Search == "" && !keepsArchived(q.View) {
		conds = append(conds, "i.archived = 0")
	}
	if q.UnreadOnly && !keepsArchived(q.View) {
		conds = append(conds, "i.read = 0")
	}
	if q.FeedID > 0 {
		conds = append(conds, "i.feed_id = ?")
		args = append(args, q.FeedID)
	}
	if q.FolderID > 0 {
		ids, err := s.descendantFolderIDs(ctx, q.UserID, q.FolderID)
		if err != nil {
			return "", nil, err
		}
		if len(ids) == 0 {
			return "", nil, ErrNotFound
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		conds = append(conds, "f.folder_id IN ("+ph+")")
		for _, id := range ids {
			args = append(args, id)
		}
	}
	if q.Since > 0 {
		conds = append(conds, "i.fetched_at > ?")
		args = append(args, q.Since)
	}
	if q.DigestOnly {
		conds = append(conds, "f.include_in_digest = 1")
	}
	if fts := ftsQuery(q.Search); fts != "" {
		conds = append(conds, "i.id IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?)")
		args = append(args, fts)
	}
	return strings.Join(conds, " AND "), args, nil
}

// keepsArchived: views that list articles whether or not they're archived.
func keepsArchived(view string) bool {
	return view == "starred" || view == "later" || view == "archive" || view == "notes"
}

// ftsQuery turns free text into a safe FTS5 prefix query.
func ftsQuery(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	words := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	var parts []string
	for _, w := range words {
		parts = append(parts, `"`+w+`"*`)
	}
	return strings.Join(parts, " AND ")
}

const itemListCols = `i.id, i.feed_id, i.url, i.title, i.author, i.summary, i.image_url, i.comments_url, i.meta, i.published_at, i.fetched_at, i.read, i.starred, i.later, i.archived, i.extract_source,
	COALESCE(NULLIF(f.custom_title,''), NULLIF(f.title,''), f.url), f.kind, f.site_url, f.icon_url,
	(SELECT COUNT(*) FROM notes n WHERE n.item_id = i.id), EXISTS(SELECT 1 FROM shares sh WHERE sh.item_id = i.id)`

func scanListItem(rows *sql.Rows) (*Item, error) {
	var it Item
	err := rows.Scan(&it.ID, &it.FeedID, &it.URL, &it.Title, &it.Author, &it.Summary, &it.ImageURL, &it.CommentsURL, &it.Meta,
		&it.PublishedAt, &it.FetchedAt, &it.Read, &it.Starred, &it.Later, &it.Archived, &it.ExtractSource, &it.FeedTitle, &it.FeedKind, &it.FeedSite, &it.FeedIcon, &it.Notes, &it.Shared)
	return &it, err
}

func (s *Store) ListItems(ctx context.Context, q Query) ([]*Item, error) {
	where, args, err := s.where(ctx, q)
	if err != nil {
		return nil, err
	}
	order := "i.published_at DESC, i.id DESC"
	if q.View == "starred" && q.Search == "" {
		order = "i.starred_at DESC, i.id DESC"
	}
	if q.View == "later" && q.Search == "" {
		order = "i.later_at DESC, i.id DESC"
	}
	if q.View == "archive" && q.Search == "" {
		order = "i.archived_at DESC, i.id DESC"
	}
	if q.Before > 0 || q.BeforeID > 0 {
		if q.Oldest {
			where += " AND (i.published_at > ? OR (i.published_at = ? AND i.id > ?))"
		} else {
			where += " AND (i.published_at < ? OR (i.published_at = ? AND i.id < ?))"
		}
		args = append(args, q.Before, q.Before, q.BeforeID)
		order = "i.published_at DESC, i.id DESC"
	}
	if q.Oldest {
		order = "i.published_at ASC, i.id ASC"
	}
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 50
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemListCols+` FROM items i JOIN feeds f ON f.id = i.feed_id WHERE `+where+` ORDER BY `+order+` LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Item{}
	for rows.Next() {
		it, err := scanListItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) GetItem(ctx context.Context, userID, id int64) (*Item, error) {
	var it Item
	err := s.DB.QueryRowContext(ctx, `SELECT i.id, i.feed_id, i.user_id, i.guid, i.url, i.title, i.author, i.content, i.full_content, i.extract_source, i.extract_error,
		i.summary, i.image_url, i.comments_url, i.meta, i.published_at, i.fetched_at, i.read, i.starred, i.later, i.archived,
		COALESCE(NULLIF(f.custom_title,''), NULLIF(f.title,''), f.url), f.kind, f.site_url, f.icon_url
		FROM items i JOIN feeds f ON f.id = i.feed_id WHERE i.id = ? AND i.user_id = ?`, id, userID).Scan(
		&it.ID, &it.FeedID, &it.UserID, &it.GUID, &it.URL, &it.Title, &it.Author, &it.Content, &it.FullContent, &it.ExtractSource, &it.ExtractError,
		&it.Summary, &it.ImageURL, &it.CommentsURL, &it.Meta, &it.PublishedAt, &it.FetchedAt, &it.Read, &it.Starred, &it.Later, &it.Archived,
		&it.FeedTitle, &it.FeedKind, &it.FeedSite, &it.FeedIcon)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &it, err
}

func (s *Store) SetRead(ctx context.Context, userID int64, ids []int64, read bool) error {
	if len(ids) == 0 {
		return nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := []any{b2i(read), now(), userID}
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE items SET read = ?, read_at = ? WHERE user_id = ? AND id IN (`+ph+`)`, args...)
	return err
}

func (s *Store) SetStarred(ctx context.Context, userID, id int64, starred bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE items SET starred = ?, starred_at = ? WHERE user_id = ? AND id = ?`, b2i(starred), now(), userID, id)
	return err
}

// SetLater adds or removes an item from Read later. Saving an archived item
// for later brings it back out of the archive.
func (s *Store) SetLater(ctx context.Context, userID, id int64, later bool) error {
	q := `UPDATE items SET later = ?, later_at = ? WHERE user_id = ? AND id = ?`
	if later {
		q = `UPDATE items SET later = ?, later_at = ?, archived = 0 WHERE user_id = ? AND id = ?`
	}
	_, err := s.DB.ExecContext(ctx, q, b2i(later), now(), userID, id)
	return err
}

// ItemFlags is the user state of an item, used to undo an action exactly.
type ItemFlags struct {
	Read     bool `json:"read"`
	Starred  bool `json:"starred"`
	Later    bool `json:"later"`
	Archived bool `json:"archived"`
}

func (s *Store) RestoreFlags(ctx context.Context, userID, id int64, f ItemFlags) error {
	t := now()
	res, err := s.DB.ExecContext(ctx, `UPDATE items SET read = ?, starred = ?, later = ?, archived = ?,
		starred_at = CASE WHEN starred = ? THEN starred_at ELSE ? END,
		later_at = CASE WHEN later = ? THEN later_at ELSE ? END,
		archived_at = CASE WHEN archived = ? THEN archived_at ELSE ? END
		WHERE user_id = ? AND id = ?`,
		b2i(f.Read), b2i(f.Starred), b2i(f.Later), b2i(f.Archived),
		b2i(f.Starred), t, b2i(f.Later), t, b2i(f.Archived), t, userID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetArchived moves items into (or back out of) the archive. Archiving marks
// them read and takes them off the Read later list.
func (s *Store) SetArchived(ctx context.Context, userID int64, ids []int64, archived bool) error {
	if len(ids) == 0 {
		return nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	t := now()
	args := []any{t, userID}
	for _, id := range ids {
		args = append(args, id)
	}
	q := `UPDATE items SET archived = 1, archived_at = ?, read = 1, read_at = CASE WHEN read = 1 THEN read_at ELSE ? END, later = 0 WHERE user_id = ? AND id IN (` + ph + `)`
	if archived {
		args = append([]any{t}, args...)
	} else {
		q = `UPDATE items SET archived = 0, archived_at = ? WHERE user_id = ? AND id IN (` + ph + `)`
	}
	_, err := s.DB.ExecContext(ctx, q, args...)
	return err
}

// ArchiveAll archives everything matched by q (ignoring pagination). With
// readOnly, only articles already read are archived.
func (s *Store) ArchiveAll(ctx context.Context, q Query, readOnly bool, olderThan int64) (int64, error) {
	q.UnreadOnly = false
	where, args, err := s.where(ctx, q)
	if err != nil {
		return 0, err
	}
	if readOnly {
		where += " AND i.read = 1"
	}
	if olderThan > 0 {
		where += " AND i.published_at < ?"
		args = append(args, olderThan)
	}
	t := now()
	res, err := s.DB.ExecContext(ctx, `UPDATE items SET archived = 1, archived_at = ?, later = 0, read_at = CASE WHEN read = 1 THEN read_at ELSE ? END, read = 1
		WHERE archived = 0 AND id IN (SELECT i.id FROM items i JOIN feeds f ON f.id = i.feed_id WHERE `+where+`)`,
		append([]any{t, t}, args...)...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// MarkAllRead marks everything matched by q (ignoring pagination) as read.
// If olderThan > 0 only items published before it are affected.
func (s *Store) MarkAllRead(ctx context.Context, q Query, olderThan int64) (int64, error) {
	q.UnreadOnly = false
	where, args, err := s.where(ctx, q)
	if err != nil {
		return 0, err
	}
	if olderThan > 0 {
		where += " AND i.published_at < ?"
		args = append(args, olderThan)
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE items SET read = 1, read_at = ? WHERE read = 0 AND id IN (SELECT i.id FROM items i JOIN feeds f ON f.id = i.feed_id WHERE `+where+`)`,
		append([]any{now()}, args...)...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type Counts struct {
	All      int `json:"all"`
	Unread   int `json:"unread"`
	Starred  int `json:"starred"`
	Later    int `json:"later"`
	Archived int `json:"archived"`
	Today    int `json:"today"`
	Notes    int `json:"notes"` // articles with notes or a share link
}

func (s *Store) Counts(ctx context.Context, userID int64) Counts {
	var c Counts
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(read = 0),0), COALESCE(SUM(starred),0), COALESCE(SUM(later),0), COALESCE(SUM(archived),0), COALESCE(SUM(published_at >= ? AND read = 0 AND archived = 0),0) FROM items WHERE user_id = ?`,
		time.Now().Add(-24*time.Hour).Unix(), userID).Scan(&c.All, &c.Unread, &c.Starred, &c.Later, &c.Archived, &c.Today)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT item_id FROM notes WHERE owner_id = ? UNION SELECT item_id FROM shares WHERE user_id = ?)`, userID, userID).Scan(&c.Notes)
	return c
}

// ItemsNeedingExtraction returns recent items of full-content feeds without extracted content.
func (s *Store) ItemsNeedingExtraction(ctx context.Context, feedID int64, limit int) ([]*Item, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, url FROM items WHERE feed_id = ? AND full_content = '' AND extract_error = '' AND url != '' ORDER BY published_at DESC LIMIT ?`, feedID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		var it Item
		rows.Scan(&it.ID, &it.URL)
		out = append(out, &it)
	}
	return out, rows.Err()
}

// Cleanup deletes old items, keeping starred, read-later and archived ones,
// and any with notes or a share link.
func (s *Store) Cleanup(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays).Unix()
	res, err := s.DB.ExecContext(ctx, `DELETE FROM items WHERE starred = 0 AND later = 0 AND archived = 0 AND published_at < ? AND fetched_at < ?
		AND id NOT IN (SELECT item_id FROM notes) AND id NOT IN (SELECT item_id FROM shares)`, cutoff, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DigestItems returns items for an email digest grouped later by feed.
func (s *Store) DigestItems(ctx context.Context, u *User, since int64, limit int) ([]*Item, error) {
	q := Query{UserID: u.ID, Since: since, DigestOnly: true, UnreadOnly: u.DigestUnreadOnly, Limit: 200}
	where, args, err := s.where(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemListCols+` FROM items i JOIN feeds f ON f.id = i.feed_id WHERE `+where+
		` ORDER BY f.folder_id, f.id, i.published_at DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("digest items: %w", err)
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		it, err := scanListItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
