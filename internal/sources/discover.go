package sources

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

	"github.com/PuerkitoBio/goquery"
	"github.com/mmcdole/gofeed"
)

// Candidate is a subscription that can be created.
type Candidate struct {
	Kind   string `json:"kind"`
	URL    string `json:"url"`
	Config string `json:"config"`
	Title  string `json:"title"`
	Site   string `json:"site"`
	Hint   string `json:"hint,omitempty"`
	// FullContent suggests enabling full-article extraction for this feed.
	FullContent bool `json:"full_content"`
}

var redditRe = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.|old\.)?reddit\.com/(r|user|u)/([A-Za-z0-9_-]+)`)
var substackRe = regexp.MustCompile(`(?i)^(?:https?://)?([a-z0-9-]+)\.substack\.com`)
var ytChannelRe = regexp.MustCompile(`(?i)youtube\.com/channel/(UC[\w-]{20,})`)
var mediumRe = regexp.MustCompile(`(?i)^(?:https?://)?medium\.com/(@?[\w.-]+)`)

// Discover resolves free-form user input into one or more candidate feeds.
func Discover(ctx context.Context, env *Env, input string) ([]Candidate, error) {
	in := strings.TrimSpace(input)
	if in == "" {
		return nil, errors.New("enter a URL")
	}
	low := strings.ToLower(in)

	// Hacker News
	if low == "hn" || low == "hackernews" || strings.Contains(low, "news.ycombinator.com") {
		cfg := HNConfig{List: "front_page"}
		switch {
		case strings.Contains(low, "/show"):
			cfg.List = "show_hn"
		case strings.Contains(low, "/ask"):
			cfg.List = "ask_hn"
		case strings.Contains(low, "/best"):
			cfg.List = "best"
		case strings.Contains(low, "/newest"):
			cfg.List = "newest"
		}
		b, _ := json.Marshal(cfg)
		return []Candidate{{Kind: KindHackerNews, URL: "hn:" + cfg.List, Config: string(b), Title: cfg.Title(), Site: "https://news.ycombinator.com/", FullContent: true}}, nil
	}
	// arXiv categories
	if c, ok := ParseArxivInput(in); ok {
		return []Candidate{ArxivCandidate(c)}, nil
	}
	// GitHub repository
	if strings.Contains(low, "github.com/") {
		if o, r, ok := ParseGitHubRepo(in); ok {
			return []Candidate{GitHubCandidate(o, r, GitHubConfig{MergedPRs: true, Releases: true})}, nil
		}
	}
	// Apache mailing list
	if strings.Contains(low, "lists.apache.org") || (strings.Contains(low, "@") && strings.HasSuffix(low, ".apache.org")) {
		if c, ok := ParseApacheList(in); ok {
			return []Candidate{ApacheCandidate(c)}, nil
		}
	}
	// Reddit
	if m := redditRe.FindStringSubmatch(in); m != nil {
		kind := "r"
		if m[1] != "r" {
			kind = "user"
		}
		u := fmt.Sprintf("https://www.reddit.com/%s/%s/.rss", kind, m[2])
		return []Candidate{{Kind: KindRSS, URL: u, Title: kind + "/" + m[2], Site: u, FullContent: true}}, nil
	}
	// Substack
	if m := substackRe.FindStringSubmatch(in); m != nil {
		u := fmt.Sprintf("https://%s.substack.com/feed", strings.ToLower(m[1]))
		return probe(ctx, env, u)
	}
	if m := mediumRe.FindStringSubmatch(in); m != nil {
		return probe(ctx, env, "https://medium.com/feed/"+m[1])
	}
	if m := ytChannelRe.FindStringSubmatch(in); m != nil {
		return probe(ctx, env, "https://www.youtube.com/feeds/videos.xml?channel_id="+m[1])
	}
	// bare "owner/repo"
	if regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(in) && !strings.Contains(in, ".") {
		o, r, _ := ParseGitHubRepo(in)
		return []Candidate{GitHubCandidate(o, r, GitHubConfig{MergedPRs: true, Releases: true})}, nil
	}
	if !strings.Contains(in, "://") {
		in = "https://" + in
	}
	return probe(ctx, env, in)
}

func GitHubCandidate(owner, repo string, cfg GitHubConfig) Candidate {
	cfg.Owner, cfg.Repo = owner, repo
	b, _ := json.Marshal(cfg)
	return Candidate{Kind: KindGitHub, URL: "github:" + owner + "/" + repo, Config: string(b), Title: owner + "/" + repo, Site: "https://github.com/" + owner + "/" + repo,
		Hint: "Merged pull requests and releases"}
}

func ApacheCandidate(c ApacheConfig) Candidate {
	b, _ := json.Marshal(c)
	return Candidate{Kind: KindApache, URL: "apache:" + c.Address(), Config: string(b), Title: c.Address(),
		Site: fmt.Sprintf("https://%s/list.html?%s", c.host(), c.Address()), Hint: "One entry per discussion thread"}
}

func fetchBody(ctx context.Context, env *Env, u string) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", env.UserAgent)
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, text/html;q=0.9, */*;q=0.5")
	resp, err := env.Client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return resp, nil, err
	}
	if resp.StatusCode >= 400 {
		return resp, body, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp, body, nil
}

func probe(ctx context.Context, env *Env, u string) ([]Candidate, error) {
	resp, body, err := fetchBody(ctx, env, u)
	if err != nil {
		return nil, fmt.Errorf("couldn't load %s: %w", u, err)
	}
	final := resp.Request.URL.String()
	if f, err := gofeed.NewParser().Parse(bytes.NewReader(body)); err == nil {
		return []Candidate{feedCandidate(final, f)}, nil
	}
	// HTML page: look for <link rel="alternate">
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("no feed found at that address")
	}
	base := resp.Request.URL
	var links []string
	seen := map[string]bool{}
	doc.Find(`link[rel~="alternate"], link[rel="feed"]`).Each(func(_ int, s *goquery.Selection) {
		t, _ := s.Attr("type")
		t = strings.ToLower(t)
		if !strings.Contains(t, "rss") && !strings.Contains(t, "atom") && !strings.Contains(t, "feed+json") && !strings.Contains(t, "xml") {
			return
		}
		href, _ := s.Attr("href")
		if href == "" {
			return
		}
		ref, err := url.Parse(href)
		if err != nil {
			return
		}
		abs := base.ResolveReference(ref).String()
		if !seen[abs] {
			seen[abs] = true
			links = append(links, abs)
		}
	})
	if len(links) == 0 {
		for _, p := range []string{"/feed", "/rss", "/feed.xml", "/atom.xml", "/index.xml", "/rss.xml", "/feed/"} {
			ref, _ := url.Parse(p)
			links = append(links, base.ResolveReference(ref).String())
		}
	}
	var out []Candidate
	for _, l := range links {
		if len(out) >= 5 {
			break
		}
		_, b, err := fetchBody(ctx, env, l)
		if err != nil {
			continue
		}
		f, err := gofeed.NewParser().Parse(bytes.NewReader(b))
		if err != nil {
			continue
		}
		out = append(out, feedCandidate(l, f))
	}
	if len(out) == 0 {
		return nil, errors.New("no RSS or Atom feed found on that page")
	}
	return out, nil
}

func feedCandidate(u string, f *gofeed.Feed) Candidate {
	c := Candidate{Kind: KindRSS, URL: u, Title: strings.TrimSpace(f.Title), Site: f.Link}
	if c.Title == "" {
		c.Title = hostOf(u)
	}
	// Suggest full-content extraction when the feed only carries short summaries.
	short := 0
	for _, it := range f.Items {
		if len(it.Content) < 400 && len(it.Description) < 400 {
			short++
		}
	}
	c.FullContent = len(f.Items) > 0 && short*2 > len(f.Items)
	if strings.Contains(u, "youtube.com") {
		c.FullContent = false
	}
	c.Hint = fmt.Sprintf("%d recent entries", len(f.Items))
	return c
}
