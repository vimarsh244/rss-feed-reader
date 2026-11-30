// Package fetcher refreshes subscriptions in the background and extracts full
// article content for feeds that ask for it.
package fetcher

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/extract"
	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
	"github.com/vimarsh244/rss-feed-reader/internal/settings"
	"github.com/vimarsh244/rss-feed-reader/internal/sources"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

type Service struct {
	Store     *store.Store
	Sources   *sources.Registry
	Extractor *extract.Extractor
	Settings  *settings.Settings
	Workers   int
	Log       *slog.Logger

	extractQ chan int64
	running  sync.Map // feedID -> struct{}
	wake     chan struct{}
}

func New(st *store.Store, reg *sources.Registry, ex *extract.Extractor, set *settings.Settings, workers int, log *slog.Logger) *Service {
	return &Service{Store: st, Sources: reg, Extractor: ex, Settings: set, Workers: workers, Log: log,
		extractQ: make(chan int64, 2000), wake: make(chan struct{}, 1)}
}

// Start runs the scheduler until ctx is cancelled.
func (s *Service) Start(ctx context.Context) {
	for i := 0; i < 2; i++ {
		go s.extractWorker(ctx)
	}
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		lastCleanup := time.Time{}
		s.RunDue(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-s.wake:
			}
			s.RunDue(ctx)
			if time.Since(lastCleanup) > 12*time.Hour {
				lastCleanup = time.Now()
				n, err := s.Store.Cleanup(ctx, s.Settings.RetentionDays())
				s.Store.PurgeSessions(ctx)
				if err != nil {
					s.Log.Error("cleanup", "err", err)
				} else if n > 0 {
					s.Log.Info("cleanup removed old items", "count", n)
				}
			}
		}
	}()
}

// Wake triggers an immediate scheduler pass.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// RunDue refreshes all feeds that are due, using a worker pool.
func (s *Service) RunDue(ctx context.Context) {
	feeds, err := s.Store.DueFeeds(ctx, 500)
	if err != nil {
		s.Log.Error("due feeds", "err", err)
		return
	}
	if len(feeds) == 0 {
		return
	}
	s.Log.Info("refreshing feeds", "count", len(feeds))
	sem := make(chan struct{}, s.Workers)
	var wg sync.WaitGroup
	for _, f := range feeds {
		wg.Add(1)
		sem <- struct{}{}
		go func(f *store.Feed) {
			defer wg.Done()
			defer func() { <-sem }()
			if _, err := s.Refresh(ctx, f); err != nil {
				s.Log.Warn("refresh failed", "feed", f.ID, "url", f.URL, "err", err)
			}
		}(f)
	}
	wg.Wait()
}

