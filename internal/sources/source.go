// Package sources knows how to fetch entries from the different kinds of
// subscriptions: plain RSS/Atom (incl. Substack, Reddit, YouTube…), GitHub
// repositories, Hacker News and Apache mailing lists.
package sources

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	KindRSS        = "rss"
	KindGitHub     = "github"
	KindHackerNews = "hackernews"
	KindApache     = "apache"
	KindSaved      = "saved" // pages saved for later via "Save link"; never fetched
)

type Entry struct {
	GUID        string
	URL         string
	Title       string
	Author      string
	ContentHTML string
	Summary     string // optional plain-text summary (otherwise derived from ContentHTML)
	ImageURL    string
	CommentsURL string
	Published   time.Time
	Meta        map[string]any
}

type FeedInfo struct {
	Title, SiteURL, Description, IconURL string
}

type Result struct {
	Info         FeedInfo
	Entries      []Entry
	NotModified  bool
	ETag         string
	LastModified string
	UpdateMeta   bool // refresh meta (points, comments) of already-known entries
}

// Request carries everything a source needs to fetch one subscription.
type Request struct {
	URL          string
	Config       string
	ETag         string
	LastModified string
	FirstFetch   bool
	Seen         func(guid string) bool
}

type Source interface {
	Fetch(ctx context.Context, r Request) (*Result, error)
}

type Env struct {
	Client      *http.Client
	UserAgent   string
	GitHubToken func() string
}

type Registry struct {
	env     *Env
	sources map[string]Source
}

func NewRegistry(env *Env) *Registry {
	return &Registry{env: env, sources: map[string]Source{
		KindRSS:        &RSS{env: env},
		KindGitHub:     &GitHub{env: env},
		KindHackerNews: &HackerNews{env: env},
		KindApache:     &Apache{env: env},
		KindArxiv:      &Arxiv{env: env},
	}}
}

func (r *Registry) Get(kind string) (Source, bool) {
	s, ok := r.sources[kind]
	return s, ok
}

func (r *Registry) Env() *Env { return r.env }

func (e *Env) getJSON(ctx context.Context, u string, headers map[string]string, out any) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "feedreader/1.0 (+self-hosted RSS reader)")
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return resp, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return resp, err
	}
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return resp, fmt.Errorf("HTTP %d from %s: %s", resp.StatusCode, hostOf(u), msg)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return resp, fmt.Errorf("decode %s: %w", hostOf(u), err)
		}
	}
	return resp, nil
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	return p.Host
}

func hashGUID(parts ...string) string {
	h := sha1.Sum([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:])
}

// FaviconFor returns a favicon service URL for a site.
func FaviconFor(site string) string {
	h := hostOf(site)
	if h == "" {
		return ""
	}
	return "https://icons.duckduckgo.com/ip3/" + h + ".ico"
}
