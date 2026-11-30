package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
)

// ApacheConfig points at a lists.apache.org (PonyMail) mailing list.
type ApacheConfig struct {
	List   string `json:"list"`   // e.g. "dev"
	Domain string `json:"domain"` // e.g. "kafka.apache.org"
	Host   string `json:"host,omitempty"`
	// IncludeBots keeps automated Jira/GitHub/CI notification threads (hidden by default).
	IncludeBots bool `json:"include_bots,omitempty"`
}

var botSubjectRe = regexp.MustCompile(`(?i)^\s*(re:\s*)?\[(jira|github|gitbox|pr|ci|jenkins|build|commits?)\]|^\s*\[(GitHub|jira)\]|^\s*(build failed|build is back|jenkins build)`)
var botFromRe = regexp.MustCompile(`(?i)\((jira|github|gitbox)\)|via github|gitbox@|jira@|notifications@github|jenkins@|buildbot`)

func isBotThread(subject, from string) bool {
	return botSubjectRe.MatchString(subject) || botFromRe.MatchString(from)
}

func (c ApacheConfig) host() string {
	if c.Host != "" {
		return c.Host
	}
	return "lists.apache.org"
}

func (c ApacheConfig) Address() string { return c.List + "@" + c.Domain }

var apacheListRe = regexp.MustCompile(`([a-z0-9._-]+)@([a-z0-9.-]+\.[a-z]+)`)

// ParseApacheList accepts "dev@kafka.apache.org" or a lists.apache.org URL.
func ParseApacheList(s string) (ApacheConfig, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		// https://lists.apache.org/list.html?dev@kafka.apache.org or list?dev@kafka.apache.org
		raw := u.RawQuery
		if raw == "" {
			raw = u.Path
		}
		if m := apacheListRe.FindStringSubmatch(raw); m != nil {
			c := ApacheConfig{List: m[1], Domain: m[2]}
			if u.Host != "lists.apache.org" {
				c.Host = u.Host
			}
			return c, true
		}
		return ApacheConfig{}, false
	}
	if m := apacheListRe.FindStringSubmatch(s); m != nil {
		return ApacheConfig{List: m[1], Domain: m[2]}, true
	}
	return ApacheConfig{}, false
}

type Apache struct{ env *Env }

type ponyEmail struct {
	ID      string `json:"id"`
	MID     string `json:"mid"`
	Subject string `json:"subject"`
	From    string `json:"from"`
	Epoch   int64  `json:"epoch"`
	Body    string `json:"body"`
}

type ponyThread struct {
	TID      string        `json:"tid"`
	Subject  string        `json:"subject"`
	Epoch    int64         `json:"epoch"`
	Children []*ponyThread `json:"children"`
}

var subjPrefixRe = regexp.MustCompile(`(?i)^\s*((re|fwd?|aw|sv)\s*(\[\d+\])?\s*:\s*)+`)

func normSubject(s string) string {
	return strings.ToLower(strings.TrimSpace(subjPrefixRe.ReplaceAllString(s, "")))
}

func countThread(t *ponyThread) int {
	n := 1
	for _, c := range t.Children {
		n += countThread(c)
	}
	return n
}

func latestEpoch(t *ponyThread) int64 {
	e := t.Epoch
	for _, c := range t.Children {
		if x := latestEpoch(c); x > e {
			e = x
		}
	}
	return e
}

func cleanFrom(f string) string {
	if i := strings.Index(f, "<"); i > 0 {
		return strings.Trim(strings.TrimSpace(f[:i]), `"`)
	}
	return f
}

func (a *Apache) Fetch(ctx context.Context, r Request) (*Result, error) {
	var c ApacheConfig
	if err := json.Unmarshal([]byte(r.Config), &c); err != nil || c.List == "" || c.Domain == "" {
		return nil, errors.New("apache: list and domain are required")
	}
	window := "lte=7d"
	if r.FirstFetch {
		window = "lte=21d"
	}
	q := url.Values{"list": {c.List}, "domain": {c.Domain}, "d": {window}}
	var stats struct {
		Emails  []ponyEmail   `json:"emails"`
		Threads []*ponyThread `json:"thread_struct"`
	}
	if _, err := a.env.getJSON(ctx, "https://"+c.host()+"/api/stats.lua?"+q.Encode(), nil, &stats); err != nil {
		return nil, err
	}
	byID := map[string]ponyEmail{}
	for _, e := range stats.Emails {
		byID[e.ID] = e
	}
	res := &Result{UpdateMeta: true}
	if r.FirstFetch {
		res.Info = FeedInfo{
			Title:   c.Address(),
			SiteURL: fmt.Sprintf("https://%s/list.html?%s", c.host(), c.Address()),
			IconURL: FaviconFor("https://" + c.Domain),
		}
	}
	seenSubj := map[string]bool{}
	fetched := 0
	for _, t := range stats.Threads {
		subj := strings.TrimSpace(subjPrefixRe.ReplaceAllString(t.Subject, ""))
		key := normSubject(t.Subject)
		if key == "" || seenSubj[key] {
			continue
		}
		seenSubj[key] = true
		guid := "thread-" + hashGUID(c.Address(), key)
		em := byID[t.TID]
		if !c.IncludeBots && isBotThread(t.Subject, em.From) {
			continue
		}
		body := em.Body
		// fetch the complete body of new threads only
		if (r.Seen == nil || !r.Seen(guid)) && fetched < 25 {
			var full ponyEmail
			if _, err := a.env.getJSON(ctx, "https://"+c.host()+"/api/email.lua?id="+url.QueryEscape(t.TID), nil, &full); err == nil && full.Body != "" {
				body = full.Body
				if em.From == "" {
					em.From = full.From
				}
			}
			fetched++
		}
		body = stripQuotedTail(body)
		replies := countThread(t) - 1
		res.Entries = append(res.Entries, Entry{
			GUID:        guid,
			URL:         fmt.Sprintf("https://%s/thread/%s", c.host(), t.TID),
			Title:       subj,
			Author:      cleanFrom(em.From),
			ContentHTML: sanitize.PlainToHTML(body),
			CommentsURL: fmt.Sprintf("https://%s/thread/%s", c.host(), t.TID),
			Published:   time.Unix(t.Epoch, 0),
			Meta: map[string]any{
				"type": "mail", "tid": t.TID, "replies": replies, "list": c.Address(), "host": c.host(),
				"last_activity": latestEpoch(t),
			},
		})
	}
	return res, nil
}

