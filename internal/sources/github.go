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
	"regexp"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
)

// GitHubConfig selects what to follow in a repository.
type GitHubConfig struct {
	Owner     string `json:"owner"`
	Repo      string `json:"repo"`
	MergedPRs bool   `json:"merged_prs"`
	Releases  bool   `json:"releases"`
	Issues    bool   `json:"issues"`
	Commits   bool   `json:"commits"`
	Branch    string `json:"branch,omitempty"` // only merged PRs into this base branch
}

func ParseGitHubConfig(raw string) (GitHubConfig, error) {
	var c GitHubConfig
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return c, err
	}
	if c.Owner == "" || c.Repo == "" {
		return c, errors.New("github: owner and repo are required")
	}
	if !c.MergedPRs && !c.Releases && !c.Issues && !c.Commits {
		c.MergedPRs, c.Releases = true, true
	}
	return c, nil
}

var ghRepoRe = regexp.MustCompile(`^(?:https?://)?(?:www\.)?(?:github\.com/)?([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?(?:/.*)?$`)

// ParseGitHubRepo accepts "owner/repo" or a github.com URL.
func ParseGitHubRepo(s string) (owner, repo string, ok bool) {
	s = strings.TrimSpace(s)
	m := ghRepoRe.FindStringSubmatch(s)
	if m == nil {
		return "", "", false
	}
	if strings.Contains(s, ".") && !strings.Contains(s, "github.com") && strings.Contains(s, "://") {
		return "", "", false
	}
	return m[1], m[2], true
}

type GitHub struct{ env *Env }

type ghUser struct {
	Login     string `json:"login"`
	AvatarURL string `json:"avatar_url"`
}

type ghLabel struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

type ghPull struct {
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	HTMLURL  string    `json:"html_url"`
	BodyHTML string    `json:"body_html"`
	User     ghUser    `json:"user"`
	Labels   []ghLabel `json:"labels"`
	MergedAt *string   `json:"merged_at"`
	Base     struct {
		Ref string `json:"ref"`
	} `json:"base"`
	Head struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Comments    int       `json:"comments"`
	Draft       bool      `json:"draft"`
	PullRequest *struct{} `json:"pull_request,omitempty"`
	CreatedAt   string    `json:"created_at"`
	State       string    `json:"state"`
}

