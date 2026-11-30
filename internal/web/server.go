// Package web serves the reader UI, the JSON API, settings and admin pages.
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/digest"
	"github.com/vimarsh244/rss-feed-reader/internal/fetcher"
	"github.com/vimarsh244/rss-feed-reader/internal/settings"
	"github.com/vimarsh244/rss-feed-reader/internal/sources"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

const sessionCookie = "fr_session"

type Server struct {
	Store    *store.Store
	Settings *settings.Settings
	Fetcher  *fetcher.Service
	Digest   *digest.Service
	SrcEnv   *sources.Env
	Log      *slog.Logger
	Version  string

	tpl          map[string]*template.Template
	limiter      *rateLimiter
	guestLimiter *rateLimiter // comments through share links, per address
}

func New(st *store.Store, set *settings.Settings, f *fetcher.Service, d *digest.Service, env *sources.Env, log *slog.Logger, version string) (*Server, error) {
	s := &Server{Store: st, Settings: set, Fetcher: f, Digest: d, SrcEnv: env, Log: log, Version: version, limiter: newRateLimiter(10, 10*time.Minute), guestLimiter: newRateLimiter(40, 10*time.Minute)}
	if err := s.loadTemplates(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) loadTemplates() error {
	funcs := template.FuncMap{
		"json": func(v any) template.JS {
			b, _ := json.Marshal(v)
			return template.JS(b)
		},
		"time": func(ts int64) string {
			if ts == 0 {
				return "never"
			}
			return time.Unix(ts, 0).Format("Jan 2, 2006 15:04")
		},
		"list": func(v ...string) []string { return v },
	}
	s.tpl = map[string]*template.Template{}
	for _, page := range []string{"login.html", "signup.html", "app.html", "settings.html", "admin.html", "share.html"} {
		t, err := template.New("").Funcs(funcs).ParseFS(templateFS, "templates/base.html", "templates/icons.html", "templates/"+page)
		if err != nil {
			return err
		}
		s.tpl[page] = t
	}
	return nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	fileServer := http.StripPrefix("/static/", http.FileServer(http.FS(static)))
	mux.Handle("GET /static/", cacheControl(fileServer))
	mux.HandleFunc("GET /icons/{name}", serveIcon)
	// The manifest takes the accent from its URL (the page links the signed-in
	// user's), so the installed app's icon and colour match their choice.
	mux.HandleFunc("GET /manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		accent, c := accentOf(r.URL.Query().Get("accent"))
		ic := "/icons/" + accent
		w.Header().Set("Content-Type", "application/manifest+json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "/", "name": s.Settings.SiteName(), "short_name": s.Settings.SiteName(), "start_url": "/", "display": "standalone",
			"background_color": "#000000", "theme_color": c.String(),
			"icons": []map[string]string{
				{"src": ic + ".svg", "sizes": "any", "type": "image/svg+xml", "purpose": "any"},
				{"src": ic + "-192.png", "sizes": "192x192", "type": "image/png", "purpose": "any"},
				{"src": ic + "-512.png", "sizes": "512x512", "type": "image/png", "purpose": "any"},
				{"src": ic + "-maskable.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable"},
			},
			// Lets the installed app appear in the phone's share sheet ("Read later").
			"share_target": map[string]any{"action": "/save", "method": "GET", "params": map[string]string{"title": "title", "text": "text", "url": "url"}},
		})
	})
	// The service worker must be served from the root so it can control the
	// whole app; its version follows the static assets so deploys update it.
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		b, _ := staticFS.ReadFile("static/sw.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		// A worker is bound by the CSP of its own script. It fetches feed
		// pictures from other sites (to keep them for offline reading), so it
		// needs connect-src beyond 'self'; the page keeps the strict policy.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' https: http:; img-src * data:")
		w.Write(bytes.ReplaceAll(b, []byte("__VERSION__"), []byte(assetVersion)))
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })

	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.loginSubmit)
	mux.HandleFunc("GET /signup", s.signupPage)
	mux.HandleFunc("POST /signup", s.signupSubmit)
	mux.HandleFunc("POST /logout", s.logout)

	mux.HandleFunc("GET /{$}", s.page(s.appPage))
	mux.HandleFunc("GET /settings", s.page(s.settingsPage))
	mux.HandleFunc("POST /settings", s.page(s.settingsSubmit))
	mux.HandleFunc("GET /settings/digest/preview", s.page(s.digestPreview))
	mux.HandleFunc("GET /export.opml", s.page(s.exportOPML))
	mux.HandleFunc("GET /export/backup", s.page(s.exportBackup))
	importBackup := s.page(s.importBackup)
	mux.HandleFunc("POST /import/backup", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBackupUpload)
		importBackup(w, r)
	})
	mux.HandleFunc("GET /save", s.page(s.savePage))
	mux.HandleFunc("GET /admin", s.page(s.admin(s.adminPage)))
	mux.HandleFunc("POST /admin", s.page(s.admin(s.adminSubmit)))

	api := func(pattern string, h func(http.ResponseWriter, *http.Request, *store.User)) {
		mux.HandleFunc(pattern, s.apiAuth(h))
	}
	api("GET /api/bootstrap", s.apiBootstrap)
	api("GET /api/items", s.apiItems)
	api("GET /api/items/{id}", s.apiItem)
	api("POST /api/items/{id}/read", s.apiItemRead)
	api("POST /api/items/{id}/star", s.apiItemStar)
	api("POST /api/items/{id}/extract", s.apiItemExtract)
	api("POST /api/items/{id}/later", s.apiItemLater)
	api("POST /api/items/{id}/archive", s.apiItemArchive)
	api("POST /api/items/{id}/restore", s.apiItemRestore)
	api("POST /api/archive-all", s.apiArchiveAll)
	api("POST /api/offline", s.apiOffline)
	api("POST /api/save", s.apiSaveURL)
	api("GET /api/items/{id}/discussion", s.apiItemDiscussion)
	api("POST /api/items/read", s.apiItemsRead)
	api("POST /api/mark-all-read", s.apiMarkAllRead)
	api("POST /api/discover", s.apiDiscover)
	api("POST /api/feeds", s.apiCreateFeed)
	api("PATCH /api/feeds/{id}", s.apiUpdateFeed)
	api("DELETE /api/feeds/{id}", s.apiDeleteFeed)
	api("POST /api/feeds/{id}/refresh", s.apiRefreshFeed)
	api("POST /api/folders", s.apiCreateFolder)
	api("PATCH /api/folders/{id}", s.apiUpdateFolder)
	api("DELETE /api/folders/{id}", s.apiDeleteFolder)
	api("POST /api/refresh", s.apiRefreshAll)
	api("PUT /api/prefs", s.apiPrefs)
	api("POST /api/opml", s.apiImportOPML)
	api("POST /api/order", s.apiOrder)
	api("GET /api/items/{id}/notes", s.apiNotes)
	api("POST /api/items/{id}/notes", s.apiAddNote)
	api("PATCH /api/notes/{nid}", s.apiEditNote)
	api("DELETE /api/notes/{nid}", s.apiDeleteNote)
	api("PUT /api/items/{id}/share", s.apiShare)
	api("DELETE /api/items/{id}/share", s.apiUnshare)

	// Shared articles: anyone with the link can read and comment.
	mux.HandleFunc("GET /s/{token}", s.sharePage)
	mux.HandleFunc("GET /api/s/{token}/notes", s.publicAPI(s.publicNotes))
	mux.HandleFunc("POST /api/s/{token}/notes", s.publicAPI(s.publicAddNote))
	mux.HandleFunc("PATCH /api/s/{token}/notes/{nid}", s.publicAPI(s.publicEditNote))
	mux.HandleFunc("DELETE /api/s/{token}/notes/{nid}", s.publicAPI(s.publicDeleteNote))

	return s.securityHeaders(s.logRequests(mux))
}