// stripQuotedTail removes the "On ... wrote:" quoted history at the end of emails.
var wroteRe = regexp.MustCompile(`(?m)^On .{5,200}wrote:\s*$`)

func stripQuotedTail(body string) string {
	if loc := wroteRe.FindStringIndex(body); loc != nil && loc[0] > 200 {
		return strings.TrimSpace(body[:loc[0]]) + "\n\n[…quoted text hidden]"
	}
	return body
}

// ApacheThread fetches a mailing-list thread as a discussion tree.
func ApacheThread(ctx context.Context, env *Env, host, tid string) ([]*Comment, error) {
	if host == "" {
		host = "lists.apache.org"
	}
	type node struct {
		ID       string  `json:"id"`
		Mid      string  `json:"mid"`
		From     string  `json:"from"`
		Body     string  `json:"body"`
		Epoch    int64   `json:"epoch"`
		Children []*node `json:"children"`
	}
	var out struct {
		Thread *node `json:"thread"`
	}
	if _, err := env.getJSON(ctx, "https://"+host+"/api/thread.lua?id="+url.QueryEscape(tid), nil, &out); err != nil {
		return nil, err
	}
	if out.Thread == nil {
		return []*Comment{}, nil
	}
	// The thread API gives only the tree (sender, date) for replies; each
	// reply's text comes from the email API. Fetch those a few at a time.
	var missing []*node
	var walk func(ns []*node)
	walk = func(ns []*node) {
		for _, n := range ns {
			if n.Body == "" && (n.Mid != "" || n.ID != "") && len(missing) < 150 {
				missing = append(missing, n)
			}
			walk(n.Children)
		}
	}
	walk(out.Thread.Children)
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for _, n := range missing {
		wg.Add(1)
		sem <- struct{}{}
		go func(n *node) {
			defer func() { <-sem; wg.Done() }()
			id := n.Mid
			if id == "" {
				id = n.ID
			}
			var em struct {
				From string `json:"from"`
				Body string `json:"body"`
			}
			if _, err := env.getJSON(ctx, "https://"+host+"/api/email.lua?id="+url.QueryEscape(id), nil, &em); err == nil {
				n.Body = em.Body
				if n.From == "" {
					n.From = em.From
				}
			}
		}(n)
	}
	wg.Wait()
	var conv func(ns []*node, depth int) []*Comment
	conv = func(ns []*node, depth int) []*Comment {
		res := []*Comment{}
		for _, n := range ns {
			text := stripQuoted(n.Body)
			if text == "" {
				text = "(message couldn't be loaded)"
			}
			c := &Comment{Author: cleanFrom(n.From), HTML: sanitize.PlainToHTML(text), Time: n.Epoch}
			if depth < 12 {
				c.Children = conv(n.Children, depth+1)
			}
			res = append(res, c)
		}
		return res
	}
	return mergeDuplicates(conv(out.Thread.Children, 0)), nil
}

// mergeDuplicates folds together sibling messages with the same sender and
// text (the archive lists some messages twice, each copy with its own
// replies), then does the same for the merged replies.
func mergeDuplicates(cs []*Comment) []*Comment {
	out := []*Comment{}
	seen := map[string]*Comment{}
	for _, c := range cs {
		key := c.Author + "\x00" + c.HTML
		if prev := seen[key]; prev != nil {
			prev.Children = append(prev.Children, c.Children...)
			continue
		}
		seen[key] = c
		out = append(out, c)
	}
	for _, c := range out {
		c.Children = mergeDuplicates(c.Children)
	}
	return out
}

// stripQuoted drops quoted reply history entirely (for thread replies).
func stripQuoted(body string) string {
	if loc := wroteRe.FindStringIndex(body); loc != nil && loc[0] > 0 {
		body = body[:loc[0]]
	}
	var lines []string
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), ">") {
			continue
		}
		lines = append(lines, l)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
