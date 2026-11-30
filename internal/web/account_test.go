package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

func TestRenameUser(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, _ := st.CreateUser(ctx, "admin", "password123", "", true)
	st.CreateUser(ctx, "bob", "password123", "", false)
	if err := st.RenameUser(ctx, a.ID, "BOB"); err == nil {
		t.Error("renamed onto an existing username")
	}
	if err := st.RenameUser(ctx, a.ID, "vim"); err != nil {
		t.Fatal(err)
	}
	u, err := st.UserByUsername(ctx, "vim")
	if err != nil || u.ID != a.ID || !u.IsAdmin || !store.CheckPassword(u.PasswordHash, "password123") {
		t.Errorf("after rename: %+v %v", u, err)
	}
}

func TestAccentIcons(t *testing.T) {
	for path, want := range map[string]int{"/icons/teal-512.png": 200, "/icons/rose.svg": 200, "/icons/orange-maskable.png": 200, "/icons/pink.svg": 404, "/icons/teal-64.png": 404} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		mux := http.NewServeMux()
		mux.HandleFunc("GET /icons/{name}", serveIcon)
		mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d", path, rec.Code)
		}
		if want == 200 && path[len(path)-3:] == "png" && !bytes.HasPrefix(rec.Body.Bytes(), []byte("\x89PNG")) {
			t.Errorf("%s: not a PNG", path)
		}
	}
}
