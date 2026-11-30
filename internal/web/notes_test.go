package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/vimarsh244/rss-feed-reader/internal/config"
	"github.com/vimarsh244/rss-feed-reader/internal/settings"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

type client struct {
	t       *testing.T
	base    string
	session string
	guest   string
}

func (c client) do(method, path string, body any) (int, map[string]any) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	req.Header.Set("X-Requested-With", "feedreader")
	req.Header.Set("Content-Type", "application/json")
	if c.session != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: c.session})
	}
	if c.guest != "" {
		req.Header.Set("X-Guest-Key", c.guest)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestNotesAndShareLinks(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(st, settings.New(config.Config{BaseURL: "https://rss.example"}, st), nil, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	alice, _ := st.CreateUser(ctx, "alice", "password123", "", true)
	bob, _ := st.CreateUser(ctx, "bob", "password123", "", false)
	feed, _ := st.CreateFeed(ctx, &store.Feed{UserID: alice.ID, Kind: "rss", URL: "https://example.com/feed"})
	itemID, _, _ := st.InsertItem(ctx, &store.Item{FeedID: feed.ID, UserID: alice.ID, GUID: "a", Title: "Stream processing at scale",
		URL: "https://example.com/a", Content: "<p>Exactly-once delivery is hard.</p><script>alert(1)</script>", PublishedAt: 1000}, false)
	sa, _ := st.CreateSession(ctx, alice.ID, "test")
	sb, _ := st.CreateSession(ctx, bob.ID, "test")
	A := client{t: t, base: ts.URL, session: sa}
	B := client{t: t, base: ts.URL, session: sb}
	item := "/api/items/" + strconv.FormatInt(itemID, 10)

	// Alice highlights a passage and comments on it.
	code, hl := A.do("POST", item+"/notes", map[string]any{"quote": "Exactly-once  delivery", "prefix": "", "suffix": " is hard.", "pos": 0, "color": "nope"})
	if code != 200 || hl["color"] != "yellow" || hl["quote"] != "Exactly-once delivery" || hl["mine"] != true {
		t.Fatalf("highlight: %d %v", code, hl)
	}
	hlID := int64(hl["id"].(float64))
	if code, _ := A.do("POST", item+"/notes", map[string]any{"body": "  "}); code != 400 {
		t.Errorf("empty comment accepted: %d", code)
	}
	if code, _ := A.do("POST", item+"/notes", map[string]any{"body": strings.Repeat("x", maxNoteBody+1)}); code != 400 {
		t.Errorf("huge comment accepted: %d", code)
	}
	// Bob can't see or touch Alice's notes.
	if code, _ := B.do("GET", item+"/notes", nil); code != 404 {
		t.Errorf("bob read alice's notes: %d", code)
	}
	if code, _ := B.do("DELETE", "/api/notes/"+strconv.FormatInt(hlID, 10), nil); code != 404 {
		t.Errorf("bob deleted alice's note: %d", code)
	}
	if code, _ := B.do("PUT", item+"/share", map[string]any{"allow_comments": true}); code != 404 {
		t.Errorf("bob shared alice's item: %d", code)
	}

	// Alice shares it.
	code, sh := A.do("PUT", item+"/share", map[string]any{"allow_comments": true})
	if code != 200 {
		t.Fatalf("share: %d %v", code, sh)
	}
	token := sh["share"].(map[string]any)["token"].(string)
	if len(token) < 20 {
		t.Fatalf("short token %q", token)
	}
	// Sharing again keeps the link.
	_, sh2 := A.do("PUT", item+"/share", map[string]any{"allow_comments": true})
	if sh2["share"].(map[string]any)["token"] != token {
		t.Error("token changed without asking")
	}

	// The page renders, sanitized, and isn't for search engines.
	res, _ := http.Get(ts.URL + "/s/" + token)
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.Contains(page, []byte("Stream processing at scale")) || bytes.Contains(page, []byte("alert(1)")) || res.Header.Get("X-Robots-Tag") == "" {
		t.Errorf("share page: %d robots=%q", res.StatusCode, res.Header.Get("X-Robots-Tag"))
	}
	if res, _ := http.Get(ts.URL + "/s/not-a-real-token-at-all"); res.StatusCode != 404 {
		t.Errorf("unknown token: %d", res.StatusCode)
	}

	pub := "/api/s/" + token + "/notes"
	G1 := client{t: t, base: ts.URL, guest: "guest-one-key-0123456789"}
	G2 := client{t: t, base: ts.URL, guest: "guest-two-key-0123456789"}
	code, list := G1.do("GET", pub, nil)
	if code != 200 || len(list["notes"].([]any)) != 1 {
		t.Fatalf("guest list: %d %v", code, list)
	}
	if n := list["notes"].([]any)[0].(map[string]any); n["mine"] != false || n["owner"] != true || n["author"] != "alice" {
		t.Errorf("guest sees %v", n)
	}
	if code, _ := G1.do("POST", pub, map[string]any{"body": "hi"}); code != 400 {
		t.Errorf("comment without a name: %d", code)
	}
	code, gc := G1.do("POST", pub, map[string]any{"parent_id": hlID, "body": "<b>Agreed</b>‮", "name": " Carol\n"})
	if code != 200 || gc["author"] != "Carol" || gc["body"] != "<b>Agreed</b>" || gc["mine"] != true || gc["parent_id"].(float64) != float64(hlID) {
		t.Fatalf("guest reply: %d %v", code, gc)
	}
	gcID := strconv.FormatInt(int64(gc["id"].(float64)), 10)
	// Someone else can't edit or delete it; Carol can edit it.
	if code, _ := G2.do("DELETE", pub+"/"+gcID, nil); code != 403 {
		t.Errorf("other guest deleted: %d", code)
	}
	if code, _ := G2.do("PATCH", pub+"/"+gcID, map[string]any{"body": "x"}); code != 403 {
		t.Errorf("other guest edited: %d", code)
	}
	if code, e := G1.do("PATCH", pub+"/"+gcID, map[string]any{"body": "Agreed!"}); code != 200 || e["body"] != "Agreed!" {
		t.Errorf("guest edit: %d %v", code, e)
	}
	// Guests can't remove the owner's highlight.
	if code, _ := G1.do("DELETE", pub+"/"+strconv.FormatInt(hlID, 10), nil); code != 403 {
		t.Errorf("guest deleted owner's highlight: %d", code)
	}
	// Changes need the header (no cross-site form posts).
	req, _ := http.NewRequest("POST", ts.URL+pub, strings.NewReader(`{"body":"x","name":"y"}`))
	req.Header.Set("X-Guest-Key", "guest-one-key-0123456789")
	if res, _ := http.DefaultClient.Do(req); res.StatusCode != 403 {
		t.Errorf("no X-Requested-With: %d", res.StatusCode)
	}

	// Alice sees Carol's reply and can remove it.
	_, mine := A.do("GET", item+"/notes", nil)
	if len(mine["notes"].([]any)) != 2 || mine["share"] == nil {
		t.Fatalf("owner list: %v", mine)
	}
	if code, _ := A.do("DELETE", "/api/notes/"+gcID, nil); code != 200 {
		t.Errorf("owner moderation: %d", code)
	}

	// Comments off: guests can read but not post.
	A.do("PUT", item+"/share", map[string]any{"allow_comments": false})
	if code, _ := G1.do("POST", pub, map[string]any{"body": "hi", "name": "Carol"}); code != 403 {
		t.Errorf("posted with comments off: %d", code)
	}
	if code, _ := G1.do("GET", pub, nil); code != 200 {
		t.Errorf("read with comments off: %d", code)
	}

	// A new link retires the old one; stopping sharing retires it too.
	_, sh3 := A.do("PUT", item+"/share", map[string]any{"allow_comments": true, "new_link": true})
	token2 := sh3["share"].(map[string]any)["token"].(string)
	if token2 == token {
		t.Fatal("new link has the old token")
	}
	if code, _ := G1.do("GET", pub, nil); code != 404 {
		t.Errorf("old link still works: %d", code)
	}
	A.do("DELETE", item+"/share", nil)
	if code, _ := G1.do("GET", "/api/s/"+token2+"/notes", nil); code != 404 {
		t.Errorf("link works after unsharing: %d", code)
	}

	// Articles with notes survive cleanup and show up in the Notes view.
	st.DB.Exec(`UPDATE items SET fetched_at = 0`)
	st.Cleanup(ctx, 1)
	if _, err := st.GetItem(ctx, alice.ID, itemID); err != nil {
		t.Error("annotated article was cleaned up")
	}
	items, _ := st.ListItems(ctx, store.Query{UserID: alice.ID, View: "notes"})
	if len(items) != 1 || items[0].Notes != 1 {
		t.Errorf("notes view: %+v", items)
	}
	if c := st.Counts(ctx, alice.ID); c.Notes != 1 {
		t.Errorf("notes count %d", c.Notes)
	}
}