// assetVersion fingerprints the embedded static files. It goes into the
// ?v= of CSS/JS links, so every deploy that changes them busts the browser
// cache (the files themselves are cached as immutable).
var assetVersion = func() string {
	h := sha256.New()
	fs.WalkDir(staticFS, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := staticFS.ReadFile(path)
		if err == nil {
			h.Write([]byte(path))
			h.Write(b)
		}
		return err
	})
	return hex.EncodeToString(h.Sum(nil))[:12]
}()

func cacheControl(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=300")
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src * data:; media-src *; frame-src https://www.youtube.com https://www.youtube-nocookie.com https://player.vimeo.com; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'self'")
		h.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int) { w.status = c; w.ResponseWriter.WriteHeader(c) }

func (s *Server) logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		h.ServeHTTP(sw, r)
		if strings.HasPrefix(r.URL.Path, "/static/") {
			return
		}
		s.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur", time.Since(start).Round(time.Millisecond))
	})
}

// ---- auth helpers ----

type ctxKey int

const userKey ctxKey = 1

func (s *Server) currentUser(r *http.Request) (*store.User, string) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, ""
	}
	u, err := s.Store.UserBySession(r.Context(), c.Value)
	if err != nil {
		return nil, ""
	}
	return u, c.Value
}

func csrfToken(session string) string {
	h := sha256.Sum256([]byte("csrf:" + session))
	return hex.EncodeToString(h[:16])
}

