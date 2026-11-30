// Package extract downloads a web page and extracts its readable article
// content, so it can be shown inside the reader instead of redirecting.
//
// Strategy: fetch the page directly; if that fails (blocked, paywalled,
// rate-limited, too short) fall back to archive.ph and then the Wayback Machine.
package extract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	readability "github.com/go-shiori/go-readability"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
)

type Result struct {
	HTML    string
	Source  string // direct | archive.ph | wayback
	Title   string
	Image   string
	Excerpt string
	Byline  string
}

type Extractor struct {
	Client          *http.Client
	UserAgent       string
	ArchiveFallback func() bool
}

func New(ua string, archiveFallback func() bool) *Extractor {
	return &Extractor{
		Client:          &http.Client{Timeout: 25 * time.Second},
		UserAgent:       ua,
		ArchiveFallback: archiveFallback,
	}
}

const minTextLen = 250

var errTooShort = errors.New("extracted content too short (paywall or JavaScript-only page?)")

// Extract tries all strategies in order and returns the first good result.
func (e *Extractor) Extract(ctx context.Context, pageURL string) (*Result, error) {
	if pageURL == "" {
		return nil, errors.New("item has no link")
	}
	if skip := unsupported(pageURL); skip != "" {
		return nil, errors.New(skip)
	}
	var errs []string
	res, err := e.direct(ctx, pageURL)
	if err == nil {
		return res, nil
	}
	errs = append(errs, "direct: "+err.Error())
	if e.ArchiveFallback == nil || e.ArchiveFallback() {
		res, err = e.archivePh(ctx, pageURL)
		if err == nil {
			return res, nil
		}
		errs = append(errs, "archive.ph: "+err.Error())
		res, err = e.wayback(ctx, pageURL)
		if err == nil {
			return res, nil
		}
		errs = append(errs, "wayback: "+err.Error())
	}
	return nil, errors.New(strings.Join(errs, "; "))
}

// ExtractVia forces a specific strategy (direct, archive.ph, wayback).
func (e *Extractor) ExtractVia(ctx context.Context, pageURL, via string) (*Result, error) {
	switch via {
	case "archive.ph":
		return e.archivePh(ctx, pageURL)
	case "wayback":
		return e.wayback(ctx, pageURL)
	case "direct":
		return e.direct(ctx, pageURL)
	}
	return e.Extract(ctx, pageURL)
}

func unsupported(u string) string {
	if arxivHTMLFor(u) != "" {
		return "" // its HTML version is tried first
	}
	lu := strings.ToLower(u)
	switch {
	case strings.HasSuffix(lu, ".pdf"):
		return "PDF documents can't be shown inline"
	case strings.Contains(lu, "youtube.com/watch"), strings.Contains(lu, "youtu.be/"):
		return "video page"
	case strings.Contains(lu, "news.ycombinator.com/item"):
		return "discussion page"
	}
	return ""
}

func (e *Extractor) get(ctx context.Context, u string) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", e.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := e.Client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp, nil, err
	}
	if resp.StatusCode >= 400 {
		return resp, body, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp, body, nil
}

func (e *Extractor) parse(body []byte, pageURL *url.URL, source string) (*Result, error) {
	art, err := readability.FromReader(bytes.NewReader(body), pageURL)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(art.TextContent)
	if len(text) < minTextLen {
		return nil, errTooShort
	}
	if looksBlocked(text) {
		return nil, errors.New("page looks like a bot check or paywall")
	}
	clean := sanitize.HTML(art.Content, pageURL.String())
	return &Result{
		HTML:    clean,
		Source:  source,
		Title:   art.Title,
		Image:   art.Image,
		Excerpt: sanitize.Truncate(strings.Join(strings.Fields(art.Excerpt), " "), 300),
		Byline:  art.Byline,
	}, nil
}

var blockedRe = regexp.MustCompile(`(?i)(verify you are (a )?human|enable javascript and cookies|checking your browser|access denied|subscribe to continue reading|please complete the security check|attention required!)`)

