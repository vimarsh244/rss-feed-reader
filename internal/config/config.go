// Package config loads runtime configuration from environment variables.
//
// Most values can additionally be overridden at runtime from the admin panel;
// those overrides live in the settings table (see store.Settings) and take
// precedence over the environment.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr string // LISTEN_ADDR, default ":8080"
	DataDir    string // DATA_DIR, default "./data"
	BaseURL    string // BASE_URL, used in emails, e.g. https://rss.example.com

	AllowSignups bool // ALLOW_SIGNUPS (default false; the first user can always sign up)

	AdminUsername string // ADMIN_USERNAME - bootstrap admin on first start
	AdminPassword string // ADMIN_PASSWORD
	AdminEmail    string // ADMIN_EMAIL

	FetchInterval   time.Duration // FETCH_INTERVAL, default 30m
	FetchWorkers    int           // FETCH_WORKERS, default 4
	RetentionDays   int           // RETENTION_DAYS, default 90 (starred items are kept forever)
	GitHubToken     string        // GITHUB_TOKEN (optional, raises API rate limits)
	UserAgent       string        // USER_AGENT for article fetching
	ArchiveFallback bool          // ARCHIVE_FALLBACK, default true (archive.ph / Wayback)

	SMTPHost     string // SMTP_HOST
	SMTPPort     int    // SMTP_PORT, default 587
	SMTPUsername string // SMTP_USERNAME
	SMTPPassword string // SMTP_PASSWORD
	SMTPFrom     string // SMTP_FROM, e.g. "Feeds <feeds@example.com>"
	SMTPTLS      string // SMTP_TLS: starttls (default) | tls | none

	SecureCookies bool // SECURE_COOKIES, default: true when BASE_URL is https
}

func Load() Config {
	c := Config{
		ListenAddr:      env("LISTEN_ADDR", ":8080"),
		DataDir:         env("DATA_DIR", "./data"),
		BaseURL:         strings.TrimRight(env("BASE_URL", "http://localhost:8080"), "/"),
		AllowSignups:    envBool("ALLOW_SIGNUPS", false),
		AdminUsername:   env("ADMIN_USERNAME", ""),
		AdminPassword:   env("ADMIN_PASSWORD", ""),
		AdminEmail:      env("ADMIN_EMAIL", ""),
		FetchInterval:   envDuration("FETCH_INTERVAL", 30*time.Minute),
		FetchWorkers:    envInt("FETCH_WORKERS", 4),
		RetentionDays:   envInt("RETENTION_DAYS", 90),
		GitHubToken:     env("GITHUB_TOKEN", ""),
		UserAgent:       env("USER_AGENT", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"),
		ArchiveFallback: envBool("ARCHIVE_FALLBACK", true),
		SMTPHost:        env("SMTP_HOST", ""),
		SMTPPort:        envInt("SMTP_PORT", 587),
		SMTPUsername:    env("SMTP_USERNAME", ""),
		SMTPPassword:    env("SMTP_PASSWORD", ""),
		SMTPFrom:        env("SMTP_FROM", ""),
		SMTPTLS:         strings.ToLower(env("SMTP_TLS", "starttls")),
	}
	c.SecureCookies = envBool("SECURE_COOKIES", strings.HasPrefix(c.BaseURL, "https://"))
	if c.FetchWorkers < 1 {
		c.FetchWorkers = 1
	}
	return c
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	v, ok := os.LookupEnv(k)
	if !ok || v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envInt(k string, def int) int {
	v, ok := os.LookupEnv(k)
	if !ok || v == "" {
		return def
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return i
}

func envDuration(k string, def time.Duration) time.Duration {
	v, ok := os.LookupEnv(k)
	if !ok || v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}
