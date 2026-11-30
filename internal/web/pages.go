package web

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/digest"
	"github.com/vimarsh244/rss-feed-reader/internal/mailer"
	"github.com/vimarsh244/rss-feed-reader/internal/settings"
	"github.com/vimarsh244/rss-feed-reader/internal/sources"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

func compileFilter(f string) (*regexp.Regexp, error) { return regexp.Compile("(?i)" + f) }

func (s *Server) appPage(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	s.render(w, "app.html", map[string]any{"User": u, "Prefs": u.Prefs, "CSRF": csrf})
}

// savePage handles the bookmarklet and the PWA share target: /save?url=…&title=…
func (s *Server) savePage(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	q := r.URL.Query()
	target := q.Get("url")
	if target == "" {
		// Android share sheets often put the link inside "text".
		if m := regexp.MustCompile(`https?://\S+`).FindString(q.Get("text")); m != "" {
			target = m
		}
	}
	it, err := s.Fetcher.SaveURL(r.Context(), u.ID, target, q.Get("title"))
	if err != nil {
		http.Error(w, "Couldn't save: "+err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/?view=later&item=%d", it.ID), http.StatusSeeOther)
}

var weekdays = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

func (s *Server) settingsData(r *http.Request, u *store.User, csrf string) map[string]any {
	hours := make([]int, 24)
	for i := range hours {
		hours[i] = i
	}
	return map[string]any{
		"User": u, "Prefs": u.Prefs, "CSRF": csrf, "Hours": hours, "Weekdays": weekdays,
		"SMTPConfigured": s.Settings.SMTP().Configured(),
		"BaseURL":        s.Settings.BaseURL(),
		"Stats":          s.Store.UserStatsFor(r.Context(), u.ID),
		"Flash":          r.URL.Query().Get("ok"),
		"Error":          r.URL.Query().Get("err"),
		"NextDigest":     nextDigestLabel(u),
		"Bookmarklet": template.URL("javascript:(function(){location.href='" + s.Settings.BaseURL() +
			"/save?url='+encodeURIComponent(location.href)+'&title='+encodeURIComponent(document.title)})()"),
	}
}

func nextDigestLabel(u *store.User) string {
	if u.DigestFrequency != "daily" && u.DigestFrequency != "weekly" {
		return ""
	}
	last := digest.LastScheduled(u, time.Now())
	next := last.AddDate(0, 0, 1)
	if u.DigestFrequency == "weekly" {
		next = last.AddDate(0, 0, 7)
	}
	return next.Format("Mon Jan 2, 15:04 MST")
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	s.render(w, "settings.html", s.settingsData(r, u, csrf))
}

func redirectOK(w http.ResponseWriter, r *http.Request, path, msg, anchor string) {
	http.Redirect(w, r, path+"?ok="+urlQueryEscape(msg)+anchor, http.StatusSeeOther)
}

func redirectErr(w http.ResponseWriter, r *http.Request, path, msg, anchor string) {
	http.Redirect(w, r, path+"?err="+urlQueryEscape(msg)+anchor, http.StatusSeeOther)
}

func (s *Server) settingsSubmit(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	ctx := r.Context()
	switch r.FormValue("section") {
	case "digest":
		u.Email = strings.TrimSpace(r.FormValue("email"))
		freq := r.FormValue("digest_frequency")
		if freq != "daily" && freq != "weekly" {
			freq = "off"
		}
		u.DigestFrequency = freq
		u.DigestHour, _ = strconv.Atoi(r.FormValue("digest_hour"))
		u.DigestWeekday, _ = strconv.Atoi(r.FormValue("digest_weekday"))
		if tz := strings.TrimSpace(r.FormValue("timezone")); tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				redirectErr(w, r, "/settings", "Unknown timezone "+tz, "#digest")
				return
			}
			u.Timezone = tz
		}
		u.DigestUnreadOnly = r.FormValue("digest_unread_only") == "on"
		u.DigestMaxPerFeed, _ = strconv.Atoi(r.FormValue("digest_max_per_feed"))
		if u.DigestMaxPerFeed < 1 || u.DigestMaxPerFeed > 50 {
			u.DigestMaxPerFeed = 8
		}
		if freq != "off" && u.Email == "" {
			redirectErr(w, r, "/settings", "Add an email address to receive digests.", "#digest")
			return
		}
		if err := s.Store.UpdateProfile(ctx, u); err != nil {
			redirectErr(w, r, "/settings", err.Error(), "#digest")
			return
		}
		// Don't immediately send a backlog digest for the slot that just passed.
		if u.LastDigestAt == 0 && freq != "off" {
			s.Store.SetLastDigest(ctx, u.ID, time.Now())
		}
		redirectOK(w, r, "/settings", "Digest settings saved.", "#digest")
	case "send_digest":
		since := time.Now().Add(-24 * time.Hour)
		if u.DigestFrequency == "weekly" {
			since = time.Now().AddDate(0, 0, -7)
		}
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		n, err := s.Digest.Send(cctx, u, since, true)
		if err != nil {
			redirectErr(w, r, "/settings", "Sending failed: "+err.Error(), "#digest")
			return
		}
		redirectOK(w, r, "/settings", fmt.Sprintf("Test digest with %d items sent to %s.", n, u.Email), "#digest")
	case "reading":
		p := u.Prefs
		p.Theme = oneOf(r.FormValue("theme"), "system", "light", "dark", "oled")
		p.Accent = oneOf(r.FormValue("accent"), "orange", "indigo", "teal", "rose", "violet", "blue", "green")
		p.View = oneOf(r.FormValue("view"), "list", "cards", "magazine")
		p.FontFamily = oneOf(r.FormValue("font_family"), "serif", "sans", "mono")
		p.ContentWidth = oneOf(r.FormValue("content_width"), "normal", "narrow", "wide")
		p.FontSize, _ = strconv.Atoi(r.FormValue("font_size"))
		if p.FontSize < 12 || p.FontSize > 30 {
			p.FontSize = 18
		}
		p.MarkReadOnOpen = r.FormValue("mark_read_on_open") == "on"
		p.MarkReadOnScroll = r.FormValue("mark_read_on_scroll") == "on"
		p.UnreadOnly = r.FormValue("unread_only") == "on"
		p.SortOldest = r.FormValue("sort_oldest") == "on"
		p.OpenFullByDefault = r.FormValue("open_full_by_default") == "on"
		p.SwipeLeft = swipeAction(r.FormValue("swipe_left"), "later")
		p.SwipeRight = swipeAction(r.FormValue("swipe_right"), "archive")
		s.Store.UpdatePrefs(ctx, u.ID, p)
		redirectOK(w, r, "/settings", "Reading preferences saved.", "#reading")
	case "username":
		name := strings.TrimSpace(r.FormValue("new_username"))
		if !usernameRe.MatchString(name) {
			redirectErr(w, r, "/settings", "Usernames are 3–32 characters: letters, numbers, dot, dash or underscore.", "#account")
			return
		}
		if !store.CheckPassword(u.PasswordHash, r.FormValue("current")) {
			redirectErr(w, r, "/settings", "Your current password is incorrect.", "#account")
			return
		}
		if name == u.Username {
			redirectOK(w, r, "/settings", "That's already your username.", "#account")
			return
		}
		if err := s.Store.RenameUser(ctx, u.ID, name); err != nil {
			redirectErr(w, r, "/settings", err.Error(), "#account")
			return
		}
		redirectOK(w, r, "/settings", "Username changed to "+name+". Sign in with it from now on.", "#account")
	case "password":
		if !store.CheckPassword(u.PasswordHash, r.FormValue("current")) {
			redirectErr(w, r, "/settings", "Your current password is incorrect.", "#account")
			return
		}
		if len(r.FormValue("new")) < 8 || r.FormValue("new") != r.FormValue("new2") {
			redirectErr(w, r, "/settings", "New passwords must match and be at least 8 characters.", "#account")
			return
		}
		s.Store.SetPassword(ctx, u.ID, r.FormValue("new"))
		redirectOK(w, r, "/settings", "Password changed.", "#account")
	case "opml":
		file, _, err := r.FormFile("opml")
		if err != nil {
			redirectErr(w, r, "/settings", "Choose an OPML file to import.", "#import")
			return
		}
		defer file.Close()
		n, err := s.importOPML(ctx, u, file)
		if err != nil {
			redirectErr(w, r, "/settings", "Import failed: "+err.Error(), "#import")
			return
		}
		s.Fetcher.Wake()
		redirectOK(w, r, "/settings", fmt.Sprintf("Imported %d subscriptions. They'll appear as they're fetched.", n), "#import")
	default:
		http.Error(w, "unknown section", 400)
	}
}

