package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// A backup is one JSON document holding everything an account has: settings,
// folders, subscriptions and every stored article with its read / starred /
// later / archived state, highlights, comments and share link. Articles are
// streamed one at a time, so large libraries never sit in memory whole.
//
// Importing merges into the signed-in account: subscriptions that already
// exist are reused, articles already there keep their place and gain any
// state from the backup, and re-importing the same file changes nothing.

const BackupFormat = "feedreader-backup"
const BackupVersion = 1

type BackupAccount struct {
	Username         string `json:"username"`
	Email            string `json:"email,omitempty"`
	Prefs            Prefs  `json:"prefs"`
	DigestFrequency  string `json:"digest_frequency"`
	DigestHour       int    `json:"digest_hour"`
	DigestWeekday    int    `json:"digest_weekday"`
	Timezone         string `json:"timezone"`
	DigestUnreadOnly bool   `json:"digest_unread_only"`
	DigestMaxPerFeed int    `json:"digest_max_per_feed"`
}

type BackupFolder struct {
	ID        int64  `json:"id"`
	ParentID  *int64 `json:"parent_id,omitempty"`
	Name      string `json:"name"`
	Position  int    `json:"position"`
	Collapsed bool   `json:"collapsed,omitempty"`
}

type BackupFeed struct {
	ID              int64           `json:"id"`
	FolderID        *int64          `json:"folder_id,omitempty"`
	Kind            string          `json:"kind"`
	URL             string          `json:"url"`
	Config          json.RawMessage `json:"config,omitempty"`
	Title           string          `json:"title"`
	CustomTitle     string          `json:"custom_title,omitempty"`
	SiteURL         string          `json:"site_url,omitempty"`
	Description     string          `json:"description,omitempty"`
	IconURL         string          `json:"icon_url,omitempty"`
	FullContent     bool            `json:"full_content"`
	IncludeInDigest bool            `json:"include_in_digest"`
	Paused          bool            `json:"paused"`
	FilterExclude   string          `json:"filter_exclude,omitempty"`
	Position        int             `json:"position"`
	CreatedAt       int64           `json:"created_at"`
}

type BackupItem struct {
	Feed          int64           `json:"feed"`
	GUID          string          `json:"guid"`
	URL           string          `json:"url,omitempty"`
	Title         string          `json:"title"`
	Author        string          `json:"author,omitempty"`
	Content       string          `json:"content,omitempty"`
	FullContent   string          `json:"full_content,omitempty"`
	ExtractSource string          `json:"extract_source,omitempty"`
	Summary       string          `json:"summary,omitempty"`
	ImageURL      string          `json:"image_url,omitempty"`
	CommentsURL   string          `json:"comments_url,omitempty"`
	Meta          json.RawMessage `json:"meta,omitempty"`
	PublishedAt   int64           `json:"published_at"`
	FetchedAt     int64           `json:"fetched_at"`
	Read          bool            `json:"read,omitempty"`
	ReadAt        int64           `json:"read_at,omitempty"`
	Starred       bool            `json:"starred,omitempty"`
	StarredAt     int64           `json:"starred_at,omitempty"`
	Later         bool            `json:"later,omitempty"`
	LaterAt       int64           `json:"later_at,omitempty"`
	Archived      bool            `json:"archived,omitempty"`
	ArchivedAt    int64           `json:"archived_at,omitempty"`
	Notes         []BackupNote    `json:"notes,omitempty"`
	Share         *BackupShare    `json:"share,omitempty"`
}

// BackupNote is a highlight or comment. Mine marks the account owner's own;
// the others were left by guests through the share link (GuestKey is the
// hash their browser's key maps to, so they can still edit them).
type BackupNote struct {
	ID        int64  `json:"id"`
	ParentID  *int64 `json:"parent_id,omitempty"`
	Mine      bool   `json:"mine"`
	GuestName string `json:"guest_name,omitempty"`
	GuestKey  string `json:"guest_key,omitempty"`
	Quote     string `json:"quote,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	Suffix    string `json:"suffix,omitempty"`
	Pos       int    `json:"pos"`
	Color     string `json:"color,omitempty"`
	Body      string `json:"body,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type BackupShare struct {
	Token         string `json:"token"`
	AllowComments bool   `json:"allow_comments"`
	CreatedAt     int64  `json:"created_at"`
}

func rawJSON(s string) json.RawMessage {
	if s == "" || !json.Valid([]byte(s)) {
		return json.RawMessage("{}")
	}
	return json.RawMessage(s)
}

