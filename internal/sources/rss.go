package sources

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
)

// RSS handles RSS, Atom and JSON Feed URLs (Substack, Reddit, YouTube, blogs…).
type RSS struct{ env *Env }

func (s *RSS) Fetch(ctx context.Context, r Request) (*Result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", s.env.UserAgent)
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/feed+json, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5")
	if r.ETag != "" {
		req.Header.Set("If-None-Match", r.ETag)
	}
	if r.LastModified != "" {
		req.Header.Set("If-Modified-Since", r.LastModified)
	}
	resp, err := s.env.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return &Result{NotModified: true, ETag: r.ETag, LastModified: r.LastModified}, nil
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, err
	}
	feed, err := gofeed.NewParser().Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("not a valid feed: %w", err)
	}
	res := ParseFeed(feed, resp.Request.URL.String())
	res.ETag = resp.Header.Get("ETag")
	res.LastModified = resp.Header.Get("Last-Modified")
	return res, nil
}

// ParseFeed converts a parsed gofeed.Feed into our Result.
func ParseFeed(feed *gofeed.Feed, feedURL string) *Result {
	res := &Result{Info: FeedInfo{
		Title:       strings.TrimSpace(feed.Title),
		SiteURL:     feed.Link,
		Description: sanitize.Truncate(sanitize.Text(feed.Description), 300),
	}}
	if res.Info.SiteURL == "" {
		res.Info.SiteURL = feedURL
	}
	if feed.Image != nil && feed.Image.URL != "" && !strings.Contains(res.Info.SiteURL, "youtube.com") {
		res.Info.IconURL = feed.Image.URL
	} else {
		res.Info.IconURL = FaviconFor(res.Info.SiteURL)
	}
	nowT := time.Now()
	for _, it := range feed.Items {
		e := Entry{
			URL:   strings.TrimSpace(it.Link),
			Title: strings.TrimSpace(sanitize.Text(it.Title)),
		}
		e.GUID = strings.TrimSpace(it.GUID)
		if e.GUID == "" {
			e.GUID = e.URL
		}
		if e.GUID == "" {
			e.GUID = hashGUID(it.Title, it.Published)
		}
		if len(it.Authors) > 0 && it.Authors[0] != nil {
			e.Author = it.Authors[0].Name
		} else if it.DublinCoreExt != nil && len(it.DublinCoreExt.Creator) > 0 {
			e.Author = it.DublinCoreExt.Creator[0]
		}
		content := it.Content
		if len(strings.TrimSpace(content)) < len(strings.TrimSpace(it.Description)) {
			content = it.Description
		}
		// YouTube: media:group/media:description
		if content == "" {
			if mg, ok := it.Extensions["media"]["group"]; ok && len(mg) > 0 {
				if d, ok := mg[0].Children["description"]; ok && len(d) > 0 {
					content = sanitize.PlainToHTML(d[0].Value)
				}
			}
		}
		e.ContentHTML = content
		if it.Image != nil && it.Image.URL != "" {
			e.ImageURL = it.Image.URL
		}
		if e.ImageURL == "" {
			for _, enc := range it.Enclosures {
				if strings.HasPrefix(enc.Type, "image/") {
					e.ImageURL = enc.URL
					break
				}
			}
		}
		if e.ImageURL == "" {
			e.ImageURL = mediaImage(it)
		}
		if e.ImageURL == "" {
			e.ImageURL = sanitize.FirstImage(content)
		}
		// Audio/video enclosures (podcasts)
		for _, enc := range it.Enclosures {
			if strings.HasPrefix(enc.Type, "audio/") || strings.HasPrefix(enc.Type, "video/") {
				tag := "audio"
				if strings.HasPrefix(enc.Type, "video/") {
					tag = "video"
				}
				e.ContentHTML = fmt.Sprintf(`<p><%s controls preload="none" src="%s"></%s></p>`, tag, enc.URL, tag) + e.ContentHTML
				break
			}
		}
		if c, ok := it.Custom["comments"]; ok {
			e.CommentsURL = c
		}
		switch {
		case it.PublishedParsed != nil:
			e.Published = *it.PublishedParsed
		case it.UpdatedParsed != nil:
			e.Published = *it.UpdatedParsed
		case !looseDate(it.Published).IsZero():
			e.Published = looseDate(it.Published)
		case !looseDate(it.Updated).IsZero():
			e.Published = looseDate(it.Updated)
		default:
			e.Published = nowT
		}
		if e.Published.After(nowT.Add(time.Hour)) {
			e.Published = nowT
		}
		if len(it.Categories) > 0 {
			cats := it.Categories
			if len(cats) > 6 {
				cats = cats[:6]
			}
			e.Meta = map[string]any{"tags": cats}
		}
		res.Entries = append(res.Entries, e)
	}
	return res
}

// looseDate parses dates that gofeed rejects, such as
// "Fri, 14 Jul 2023, 13:15:00 -0600" (note the comma after the year).
func looseDate(s string) time.Time {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, ",", " ")), " ")
	s = strings.Replace(s, " Sept ", " Sep ", 1)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		"Mon 2 Jan 2006 15:04:05 -0700", "Mon 2 Jan 2006 15:04 -0700", "Mon 2 Jan 2006 15:04:05 MST", "Mon 2 Jan 2006 15:04 MST",
		"2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04 -0700", "2 Jan 2006 15:04:05 MST",
		"Mon 2 January 2006 15:04:05 -0700", "Mon Jan 2 2006 15:04:05 -0700", "Mon Jan 2 15:04:05 MST 2006",
		"Mon 2 Jan 2006 15:04:05", "Mon 2 Jan 2006", "2 Jan 2006", "January 2 2006", "Jan 2 2006",
		"2006-01-02 15:04:05 -0700", "2006-01-02 15:04:05", "2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func mediaImage(it *gofeed.Item) string {
	m, ok := it.Extensions["media"]
	if !ok {
		return ""
	}
	for _, key := range []string{"thumbnail", "content"} {
		for _, x := range m[key] {
			if u := x.Attrs["url"]; u != "" {
				if key == "content" && x.Attrs["medium"] != "" && x.Attrs["medium"] != "image" {
					continue
				}
				return u
			}
		}
	}
	if g, ok := m["group"]; ok && len(g) > 0 {
		for _, x := range g[0].Children["thumbnail"] {
			if u := x.Attrs["url"]; u != "" {
				return u
			}
		}
	}
	return ""
}