type ghRelease struct {
	ID          int64  `json:"id"`
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	HTMLURL     string `json:"html_url"`
	BodyHTML    string `json:"body_html"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
	Author      ghUser `json:"author"`
}

func (g *GitHub) headers() map[string]string {
	h := map[string]string{
		"Accept":               "application/vnd.github.full+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}
	if g.env.GitHubToken != nil {
		if t := g.env.GitHubToken(); t != "" {
			h["Authorization"] = "Bearer " + t
		}
	}
	return h
}

func (g *GitHub) hasToken() bool {
	return g.env.GitHubToken != nil && g.env.GitHubToken() != ""
}

func (g *GitHub) Fetch(ctx context.Context, r Request) (*Result, error) {
	c, err := ParseGitHubConfig(r.Config)
	if err != nil {
		return nil, err
	}
	base := fmt.Sprintf("https://api.github.com/repos/%s/%s", c.Owner, c.Repo)
	res := &Result{UpdateMeta: true}
	if r.FirstFetch {
		var repo struct {
			FullName    string `json:"full_name"`
			Description string `json:"description"`
			HTMLURL     string `json:"html_url"`
			Owner       ghUser `json:"owner"`
		}
		if _, err := g.env.getJSON(ctx, base, g.headers(), &repo); err != nil {
			return nil, err
		}
		res.Info = FeedInfo{Title: repo.FullName, Description: repo.Description, SiteURL: repo.HTMLURL, IconURL: repo.Owner.AvatarURL}
	}
	var errs []string
	if c.MergedPRs {
		if err := g.mergedPRs(ctx, base, c, res); err != nil {
			errs = append(errs, "pull requests: "+err.Error())
		}
	}
	if c.Releases {
		if err := g.releases(ctx, base, c, res); err != nil {
			errs = append(errs, "releases: "+err.Error())
		}
	}
	if c.Issues {
		if err := g.issues(ctx, base, c, res); err != nil {
			errs = append(errs, "issues: "+err.Error())
		}
	}
	if c.Commits {
		if err := g.commits(ctx, c, res); err != nil {
			errs = append(errs, "commits: "+err.Error())
		}
	}
	if len(errs) > 0 && len(res.Entries) == 0 {
		return nil, errors.New(strings.Join(errs, "; "))
	}
	return res, nil
}

func labelsMeta(ls []ghLabel) []map[string]string {
	out := []map[string]string{}
	for _, l := range ls {
		out = append(out, map[string]string{"name": l.Name, "color": l.Color})
	}
	return out
}

func (g *GitHub) mergedPRs(ctx context.Context, base string, c GitHubConfig, res *Result) error {
	u := base + "/pulls?state=closed&sort=updated&direction=desc&per_page=50"
	if c.Branch != "" {
		u += "&base=" + c.Branch
	}
	var pulls []ghPull
	if _, err := g.env.getJSON(ctx, u, g.headers(), &pulls); err != nil {
		return err
	}
	for _, p := range pulls {
		if p.MergedAt == nil {
			continue
		}
		t, _ := time.Parse(time.RFC3339, *p.MergedAt)
		body := p.BodyHTML
		if strings.TrimSpace(body) == "" {
			body = "<p><em>No description provided.</em></p>"
		}
		header := fmt.Sprintf(`<p class="gh-meta">Merged <code>%s</code> → <code>%s</code> by <strong>@%s</strong></p>`,
			html.EscapeString(p.Head.Ref), html.EscapeString(p.Base.Ref), html.EscapeString(p.User.Login))
		res.Entries = append(res.Entries, Entry{
			GUID:        fmt.Sprintf("pr-%d", p.Number),
			URL:         p.HTMLURL,
			Title:       fmt.Sprintf("#%d %s", p.Number, p.Title),
			Author:      p.User.Login,
			ContentHTML: header + body,
			Summary:     sanitize.Text(p.BodyHTML),
			Published:   t,
			ImageURL:    "",
			Meta: map[string]any{
				"type": "pr", "number": p.Number, "labels": labelsMeta(p.Labels), "avatar": p.User.AvatarURL,
				"base": p.Base.Ref,
			},
		})
	}
	return nil
}

func (g *GitHub) releases(ctx context.Context, base string, c GitHubConfig, res *Result) error {
	if !g.hasToken() {
		// Save API quota: the public releases Atom feed needs no token.
		return g.releasesAtom(ctx, c, res)
	}
	var rels []ghRelease
	if _, err := g.env.getJSON(ctx, base+"/releases?per_page=20", g.headers(), &rels); err != nil {
		return err
	}
	for _, rl := range rels {
		if rl.Draft {
			continue
		}
		t, _ := time.Parse(time.RFC3339, rl.PublishedAt)
		name := rl.Name
		if name == "" {
			name = rl.TagName
		}
		title := fmt.Sprintf("Release %s", name)
		if !strings.Contains(name, rl.TagName) {
			title = fmt.Sprintf("Release %s (%s)", name, rl.TagName)
		}
		res.Entries = append(res.Entries, Entry{
			GUID:        fmt.Sprintf("release-%d", rl.ID),
			URL:         rl.HTMLURL,
			Title:       title,
			Author:      rl.Author.Login,
			ContentHTML: rl.BodyHTML,
			Published:   t,
			Meta:        map[string]any{"type": "release", "tag": rl.TagName, "prerelease": rl.Prerelease, "avatar": rl.Author.AvatarURL},
		})
	}
	return nil
}

func (g *GitHub) atom(ctx context.Context, u string) (*gofeed.Feed, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", g.env.UserAgent)
	resp, err := g.env.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	return gofeed.NewParser().Parse(bytes.NewReader(body))
}

func (g *GitHub) releasesAtom(ctx context.Context, c GitHubConfig, res *Result) error {
	f, err := g.atom(ctx, fmt.Sprintf("https://github.com/%s/%s/releases.atom", c.Owner, c.Repo))
	if err != nil {
		return err
	}
	for _, it := range f.Items {
		t := time.Now()
		if it.UpdatedParsed != nil {
			t = *it.UpdatedParsed
		}
		author := ""
		if len(it.Authors) > 0 {
			author = it.Authors[0].Name
		}
		tag := it.Link[strings.LastIndex(it.Link, "/")+1:]
		res.Entries = append(res.Entries, Entry{
			GUID:        "release-atom-" + tag,
			URL:         it.Link,
			Title:       "Release " + it.Title,
			Author:      author,
			ContentHTML: it.Content,
			Published:   t,
			Meta:        map[string]any{"type": "release", "tag": tag},
		})
	}
	return nil
}

func (g *GitHub) commits(ctx context.Context, c GitHubConfig, res *Result) error {
	branch := c.Branch
	u := fmt.Sprintf("https://github.com/%s/%s/commits.atom", c.Owner, c.Repo)
	if branch != "" {
		u = fmt.Sprintf("https://github.com/%s/%s/commits/%s.atom", c.Owner, c.Repo, branch)
	}
	f, err := g.atom(ctx, u)
	if err != nil {
		return err
	}
	for _, it := range f.Items {
		t := time.Now()
		if it.UpdatedParsed != nil {
			t = *it.UpdatedParsed
		}
		author := ""
		if len(it.Authors) > 0 {
			author = it.Authors[0].Name
		}
		res.Entries = append(res.Entries, Entry{
			GUID:        "commit-" + it.GUID,
			URL:         it.Link,
			Title:       strings.TrimSpace(it.Title),
			Author:      author,
			ContentHTML: it.Content,
			Published:   t,
			Meta:        map[string]any{"type": "commit"},
		})
	}
	return nil
}

func (g *GitHub) issues(ctx context.Context, base string, c GitHubConfig, res *Result) error {
	var issues []ghPull
	if _, err := g.env.getJSON(ctx, base+"/issues?state=all&sort=created&direction=desc&per_page=30", g.headers(), &issues); err != nil {
		return err
	}
	for _, is := range issues {
		if is.PullRequest != nil {
			continue
		}
		t, _ := time.Parse(time.RFC3339, is.CreatedAt)
		res.Entries = append(res.Entries, Entry{
			GUID:        fmt.Sprintf("issue-%d", is.Number),
			URL:         is.HTMLURL,
			Title:       fmt.Sprintf("Issue #%d %s", is.Number, is.Title),
			Author:      is.User.Login,
			ContentHTML: is.BodyHTML,
			Published:   t,
			Meta:        map[string]any{"type": "issue", "number": is.Number, "labels": labelsMeta(is.Labels), "comments": is.Comments, "state": is.State, "avatar": is.User.AvatarURL},
		})
	}
	return nil
}