// ExportBackup writes the account's backup to w as JSON.
func (s *Store) ExportBackup(ctx context.Context, u *User, app string, exportedAt int64, w io.Writer) error {
	enc := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	}
	put := func(str string) error { _, err := io.WriteString(w, str); return err }

	acct := BackupAccount{Username: u.Username, Email: u.Email, Prefs: u.Prefs, DigestFrequency: u.DigestFrequency, DigestHour: u.DigestHour,
		DigestWeekday: u.DigestWeekday, Timezone: u.Timezone, DigestUnreadOnly: u.DigestUnreadOnly, DigestMaxPerFeed: u.DigestMaxPerFeed}
	head, _ := json.Marshal(struct {
		Format     string `json:"format"`
		Version    int    `json:"version"`
		App        string `json:"app"`
		ExportedAt int64  `json:"exported_at"`
	}{BackupFormat, BackupVersion, app, exportedAt})
	if err := put(string(head[:len(head)-1]) + `,"account":`); err != nil {
		return err
	}
	if err := enc(acct); err != nil {
		return err
	}

	folders := []BackupFolder{}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, parent_id, name, position, collapsed FROM folders WHERE user_id = ? ORDER BY id`, u.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var f BackupFolder
		var parent sql.NullInt64
		if err := rows.Scan(&f.ID, &parent, &f.Name, &f.Position, &f.Collapsed); err != nil {
			rows.Close()
			return err
		}
		if parent.Valid {
			f.ParentID = &parent.Int64
		}
		folders = append(folders, f)
	}
	rows.Close()
	if err := put(`,"folders":`); err != nil {
		return err
	}
	if err := enc(folders); err != nil {
		return err
	}

	feeds := []BackupFeed{}
	rows, err = s.DB.QueryContext(ctx, `SELECT id, folder_id, kind, url, config, title, custom_title, site_url, description, icon_url,
		full_content, include_in_digest, paused, filter_exclude, position, created_at FROM feeds WHERE user_id = ? ORDER BY id`, u.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var f BackupFeed
		var folder sql.NullInt64
		var cfg string
		if err := rows.Scan(&f.ID, &folder, &f.Kind, &f.URL, &cfg, &f.Title, &f.CustomTitle, &f.SiteURL, &f.Description, &f.IconURL,
			&f.FullContent, &f.IncludeInDigest, &f.Paused, &f.FilterExclude, &f.Position, &f.CreatedAt); err != nil {
			rows.Close()
			return err
		}
		if folder.Valid {
			f.FolderID = &folder.Int64
		}
		f.Config = rawJSON(cfg)
		feeds = append(feeds, f)
	}
	rows.Close()
	if err := put(`,"feeds":`); err != nil {
		return err
	}
	if err := enc(feeds); err != nil {
		return err
	}

	// Notes and share links, gathered up front and attached to their articles.
	notes := map[int64][]BackupNote{}
	rows, err = s.DB.QueryContext(ctx, `SELECT item_id, id, parent_id, user_id, guest_name, guest_key, quote, prefix, suffix, pos, color, body, created_at, updated_at
		FROM notes WHERE owner_id = ? ORDER BY id`, u.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var n BackupNote
		var item int64
		var parent, user sql.NullInt64
		if err := rows.Scan(&item, &n.ID, &parent, &user, &n.GuestName, &n.GuestKey, &n.Quote, &n.Prefix, &n.Suffix, &n.Pos, &n.Color, &n.Body, &n.CreatedAt, &n.UpdatedAt); err != nil {
			rows.Close()
			return err
		}
		if parent.Valid {
			n.ParentID = &parent.Int64
		}
		n.Mine = user.Valid && user.Int64 == u.ID
		notes[item] = append(notes[item], n)
	}
	rows.Close()
	shares := map[int64]*BackupShare{}
	rows, err = s.DB.QueryContext(ctx, `SELECT item_id, token, allow_comments, created_at FROM shares WHERE user_id = ?`, u.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var item int64
		var sh BackupShare
		if err := rows.Scan(&item, &sh.Token, &sh.AllowComments, &sh.CreatedAt); err != nil {
			rows.Close()
			return err
		}
		shares[item] = &sh
	}
	rows.Close()

	if err := put(`,"items":[`); err != nil {
		return err
	}
	rows, err = s.DB.QueryContext(ctx, `SELECT id, feed_id, guid, url, title, author, content, full_content, extract_source, summary, image_url, comments_url, meta,
		published_at, fetched_at, read, read_at, starred, starred_at, later, later_at, archived, archived_at FROM items WHERE user_id = ? ORDER BY id`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	first := true
	for rows.Next() {
		var it BackupItem
		var id int64
		var meta string
		if err := rows.Scan(&id, &it.Feed, &it.GUID, &it.URL, &it.Title, &it.Author, &it.Content, &it.FullContent, &it.ExtractSource, &it.Summary,
			&it.ImageURL, &it.CommentsURL, &meta, &it.PublishedAt, &it.FetchedAt, &it.Read, &it.ReadAt, &it.Starred, &it.StarredAt,
			&it.Later, &it.LaterAt, &it.Archived, &it.ArchivedAt); err != nil {
			return err
		}
		it.Meta = rawJSON(meta)
		it.Notes = notes[id]
		it.Share = shares[id]
		if !first {
			if err := put(","); err != nil {
				return err
			}
		}
		first = false
		if err := put("\n"); err != nil {
			return err
		}
		if err := enc(it); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return put("\n]}\n")
}

// ImportOptions control how a backup is merged in. The hooks let the caller
// re-check everything that came from the file before it is stored.
type ImportOptions struct {
	Settings  bool                     // also restore preferences and digest settings
	KnownKind func(kind string) bool   // subscription kinds this server can fetch
	CleanItem func(it *BackupItem)     // sanitizes an article's HTML, links and metadata
	CleanNote func(n *BackupNote) bool // false drops the note
	CleanFeed func(f *BackupFeed)      // sanitizes a subscription's links
	CleanAcct func(a *BackupAccount)   // validates preferences
}

type ImportStats struct {
	Folders, Feeds, NewFeeds, Items, NewItems, Notes, Shares, NewLinks, Skipped int
}

// ImportBackup reads a backup from r and merges it into the user's account in
// one transaction: on any error nothing is changed.
func (s *Store) ImportBackup(ctx context.Context, u *User, r io.Reader, o ImportOptions) (*ImportStats, error) {
	dec := json.NewDecoder(r)
	st := &ImportStats{}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("this isn't a backup file")
	}
	var (
		format    string
		version   int
		acct      *BackupAccount
		folders   = map[int64]int64{} // backup id → id here
		feeds     = map[int64]int64{}
		seenFeeds bool
	)
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("reading backup: %w", err)
		}
		key, _ := t.(string)
		if (key == "account" || key == "folders" || key == "feeds" || key == "items") && format != BackupFormat {
			return nil, errors.New("this isn't a backup file")
		}
		switch key {
		case "format":
			if err := dec.Decode(&format); err != nil || format != BackupFormat {
				return nil, errors.New("this isn't a backup file")
			}
		case "version":
			if err := dec.Decode(&version); err != nil {
				return nil, err
			}
			if version > BackupVersion {
				return nil, errors.New("this backup is from a newer version of the app; update this server first")
			}
		case "account":
			acct = &BackupAccount{}
			if err := dec.Decode(acct); err != nil {
				return nil, fmt.Errorf("reading account: %w", err)
			}
		case "folders":
			var list []BackupFolder
			if err := dec.Decode(&list); err != nil {
				return nil, fmt.Errorf("reading folders: %w", err)
			}
			if err := importFolders(ctx, tx, u.ID, list, folders); err != nil {
				return nil, err
			}
			st.Folders = len(list)
		case "feeds":
			var list []BackupFeed
			if err := dec.Decode(&list); err != nil {
				return nil, fmt.Errorf("reading subscriptions: %w", err)
			}
			for i := range list {
				f := &list[i]
				if o.KnownKind != nil && !o.KnownKind(f.Kind) {
					st.Skipped++
					continue
				}
				if o.CleanFeed != nil {
					o.CleanFeed(f)
				}
				id, created, err := importFeed(ctx, tx, u.ID, f, folders)
				if err != nil {
					return nil, err
				}
				feeds[f.ID] = id
				st.Feeds++
				if created {
					st.NewFeeds++
				}
			}
			seenFeeds = true
		case "items":
			if !seenFeeds {
				return nil, errors.New("the backup lists articles before subscriptions")
			}
			if t, err := dec.Token(); err != nil || t != json.Delim('[') {
				return nil, errors.New("reading articles: expected a list")
			}
			for dec.More() {
				var it BackupItem
				if err := dec.Decode(&it); err != nil {
					return nil, fmt.Errorf("reading article %d: %w", st.Items+1, err)
				}
				feed, ok := feeds[it.Feed]
				if !ok || strings.TrimSpace(it.GUID) == "" {
					st.Skipped++
					continue
				}
				if o.CleanItem != nil {
					o.CleanItem(&it)
				}
				if err := importItem(ctx, tx, u.ID, feed, &it, o, st); err != nil {
					return nil, err
				}
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return nil, err
			}
		}
	}
	if format != BackupFormat {
		return nil, errors.New("this isn't a backup file")
	}

	if o.Settings && acct != nil {
		if o.CleanAcct != nil {
			o.CleanAcct(acct)
		}
		p, _ := json.Marshal(acct.Prefs)
		if _, err := tx.ExecContext(ctx, `UPDATE users SET prefs=?, digest_frequency=?, digest_hour=?, digest_weekday=?, timezone=?, digest_unread_only=?, digest_max_per_feed=?,
			email = CASE WHEN email = '' THEN ? ELSE email END WHERE id=?`,
			string(p), acct.DigestFrequency, acct.DigestHour, acct.DigestWeekday, acct.Timezone, b2i(acct.DigestUnreadOnly), acct.DigestMaxPerFeed,
			strings.TrimSpace(acct.Email), u.ID); err != nil {
			return nil, err
		}
	}
	return st, tx.Commit()
}

// importFolders recreates the folder tree, reusing folders with the same name
// under the same parent.
func validToken(t string) bool {
	if len(t) < 16 || len(t) > 64 {
		return false
	}
	for _, c := range t {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func importFolders(ctx context.Context, tx *sql.Tx, userID int64, list []BackupFolder, ids map[int64]int64) error {
	pending := list
	for len(pending) > 0 {
		var next []BackupFolder
		for _, f := range pending {
			var parent *int64
			if f.ParentID != nil {
				p, ok := ids[*f.ParentID]
				if !ok {
					next = append(next, f) // parent not made yet
					continue
				}
				parent = &p
			}
			name := strings.TrimSpace(f.Name)
			if name == "" {
				name = "Folder"
			}
			var id int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM folders WHERE user_id = ? AND name = ? AND parent_id IS ?`, userID, name, parent).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				res, err := tx.ExecContext(ctx, `INSERT INTO folders(user_id, parent_id, name, position, collapsed) VALUES (?,?,?,?,?)`, userID, parent, name, f.Position, b2i(f.Collapsed))
				if err != nil {
					return err
				}
				id, _ = res.LastInsertId()
			} else if err != nil {
				return err
			}
			ids[f.ID] = id
		}
		if len(next) == len(pending) { // parents missing or a loop: put them at the top
			for i := range next {
				next[i].ParentID = nil
			}
		}
		pending = next
	}
	return nil
}