// swipeAction validates a swipe preference, falling back to def.
func swipeAction(v, def string) string {
	for _, a := range store.SwipeActions {
		if v == a {
			return v
		}
	}
	return def
}

func oneOf(v string, allowed ...string) string {
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return allowed[0]
}

func (s *Server) digestPreview(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	since := time.Now().Add(-24 * time.Hour)
	if u.DigestFrequency == "weekly" || r.URL.Query().Get("period") == "weekly" {
		since = time.Now().AddDate(0, 0, -7)
		if u.DigestFrequency != "weekly" {
			u.DigestFrequency = "weekly"
		}
	}
	_, html, _, err := s.Digest.Build(r.Context(), u, since)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src * data:; style-src 'unsafe-inline'")
	w.Write([]byte(html))
}

// ---- admin ----

type adminSetting struct {
	Key, Label, Help, Type, Value string
	Overridden                    bool
	Options                       []string
}

func (s *Server) adminSettings() []adminSetting {
	set := s.Settings
	smtp := set.SMTP()
	mk := func(key, label, help, typ, val string, opts ...string) adminSetting {
		return adminSetting{Key: key, Label: label, Help: help, Type: typ, Value: val, Overridden: set.IsOverridden(key), Options: opts}
	}
	secret := func(v string) string {
		if v == "" {
			return ""
		}
		return "••••••••"
	}
	return []adminSetting{
		mk(settings.KeyAllowSignups, "Allow new sign-ups", "Env: ALLOW_SIGNUPS", "bool", strconv.FormatBool(set.AllowSignups())),
		mk(settings.KeySiteName, "Site name", "Shown in the UI and emails", "text", set.SiteName()),
		mk(settings.KeyBaseURL, "Public URL", "Env: BASE_URL — used for links in emails", "text", set.BaseURL()),
		mk(settings.KeyFetchMinutes, "Refresh interval (minutes)", "Env: FETCH_INTERVAL", "number", strconv.Itoa(int(set.FetchInterval()/time.Minute))),
		mk(settings.KeyRetentionDays, "Keep articles for (days)", "Env: RETENTION_DAYS — starred and read-later items are kept forever", "number", strconv.Itoa(set.RetentionDays())),
		mk(settings.KeyArchiveFallback, "archive.ph / Wayback fallback", "Env: ARCHIVE_FALLBACK — used when a page can't be fetched directly", "bool", strconv.FormatBool(set.ArchiveFallback())),
		mk(settings.KeyGitHubToken, "GitHub token", "Env: GITHUB_TOKEN — optional, raises API limits from 60 to 5000 req/hour", "secret", secret(set.GitHubToken())),
		mk(settings.KeySMTPHost, "SMTP host", "Env: SMTP_HOST", "text", smtp.Host),
		mk(settings.KeySMTPPort, "SMTP port", "Env: SMTP_PORT", "number", strconv.Itoa(smtp.Port)),
		mk(settings.KeySMTPUser, "SMTP username", "Env: SMTP_USERNAME", "text", smtp.Username),
		mk(settings.KeySMTPPass, "SMTP password", "Env: SMTP_PASSWORD", "secret", secret(smtp.Password)),
		mk(settings.KeySMTPFrom, "From address", "Env: SMTP_FROM, e.g. Feeds <feeds@example.com>", "text", smtp.From),
		mk(settings.KeySMTPTLS, "SMTP security", "Env: SMTP_TLS", "select", smtp.TLS, "starttls", "tls", "none"),
	}
}