// Refresh fetches one feed now and stores new entries. It returns the number of new items.
func (s *Service) Refresh(ctx context.Context, f *store.Feed) (int, error) {
	if _, busy := s.running.LoadOrStore(f.ID, struct{}{}); busy {
		return 0, nil
	}
	defer s.running.Delete(f.ID)

	src, ok := s.Sources.Get(f.Kind)
	if !ok {
		return 0, errors.New("unknown feed kind " + f.Kind)
	}
	interval := s.Settings.FetchInterval()
	if f.Kind == sources.KindGitHub && s.Settings.GitHubToken() == "" && interval < time.Hour {
		interval = time.Hour // stay within unauthenticated API limits
	}
	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	res, err := src.Fetch(cctx, sources.Request{
		URL: f.URL, Config: f.Config, ETag: f.ETag, LastModified: f.LastModified,
		FirstFetch: f.LastFetchedAt == 0 || f.Title == "",
		Seen: func(guid string) bool {
			var n int
			s.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE feed_id = ? AND guid = ?`, f.ID, guid).Scan(&n)
			return n > 0
		},
	})
	if err != nil {
		backoff := interval * time.Duration(1<<min(f.ErrorCount, 4))
		if backoff > 24*time.Hour {
			backoff = 24 * time.Hour
		}
		s.Store.RecordFetch(ctx, f.ID, store.FetchResult{Err: truncate(err.Error(), 500), NextFetchAt: time.Now().Add(backoff).Unix()})
		return 0, err
	}
	next := time.Now().Add(jitter(interval)).Unix()
	if res.NotModified {
		s.Store.RecordFetch(ctx, f.ID, store.FetchResult{ETag: res.ETag, LastModified: res.LastModified, NextFetchAt: next})
		return 0, nil
	}
	var exclude *regexp.Regexp
	if f.FilterExclude != "" {
		exclude, _ = regexp.Compile("(?i)" + f.FilterExclude)
	}
	cutoff := time.Time{}
	if d := s.Settings.RetentionDays(); d > 0 {
		cutoff = time.Now().AddDate(0, 0, -d)
	}
	added := 0
	entries := res.Entries
	if len(entries) > 200 {
		entries = entries[:200]
	}
	firstFetch := f.LastFetchedAt == 0
	for i, e := range entries {
		if exclude != nil && (exclude.MatchString(e.Title) || exclude.MatchString(e.Author)) {
			continue
		}
		// Skip posts older than the retention window (they'd be deleted, then
		// re-added as new on the next fetch), except that a newly added feed
		// keeps its latest few so a quiet blog doesn't show up empty.
		if !cutoff.IsZero() && e.Published.Before(cutoff) && !(firstFetch && i < 10) {
			s.Store.FixPublished(ctx, f.ID, truncate(e.GUID, 500), e.Published.Unix())
			continue
		}
		content := sanitize.HTML(e.ContentHTML, firstNonEmpty(e.URL, f.SiteURL))
		meta := "{}"
		if e.Meta != nil {
			b, _ := json.Marshal(e.Meta)
			meta = string(b)
		}
		it := &store.Item{
			FeedID: f.ID, UserID: f.UserID, GUID: truncate(e.GUID, 500), URL: e.URL, Title: e.Title, Author: e.Author,
			Content: content, Summary: summaryOf(e, content), ImageURL: e.ImageURL,
			CommentsURL: e.CommentsURL, Meta: meta, PublishedAt: e.Published.Unix(),
		}
		if it.Title == "" {
			it.Title = sanitize.Truncate(it.Summary, 90)
		}
		id, inserted, err := s.Store.InsertItem(ctx, it, res.UpdateMeta)
		if err != nil {
			s.Log.Error("insert item", "err", err)
			continue
		}
		if inserted {
			added++
			if f.FullContent && it.URL != "" && it.URL != it.CommentsURL {
				select {
				case s.extractQ <- id:
				default:
				}
			}
		}
	}
	s.Store.RecordFetch(ctx, f.ID, store.FetchResult{
		Title: res.Info.Title, SiteURL: res.Info.SiteURL, Description: res.Info.Description, IconURL: res.Info.IconURL,
		ETag: res.ETag, LastModified: res.LastModified, NextFetchAt: next,
	})
	return added, nil
}

// QueueExtract asks the background worker to download the full article of
// these items (skipping any when the queue is full).
func (s *Service) QueueExtract(ids []int64) {
	for _, id := range ids {
		select {
		case s.extractQ <- id:
		default:
			return
		}
	}
}

// QueueBackfill enqueues extraction of recent items of a feed (after enabling full content).
func (s *Service) QueueBackfill(ctx context.Context, feedID int64) {
	items, err := s.Store.ItemsNeedingExtraction(ctx, feedID, 30)
	if err != nil {
		return
	}
	for _, it := range items {
		select {
		case s.extractQ <- it.ID:
		default:
		}
	}
}

func (s *Service) extractWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-s.extractQ:
			var url string
			if err := s.Store.DB.QueryRowContext(ctx, `SELECT url FROM items WHERE id = ? AND full_content = ''`, id).Scan(&url); err != nil {
				continue
			}
			s.extractAndStore(ctx, id, url, "")
		}
	}
}

func (s *Service) extractAndStore(ctx context.Context, id int64, url, via string) (*extract.Result, error) {
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	r, err := s.Extractor.ExtractVia(cctx, url, via)
	if err != nil {
		s.Store.SetFullContent(ctx, id, "", "", truncate(err.Error(), 500), "", "")
		return nil, err
	}
	s.Store.SetFullContent(ctx, id, r.HTML, r.Source, "", r.Image, sanitize.Summary(r.HTML, 280))
	return r, nil
}

// ExtractNow extracts an item's article synchronously (from the reader UI).
func (s *Service) ExtractNow(ctx context.Context, userID, itemID int64, via string) (*store.Item, error) {
	it, err := s.Store.GetItem(ctx, userID, itemID)
	if err != nil {
		return nil, err
	}
	target := it.URL
	var meta map[string]any
	json.Unmarshal([]byte(it.Meta), &meta)
	if h, ok := meta["html_url"].(string); ok && h != "" {
		target = h // arXiv: the HTML rendering of the full paper
	}
	if _, err := s.extractAndStore(ctx, it.ID, target, via); err != nil {
		return nil, err
	}
	return s.Store.GetItem(ctx, userID, itemID)
}

// SaveURL stores any web page in the user's "Saved pages" feed and the read-later queue.
func (s *Service) SaveURL(ctx context.Context, userID int64, pageURL, title string) (*store.Item, error) {
	pageURL = strings.TrimSpace(pageURL)
	if !strings.HasPrefix(pageURL, "http://") && !strings.HasPrefix(pageURL, "https://") {
		return nil, errors.New("only http(s) links can be saved")
	}
	f, err := s.Store.SavedFeed(ctx, userID)
	if err != nil {
		return nil, err
	}
	// Already saved? Just re-queue it.
	var existing int64
	s.Store.DB.QueryRowContext(ctx, `SELECT id FROM items WHERE feed_id = ? AND guid = ?`, f.ID, pageURL).Scan(&existing)
	if existing == 0 {
		it := &store.Item{FeedID: f.ID, UserID: userID, GUID: pageURL, URL: pageURL, Title: strings.TrimSpace(title), PublishedAt: time.Now().Unix(),
			Meta: `{"type":"saved"}`}
		if it.Title == "" {
			it.Title = pageURL
		}
		id, _, err := s.Store.InsertItem(ctx, it, false)
		if err != nil {
			return nil, err
		}
		existing = id
		cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		r, xerr := s.Extractor.Extract(cctx, pageURL)
		cancel()
		if xerr == nil {
			s.Store.SetFullContent(ctx, id, r.HTML, r.Source, "", r.Image, sanitize.Summary(r.HTML, 280))
			if r.Title != "" && (title == "" || title == pageURL) {
				s.Store.DB.ExecContext(ctx, `UPDATE items SET title = ?, author = ? WHERE id = ?`, r.Title, r.Byline, id)
			}
		} else {
			s.Store.SetFullContent(ctx, id, "", "", truncate(xerr.Error(), 500), "", "")
		}
	}
	s.Store.SetLater(ctx, userID, existing, true)
	s.Store.SetRead(ctx, userID, []int64{existing}, false)
	return s.Store.GetItem(ctx, userID, existing)
}

func jitter(d time.Duration) time.Duration {
	n := time.Now().UnixNano() % int64(d/10+1)
	return d + time.Duration(n)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func summaryOf(e sources.Entry, content string) string {
	if e.Summary != "" {
		return sanitize.Truncate(strings.Join(strings.Fields(e.Summary), " "), 280)
	}
	return sanitize.Summary(content, 280)
}