func importFeed(ctx context.Context, tx *sql.Tx, userID int64, f *BackupFeed, folders map[int64]int64) (int64, bool, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM feeds WHERE user_id = ? AND kind = ? AND url = ?`, userID, f.Kind, f.URL).Scan(&id)
	if err == nil {
		return id, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	var folder *int64
	if f.FolderID != nil {
		if v, ok := folders[*f.FolderID]; ok {
			folder = &v
		}
	}
	cfg := string(f.Config)
	if cfg == "" || !json.Valid(f.Config) {
		cfg = "{}"
	}
	created := f.CreatedAt
	if created <= 0 {
		created = now()
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO feeds(user_id, folder_id, kind, url, config, title, custom_title, site_url, description, icon_url,
		full_content, include_in_digest, paused, filter_exclude, position, created_at, next_fetch_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0)`,
		userID, folder, f.Kind, f.URL, cfg, f.Title, f.CustomTitle, f.SiteURL, f.Description, f.IconURL,
		b2i(f.FullContent), b2i(f.IncludeInDigest), b2i(f.Paused), f.FilterExclude, f.Position, created)
	if err != nil {
		return 0, false, err
	}
	id, _ = res.LastInsertId()
	return id, true, nil
}

func importItem(ctx context.Context, tx *sql.Tx, userID, feedID int64, it *BackupItem, o ImportOptions, st *ImportStats) error {
	meta := string(it.Meta)
	if meta == "" || !json.Valid(it.Meta) {
		meta = "{}"
	}
	if it.FullContent == "" {
		it.ExtractSource = ""
	}
	if it.FetchedAt <= 0 {
		it.FetchedAt = now()
	}
	var existed bool
	tx.QueryRowContext(ctx, `SELECT 1 FROM items WHERE feed_id = ? AND guid = ?`, feedID, it.GUID).Scan(&existed)
	// New articles come in as they were; ones already here keep their content
	// and pick up any read / starred / later / archived state from the backup.
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO items(feed_id, user_id, guid, url, title, author, content, full_content, extract_source, summary, image_url, comments_url, meta,
		published_at, fetched_at, read, read_at, starred, starred_at, later, later_at, archived, archived_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(feed_id, guid) DO UPDATE SET
			read = max(read, excluded.read), read_at = max(read_at, excluded.read_at),
			starred = max(starred, excluded.starred), starred_at = max(starred_at, excluded.starred_at),
			later = max(later, excluded.later), later_at = max(later_at, excluded.later_at),
			archived = max(archived, excluded.archived), archived_at = max(archived_at, excluded.archived_at),
			full_content = CASE WHEN full_content = '' THEN excluded.full_content ELSE full_content END,
			extract_source = CASE WHEN full_content = '' THEN excluded.extract_source ELSE extract_source END
		RETURNING id`,
		feedID, userID, it.GUID, it.URL, it.Title, it.Author, it.Content, it.FullContent, it.ExtractSource, it.Summary, it.ImageURL, it.CommentsURL, meta,
		it.PublishedAt, it.FetchedAt, b2i(it.Read), it.ReadAt, b2i(it.Starred), it.StarredAt, b2i(it.Later), it.LaterAt, b2i(it.Archived), it.ArchivedAt).Scan(&id)
	if err != nil {
		return fmt.Errorf("saving %q: %w", it.Title, err)
	}
	st.Items++
	if !existed {
		st.NewItems++
	}

	// Highlights first, then replies, so replies can find their parent.
	noteIDs := map[int64]int64{}
	for pass := 0; pass < 2; pass++ {
		for i := range it.Notes {
			n := &it.Notes[i]
			if (pass == 0) != (n.ParentID == nil) {
				continue
			}
			if o.CleanNote != nil && !o.CleanNote(n) {
				continue
			}
			var parent *int64
			if n.ParentID != nil {
				p, ok := noteIDs[*n.ParentID]
				if !ok {
					continue
				}
				parent = &p
			}
			var user *int64
			guestName, guestKey := n.GuestName, n.GuestKey
			if n.Mine {
				user, guestName, guestKey = &userID, "", ""
			}
			// The same note imported twice is kept once.
			var nid int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM notes WHERE item_id = ? AND created_at = ? AND body = ? AND quote = ? AND user_id IS ? AND guest_key = ?`,
				id, n.CreatedAt, n.Body, n.Quote, user, guestKey).Scan(&nid)
			if errors.Is(err, sql.ErrNoRows) {
				res, err := tx.ExecContext(ctx, `INSERT INTO notes(item_id, owner_id, parent_id, user_id, guest_name, guest_key, quote, prefix, suffix, pos, color, body, created_at, updated_at)
					VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, userID, parent, user, guestName, guestKey, n.Quote, n.Prefix, n.Suffix, n.Pos, n.Color, n.Body, n.CreatedAt, n.UpdatedAt)
				if err != nil {
					return err
				}
				nid, _ = res.LastInsertId()
				st.Notes++
			} else if err != nil {
				return err
			}
			noteIDs[n.ID] = nid
		}
	}

	if sh := it.Share; sh != nil {
		var has bool
		tx.QueryRowContext(ctx, `SELECT 1 FROM shares WHERE item_id = ?`, id).Scan(&has)
		if !has {
			// Keep the link people already have, unless it's in use here.
			token := sh.Token
			var taken bool
			tx.QueryRowContext(ctx, `SELECT 1 FROM shares WHERE token = ?`, token).Scan(&taken)
			if taken || !validToken(token) {
				b := make([]byte, 18)
				rand.Read(b)
				token = base64.RawURLEncoding.EncodeToString(b)
				st.NewLinks++
			}
			created := sh.CreatedAt
			if created <= 0 {
				created = now()
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO shares(token, item_id, user_id, allow_comments, created_at) VALUES (?,?,?,?,?)`,
				token, id, userID, b2i(sh.AllowComments), created); err != nil {
				return err
			}
			st.Shares++
		}
	}
	return nil
}
