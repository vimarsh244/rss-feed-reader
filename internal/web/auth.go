package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

func urlQueryEscape(s string) string { return url.QueryEscape(s) }

func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

func (s *Server) signupAllowed(r *http.Request) (allowed bool, first bool) {
	n, _ := s.Store.CountUsers(r.Context())
	if n == 0 {
		return true, true
	}
	return s.Settings.AllowSignups(), false
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if u, _ := s.currentUser(r); u != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	allowed, first := s.signupAllowed(r)
	if first {
		http.Redirect(w, r, "/signup", http.StatusSeeOther)
		return
	}
	s.render(w, "login.html", map[string]any{"Next": r.URL.Query().Get("next"), "SignupAllowed": allowed})
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	allowed, _ := s.signupAllowed(r)
	data := map[string]any{"Next": r.FormValue("next"), "SignupAllowed": allowed, "Username": r.FormValue("username")}
	if !s.limiter.Allow("login:" + clientIP(r)) {
		data["Error"] = "Too many attempts. Please wait a few minutes and try again."
		w.WriteHeader(http.StatusTooManyRequests)
		s.render(w, "login.html", data)
		return
	}
	u, err := s.Store.UserByUsername(r.Context(), r.FormValue("username"))
	if err != nil || !store.CheckPassword(u.PasswordHash, r.FormValue("password")) {
		data["Error"] = "Incorrect username or password."
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "login.html", data)
		return
	}
	if u.Disabled {
		data["Error"] = "This account has been disabled by an administrator."
		w.WriteHeader(http.StatusForbidden)
		s.render(w, "login.html", data)
		return
	}
	tok, err := s.Store.CreateSession(r.Context(), u.ID, r.UserAgent())
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.Store.TouchLogin(r.Context(), u.ID)
	s.setSession(w, tok)
	http.Redirect(w, r, safeNext(r.FormValue("next")), http.StatusSeeOther)
}

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,32}$`)

func (s *Server) signupPage(w http.ResponseWriter, r *http.Request) {
	allowed, first := s.signupAllowed(r)
	s.render(w, "signup.html", map[string]any{"Allowed": allowed, "First": first})
}

func (s *Server) signupSubmit(w http.ResponseWriter, r *http.Request) {
	allowed, first := s.signupAllowed(r)
	data := map[string]any{"Allowed": allowed, "First": first, "Username": r.FormValue("username"), "Email": r.FormValue("email")}
	if !allowed {
		w.WriteHeader(http.StatusForbidden)
		s.render(w, "signup.html", data)
		return
	}
	if !s.limiter.Allow("signup:" + clientIP(r)) {
		data["Error"] = "Too many attempts. Please wait a few minutes."
		s.render(w, "signup.html", data)
		return
	}
	username := strings.TrimSpace(r.FormValue("username"))
	pw := r.FormValue("password")
	switch {
	case !usernameRe.MatchString(username):
		data["Error"] = "Usernames are 3–32 characters: letters, numbers, dot, dash or underscore."
	case len(pw) < 8:
		data["Error"] = "Passwords need at least 8 characters."
	case pw != r.FormValue("password2"):
		data["Error"] = "The two passwords don't match."
	}
	if data["Error"] != nil {
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, "signup.html", data)
		return
	}
	u, err := s.Store.CreateUser(r.Context(), username, pw, r.FormValue("email"), first)
	if err != nil {
		data["Error"] = err.Error()
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, "signup.html", data)
		return
	}
	if r.FormValue("tz") != "" {
		u.Timezone = r.FormValue("tz")
		s.Store.UpdateProfile(r.Context(), u)
	}
	if r.FormValue("starter") == "on" {
		s.addStarterFeeds(r, u)
	}
	tok, _ := s.Store.CreateSession(r.Context(), u.ID, r.UserAgent())
	s.setSession(w, tok)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.Store.DeleteSession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