type adminUserRow struct {
	*store.User
	Stats store.UserStats
}

func (s *Server) adminPage(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	ctx := r.Context()
	users, _ := s.Store.ListUsers(ctx)
	var rows []adminUserRow
	for _, usr := range users {
		rows = append(rows, adminUserRow{User: usr, Stats: s.Store.UserStatsFor(ctx, usr.ID)})
	}
	failing, _ := s.failingFeeds(ctx)
	digests, _ := s.Store.RecentDigests(ctx, 15)
	s.render(w, "admin.html", map[string]any{
		"User": u, "Prefs": u.Prefs, "CSRF": csrf, "Users": rows, "Stats": s.Store.GlobalStats(ctx),
		"Settings": s.adminSettings(), "Failing": failing, "Digests": digests,
		"SMTPConfigured": s.Settings.SMTP().Configured(),
		"Flash":          r.URL.Query().Get("ok"), "Error": r.URL.Query().Get("err"),
	})
}

type failingFeed struct {
	ID         int64
	Username   string
	Title      string
	URL        string
	Error      string
	ErrorCount int
	LastFetch  int64
}

func (s *Server) failingFeeds(ctx context.Context) ([]failingFeed, error) {
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT f.id, u.username, COALESCE(NULLIF(f.custom_title,''), NULLIF(f.title,''), f.url), f.url, f.last_error, f.error_count, f.last_fetched_at
		FROM feeds f JOIN users u ON u.id = f.user_id WHERE f.error_count > 0 ORDER BY f.error_count DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []failingFeed
	for rows.Next() {
		var f failingFeed
		rows.Scan(&f.ID, &f.Username, &f.Title, &f.URL, &f.Error, &f.ErrorCount, &f.LastFetch)
		out = append(out, f)
	}
	return out, nil
}