type pageHandler func(w http.ResponseWriter, r *http.Request, u *store.User, csrf string)

// page wraps handlers for HTML pages that require login (and CSRF on POST).
func (s *Server) page(h pageHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, sess := s.currentUser(r)
		if u == nil {
			n, _ := s.Store.CountUsers(r.Context())
			if n == 0 {
				http.Redirect(w, r, "/signup", http.StatusSeeOther)
				return
			}
			target := "/login"
			if r.URL.RequestURI() != "/" {
				target += "?next=" + urlQueryEscape(r.URL.RequestURI())
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		tok := csrfToken(sess)
		if r.Method == http.MethodPost {
			r.ParseMultipartForm(8 << 20)
			if r.FormValue("csrf") != tok {
				http.Error(w, "invalid form token, please reload the page", http.StatusForbidden)
				return
			}
		}
		h(w, r.WithContext(context.WithValue(r.Context(), userKey, u)), u, tok)
	}
}

func (s *Server) admin(h pageHandler) pageHandler {
	return func(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
		if !u.IsAdmin {
			http.Error(w, "admins only", http.StatusForbidden)
			return
		}
		h(w, r, u, csrf)
	}
}

func (s *Server) apiAuth(h func(http.ResponseWriter, *http.Request, *store.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := s.currentUser(r)
		if u == nil {
			jsonError(w, http.StatusUnauthorized, "not signed in")
			return
		}
		// CSRF: state-changing API calls must come from our own scripts.
		if r.Method != http.MethodGet && r.Header.Get("X-Requested-With") != "feedreader" {
			jsonError(w, http.StatusForbidden, "missing X-Requested-With header")
			return
		}
		h(w, r, u)
	}
}

func (s *Server) setSession(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: s.Settings.Env.SecureCookies, MaxAge: int(store.SessionTTL.Seconds()),
	})
}

func (s *Server) render(w http.ResponseWriter, name string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["SiteName"] = s.Settings.SiteName()
	data["Version"] = assetVersion
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Pages depend on who is signed in: never let the browser show a stale copy
	// from its back/forward cache (e.g. the sign-in form after signing in).
	w.Header().Set("Cache-Control", "no-store")
	if err := s.tpl[name].ExecuteTemplate(w, "base", data); err != nil {
		s.Log.Error("render", "tpl", name, "err", err)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func apiErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		jsonError(w, http.StatusNotFound, "not found")
		return
	}
	jsonError(w, http.StatusBadRequest, err.Error())
}

func clientIP(r *http.Request) string {
	// Use the entry appended by the nearest proxy (Traefik/Caddy in Coolify);
	// earlier entries are client-controlled and could be spoofed.
	if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
		parts := strings.Split(xf, ",")
		return strings.TrimSpace(parts[len(parts)-1])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---- simple login rate limiter ----

type rateLimiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time
}

func newRateLimiter(max int, window time.Duration) *rateLimiter {
	return &rateLimiter{max: max, window: window, hits: map[string][]time.Time{}}
}

func (l *rateLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	h := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			h = append(h, t)
		}
	}
	if len(h) >= l.max {
		l.hits[key] = h
		return false
	}
	l.hits[key] = append(h, now)
	return true
}
