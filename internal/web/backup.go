package web

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
	"github.com/vimarsh244/rss-feed-reader/internal/sources"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

// Full backups: everything in an account in one file, which can be restored
// into any account on any server running this app.

const maxBackupUpload = 1 << 30

func (s *Server) exportBackup(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	name := fmt.Sprintf("feeds-backup-%s-%s.json.gz", u.Username, time.Now().Format("2006-01-02"))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	gz := gzip.NewWriter(w)
	bw := bufio.NewWriterSize(gz, 64<<10)
	if err := s.Store.ExportBackup(r.Context(), u, s.Version, time.Now().Unix(), bw); err != nil {
		// Headers are gone by now; a cut-off file fails to import rather than
		// importing half an account.
		s.Log.Error("backup export failed", "user", u.Username, "err", err)
		return
	}
	bw.Flush()
	gz.Close()
}

func (s *Server) importBackup(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	file, _, err := r.FormFile("backup")
	if err != nil {
		redirectErr(w, r, "/settings", "Choose a backup file to restore.", "#backup")
		return
	}
	defer file.Close()
	// Accept the .json.gz this app makes, or the JSON inside it.
	br := bufio.NewReader(file)
	var rd io.Reader = br
	if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			redirectErr(w, r, "/settings", "That file couldn't be read.", "#backup")
			return
		}
		defer gz.Close()
		rd = gz
	}
	st, err := s.Store.ImportBackup(r.Context(), u, rd, store.ImportOptions{
		Settings:  r.FormValue("settings") == "on",
		KnownKind: knownKind,
		CleanFeed: cleanBackupFeed,
		CleanItem: cleanBackupItem,
		CleanNote: cleanBackupNote,
		CleanAcct: cleanBackupAccount,
	})
	if err != nil {
		redirectErr(w, r, "/settings", "Nothing was restored: "+err.Error(), "#backup")
		return
	}
	if s.Fetcher != nil {
		s.Fetcher.Wake()
	}
	if st.NewFeeds+st.NewItems+st.Notes+st.Shares == 0 && st.Items > 0 {
		redirectOK(w, r, "/settings", fmt.Sprintf("Everything in this backup is already here (%d subscriptions, %d articles).", st.Feeds, st.Items), "#backup")
		return
	}
	msg := fmt.Sprintf("Restored %d subscriptions (%d new), %d articles (%d new), %d highlights and comments, %d share links.",
		st.Feeds, st.NewFeeds, st.Items, st.NewItems, st.Notes, st.Shares)
	if st.NewLinks > 0 {
		msg += fmt.Sprintf(" %d share links were already in use here and got new addresses.", st.NewLinks)
	}
	if st.Skipped > 0 {
		msg += fmt.Sprintf(" %d entries couldn't be used and were skipped.", st.Skipped)
	}
	redirectOK(w, r, "/settings", msg, "#backup")
}

// ---- checking what comes in ----
//
// A backup is just a file: it may have been edited, or come from someone
// else. Everything in it is held to the same rules as content fetched from
// the web before it's stored, since the reader shows stored HTML as is.

func knownKind(k string) bool {
	switch k {
	case sources.KindRSS, sources.KindGitHub, sources.KindHackerNews, sources.KindApache, sources.KindArxiv, sources.KindSaved:
		return true
	}
	return false
}

// webURL keeps http(s) links only.
func webURL(u string) string {
	u = strings.TrimSpace(u)
	l := strings.ToLower(u)
	if strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") {
		return u
	}
	return ""
}

func plain(s string, n int) string {
	return clip(cleanText(strings.ToValidUTF8(s, ""), false), n)
}

func cleanBackupFeed(f *store.BackupFeed) {
	if f.Kind == sources.KindRSS {
		f.URL = webURL(f.URL)
	}
	f.SiteURL = webURL(f.SiteURL)
	if !strings.HasPrefix(f.IconURL, "data:image/") {
		f.IconURL = webURL(f.IconURL)
	}
	f.Title = plain(f.Title, 300)
	f.CustomTitle = plain(f.CustomTitle, 300)
	f.Description = plain(f.Description, 1000)
	f.FilterExclude = clip(strings.ToValidUTF8(f.FilterExclude, ""), 2000)
}

func cleanBackupItem(it *store.BackupItem) {
	it.URL = webURL(it.URL)
	it.CommentsURL = webURL(it.CommentsURL)
	it.ImageURL = webURL(it.ImageURL)
	base := it.URL
	if it.Content != "" {
		it.Content = sanitize.HTML(it.Content, base)
	}
	if it.FullContent != "" {
		it.FullContent = sanitize.HTML(it.FullContent, base)
	}
	it.Title = plain(it.Title, 1000)
	it.Author = plain(it.Author, 300)
	it.Summary = plain(it.Summary, 2000)
	it.GUID = clip(strings.ToValidUTF8(it.GUID, ""), 2000)
	it.ExtractSource = plain(it.ExtractSource, 100)
	it.Meta = cleanMeta(it.Meta)
}

