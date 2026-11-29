package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type Folder struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"-"`
	ParentID  *int64 `json:"parent_id"`
	Name      string `json:"name"`
	Position  int    `json:"position"`
	Collapsed bool   `json:"collapsed"`
}

type Feed struct {
	ID              int64  `json:"id"`
	UserID          int64  `json:"-"`
	FolderID        *int64 `json:"folder_id"`
	Kind            string `json:"kind"`
	URL             string `json:"url"`
	Config          string `json:"config"`
	Title           string `json:"title"`
	CustomTitle     string `json:"custom_title"`
	SiteURL         string `json:"site_url"`
	Description     string `json:"description"`
	IconURL         string `json:"icon_url"`
	ETag            string `json:"-"`
	LastModified    string `json:"-"`
	LastFetchedAt   int64  `json:"last_fetched_at"`
	NextFetchAt     int64  `json:"next_fetch_at"`
	LastError       string `json:"last_error"`
	ErrorCount      int    `json:"error_count"`
	FullContent     bool   `json:"full_content"`
	IncludeInDigest bool   `json:"include_in_digest"`
	Paused          bool   `json:"paused"`
	FilterExclude   string `json:"filter_exclude"`
	Position        int    `json:"position"`
	CreatedAt       int64  `json:"created_at"`

	// computed
	Unread int `json:"unread"`
	Total  int `json:"total,omitempty"`
}

func (f *Feed) DisplayTitle() string {
	if f.CustomTitle != "" {
		return f.CustomTitle
	}
	if f.Title != "" {
		return f.Title
	}
	return f.URL
}

const feedCols = `id, user_id, folder_id, kind, url, config, title, custom_title, site_url, description, icon_url, etag, last_modified,
	last_fetched_at, next_fetch_at, last_error, error_count, full_content, include_in_digest, paused, filter_exclude, position, created_at`

func scanFeed(row interface{ Scan(...any) error }, extra ...any) (*Feed, error) {
	var f Feed
	var folder sql.NullInt64
	dest := []any{&f.ID, &f.UserID, &folder, &f.Kind, &f.URL, &f.Config, &f.Title, &f.CustomTitle, &f.SiteURL, &f.Description, &f.IconURL,
		&f.ETag, &f.LastModified, &f.LastFetchedAt, &f.NextFetchAt, &f.LastError, &f.ErrorCount, &f.FullContent, &f.IncludeInDigest,
		&f.Paused, &f.FilterExclude, &f.Position, &f.CreatedAt}
	dest = append(dest, extra...)
	err := row.Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if folder.Valid {
		v := folder.Int64
		f.FolderID = &v
	}
	return &f, nil
}

// ---- folders ----

func (s *Store) ListFolders(ctx context.Context, userID int64) ([]*Folder, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, user_id, parent_id, name, position, collapsed FROM folders WHERE user_id = ? ORDER BY position, name COLLATE NOCASE`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Folder
	for rows.Next() {
		var f Folder
		var parent sql.NullInt64
		if err := rows.Scan(&f.ID, &f.UserID, &parent, &f.Name, &f.Position, &f.Collapsed); err != nil {
			return nil, err
		}
		if parent.Valid {
			v := parent.Int64
			f.ParentID = &v
		}
		out = append(out, &f)
	}
	return out, rows.Err()
}

func (s *Store) folderOwned(ctx context.Context, userID int64, id *int64) error {
	if id == nil {
		return nil
	}
	var n int
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM folders WHERE id = ? AND user_id = ?`, *id, userID).Scan(&n)
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CreateFolder(ctx context.Context, userID int64, name string, parentID *int64) (*Folder, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("folder name is required")
	}
	if err := s.folderOwned(ctx, userID, parentID); err != nil {
		return nil, err
	}
	var pos int
	s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(position),0)+1 FROM folders WHERE user_id = ?`, userID).Scan(&pos)
	res, err := s.DB.ExecContext(ctx, `INSERT INTO folders(user_id, parent_id, name, position) VALUES (?,?,?,?)`, userID, parentID, name, pos)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Folder{ID: id, UserID: userID, ParentID: parentID, Name: name, Position: pos}, nil
}

