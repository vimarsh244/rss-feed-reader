// Command feedreader is a self-hosted RSS reader with email digests.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/config"
	"github.com/vimarsh244/rss-feed-reader/internal/digest"
	"github.com/vimarsh244/rss-feed-reader/internal/extract"
	"github.com/vimarsh244/rss-feed-reader/internal/fetcher"
	"github.com/vimarsh244/rss-feed-reader/internal/settings"
	"github.com/vimarsh244/rss-feed-reader/internal/sources"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
	"github.com/vimarsh244/rss-feed-reader/internal/web"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		addr := os.Getenv("LISTEN_ADDR")
		if addr == "" || addr[0] == ':' {
			addr = "127.0.0.1" + map[bool]string{true: addr, false: ":8080"}[addr != ""]
		}
		c := http.Client{Timeout: 3 * time.Second}
		resp, err := c.Get("http://" + addr + "/healthz")
		if err != nil || resp.StatusCode != 200 {
			os.Exit(1)
		}
		os.Exit(0)
	}

	level := slog.LevelInfo
	if os.Getenv("DEBUG") != "" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg := config.Load()
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := bootstrapAdmin(ctx, st, cfg, log); err != nil {
		return err
	}

	set := settings.New(cfg, st)
	env := &sources.Env{
		Client:      &http.Client{Timeout: 45 * time.Second},
		UserAgent:   cfg.UserAgent,
		GitHubToken: set.GitHubToken,
	}
	reg := sources.NewRegistry(env)
	ex := extract.New(cfg.UserAgent, set.ArchiveFallback)
	fs := fetcher.New(st, reg, ex, set, cfg.FetchWorkers, log)
	dg := &digest.Service{Store: st, Settings: set, Log: log}

	srv, err := web.New(st, set, fs, dg, env, log, version)
	if err != nil {
		return err
	}
	fs.Start(ctx)
	dg.Start(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		httpSrv.Shutdown(shutdown)
	}()
	log.Info("listening", "addr", cfg.ListenAddr, "data", cfg.DataDir, "base_url", set.BaseURL(), "signups", set.AllowSignups(), "smtp", set.SMTP().Configured())
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// bootstrapAdmin creates (or promotes) the admin account from ADMIN_USERNAME/ADMIN_PASSWORD.
// It remembers which account that is, so renaming it later in Settings doesn't
// bring back a second admin under the old name on the next start.
func bootstrapAdmin(ctx context.Context, st *store.Store, cfg config.Config, log *slog.Logger) error {
	if cfg.AdminUsername == "" || cfg.AdminPassword == "" {
		return nil
	}
	const key = "env_admin_id"
	u, err := st.UserByUsername(ctx, cfg.AdminUsername)
	if errors.Is(err, store.ErrNotFound) {
		if v, ok := st.GetSetting(ctx, key); ok {
			if id, _ := strconv.ParseInt(v, 10, 64); id > 0 {
				if prev, err := st.UserByID(ctx, id); err == nil {
					log.Info("admin from environment was renamed; keeping it", "username", prev.Username)
					return nil
				}
			}
		}
		u, err = st.CreateUser(ctx, cfg.AdminUsername, cfg.AdminPassword, cfg.AdminEmail, true)
		if err != nil {
			return fmt.Errorf("create admin: %w", err)
		}
		log.Info("created admin user from environment", "username", cfg.AdminUsername)
	} else if err != nil {
		return err
	} else if !u.IsAdmin {
		st.SetAdmin(ctx, u.ID, true)
	}
	return st.SetSetting(ctx, key, strconv.FormatInt(u.ID, 10))
}
