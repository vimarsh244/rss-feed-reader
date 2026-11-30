package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vimarsh244/rss-feed-reader/internal/config"
	"github.com/vimarsh244/rss-feed-reader/internal/settings"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

func importOpts() store.ImportOptions {
	return store.ImportOptions{Settings: true, KnownKind: knownKind, CleanFeed: cleanBackupFeed, CleanItem: cleanBackupItem, CleanNote: cleanBackupNote, CleanAcct: cleanBackupAccount}
}

func TestBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, _ := New(st, settings.New(config.Config{}, st), nil, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	alice, _ := st.CreateUser(ctx, "alice", "password123", "", true)
	p := alice.Prefs
	p.Accent, p.Theme = "teal", "dark"
	st.UpdatePrefs(ctx, alice.ID, p)
	folder, _ := st.CreateFolder(ctx, alice.ID, "Research", nil)
	feed, _ := st.CreateFeed(ctx, &store.Feed{UserID: alice.ID, FolderID: &folder.ID, Kind: "rss", URL: "https://example.com/feed", Title: "Example"})
	a, _, _ := st.InsertItem(ctx, &store.Item{FeedID: feed.ID, UserID: alice.ID, GUID: "a", Title: "Starred one", URL: "https://example.com/a", Content: "<p>Exactly-once delivery is hard.</p>", PublishedAt: 1000}, false)
	b, _, _ := st.InsertItem(ctx, &store.Item{FeedID: feed.ID, UserID: alice.ID, GUID: "b", Title: "Archived one", URL: "https://example.com/b", Content: "<p>B</p>", PublishedAt: 900}, false)
	st.DB.Exec(`UPDATE items SET starred = 1, starred_at = 5, read = 1 WHERE id = ?`, a)
	st.DB.Exec(`UPDATE items SET archived = 1, archived_at = 6, later = 1 WHERE id = ?`, b)
	hl := &store.Note{ItemID: a, OwnerID: alice.ID, UserID: alice.ID, Quote: "Exactly-once delivery", Color: "green", Pos: 0}
	st.AddNote(ctx, hl)
	st.AddNote(ctx, &store.Note{ItemID: a, OwnerID: alice.ID, ParentID: hl.ID, GuestName: "Carol", GuestKey: strings.Repeat("ab", 32), Body: "Agreed"})
	sh, _ := st.ShareItem(ctx, alice.ID, a, true, false)

	// Download it the way the settings page does.
	sess, _ := st.CreateSession(ctx, alice.ID, "test")
	req, _ := http.NewRequest("GET", ts.URL+"/export/backup", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), "feeds-backup-alice-") {
		t.Fatalf("export: %v %v", err, res)
	}
	gz, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	backup, _ := io.ReadAll(gz)
	res.Body.Close()

	// Restore into a fresh account.
	vim, _ := st.CreateUser(ctx, "vim", "password123", "", false)
	s1, err := st.ImportBackup(ctx, vim, bytes.NewReader(backup), importOpts())
	if err != nil {
		t.Fatal(err)
	}
	if s1.NewFeeds != 1 || s1.NewItems != 2 || s1.Notes != 2 || s1.Shares != 1 || s1.NewLinks != 1 {
		t.Errorf("first restore: %+v", s1)
	}
	// Again: nothing new.
	s2, err := st.ImportBackup(ctx, vim, bytes.NewReader(backup), importOpts())
	if err != nil || s2.NewFeeds != 0 || s2.NewItems != 0 || s2.Notes != 0 || s2.Shares != 0 {
		t.Errorf("second restore: %+v %v", s2, err)
	}
	vim, _ = st.UserByID(ctx, vim.ID)
	if vim.Prefs.Accent != "teal" || vim.Prefs.Theme != "dark" {
		t.Errorf("prefs not restored: %+v", vim.Prefs)
	}
	if c := st.Counts(ctx, vim.ID); c.Starred != 1 || c.Archived != 1 || c.Later != 1 || c.Notes != 1 {
		t.Errorf("counts: %+v", c)
	}
	feeds, _ := st.ListFeeds(ctx, vim.ID)
	folders, _ := st.ListFolders(ctx, vim.ID)
	if len(feeds) != 1 || len(folders) != 1 || feeds[0].FolderID == nil || *feeds[0].FolderID != folders[0].ID || folders[0].Name != "Research" {
		t.Errorf("feeds %+v folders %+v", feeds, folders)
	}
	items, _ := st.ListItems(ctx, store.Query{UserID: vim.ID, View: "notes"})
	if len(items) != 1 {
		t.Fatalf("notes view: %+v", items)
	}
	ns, _ := st.ListNotes(ctx, items[0].ID)
	if len(ns) != 2 || ns[0].Color != "green" || ns[1].Body != "Agreed" || ns[1].GuestKey != strings.Repeat("ab", 32) || ns[1].ParentID != ns[0].ID {
		t.Errorf("notes: %+v", ns)
	}
	vs, _ := st.ShareForItem(ctx, vim.ID, items[0].ID)
	if vs == nil || vs.Token == sh.Token {
		t.Errorf("share link should be new here, alice still uses %s: %+v", sh.Token, vs)
	}

	// With alice's account gone, the same link carries over unchanged.
	dave, _ := st.CreateUser(ctx, "dave", "password123", "", false)
	st.DeleteUser(ctx, alice.ID)
	s3, err := st.ImportBackup(ctx, dave, bytes.NewReader(backup), importOpts())
	if err != nil || s3.NewLinks != 0 || s3.Shares != 1 {
		t.Errorf("relink: %+v %v", s3, err)
	}
}

