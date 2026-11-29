package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
)

// HNConfig selects which Hacker News stories to follow.
type HNConfig struct {
	List      string `json:"list"`       // front_page | best | show_hn | ask_hn | newest | search
	MinPoints int    `json:"min_points"` // only stories with at least this many points
	Query     string `json:"query"`      // keyword search (list=search, or as an extra filter)
}

func ParseHNConfig(raw string) HNConfig {
	var c HNConfig
	json.Unmarshal([]byte(raw), &c)
	if c.List == "" {
		c.List = "front_page"
	}
	return c
}

func (c HNConfig) Title() string {
	t := map[string]string{
		"front_page": "Hacker News — Front page",
		"best":       "Hacker News — Best",
		"show_hn":    "Show HN",
		"ask_hn":     "Ask HN",
		"newest":     "Hacker News — Newest",
		"search":     "Hacker News — “" + c.Query + "”",
	}[c.List]
	if t == "" {
		t = "Hacker News"
	}
	if c.MinPoints > 0 {
		t += fmt.Sprintf(" (%d+ points)", c.MinPoints)
	}
	return t
}

type HackerNews struct{ env *Env }

type hnHit struct {
	ObjectID    string `json:"objectID"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Author      string `json:"author"`
	Points      int    `json:"points"`
	NumComments int    `json:"num_comments"`
	StoryText   string `json:"story_text"`
	CreatedAtI  int64  `json:"created_at_i"`
}

func (h *HackerNews) Fetch(ctx context.Context, r Request) (*Result, error) {
	c := ParseHNConfig(r.Config)
	q := url.Values{}
	endpoint := "search_by_date"
	tags := "story"
	minPoints := c.MinPoints
	switch c.List {
	case "front_page":
		endpoint, tags = "search", "front_page"
	case "show_hn":
		tags = "show_hn"
	case "ask_hn":
		tags = "ask_hn"
	case "best":
		if minPoints == 0 {
			minPoints = 300
		}
		q.Set("numericFilters", fmt.Sprintf("created_at_i>%d", time.Now().Add(-72*time.Hour).Unix()))
	case "newest":
	case "search":
		endpoint = "search_by_date"
	}
	q.Set("tags", tags)
	q.Set("hitsPerPage", "60")
	if c.Query != "" {
		q.Set("query", c.Query)
	}
	if minPoints > 0 {
		nf := q.Get("numericFilters")
		if nf != "" {
			nf += ","
		}
		q.Set("numericFilters", nf+fmt.Sprintf("points>=%d", minPoints))
	}
	var out struct {
		Hits []hnHit `json:"hits"`
	}
	if _, err := h.env.getJSON(ctx, "https://hn.algolia.com/api/v1/"+endpoint+"?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	res := &Result{UpdateMeta: true, Info: FeedInfo{
		Title:   c.Title(),
		SiteURL: "https://news.ycombinator.com/",
		IconURL: "https://news.ycombinator.com/y18.svg",
	}}
	if !r.FirstFetch {
		res.Info = FeedInfo{}
	}
	for _, hit := range out.Hits {
		if hit.Title == "" {
			continue
		}
		comments := "https://news.ycombinator.com/item?id=" + hit.ObjectID
		link := hit.URL
		var content string
		if link == "" {
			link = comments
		}
		if hit.StoryText != "" {
			content = sanitize.HTML(hit.StoryText, comments)
		} else {
			host := hostOf(link)
			content = fmt.Sprintf(`<p class="hn-link">Link: <a href="%s">%s</a></p>`, html.EscapeString(link), html.EscapeString(host))
		}
		res.Entries = append(res.Entries, Entry{
			GUID:        "hn-" + hit.ObjectID,
			URL:         link,
			Title:       hit.Title,
			Author:      hit.Author,
			ContentHTML: content,
			CommentsURL: comments,
			Published:   time.Unix(hit.CreatedAtI, 0),
			Meta: map[string]any{
				"type": "hn", "points": hit.Points, "comments": hit.NumComments, "hn_id": hit.ObjectID, "domain": hostOf(hit.URL),
			},
		})
	}
	return res, nil
}

// Comment is a node of a discussion tree (HN comments, mailing list replies).
type Comment struct {
	Author   string     `json:"author"`
	HTML     string     `json:"html"`
	Time     int64      `json:"time"`
	Points   int        `json:"points,omitempty"`
	Children []*Comment `json:"children"`
}

// HNComments fetches the comment tree for a story.
func HNComments(ctx context.Context, env *Env, id string) ([]*Comment, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return nil, fmt.Errorf("bad id")
	}
	type node struct {
		Author     string  `json:"author"`
		Text       string  `json:"text"`
		CreatedAtI int64   `json:"created_at_i"`
		Children   []*node `json:"children"`
	}
	var root node
	if _, err := env.getJSON(ctx, "https://hn.algolia.com/api/v1/items/"+id, nil, &root); err != nil {
		return nil, err
	}
	var conv func(n []*node, depth int) []*Comment
	conv = func(ns []*node, depth int) []*Comment {
		out := []*Comment{}
		for _, n := range ns {
			if n.Text == "" && len(n.Children) == 0 {
				continue
			}
			c := &Comment{Author: n.Author, HTML: sanitize.HTML(n.Text, "https://news.ycombinator.com/"), Time: n.CreatedAtI}
			if depth < 12 {
				c.Children = conv(n.Children, depth+1)
			}
			out = append(out, c)
		}
		return out
	}
	return conv(root.Children, 0), nil
}
