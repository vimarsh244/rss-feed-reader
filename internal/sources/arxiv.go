package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"
)

const KindArxiv = "arxiv"

// ArxivConfig follows new papers in arXiv categories and/or matching keywords.
type ArxivConfig struct {
	Categories []string `json:"categories"` // e.g. ["cs.LG", "cs.CL"]
	Keywords   string   `json:"keywords"`   // optional free-text filter
}

func (c ArxivConfig) Title() string {
	t := "arXiv"
	if len(c.Categories) > 0 {
		t += " " + strings.Join(c.Categories, ", ")
	}
	if c.Keywords != "" {
		t += " — “" + c.Keywords + "”"
	}
	return t
}

func (c ArxivConfig) searchQuery() string {
	var parts []string
	if len(c.Categories) > 0 {
		var cats []string
		for _, cat := range c.Categories {
			cats = append(cats, "cat:"+cat)
		}
		q := strings.Join(cats, " OR ")
		if len(cats) > 1 {
			q = "(" + q + ")"
		}
		parts = append(parts, q)
	}
	if kw := strings.TrimSpace(c.Keywords); kw != "" {
		var terms []string
		for _, w := range strings.Fields(kw) {
			terms = append(terms, "all:"+w)
		}
		parts = append(parts, "("+strings.Join(terms, " AND ")+")")
	}
	return strings.Join(parts, " AND ")
}

var arxivCatRe = regexp.MustCompile(`^[a-z-]+(\.[A-Za-z-]+)?$`)

func ParseArxivConfig(raw string) (ArxivConfig, error) {
	var c ArxivConfig
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return c, err
	}
	var cats []string
	for _, cat := range c.Categories {
		cat = strings.TrimSpace(cat)
		if cat == "" {
			continue
		}
		if !arxivCatRe.MatchString(cat) {
			return c, fmt.Errorf("arxiv: %q doesn't look like a category (e.g. cs.LG)", cat)
		}
		cats = append(cats, cat)
	}
	c.Categories = cats
	if len(c.Categories) == 0 && strings.TrimSpace(c.Keywords) == "" {
		return c, errors.New("arxiv: choose at least one category or keyword")
	}
	return c, nil
}

type Arxiv struct{ env *Env }

var arxivIDRe = regexp.MustCompile(`abs/([^/v]+(?:/\d+)?)(v\d+)?$`)

func (a *Arxiv) Fetch(ctx context.Context, r Request) (*Result, error) {
	c, err := ParseArxivConfig(r.Config)
	if err != nil {
		return nil, err
	}
	q := url.Values{"search_query": {c.searchQuery()}, "sortBy": {"submittedDate"}, "sortOrder": {"descending"}, "max_results": {"60"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://export.arxiv.org/api/query?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "feedreader/1.0 (+self-hosted RSS reader)")
	resp, err := a.env.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("arXiv API: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, err
	}
	feed, err := gofeed.NewParser().Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	res := &Result{}
	if r.FirstFetch {
		res.Info = FeedInfo{Title: c.Title(), SiteURL: "https://arxiv.org/", IconURL: "https://arxiv.org/favicon.ico",
			Description: "New papers from arXiv"}
	}
	for _, it := range feed.Items {
		m := arxivIDRe.FindStringSubmatch(it.Link)
		id := ""
		if m != nil {
			id = m[1]
		}
		var authors []string
		for _, p := range it.Authors {
			authors = append(authors, p.Name)
		}
		pub := time.Now()
		if it.PublishedParsed != nil {
			pub = *it.PublishedParsed
		}
		abstract := strings.Join(strings.Fields(it.Description), " ")
		if abstract == "" {
			abstract = strings.Join(strings.Fields(it.Content), " ")
		}
		author := strings.Join(authors, ", ")
		if len(authors) > 4 {
			author = strings.Join(authors[:3], ", ") + fmt.Sprintf(" +%d more", len(authors)-3)
		}
		links := map[string]string{
			"abs":      "https://arxiv.org/abs/" + id,
			"pdf":      "https://arxiv.org/pdf/" + id,
			"html":     "https://arxiv.org/html/" + id,
			"alphaxiv": "https://www.alphaxiv.org/abs/" + id,
		}
		content := fmt.Sprintf(`<p class="paper-authors">%s</p><h3>Abstract</h3><p>%s</p>`,
			html.EscapeString(strings.Join(authors, ", ")), html.EscapeString(abstract))
		res.Entries = append(res.Entries, Entry{
			GUID:        "arxiv-" + id,
			URL:         links["abs"],
			Title:       strings.Join(strings.Fields(it.Title), " "),
			Author:      author,
			ContentHTML: content,
			Summary:     abstract,
			CommentsURL: links["alphaxiv"],
			Published:   pub,
			Meta: map[string]any{
				"type": "paper", "arxiv_id": id, "authors": authors, "tags": it.Categories,
				"pdf": links["pdf"], "html_url": links["html"], "alphaxiv": links["alphaxiv"],
			},
		})
	}
	return res, nil
}

var arxivInputRe = regexp.MustCompile(`(?i)^(?:arxiv:|https?://(?:www\.)?(?:arxiv\.org/list/|rss\.arxiv\.org/(?:rss|atom)/))([a-z-]+(?:\.[A-Za-z-]+)?(?:\+[a-z-]+(?:\.[A-Za-z-]+)?)*)`)

// ParseArxivInput accepts "arxiv:cs.LG", "arxiv:cs.LG+cs.CL" or arxiv.org list/rss URLs.
func ParseArxivInput(s string) (ArxivConfig, bool) {
	m := arxivInputRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return ArxivConfig{}, false
	}
	return ArxivConfig{Categories: strings.Split(m[1], "+")}, true
}

func ArxivCandidate(c ArxivConfig) Candidate {
	b, _ := json.Marshal(c)
	return Candidate{Kind: KindArxiv, URL: "arxiv:" + strings.Join(c.Categories, "+") + ":" + c.Keywords, Config: string(b), Title: c.Title(),
		Site: "https://arxiv.org/", Hint: "Newest papers with abstracts, PDF and alphaXiv links"}
}
