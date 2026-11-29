// Package digest builds and sends daily/weekly email digests.
package digest

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"strings"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/mailer"
	"github.com/vimarsh244/rss-feed-reader/internal/settings"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

//go:embed email.html
var emailTpl string

var tpl = template.Must(template.New("email").Funcs(template.FuncMap{
	"ago": func(ts int64) string { return humanAgo(time.Unix(ts, 0)) },
}).Parse(emailTpl))

type Service struct {
	Store    *store.Store
	Settings *settings.Settings
	Log      *slog.Logger
}

type Group struct {
	Title  string
	Icon   string
	Kind   string
	Items  []ItemView
	More   int
	FeedID int64
}

type ItemView struct {
	ID       int64
	Title    string
	URL      string
	AppURL   string
	Summary  string
	Image    string
	Author   string
	When     string
	Badge    string
	Comments string
}

type View struct {
	SiteName    string
	BaseURL     string
	Title       string
	Period      string
	DateLabel   string
	Total       int
	FeedCount   int
	Groups      []Group
	SettingsURL string
	Username    string
}

// Build renders the digest for u covering items fetched after since.
func (s *Service) Build(ctx context.Context, u *store.User, since time.Time) (*View, string, string, error) {
	items, err := s.Store.DigestItems(ctx, u, since.Unix(), 600)
	if err != nil {
		return nil, "", "", err
	}
	base := s.Settings.BaseURL()
	period := "daily"
	if u.DigestFrequency == "weekly" {
		period = "weekly"
	}
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		loc = time.UTC
	}
	v := &View{
		SiteName:    s.Settings.SiteName(),
		BaseURL:     base,
		Period:      period,
		DateLabel:   time.Now().In(loc).Format("Monday, January 2, 2006"),
		Total:       len(items),
		SettingsURL: base + "/settings#digest",
		Username:    u.Username,
	}
	if period == "weekly" {
		v.Title = "Your week in feeds"
		v.DateLabel = since.In(loc).Format("Jan 2") + " – " + time.Now().In(loc).Format("Jan 2, 2006")
	} else {
		v.Title = "Your daily digest"
	}
	max := u.DigestMaxPerFeed
	if max <= 0 {
		max = 8
	}
	idx := map[int64]int{}
	for _, it := range items {
		gi, ok := idx[it.FeedID]
		if !ok {
			gi = len(v.Groups)
			idx[it.FeedID] = gi
			icon := it.FeedIcon
			v.Groups = append(v.Groups, Group{Title: it.FeedTitle, Icon: icon, Kind: it.FeedKind, FeedID: it.FeedID})
		}
		g := &v.Groups[gi]
		if len(g.Items) >= max {
			g.More++
			continue
		}
		g.Items = append(g.Items, s.itemView(it, base))
	}
	v.FeedCount = len(v.Groups)
	var html bytes.Buffer
	if err := tpl.Execute(&html, v); err != nil {
		return nil, "", "", err
	}
	return v, html.String(), plainText(v), nil
}

func (s *Service) itemView(it *store.Item, base string) ItemView {
	iv := ItemView{
		ID: it.ID, Title: it.Title, URL: it.URL, AppURL: fmt.Sprintf("%s/?item=%d", base, it.ID),
		Summary: truncate(it.Summary, 220), Image: it.ImageURL, Author: it.Author, When: humanAgo(time.Unix(it.PublishedAt, 0)),
	}
	if !strings.HasPrefix(iv.Image, "https://") {
		iv.Image = ""
	}
	var meta map[string]any
	json.Unmarshal([]byte(it.Meta), &meta)
	switch meta["type"] {
	case "hn":
		iv.Badge = fmt.Sprintf("▲ %v · %s", num(meta["points"]), plural(num(meta["comments"]), "comment"))
		iv.Comments = it.CommentsURL
		iv.Image = ""
	case "pr":
		iv.Badge = "Merged PR"
	case "release":
		iv.Badge = "Release"
	case "issue":
		iv.Badge = "Issue"
	case "mail":
		iv.Badge = plural(num(meta["replies"]), "reply")
	}
	return iv
}

