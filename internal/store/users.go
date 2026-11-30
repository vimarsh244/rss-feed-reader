package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var ErrNotFound = errors.New("not found")

// Prefs are per-user UI preferences stored as JSON.
type Prefs struct {
	Theme             string `json:"theme"`         // system | light | dark | oled
	Accent            string `json:"accent"`        // accent colour name
	View              string `json:"view"`          // list | cards | magazine
	FontSize          int    `json:"font_size"`     // reader font size in px
	FontFamily        string `json:"font_family"`   // sans | serif | mono
	ContentWidth      string `json:"content_width"` // narrow | normal | wide
	MarkReadOnOpen    bool   `json:"mark_read_on_open"`
	MarkReadOnScroll  bool   `json:"mark_read_on_scroll"`
	UnreadOnly        bool   `json:"unread_only"`
	SortOldest        bool   `json:"sort_oldest"`
	OpenFullByDefault bool   `json:"open_full_by_default"`
	SwipeLeft         string `json:"swipe_left"`  // action when an article is swiped left (on touch screens)
	SwipeRight        string `json:"swipe_right"` // action when swiped right
}

// SwipeActions are the actions an article list swipe can trigger.
var SwipeActions = []string{"later", "archive", "read", "star", "none"}

func DefaultPrefs() Prefs {
	return Prefs{Theme: "system", Accent: "orange", View: "list", FontSize: 18, FontFamily: "serif", ContentWidth: "normal", MarkReadOnOpen: true, UnreadOnly: false, OpenFullByDefault: true,
		SwipeLeft: "later", SwipeRight: "archive"}
}

type User struct {
	ID               int64  `json:"id"`
	Username         string `json:"username"`
	PasswordHash     string `json:"-"`
	Email            string `json:"email"`
	IsAdmin          bool   `json:"is_admin"`
	Disabled         bool   `json:"disabled"`
	CreatedAt        int64  `json:"created_at"`
	LastLoginAt      int64  `json:"last_login_at"`
	Prefs            Prefs  `json:"prefs"`
	DigestFrequency  string `json:"digest_frequency"` // off | daily | weekly
	DigestHour       int    `json:"digest_hour"`
	DigestWeekday    int    `json:"digest_weekday"` // 0=Sunday
	Timezone         string `json:"timezone"`
	DigestUnreadOnly bool   `json:"digest_unread_only"`
	DigestMaxPerFeed int    `json:"digest_max_per_feed"`
	LastDigestAt     int64  `json:"last_digest_at"`
}

const userCols = `id, username, password_hash, email, is_admin, disabled, created_at, last_login_at, prefs,
	digest_frequency, digest_hour, digest_weekday, timezone, digest_unread_only, digest_max_per_feed, last_digest_at`

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	var u User
	var prefs string
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Email, &u.IsAdmin, &u.Disabled, &u.CreatedAt, &u.LastLoginAt, &prefs,
		&u.DigestFrequency, &u.DigestHour, &u.DigestWeekday, &u.Timezone, &u.DigestUnreadOnly, &u.DigestMaxPerFeed, &u.LastDigestAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.Prefs = DefaultPrefs()
	_ = json.Unmarshal([]byte(prefs), &u.Prefs)
	return &u, nil
}

func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}

func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(ctx context.Context, username, password, email string, admin bool) (*User, error) {
	username = strings.TrimSpace(username)
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	p, _ := json.Marshal(DefaultPrefs())
	res, err := s.DB.ExecContext(ctx, `INSERT INTO users(username, password_hash, email, is_admin, created_at, prefs) VALUES (?,?,?,?,?,?)`,
		username, hash, strings.TrimSpace(email), b2i(admin), now(), string(p))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, errors.New("that username is already taken")
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.UserByID(ctx, id)
}

func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

func (s *Store) UserByUsername(ctx context.Context, username string) (*User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE username = ?`, strings.TrimSpace(username)))
}

func (s *Store) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpdatePrefs(ctx context.Context, userID int64, p Prefs) error {
	b, _ := json.Marshal(p)
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET prefs = ? WHERE id = ?`, string(b), userID)
	return err
}