func (s *Server) adminSubmit(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	ctx := r.Context()
	target, _ := strconv.ParseInt(r.FormValue("user_id"), 10, 64)
	switch r.FormValue("action") {
	case "settings":
		for _, st := range s.adminSettings() {
			v, present := r.Form[st.Key]
			if st.Type == "bool" {
				val := strconv.FormatBool(present && len(v) > 0 && v[len(v)-1] == "on")
				if val != st.Value || st.Overridden {
					s.Settings.Set(ctx, st.Key, val)
				}
				continue
			}
			if !present {
				continue
			}
			val := strings.TrimSpace(v[0])
			if st.Type == "secret" && (val == "••••••••" || val == "") {
				continue // unchanged
			}
			if st.Type == "number" {
				if _, err := strconv.Atoi(val); err != nil {
					redirectErr(w, r, "/admin", st.Label+" must be a number", "#settings")
					return
				}
			}
			if val != st.Value {
				s.Settings.Set(ctx, st.Key, val)
			}
		}
		redirectOK(w, r, "/admin", "Settings saved.", "#settings")
	case "reset_setting":
		s.Settings.Reset(ctx, r.FormValue("key"))
		redirectOK(w, r, "/admin", "Setting reset to its environment value.", "#settings")
	case "test_email":
		to := strings.TrimSpace(r.FormValue("to"))
		if to == "" {
			to = u.Email
		}
		err := mailer.Send(ctx, s.Settings.SMTP(), mailer.Message{To: to, Subject: s.Settings.SiteName() + ": SMTP test",
			Text: "SMTP is configured correctly.", HTML: "<p>SMTP is configured correctly. 🎉</p>"})
		if err != nil {
			redirectErr(w, r, "/admin", "Test email failed: "+err.Error(), "#settings")
			return
		}
		redirectOK(w, r, "/admin", "Test email sent to "+to, "#settings")
	case "refresh_all":
		s.Store.ScheduleAllNow(ctx)
		s.Fetcher.Wake()
		redirectOK(w, r, "/admin", "All feeds queued for refresh.", "")
	case "create_user":
		name := strings.TrimSpace(r.FormValue("username"))
		pw := r.FormValue("password")
		if !usernameRe.MatchString(name) || len(pw) < 8 {
			redirectErr(w, r, "/admin", "Username must be 3–32 characters and password at least 8.", "#users")
			return
		}
		if _, err := s.Store.CreateUser(ctx, name, pw, r.FormValue("email"), r.FormValue("is_admin") == "on"); err != nil {
			redirectErr(w, r, "/admin", err.Error(), "#users")
			return
		}
		redirectOK(w, r, "/admin", "User "+name+" created.", "#users")
	case "toggle_admin":
		if target == u.ID {
			redirectErr(w, r, "/admin", "You can't remove your own admin rights.", "#users")
			return
		}
		tu, err := s.Store.UserByID(ctx, target)
		if err == nil {
			s.Store.SetAdmin(ctx, target, !tu.IsAdmin)
		}
		redirectOK(w, r, "/admin", "Updated.", "#users")
	case "toggle_disabled":
		if target == u.ID {
			redirectErr(w, r, "/admin", "You can't disable yourself.", "#users")
			return
		}
		tu, err := s.Store.UserByID(ctx, target)
		if err == nil {
			s.Store.SetDisabled(ctx, target, !tu.Disabled)
		}
		redirectOK(w, r, "/admin", "Updated.", "#users")
	case "reset_password":
		pw := r.FormValue("password")
		if len(pw) < 8 {
			redirectErr(w, r, "/admin", "Passwords need at least 8 characters.", "#users")
			return
		}
		s.Store.SetPassword(ctx, target, pw)
		redirectOK(w, r, "/admin", "Password reset.", "#users")
	case "delete_user":
		if target == u.ID {
			redirectErr(w, r, "/admin", "You can't delete yourself.", "#users")
			return
		}
		s.Store.DeleteUser(ctx, target)
		redirectOK(w, r, "/admin", "User deleted.", "#users")
	default:
		http.Error(w, "unknown action", 400)
	}
}

