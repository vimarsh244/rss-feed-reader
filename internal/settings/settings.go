// Package settings merges environment configuration with overrides an admin
// saved in the database. Database values win over environment variables.
package settings

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/config"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

// Keys that can be overridden from the admin panel.
const (
	KeyAllowSignups    = "allow_signups"
	KeySiteName        = "site_name"
	KeyBaseURL         = "base_url"
	KeyFetchMinutes    = "fetch_interval_minutes"
	KeyRetentionDays   = "retention_days"
	KeyGitHubToken     = "github_token"
	KeyArchiveFallback = "archive_fallback"
	KeySMTPHost        = "smtp_host"
	KeySMTPPort        = "smtp_port"
	KeySMTPUser        = "smtp_username"
	KeySMTPPass        = "smtp_password"
	KeySMTPFrom        = "smtp_from"
	KeySMTPTLS         = "smtp_tls"
)

type Settings struct {
	Env   config.Config
	store *store.Store
}

func New(cfg config.Config, st *store.Store) *Settings {
	return &Settings{Env: cfg, store: st}
}

func (s *Settings) str(key, def string) string {
	if v, ok := s.store.GetSetting(context.Background(), key); ok {
		return v
	}
	return def
}

func (s *Settings) boolean(key string, def bool) bool {
	if v, ok := s.store.GetSetting(context.Background(), key); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func (s *Settings) integer(key string, def int) int {
	if v, ok := s.store.GetSetting(context.Background(), key); ok {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return def
}

// IsOverridden reports whether key has an admin override.
func (s *Settings) IsOverridden(key string) bool {
	_, ok := s.store.GetSetting(context.Background(), key)
	return ok
}

func (s *Settings) Set(ctx context.Context, key, value string) error {
	return s.store.SetSetting(ctx, key, value)
}

func (s *Settings) Reset(ctx context.Context, key string) error {
	return s.store.DeleteSetting(ctx, key)
}

func (s *Settings) AllowSignups() bool { return s.boolean(KeyAllowSignups, s.Env.AllowSignups) }
func (s *Settings) SiteName() string   { return s.str(KeySiteName, "Feeds") }
func (s *Settings) BaseURL() string {
	return strings.TrimRight(s.str(KeyBaseURL, s.Env.BaseURL), "/")
}
func (s *Settings) FetchInterval() time.Duration {
	m := s.integer(KeyFetchMinutes, int(s.Env.FetchInterval/time.Minute))
	if m < 5 {
		m = 5
	}
	return time.Duration(m) * time.Minute
}
func (s *Settings) RetentionDays() int  { return s.integer(KeyRetentionDays, s.Env.RetentionDays) }
func (s *Settings) GitHubToken() string { return s.str(KeyGitHubToken, s.Env.GitHubToken) }
func (s *Settings) ArchiveFallback() bool {
	return s.boolean(KeyArchiveFallback, s.Env.ArchiveFallback)
}

type SMTP struct {
	Host, Username, Password, From, TLS string
	Port                                int
}

func (m SMTP) Configured() bool { return m.Host != "" && m.From != "" }

func (s *Settings) SMTP() SMTP {
	return SMTP{
		Host:     s.str(KeySMTPHost, s.Env.SMTPHost),
		Port:     s.integer(KeySMTPPort, s.Env.SMTPPort),
		Username: s.str(KeySMTPUser, s.Env.SMTPUsername),
		Password: s.str(KeySMTPPass, s.Env.SMTPPassword),
		From:     s.str(KeySMTPFrom, s.Env.SMTPFrom),
		TLS:      strings.ToLower(s.str(KeySMTPTLS, s.Env.SMTPTLS)),
	}
}