var hexColor = regexp.MustCompile(`^[0-9A-Fa-f]{3,8}$`)

// cleanMeta keeps an article's extra details (points, tags, links) but makes
// sure counts are numbers, links are web links and any HTML is sanitized.
func cleanMeta(raw json.RawMessage) json.RawMessage {
	var m map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return json.RawMessage("{}")
	}
	var walk func(key string, v any) (any, bool)
	walk = func(key string, v any) (any, bool) {
		k := strings.ToLower(key)
		switch x := v.(type) {
		case string:
			switch {
			case k == "html":
				return sanitize.HTML(x, ""), true
			case k == "pdf" || k == "alphaxiv" || k == "href" || k == "link" || strings.HasSuffix(k, "url"):
				u := webURL(x)
				return u, u != ""
			case k == "color":
				return x, hexColor.MatchString(x)
			case k == "points" || k == "comments" || k == "replies":
				return nil, false
			}
			return clip(strings.ToValidUTF8(x, ""), 5000), true
		case map[string]any:
			for kk, vv := range x {
				if nv, ok := walk(kk, vv); ok {
					x[kk] = nv
				} else {
					delete(x, kk)
				}
			}
			return x, true
		case []any:
			out := x[:0]
			for _, vv := range x {
				if nv, ok := walk(key, vv); ok {
					out = append(out, nv)
				}
			}
			return out, true
		}
		return v, true // numbers, booleans, null
	}
	for k, v := range m {
		if nv, ok := walk(k, v); ok {
			m[k] = nv
		} else {
			delete(m, k)
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

var guestKeyHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func cleanBackupNote(n *store.BackupNote) bool {
	n.Body = clip(cleanText(strings.ToValidUTF8(n.Body, ""), true), maxNoteBody)
	n.Quote = clip(cleanText(strings.ToValidUTF8(n.Quote, ""), false), maxNoteQuote)
	n.Prefix = clip(strings.ToValidUTF8(n.Prefix, ""), maxNoteContext)
	n.Suffix = clip(strings.ToValidUTF8(n.Suffix, ""), maxNoteContext)
	if n.ParentID != nil {
		n.Quote, n.Prefix, n.Suffix, n.Color = "", "", "", ""
	} else if n.Quote != "" && !noteColors[n.Color] {
		n.Color = "yellow"
	}
	if n.Quote == "" {
		n.Color = ""
	}
	if !n.Mine {
		n.GuestName = plain(n.GuestName, maxGuestName)
		if n.GuestName == "" {
			n.GuestName = "Guest"
		}
		if !guestKeyHash.MatchString(n.GuestKey) {
			n.GuestKey = ""
		}
		if n.Body == "" { // guests only ever comment
			return false
		}
	}
	if n.Pos < -1 {
		n.Pos = -1
	}
	if n.CreatedAt <= 0 {
		n.CreatedAt = time.Now().Unix()
	}
	if n.UpdatedAt < n.CreatedAt {
		n.UpdatedAt = n.CreatedAt
	}
	return n.Body != "" || n.Quote != ""
}

func cleanBackupAccount(a *store.BackupAccount) {
	a.Prefs = cleanPrefs(a.Prefs)
	a.DigestFrequency = oneOf(a.DigestFrequency, "off", "daily", "weekly")
	if a.DigestHour < 0 || a.DigestHour > 23 {
		a.DigestHour = 7
	}
	if a.DigestWeekday < 0 || a.DigestWeekday > 6 {
		a.DigestWeekday = 1
	}
	if _, err := time.LoadLocation(a.Timezone); err != nil || a.Timezone == "" {
		a.Timezone = "UTC"
	}
	if a.DigestMaxPerFeed < 1 || a.DigestMaxPerFeed > 50 {
		a.DigestMaxPerFeed = 8
	}
	a.Email = strings.TrimSpace(a.Email)
	if len(a.Email) > 254 || !strings.Contains(a.Email, "@") || strings.ContainsAny(a.Email, " \r\n<>,;") {
		a.Email = ""
	}
}

// cleanPrefs holds preferences to the choices the settings page offers.
func cleanPrefs(p store.Prefs) store.Prefs {
	p.Theme = oneOf(p.Theme, "system", "light", "dark", "oled")
	p.Accent = oneOf(p.Accent, "orange", "indigo", "teal", "rose", "violet", "blue", "green")
	p.View = oneOf(p.View, "list", "cards", "magazine")
	p.FontFamily = oneOf(p.FontFamily, "serif", "sans", "mono")
	p.ContentWidth = oneOf(p.ContentWidth, "normal", "narrow", "wide")
	if p.FontSize < 12 || p.FontSize > 30 {
		p.FontSize = 18
	}
	p.SwipeLeft = swipeAction(p.SwipeLeft, "later")
	p.SwipeRight = swipeAction(p.SwipeRight, "archive")
	return p
}