func looksBlocked(text string) bool {
	if len(text) > 3000 {
		return false
	}
	return blockedRe.MatchString(text)
}

func (e *Extractor) direct(ctx context.Context, pageURL string) (*Result, error) {
	// A link to an arXiv abstract or PDF (from Hacker News, a blog, "Save
	// link"…): read the paper's HTML version when it has one.
	if h := arxivHTMLFor(pageURL); h != "" {
		if resp, body, err := e.get(ctx, h); err == nil && isArxivHTML(resp.Request.URL) {
			if r, err := arxivPaper(body, resp.Request.URL, e.paperImages(ctx)); err == nil {
				return r, nil
			}
		}
	}
	resp, body, err := e.get(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	ct := resp.Header.Get("Content-Type")
	if ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "xml") {
		return nil, fmt.Errorf("unsupported content type %q", ct)
	}
	if isArxivHTML(resp.Request.URL) {
		if r, err := arxivPaper(body, resp.Request.URL, e.paperImages(ctx)); err == nil {
			return r, nil
		}
	}
	return e.parse(body, resp.Request.URL, "direct")
}

// paperImages fetches pictures used inside an arXiv paper's drawings: small
// images from arxiv.org only.
func (e *Extractor) paperImages(ctx context.Context) FetchImage {
	return func(u string) ([]byte, string, bool) {
		pu, err := url.Parse(u)
		if err != nil || pu.Scheme != "https" || pu.Host != "arxiv.org" {
			return nil, "", false
		}
		resp, body, err := e.get(ctx, u)
		if err != nil || len(body) > 256<<10 {
			return nil, "", false
		}
		typ := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
		switch typ {
		case "image/png", "image/jpeg", "image/gif", "image/webp", "image/svg+xml":
			return body, typ, true
		}
		return nil, "", false
	}
}

var archiveSnapshotRe = regexp.MustCompile(`^https?://archive\.(ph|today|is|li|vn|md|fo)/[A-Za-z0-9]{4,}$`)

func (e *Extractor) archivePh(ctx context.Context, pageURL string) (*Result, error) {
	resp, body, err := e.get(ctx, "https://archive.ph/newest/"+pageURL)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
			return nil, errors.New("rate limited / captcha")
		}
		return nil, err
	}
	final := resp.Request.URL.String()
	if !archiveSnapshotRe.MatchString(final) {
		if bytes.Contains(bytes.ToLower(body), []byte("captcha")) {
			return nil, errors.New("archive.ph asked this server for a CAPTCHA (it often blocks datacenter IPs)")
		}
		return nil, errors.New("no snapshot available")
	}
	// archive.ph wraps the page; readability does a decent job on the snapshot.
	u, _ := url.Parse(pageURL)
	r, err := e.parse(body, u, "archive.ph")
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (e *Extractor) wayback(ctx context.Context, pageURL string) (*Result, error) {
	_, body, err := e.get(ctx, "https://archive.org/wayback/available?url="+url.QueryEscape(pageURL))
	if err != nil {
		return nil, err
	}
	var av struct {
		ArchivedSnapshots struct {
			Closest struct {
				Available bool   `json:"available"`
				URL       string `json:"url"`
				Timestamp string `json:"timestamp"`
			} `json:"closest"`
		} `json:"archived_snapshots"`
	}
	if err := json.Unmarshal(body, &av); err != nil {
		return nil, err
	}
	c := av.ArchivedSnapshots.Closest
	if !c.Available || c.URL == "" {
		return nil, errors.New("no snapshot available")
	}
	// The "id_" flag returns the original page without the Wayback toolbar.
	raw := strings.Replace(c.URL, "/"+c.Timestamp+"/", "/"+c.Timestamp+"id_/", 1)
	_, page, err := e.get(ctx, raw)
	if err != nil {
		return nil, err
	}
	u, _ := url.Parse(pageURL)
	return e.parse(page, u, "wayback")
}