// FindOrCreateFolderPath resolves a "/"-separated path such as "Tech/Go", creating folders as needed.
func (s *Store) FindOrCreateFolderPath(ctx context.Context, userID int64, path string) (*int64, error) {
	var parent *int64
	for _, part := range strings.Split(path, "/") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var id int64
		var err error
		if parent == nil {
			err = s.DB.QueryRowContext(ctx, `SELECT id FROM folders WHERE user_id = ? AND parent_id IS NULL AND name = ? COLLATE NOCASE`, userID, part).Scan(&id)
		} else {
			err = s.DB.QueryRowContext(ctx, `SELECT id FROM folders WHERE user_id = ? AND parent_id = ? AND name = ? COLLATE NOCASE`, userID, *parent, part).Scan(&id)
		}
		if errors.Is(err, sql.ErrNoRows) {
			f, err := s.CreateFolder(ctx, userID, part, parent)
			if err != nil {
				return nil, err
			}
			id = f.ID
		} else if err != nil {
			return nil, err
		}
		v := id
		parent = &v
	}
	return parent, nil
}

type FolderPatch struct {
	Name      *string
	ParentID  **int64
	Position  *int
	Collapsed *bool
}

func (s *Store) UpdateFolder(ctx context.Context, userID, id int64, p FolderPatch) error {
	if err := s.folderOwned(ctx, userID, &id); err != nil {
		return err
	}
	if p.Name != nil {
		n := strings.TrimSpace(*p.Name)
		if n == "" {
			return errors.New("folder name is required")
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE folders SET name = ? WHERE id = ?`, n, id); err != nil {
			return err
		}
	}
	if p.ParentID != nil {
		parent := *p.ParentID
		if parent != nil {
			if err := s.folderOwned(ctx, userID, parent); err != nil {
				return err
			}
			// prevent cycles: walk up from new parent
			cur := *parent
			for {
				if cur == id {
					return errors.New("a folder can't be moved inside itself")
				}
				var next sql.NullInt64
				if err := s.DB.QueryRowContext(ctx, `SELECT parent_id FROM folders WHERE id = ?`, cur).Scan(&next); err != nil || !next.Valid {
					break
				}
				cur = next.Int64
			}
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE folders SET parent_id = ? WHERE id = ?`, parent, id); err != nil {
			return err
		}
	}
	if p.Position != nil {
		if _, err := s.DB.ExecContext(ctx, `UPDATE folders SET position = ? WHERE id = ?`, *p.Position, id); err != nil {
			return err
		}
	}
	if p.Collapsed != nil {
		if _, err := s.DB.ExecContext(ctx, `UPDATE folders SET collapsed = ? WHERE id = ?`, b2i(*p.Collapsed), id); err != nil {
			return err
		}
	}
	return nil
}

// DeleteFolder removes a folder. If deleteFeeds is false, contained feeds and
// subfolders are moved up to the folder's parent.
func (s *Store) DeleteFolder(ctx context.Context, userID, id int64, deleteFeeds bool) error {
	if err := s.folderOwned(ctx, userID, &id); err != nil {
		return err
	}
	var parent sql.NullInt64
	s.DB.QueryRowContext(ctx, `SELECT parent_id FROM folders WHERE id = ?`, id).Scan(&parent)
	var parentVal any
	if parent.Valid {
		parentVal = parent.Int64
	}
	if deleteFeeds {
		ids, err := s.descendantFolderIDs(ctx, userID, id)
		if err != nil {
			return err
		}
		for _, fid := range ids {
			if _, err := s.DB.ExecContext(ctx, `DELETE FROM feeds WHERE user_id = ? AND folder_id = ?`, userID, fid); err != nil {
				return err
			}
		}
	} else {
		s.DB.ExecContext(ctx, `UPDATE feeds SET folder_id = ? WHERE user_id = ? AND folder_id = ?`, parentVal, userID, id)
		s.DB.ExecContext(ctx, `UPDATE folders SET parent_id = ? WHERE user_id = ? AND parent_id = ?`, parentVal, userID, id)
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM folders WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

// descendantFolderIDs returns id and all nested folder IDs.
func (s *Store) descendantFolderIDs(ctx context.Context, userID, id int64) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `
		WITH RECURSIVE sub(id) AS (
			SELECT id FROM folders WHERE id = ? AND user_id = ?
			UNION ALL
			SELECT f.id FROM folders f JOIN sub ON f.parent_id = sub.id
		) SELECT id FROM sub`, id, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var v int64
		rows.Scan(&v)
		out = append(out, v)
	}
	return out, rows.Err()
}