func TestBackupImportIsSanitized(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, _ := st.CreateUser(ctx, "vim", "password123", "", false)
	evil := `{"format":"feedreader-backup","version":1,
	 "account":{"username":"x","prefs":{"theme":"\"><script>","accent":"red;}","font_size":999}},
	 "feeds":[{"id":1,"kind":"rss","url":"javascript:alert(1)","title":"F"},{"id":2,"kind":"rss","url":"https://ok.example/feed","title":"<b>F</b>","icon_url":"javascript:x"},{"id":3,"kind":"shell","url":"x"}],
	 "items":[{"feed":2,"guid":"g","title":"T","url":"javascript:alert(1)","content":"<p onclick=x>hi</p><script>alert(1)</script>","full_content":"<img src=x onerror=alert(1)>","extract_source":"x",
	   "meta":{"type":"hn","points":"<img src=x onerror=alert(1)>","comments":3,"pdf":"javascript:alert(1)","labels":[{"name":"n","color":"f00;background:url(x)"}]},
	   "notes":[{"id":1,"mine":true,"quote":"hi","color":"red","pos":0},{"id":2,"parent_id":1,"mine":false,"guest_name":"G‮","guest_key":"nothex","body":"<script>x</script>"},{"id":3,"mine":false,"guest_name":"G","quote":"hi","color":"green"}],
	   "share":{"token":"../../etc","allow_comments":true}},
	  {"feed":3,"guid":"h","title":"skipped"}]}`
	stt, err := st.ImportBackup(ctx, u, strings.NewReader(evil), importOpts())
	if err != nil {
		t.Fatal(err)
	}
	if stt.Feeds != 2 || stt.Skipped != 2 || stt.Notes != 2 || stt.NewLinks != 1 {
		t.Errorf("stats %+v", stt)
	}
	u, _ = st.UserByID(ctx, u.ID)
	if u.Prefs.Theme != "system" || u.Prefs.Accent != "orange" || u.Prefs.FontSize != 18 {
		t.Errorf("prefs %+v", u.Prefs)
	}
	var url, icon, content, full, meta string
	st.DB.QueryRow(`SELECT i.url, f.icon_url, i.content, i.full_content, i.meta FROM items i JOIN feeds f ON f.id = i.feed_id WHERE i.guid = 'g'`).Scan(&url, &icon, &content, &full, &meta)
	for _, bad := range []string{"javascript", "onclick", "onerror", "<script", "background"} {
		if strings.Contains(url+icon+content+full+meta, bad) {
			t.Errorf("%q survived: url=%q icon=%q content=%q full=%q meta=%q", bad, url, icon, content, full, meta)
		}
	}
	if !strings.Contains(meta, `"comments":3`) || strings.Contains(meta, "points") {
		t.Errorf("meta %s", meta)
	}
	var token string
	st.DB.QueryRow(`SELECT token FROM shares`).Scan(&token)
	if strings.ContainsAny(token, "./") {
		t.Errorf("token %q", token)
	}
	var color, name, key string
	st.DB.QueryRow(`SELECT color FROM notes WHERE parent_id IS NULL`).Scan(&color)
	st.DB.QueryRow(`SELECT guest_name, guest_key FROM notes WHERE parent_id IS NOT NULL`).Scan(&name, &key)
	if color != "yellow" || name != "G" || key != "" {
		t.Errorf("notes: color=%q name=%q key=%q", color, name, key)
	}
	// Not a backup at all: nothing happens.
	if _, err := st.ImportBackup(ctx, u, strings.NewReader(`{"feeds":[]}`), importOpts()); err == nil {
		t.Error("accepted a file without the format marker")
	}
}