func (s *Store) UpdateProfile(ctx context.Context, u *User) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET email=?, digest_frequency=?, digest_hour=?, digest_weekday=?, timezone=?, digest_unread_only=?, digest_max_per_feed=? WHERE id=?`,
		u.Email, u.DigestFrequency, u.DigestHour, u.DigestWeekday, u.Timezone, b2i(u.DigestUnreadOnly), u.DigestMaxPerFeed, u.ID)
	return err
}

// RenameUser changes a user's sign-in name. Sessions, feeds and notes are
// keyed by id, so everything carries over.
func (s *Store) RenameUser(ctx context.Context, userID int64, username string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET username = ? WHERE id = ?`, strings.TrimSpace(username), userID)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return errors.New("that username is already taken")
	}
	return err
}

func (s *Store) SetPassword(ctx context.Context, userID int64, pw string) error {
	hash, err := HashPassword(pw)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, userID)
	return err
}

func (s *Store) SetAdmin(ctx context.Context, userID int64, admin bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET is_admin = ? WHERE id = ?`, b2i(admin), userID)
	return err
}

func (s *Store) SetDisabled(ctx context.Context, userID int64, disabled bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET disabled = ? WHERE id = ?`, b2i(disabled), userID)
	if err == nil && disabled {
		_, err = s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	}
	return err
}

func (s *Store) DeleteUser(ctx context.Context, userID int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM items WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID)
	return err
}

func (s *Store) TouchLogin(ctx context.Context, userID int64) {
	s.DB.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, now(), userID)
}

func (s *Store) SetLastDigest(ctx context.Context, userID int64, t time.Time) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET last_digest_at = ? WHERE id = ?`, t.Unix(), userID)
	return err
}

func (s *Store) LogDigest(ctx context.Context, userID int64, count int, status, errMsg string) {
	s.DB.ExecContext(ctx, `INSERT INTO digest_log(user_id, sent_at, item_count, status, error) VALUES (?,?,?,?,?)`, userID, now(), count, status, errMsg)
}

type DigestLog struct {
	UserID    int64
	Username  string
	SentAt    int64
	ItemCount int
	Status    string
	Error     string
}

func (s *Store) RecentDigests(ctx context.Context, limit int) ([]DigestLog, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT d.user_id, u.username, d.sent_at, d.item_count, d.status, d.error FROM digest_log d JOIN users u ON u.id = d.user_id ORDER BY d.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DigestLog
	for rows.Next() {
		var d DigestLog
		if err := rows.Scan(&d.UserID, &d.Username, &d.SentAt, &d.ItemCount, &d.Status, &d.Error); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ---- sessions ----

const SessionTTL = 60 * 24 * time.Hour

func (s *Store) CreateSession(ctx context.Context, userID int64, ua string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	if len(ua) > 250 {
		ua = ua[:250]
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sessions(token, user_id, created_at, expires_at, user_agent) VALUES (?,?,?,?,?)`,
		tok, userID, now(), time.Now().Add(SessionTTL).Unix(), ua)
	return tok, err
}

func (s *Store) UserBySession(ctx context.Context, token string) (*User, error) {
	if token == "" {
		return nil, ErrNotFound
	}
	u, err := scanUser(s.DB.QueryRowContext(ctx, `SELECT `+prefixCols("u.", userCols)+` FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token = ? AND s.expires_at > ? AND u.disabled = 0`, token, now()))
	return u, err
}

func (s *Store) DeleteSession(ctx context.Context, token string) {
	s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, token)
}

func (s *Store) PurgeSessions(ctx context.Context) {
	s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now())
}

func prefixCols(prefix, cols string) string {
	parts := strings.Split(cols, ",")
	for i, p := range parts {
		parts[i] = prefix + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

// ---- global settings (admin overrides of env config) ----

func (s *Store) GetSetting(ctx context.Context, key string) (string, bool) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if err != nil {
		return "", false
	}
	return v, true
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, key)
	return err
}