func num(v any) string {
	switch x := v.(type) {
	case float64:
		return fmt.Sprintf("%d", int(x))
	case nil:
		return "0"
	}
	return fmt.Sprint(v)
}

func plainText(v *View) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s — %s\n%s · %d new items from %d feeds\n\n", v.SiteName, v.Title, v.DateLabel, v.Total, v.FeedCount)
	for _, g := range v.Groups {
		fmt.Fprintf(&b, "## %s\n", g.Title)
		for _, it := range g.Items {
			fmt.Fprintf(&b, "- %s\n  %s\n", it.Title, it.AppURL)
		}
		if g.More > 0 {
			fmt.Fprintf(&b, "  …and %d more\n", g.More)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Manage digest settings: %s\n", v.SettingsURL)
	return b.String()
}

// Send builds and emails the digest. It returns the number of items sent.
func (s *Service) Send(ctx context.Context, u *store.User, since time.Time, force bool) (int, error) {
	if u.Email == "" {
		return 0, fmt.Errorf("no email address set for %s", u.Username)
	}
	v, html, text, err := s.Build(ctx, u, since)
	if err != nil {
		return 0, err
	}
	if v.Total == 0 && !force {
		return 0, nil
	}
	subj := fmt.Sprintf("%s: %d new from %d feeds", v.Title, v.Total, v.FeedCount)
	if v.Total == 0 {
		subj = v.Title + ": nothing new"
	}
	err = mailer.Send(ctx, s.Settings.SMTP(), mailer.Message{To: u.Email, Subject: subj, HTML: html, Text: text})
	if err != nil {
		s.Store.LogDigest(ctx, u.ID, v.Total, "error", err.Error())
		return 0, err
	}
	s.Store.LogDigest(ctx, u.ID, v.Total, "sent", "")
	return v.Total, nil
}

// LastScheduled returns the most recent scheduled digest time <= now for u.
func LastScheduled(u *store.User, now time.Time) time.Time {
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		loc = time.UTC
	}
	n := now.In(loc)
	t := time.Date(n.Year(), n.Month(), n.Day(), u.DigestHour, 0, 0, 0, loc)
	if t.After(n) {
		t = t.AddDate(0, 0, -1)
	}
	if u.DigestFrequency == "weekly" {
		for int(t.Weekday()) != u.DigestWeekday {
			t = t.AddDate(0, 0, -1)
		}
	}
	return t
}

// Start checks every few minutes whether any digest is due.
func (s *Service) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			s.RunDue(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func (s *Service) RunDue(ctx context.Context) {
	if !s.Settings.SMTP().Configured() {
		return
	}
	users, err := s.Store.ListUsers(ctx)
	if err != nil {
		return
	}
	now := time.Now()
	for _, u := range users {
		if u.Disabled || u.Email == "" || (u.DigestFrequency != "daily" && u.DigestFrequency != "weekly") {
			continue
		}
		sched := LastScheduled(u, now)
		if u.LastDigestAt >= sched.Unix() {
			continue
		}
		// Don't send a stale digest hours late (e.g. after downtime): skip if > 6h past schedule.
		since := time.Unix(u.LastDigestAt, 0)
		if u.LastDigestAt == 0 {
			if u.DigestFrequency == "weekly" {
				since = sched.AddDate(0, 0, -7)
			} else {
				since = sched.AddDate(0, 0, -1)
			}
		}
		if now.Sub(sched) < 6*time.Hour {
			n, err := s.Send(ctx, u, since, false)
			if err != nil {
				s.Log.Error("digest failed", "user", u.Username, "err", err)
				continue // retry on next tick
			}
			s.Log.Info("digest sent", "user", u.Username, "items", n)
		}
		s.Store.SetLastDigest(ctx, u.ID, now)
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}

func humanAgo(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return t.Format("Jan 2")
}

func plural(n, word string) string {
	if n == "1" {
		return n + " " + word
	}
	if strings.HasSuffix(word, "y") {
		return n + " " + strings.TrimSuffix(word, "y") + "ies"
	}
	return n + " " + word + "s"
}