// ---- feeds ----

func (s *Store) ListFeeds(ctx context.Context, userID int64) ([]*Feed, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+prefixCols("f.", feedCols)+`,
		(SELECT COUNT(*) FROM items i WHERE i.feed_id = f.id AND i.read = 0)
		FROM feeds f WHERE f.user_id = ? ORDER BY f.position, COALESCE(NULLIF(f.custom_title,''), NULLIF(f.title,''), f.url) COLLATE NOCASE`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Feed
	for rows.Next() {
		var unread int
		f, err := scanFeed(rows, &unread)
		if err != nil {
			return nil, err
		}
		f.Unread = unread
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) FeedByID(ctx context.Context, userID, id int64) (*Feed, error) {
	return scanFeed(s.DB.QueryRowContext(ctx, `SELECT `+feedCols+` FROM feeds WHERE id = ? AND user_id = ?`, id, userID))
}

func (s *Store) FeedByIDAny(ctx context.Context, id int64) (*Feed, error) {
	return scanFeed(s.DB.QueryRowContext(ctx, `SELECT `+feedCols+` FROM feeds WHERE id = ?`, id))
}

func (s *Store) CreateFeed(ctx context.Context, f *Feed) (*Feed, error) {
	if err := s.folderOwned(ctx, f.UserID, f.FolderID); err != nil {
		return nil, err
	}
	if f.Config == "" {
		f.Config = "{}"
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO feeds(user_id, folder_id, kind, url, config, title, custom_title, site_url, description, icon_url, full_content, include_in_digest, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		f.UserID, f.FolderID, f.Kind, f.URL, f.Config, f.Title, f.CustomTitle, f.SiteURL, f.Description, f.IconURL, b2i(f.FullContent), b2i(f.IncludeInDigest), now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, errors.New("you are already subscribed to this feed")
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.FeedByID(ctx, f.UserID, id)
}

type FeedPatch struct {
	FolderID        **int64
	CustomTitle     *string
	URL             *string
	FullContent     *bool
	IncludeInDigest *bool
	Paused          *bool
	FilterExclude   *string
	Config          *string
	Position        *int
}

func (s *Store) UpdateFeed(ctx context.Context, userID, id int64, p FeedPatch) error {
	if _, err := s.FeedByID(ctx, userID, id); err != nil {
		return err
	}
	set := []string{}
	args := []any{}
	if p.FolderID != nil {
		if err := s.folderOwned(ctx, userID, *p.FolderID); err != nil {
			return err
		}
		set = append(set, "folder_id = ?")
		args = append(args, *p.FolderID)
	}
	if p.CustomTitle != nil {
		set = append(set, "custom_title = ?")
		args = append(args, strings.TrimSpace(*p.CustomTitle))
	}
	if p.URL != nil && strings.TrimSpace(*p.URL) != "" {
		set = append(set, "url = ?", "etag = ''", "last_modified = ''", "next_fetch_at = 0")
		args = append(args, strings.TrimSpace(*p.URL))
	}
	if p.FullContent != nil {
		set = append(set, "full_content = ?")
		args = append(args, b2i(*p.FullContent))
	}
	if p.IncludeInDigest != nil {
		set = append(set, "include_in_digest = ?")
		args = append(args, b2i(*p.IncludeInDigest))
	}
	if p.Paused != nil {
		set = append(set, "paused = ?")
		args = append(args, b2i(*p.Paused))
	}
	if p.FilterExclude != nil {
		set = append(set, "filter_exclude = ?")
		args = append(args, strings.TrimSpace(*p.FilterExclude))
	}
	if p.Config != nil {
		set = append(set, "config = ?", "etag = ''", "next_fetch_at = 0")
		args = append(args, *p.Config)
	}
	if p.Position != nil {
		set = append(set, "position = ?")
		args = append(args, *p.Position)
	}
	if len(set) == 0 {
		return nil
	}
	args = append(args, id, userID)
	_, err := s.DB.ExecContext(ctx, `UPDATE feeds SET `+strings.Join(set, ", ")+` WHERE id = ? AND user_id = ?`, args...)
	return err
}

// SavedFeed returns the user's hidden "Saved pages" feed, creating it if needed.
func (s *Store) SavedFeed(ctx context.Context, userID int64) (*Feed, error) {
	f, err := scanFeed(s.DB.QueryRowContext(ctx, `SELECT `+feedCols+` FROM feeds WHERE user_id = ? AND kind = 'saved' LIMIT 1`, userID))
	if err == nil {
		return f, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO feeds(user_id, kind, url, title, paused, include_in_digest, created_at, icon_url) VALUES (?, 'saved', 'saved:', 'Saved pages', 1, 0, ?, '')`, userID, now())
	if err != nil {
		return nil, err
	}
	return s.SavedFeed(ctx, userID)
}

func (s *Store) DeleteFeed(ctx context.Context, userID, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM feeds WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DueFeeds returns feeds whose next_fetch_at has passed.
func (s *Store) DueFeeds(ctx context.Context, limit int) ([]*Feed, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+feedCols+` FROM feeds WHERE paused = 0 AND kind != 'saved' AND next_fetch_at <= ? ORDER BY next_fetch_at LIMIT ?`, now(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Feed
	for rows.Next() {
		f, err := scanFeed(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

type FetchResult struct {
	Title, SiteURL, Description, IconURL string
	ETag, LastModified                   string
	NextFetchAt                          int64
	Err                                  string
}

func (s *Store) RecordFetch(ctx context.Context, feedID int64, r FetchResult) error {
	if r.Err != "" {
		_, err := s.DB.ExecContext(ctx, `UPDATE feeds SET last_fetched_at = ?, next_fetch_at = ?, last_error = ?, error_count = error_count + 1 WHERE id = ?`,
			now(), r.NextFetchAt, r.Err, feedID)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE feeds SET last_fetched_at = ?, next_fetch_at = ?, last_error = '', error_count = 0,
		title = CASE WHEN ? != '' THEN ? ELSE title END,
		site_url = CASE WHEN ? != '' THEN ? ELSE site_url END,
		description = CASE WHEN ? != '' THEN ? ELSE description END,
		icon_url = CASE WHEN ? != '' THEN ? ELSE icon_url END,
		etag = ?, last_modified = ? WHERE id = ?`,
		now(), r.NextFetchAt, r.Title, r.Title, r.SiteURL, r.SiteURL, r.Description, r.Description, r.IconURL, r.IconURL, r.ETag, r.LastModified, feedID)
	return err
}

func (s *Store) ScheduleNow(ctx context.Context, userID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE feeds SET next_fetch_at = 0, etag = '', last_modified = '' WHERE user_id = ? AND paused = 0`, userID)
	return err
}

func (s *Store) ScheduleAllNow(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE feeds SET next_fetch_at = 0 WHERE paused = 0`)
	return err
}

type Stats struct {
	Users, Feeds, Items, Unread, Starred, FailingFeeds int
}

func (s *Store) GlobalStats(ctx context.Context) Stats {
	var st Stats
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&st.Users)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM feeds WHERE kind != 'saved'`).Scan(&st.Feeds)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM items`).Scan(&st.Items)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE read = 0`).Scan(&st.Unread)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE starred = 1`).Scan(&st.Starred)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM feeds WHERE error_count > 0`).Scan(&st.FailingFeeds)
	return st
}

type UserStats struct {
	Feeds, Items, Unread, Starred int
}

func (s *Store) UserStatsFor(ctx context.Context, userID int64) UserStats {
	var st UserStats
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM feeds WHERE user_id = ? AND kind != 'saved'`, userID).Scan(&st.Feeds)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(read = 0),0), COALESCE(SUM(starred),0) FROM items WHERE user_id = ?`, userID).Scan(&st.Items, &st.Unread, &st.Starred)
	return st
}
