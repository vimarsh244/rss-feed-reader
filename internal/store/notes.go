package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
)

// Note is a highlight, a comment on a highlight, a reply, or a comment on
// the article as a whole (no quote).
type Note struct {
	ID        int64  `json:"id"`
	ItemID    int64  `json:"-"`
	OwnerID   int64  `json:"-"` // the user whose article this is
	ParentID  int64  `json:"parent_id,omitempty"`
	UserID    int64  `json:"-"` // 0 for guests
	GuestName string `json:"-"`
	GuestKey  string `json:"-"` // sha256 of the guest's browser key
	Quote     string `json:"quote,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	Suffix    string `json:"suffix,omitempty"`
	Pos       int    `json:"pos"`
	Color     string `json:"color,omitempty"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`

	Author string `json:"author"`
	Owner  bool   `json:"owner"` // written by the article's owner
	Mine   bool   `json:"mine"`  // written by whoever is asking
}

const noteCols = `n.id, n.item_id, n.owner_id, COALESCE(n.parent_id, 0), COALESCE(n.user_id, 0), n.guest_name, n.guest_key,
	n.quote, n.prefix, n.suffix, n.pos, n.color, n.body, n.created_at, n.updated_at, COALESCE(u.username, '')`

func scanNote(sc interface{ Scan(...any) error }) (*Note, error) {
	var n Note
	var username string
	err := sc.Scan(&n.ID, &n.ItemID, &n.OwnerID, &n.ParentID, &n.UserID, &n.GuestName, &n.GuestKey,
		&n.Quote, &n.Prefix, &n.Suffix, &n.Pos, &n.Color, &n.Body, &n.CreatedAt, &n.UpdatedAt, &username)
	if err != nil {
		return nil, err
	}
	n.Owner = n.UserID != 0 && n.UserID == n.OwnerID
	n.Author = n.GuestName
	if n.UserID != 0 {
		n.Author = username
	}
	if n.Author == "" {
		n.Author = "Anonymous"
	}
	return &n, nil
}

// ListNotes returns every note on an item, oldest first.
func (s *Store) ListNotes(ctx context.Context, itemID int64) ([]*Note, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+noteCols+` FROM notes n LEFT JOIN users u ON u.id = n.user_id
		WHERE n.item_id = ? ORDER BY n.created_at, n.id`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Note{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) GetNote(ctx context.Context, id int64) (*Note, error) {
	n, err := scanNote(s.DB.QueryRowContext(ctx, `SELECT `+noteCols+` FROM notes n LEFT JOIN users u ON u.id = n.user_id WHERE n.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return n, err
}

func (s *Store) CountNotes(ctx context.Context, itemID int64) int {
	var c int
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM notes WHERE item_id = ?`, itemID).Scan(&c)
	return c
}

// AddNote stores n. A reply hangs off the top of its thread and carries no
// highlight of its own.
func (s *Store) AddNote(ctx context.Context, n *Note) error {
	var parent any
	if n.ParentID != 0 {
		p, err := s.GetNote(ctx, n.ParentID)
		if err != nil || p.ItemID != n.ItemID {
			return ErrNotFound
		}
		if p.ParentID != 0 {
			n.ParentID = p.ParentID
		}
		parent = n.ParentID
		n.Quote, n.Prefix, n.Suffix, n.Pos, n.Color = "", "", "", -1, ""
	}
	var user any
	if n.UserID != 0 {
		user = n.UserID
	}
	t := now()
	res, err := s.DB.ExecContext(ctx, `INSERT INTO notes(item_id, owner_id, parent_id, user_id, guest_name, guest_key, quote, prefix, suffix, pos, color, body, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		n.ItemID, n.OwnerID, parent, user, n.GuestName, n.GuestKey, n.Quote, n.Prefix, n.Suffix, n.Pos, n.Color, n.Body, t, t)
	if err != nil {
		return err
	}
	n.ID, _ = res.LastInsertId()
	n.CreatedAt, n.UpdatedAt = t, t
	return nil
}

func (s *Store) UpdateNote(ctx context.Context, id int64, body, color string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE notes SET body = ?, color = ?, updated_at = ? WHERE id = ?`, body, color, now(), id)
	return err
}

// DeleteNote removes a note and its replies.
func (s *Store) DeleteNote(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM notes WHERE id = ?`, id)
	return err
}

// ---- share links ----

type Share struct {
	ID            int64  `json:"-"`
	Token         string `json:"token"`
	ItemID        int64  `json:"item_id"`
	UserID        int64  `json:"-"`
	AllowComments bool   `json:"allow_comments"`
	CreatedAt     int64  `json:"created_at"`
}

func scanShare(row *sql.Row) (*Share, error) {
	var sh Share
	err := row.Scan(&sh.ID, &sh.Token, &sh.ItemID, &sh.UserID, &sh.AllowComments, &sh.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &sh, err
}

const shareCols = `id, token, item_id, user_id, allow_comments, created_at`

func (s *Store) ShareForItem(ctx context.Context, userID, itemID int64) (*Share, error) {
	return scanShare(s.DB.QueryRowContext(ctx, `SELECT `+shareCols+` FROM shares WHERE item_id = ? AND user_id = ?`, itemID, userID))
}

func (s *Store) ShareByToken(ctx context.Context, token string) (*Share, error) {
	if len(token) < 16 || len(token) > 64 {
		return nil, ErrNotFound
	}
	return scanShare(s.DB.QueryRowContext(ctx, `SELECT `+shareCols+` FROM shares WHERE token = ?`, token))
}

// ShareItem makes (or keeps) the link for an item. With newToken, any
// existing link stops working and a new one replaces it.
func (s *Store) ShareItem(ctx context.Context, userID, itemID int64, allowComments, newToken bool) (*Share, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	set := `allow_comments = excluded.allow_comments`
	if newToken {
		set += `, token = excluded.token, created_at = excluded.created_at`
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO shares(token, item_id, user_id, allow_comments, created_at)
		SELECT ?, id, user_id, ?, ? FROM items WHERE id = ? AND user_id = ?
		ON CONFLICT(item_id) DO UPDATE SET `+set, tok, b2i(allowComments), now(), itemID, userID)
	if err != nil {
		return nil, err
	}
	return s.ShareForItem(ctx, userID, itemID)
}

func (s *Store) Unshare(ctx context.Context, userID, itemID int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM shares WHERE item_id = ? AND user_id = ?`, itemID, userID)
	return err
}