// ---- starter subscriptions for new accounts ----

func (s *Server) addStarterFeeds(r *http.Request, u *store.User) {
	ctx := r.Context()
	type starter struct {
		folder, kind, url, title string
		cfg                      any
		full                     bool
	}
	list := []starter{
		{"News", sources.KindHackerNews, "", "", sources.HNConfig{List: "front_page"}, true},
		{"Open source", sources.KindGitHub, "", "", sources.GitHubConfig{Owner: "golang", Repo: "go", MergedPRs: true, Releases: true}, false},
		{"Open source", sources.KindApache, "", "", sources.ApacheConfig{List: "dev", Domain: "kafka.apache.org"}, false},
		{"Research", sources.KindArxiv, "", "", sources.ArxivConfig{Categories: []string{"cs.LG"}}, false},
		{"Blogs", sources.KindRSS, "https://simonwillison.net/atom/everything/", "", nil, false},
	}
	for _, st := range list {
		fid, err := s.Store.FindOrCreateFolderPath(ctx, u.ID, st.folder)
		if err != nil {
			continue
		}
		raw, _ := json.Marshal(st.cfg)
		f, err := s.createFeed(ctx, u, createFeedReq{Kind: st.kind, URL: st.url, Config: raw, FolderID: fid, FullContent: st.full})
		if err == nil {
			_ = f
		}
	}
	s.Fetcher.Wake()
}
