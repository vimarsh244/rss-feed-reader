package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
	"github.com/vimarsh244/rss-feed-reader/internal/sources"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func decode(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	return dec.Decode(v)
}

func (s *Server) apiBootstrap(w http.ResponseWriter, r *http.Request, u *store.User) {
	ctx := r.Context()
	folders, err := s.Store.ListFolders(ctx, u.ID)
	if err != nil {
		apiErr(w, err)
		return
	}
	feeds, err := s.Store.ListFeeds(ctx, u.ID)
	if err != nil {
		apiErr(w, err)
		return
	}
	if folders == nil {
		folders = []*store.Folder{}
	}
	if feeds == nil {
		feeds = []*store.Feed{}
	}
	writeJSON(w, map[string]any{
		"user":        map[string]any{"id": u.ID, "username": u.Username, "is_admin": u.IsAdmin, "email": u.Email},
		"prefs":       u.Prefs,
		"folders":     folders,
		"feeds":       feeds,
		"counts":      s.Store.Counts(ctx, u.ID),
		"site":        s.Settings.SiteName(),
		"server_time": time.Now().Unix(),
	})
}

func (s *Server) queryFromRequest(r *http.Request, u *store.User) store.Query {
	v := r.URL.Query()
	q := store.Query{UserID: u.ID, View: v.Get("view"), Search: v.Get("q")}
	q.FeedID, _ = strconv.ParseInt(v.Get("feed"), 10, 64)
	q.FolderID, _ = strconv.ParseInt(v.Get("folder"), 10, 64)
	q.UnreadOnly = v.Get("unread") == "1"
	q.Oldest = v.Get("oldest") == "1"
	q.Before, _ = strconv.ParseInt(v.Get("before"), 10, 64)
	q.BeforeID, _ = strconv.ParseInt(v.Get("before_id"), 10, 64)
	q.Limit, _ = strconv.Atoi(v.Get("limit"))
	return q
}

func (s *Server) apiItems(w http.ResponseWriter, r *http.Request, u *store.User) {
	q := s.queryFromRequest(r, u)
	items, err := s.Store.ListItems(r.Context(), q)
	if err != nil {
		apiErr(w, err)
		return
	}
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	writeJSON(w, map[string]any{"items": items, "more": len(items) == limit})
}

func (s *Server) apiItem(w http.ResponseWriter, r *http.Request, u *store.User) {
	it, err := s.Store.GetItem(r.Context(), u.ID, pathID(r))
	if err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, it)
}

func (s *Server) apiItemRead(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		Read bool `json:"read"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	if err := s.Store.SetRead(r.Context(), u.ID, []int64{pathID(r)}, body.Read); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "counts": s.Store.Counts(r.Context(), u.ID)})
}

func (s *Server) apiItemsRead(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		IDs  []int64 `json:"ids"`
		Read bool    `json:"read"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	if len(body.IDs) > 1000 {
		body.IDs = body.IDs[:1000]
	}
	if err := s.Store.SetRead(r.Context(), u.ID, body.IDs, body.Read); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "counts": s.Store.Counts(r.Context(), u.ID)})
}

func (s *Server) apiItemStar(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		Starred bool `json:"starred"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	if err := s.Store.SetStarred(r.Context(), u.ID, pathID(r), body.Starred); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "counts": s.Store.Counts(r.Context(), u.ID)})
}

func (s *Server) apiItemLater(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		Later bool `json:"later"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	if err := s.Store.SetLater(r.Context(), u.ID, pathID(r), body.Later); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "counts": s.Store.Counts(r.Context(), u.ID)})
}

// apiItemArchive moves an item into or out of the archive.
func (s *Server) apiItemArchive(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		Archived bool `json:"archived"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	if err := s.Store.SetArchived(r.Context(), u.ID, []int64{pathID(r)}, body.Archived); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "counts": s.Store.Counts(r.Context(), u.ID)})
}

// apiItemRestore puts an item's flags back exactly as they were (used by Undo).
func (s *Server) apiItemRestore(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body store.ItemFlags
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	if err := s.Store.RestoreFlags(r.Context(), u.ID, pathID(r), body); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "counts": s.Store.Counts(r.Context(), u.ID)})
}

func (s *Server) apiArchiveAll(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		View      string `json:"view"`
		FeedID    int64  `json:"feed_id"`
		FolderID  int64  `json:"folder_id"`
		Search    string `json:"q"`
		ReadOnly  bool   `json:"read_only"`
		OlderThan int64  `json:"older_than"` // seconds ago
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	if body.View == "archive" {
		jsonError(w, http.StatusBadRequest, "already archived")
		return
	}
	q := store.Query{UserID: u.ID, View: body.View, FeedID: body.FeedID, FolderID: body.FolderID, Search: body.Search}
	var cutoff int64
	if body.OlderThan > 0 {
		cutoff = time.Now().Unix() - body.OlderThan
	}
	n, err := s.Store.ArchiveAll(r.Context(), q, body.ReadOnly, cutoff)
	if err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "archived": n, "counts": s.Store.Counts(r.Context(), u.ID)})
}

func (s *Server) apiSaveURL(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	it, err := s.Fetcher.SaveURL(r.Context(), u.ID, body.URL, body.Title)
	if err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"item": it, "counts": s.Store.Counts(r.Context(), u.ID)})
}

func (s *Server) apiItemExtract(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		Via string `json:"via"`
	}
	decode(r, &body)
	it, err := s.Fetcher.ExtractNow(r.Context(), u.ID, pathID(r), body.Via)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			apiErr(w, err)
			return
		}
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, it)
}

func (s *Server) apiItemDiscussion(w http.ResponseWriter, r *http.Request, u *store.User) {
	it, err := s.Store.GetItem(r.Context(), u.ID, pathID(r))
	if err != nil {
		apiErr(w, err)
		return
	}
	var meta map[string]any
	json.Unmarshal([]byte(it.Meta), &meta)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var comments []*sources.Comment
	switch meta["type"] {
	case "hn":
		id, _ := meta["hn_id"].(string)
		comments, err = sources.HNComments(ctx, s.SrcEnv, id)
	case "mail":
		tid, _ := meta["tid"].(string)
		host, _ := meta["host"].(string)
		comments, err = sources.ApacheThread(ctx, s.SrcEnv, host, tid)
	default:
		jsonError(w, http.StatusBadRequest, "this item has no discussion")
		return
	}
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]any{"comments": comments, "url": it.CommentsURL})
}

func (s *Server) apiMarkAllRead(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		View      string `json:"view"`
		FeedID    int64  `json:"feed_id"`
		FolderID  int64  `json:"folder_id"`
		Search    string `json:"q"`
		OlderThan int64  `json:"older_than"` // seconds ago
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	q := store.Query{UserID: u.ID, View: body.View, FeedID: body.FeedID, FolderID: body.FolderID, Search: body.Search}
	var cutoff int64
	if body.OlderThan > 0 {
		cutoff = time.Now().Unix() - body.OlderThan
	}
	n, err := s.Store.MarkAllRead(r.Context(), q, cutoff)
	if err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "marked": n, "counts": s.Store.Counts(r.Context(), u.ID)})
}

func (s *Server) apiDiscover(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		Input string `json:"input"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cands, err := sources.Discover(ctx, s.SrcEnv, body.Input)
	if err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"candidates": cands})
}

type createFeedReq struct {
	Kind        string          `json:"kind"`
	URL         string          `json:"url"`
	Config      json.RawMessage `json:"config"`
	Title       string          `json:"title"`
	FolderID    *int64          `json:"folder_id"`
	FullContent bool            `json:"full_content"`
}

func (s *Server) apiCreateFeed(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req createFeedReq
	if err := decode(r, &req); err != nil {
		apiErr(w, err)
		return
	}
	f, err := s.createFeed(r.Context(), u, req)
	if err != nil {
		apiErr(w, err)
		return
	}
	// Fetch synchronously so the user immediately sees entries (bounded time).
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	n, ferr := s.Fetcher.Refresh(ctx, f)
	f, _ = s.Store.FeedByID(r.Context(), u.ID, f.ID)
	resp := map[string]any{"feed": f, "added": n}
	if ferr != nil {
		resp["warning"] = ferr.Error()
	}
	writeJSON(w, resp)
}

// configString normalises a JSON config that may arrive as an object or a string.
func configString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "{}"
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s == "" {
			return "{}"
		}
		return s
	}
	return string(raw)
}

func (s *Server) createFeed(ctx context.Context, u *store.User, req createFeedReq) (*store.Feed, error) {
	cfg := configString(req.Config)
	f := &store.Feed{UserID: u.ID, FolderID: req.FolderID, Kind: req.Kind, URL: strings.TrimSpace(req.URL), Config: cfg,
		CustomTitle: strings.TrimSpace(req.Title), FullContent: req.FullContent, IncludeInDigest: true}
	switch req.Kind {
	case sources.KindRSS:
		if !strings.HasPrefix(f.URL, "http://") && !strings.HasPrefix(f.URL, "https://") {
			return nil, errors.New("feed URL must start with http:// or https://")
		}
	case sources.KindGitHub:
		c, err := sources.ParseGitHubConfig(cfg)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(c)
		f.Config = string(b)
		f.URL = "github:" + c.Owner + "/" + c.Repo
		f.FullContent = false
	case sources.KindHackerNews:
		c := sources.ParseHNConfig(cfg)
		b, _ := json.Marshal(c)
		f.Config = string(b)
		f.URL = "hn:" + c.List
		if c.Query != "" {
			f.URL += ":" + c.Query
		}
		if c.MinPoints > 0 {
			f.URL += ":" + strconv.Itoa(c.MinPoints)
		}
	case sources.KindArxiv:
		c, err := sources.ParseArxivConfig(cfg)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(c)
		f.Config = string(b)
		f.URL = sources.ArxivCandidate(c).URL
		f.FullContent = false
	case sources.KindApache:
		var c sources.ApacheConfig
		if err := json.Unmarshal([]byte(cfg), &c); err != nil || c.List == "" || c.Domain == "" {
			if pc, ok := sources.ParseApacheList(f.URL); ok {
				c = pc
			} else {
				return nil, errors.New("enter a list address like dev@kafka.apache.org")
			}
		}
		b, _ := json.Marshal(c)
		f.Config = string(b)
		f.URL = "apache:" + c.Address()
		f.FullContent = false
	default:
		return nil, errors.New("unknown subscription type")
	}
	if f.CustomTitle != "" {
		f.Title = f.CustomTitle
		f.CustomTitle = ""
	}
	return s.Store.CreateFeed(ctx, f)
}

func (s *Server) apiUpdateFeed(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body map[string]json.RawMessage
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	var p store.FeedPatch
	if raw, ok := body["folder_id"]; ok {
		var fid *int64
		json.Unmarshal(raw, &fid)
		if fid != nil && *fid == 0 {
			fid = nil
		}
		p.FolderID = &fid
	}
	str := func(k string) *string {
		if raw, ok := body[k]; ok {
			var v string
			if json.Unmarshal(raw, &v) == nil {
				return &v
			}
		}
		return nil
	}
	boolean := func(k string) *bool {
		if raw, ok := body[k]; ok {
			var v bool
			if json.Unmarshal(raw, &v) == nil {
				return &v
			}
		}
		return nil
	}
	p.CustomTitle = str("custom_title")
	p.URL = str("url")
	p.FilterExclude = str("filter_exclude")
	p.FullContent = boolean("full_content")
	p.IncludeInDigest = boolean("include_in_digest")
	p.Paused = boolean("paused")
	if raw, ok := body["config"]; ok {
		c := configString(raw)
		p.Config = &c
	}
	if p.FilterExclude != nil && *p.FilterExclude != "" {
		if _, err := compileFilter(*p.FilterExclude); err != nil {
			jsonError(w, 400, "invalid filter: "+err.Error())
			return
		}
	}
	id := pathID(r)
	before, err := s.Store.FeedByID(r.Context(), u.ID, id)
	if err != nil {
		apiErr(w, err)
		return
	}
	if before.Kind != sources.KindRSS {
		p.URL = nil // derived from config
	}
	if err := s.Store.UpdateFeed(r.Context(), u.ID, id, p); err != nil {
		apiErr(w, err)
		return
	}
	if p.FullContent != nil && *p.FullContent && !before.FullContent {
		s.Fetcher.QueueBackfill(context.Background(), id)
	}
	if p.Config != nil || p.URL != nil {
		s.Fetcher.Wake()
	}
	f, _ := s.Store.FeedByID(r.Context(), u.ID, id)
	writeJSON(w, map[string]any{"feed": f})
}

func (s *Server) apiDeleteFeed(w http.ResponseWriter, r *http.Request, u *store.User) {
	if err := s.Store.DeleteFeed(r.Context(), u.ID, pathID(r)); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "counts": s.Store.Counts(r.Context(), u.ID)})
}

func (s *Server) apiRefreshFeed(w http.ResponseWriter, r *http.Request, u *store.User) {
	f, err := s.Store.FeedByID(r.Context(), u.ID, pathID(r))
	if err != nil {
		apiErr(w, err)
		return
	}
	f.ETag, f.LastModified = "", ""
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	n, ferr := s.Fetcher.Refresh(ctx, f)
	f, _ = s.Store.FeedByID(r.Context(), u.ID, f.ID)
	resp := map[string]any{"feed": f, "added": n}
	if ferr != nil {
		resp["error"] = ferr.Error()
	}
	writeJSON(w, resp)
}

func (s *Server) apiRefreshAll(w http.ResponseWriter, r *http.Request, u *store.User) {
	if err := s.Store.ScheduleNow(r.Context(), u.ID); err != nil {
		apiErr(w, err)
		return
	}
	s.Fetcher.Wake()
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) apiCreateFolder(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		Name     string `json:"name"`
		ParentID *int64 `json:"parent_id"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	if body.ParentID != nil && *body.ParentID == 0 {
		body.ParentID = nil
	}
	f, err := s.Store.CreateFolder(r.Context(), u.ID, body.Name, body.ParentID)
	if err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"folder": f})
}

func (s *Server) apiUpdateFolder(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body map[string]json.RawMessage
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	var p store.FolderPatch
	if raw, ok := body["name"]; ok {
		var v string
		json.Unmarshal(raw, &v)
		p.Name = &v
	}
	if raw, ok := body["parent_id"]; ok {
		var pid *int64
		json.Unmarshal(raw, &pid)
		if pid != nil && *pid == 0 {
			pid = nil
		}
		p.ParentID = &pid
	}
	if raw, ok := body["collapsed"]; ok {
		var v bool
		json.Unmarshal(raw, &v)
		p.Collapsed = &v
	}
	if err := s.Store.UpdateFolder(r.Context(), u.ID, pathID(r), p); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) apiDeleteFolder(w http.ResponseWriter, r *http.Request, u *store.User) {
	del := r.URL.Query().Get("delete_feeds") == "1"
	if err := s.Store.DeleteFolder(r.Context(), u.ID, pathID(r), del); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// apiOrder persists drag-and-drop ordering of folders and feeds.
func (s *Server) apiOrder(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		Folders []int64 `json:"folders"`
		Feeds   []int64 `json:"feeds"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	for i, id := range body.Folders {
		pos := i
		s.Store.UpdateFolder(r.Context(), u.ID, id, store.FolderPatch{Position: &pos})
	}
	for i, id := range body.Feeds {
		pos := i
		s.Store.UpdateFeed(r.Context(), u.ID, id, store.FeedPatch{Position: &pos})
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) apiPrefs(w http.ResponseWriter, r *http.Request, u *store.User) {
	p := u.Prefs
	if err := decode(r, &p); err != nil {
		apiErr(w, err)
		return
	}
	if p.FontSize < 12 || p.FontSize > 30 {
		p.FontSize = 18
	}
	p.SwipeLeft = swipeAction(p.SwipeLeft, "later")
	p.SwipeRight = swipeAction(p.SwipeRight, "archive")
	if err := s.Store.UpdatePrefs(r.Context(), u.ID, p); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"prefs": p})
}

// apiOffline returns the articles a device should keep for offline reading:
// everything in Read later, recent starred items and the newest unread ones.
// The client lists what it already has ("have": [[id, hasFullArticle], …]);
// those come back as flags only unless a full article has appeared since.
// Teaser-only articles are queued for extraction so a later sync can carry
// the whole text.
func (s *Server) apiOffline(w http.ResponseWriter, r *http.Request, u *store.User) {
	var body struct {
		Limit int        `json:"limit"`
		Have  [][2]int64 `json:"have"`
	}
	if err := decode(r, &body); err != nil {
		apiErr(w, err)
		return
	}
	if body.Limit < 0 || body.Limit > 1000 {
		body.Limit = 1000
	}
	have := make(map[int64]bool, len(body.Have))
	for _, h := range body.Have {
		have[h[0]] = h[1] == 1
	}
	ctx := r.Context()
	var ids []int64
	seen := map[int64]bool{}
	add := func(q store.Query, max int) {
		q.UserID = u.ID
		for len(ids) < 2000 && max > 0 {
			q.Limit = min(max, 200)
			list, err := s.Store.ListItems(ctx, q)
			if err != nil || len(list) == 0 {
				return
			}
			for _, it := range list {
				if !seen[it.ID] {
					seen[it.ID] = true
					ids = append(ids, it.ID)
				}
			}
			max -= len(list)
			if len(list) < q.Limit {
				return
			}
			last := list[len(list)-1]
			q.Before, q.BeforeID = last.PublishedAt, last.ID
		}
	}
	if body.Limit > 0 {
		add(store.Query{View: "later"}, 500)
		add(store.Query{View: "starred"}, 100)
		add(store.Query{View: "unread"}, body.Limit)
	}
	out := make([]any, 0, len(ids))
	var extract []int64
	for _, id := range ids {
		it, err := s.Store.GetItem(ctx, u.ID, id)
		if err != nil {
			continue
		}
		if full, ok := have[id]; ok && (full || it.FullContent == "") {
			out = append(out, map[string]any{"id": it.ID, "read": it.Read, "starred": it.Starred, "later": it.Later, "archived": it.Archived, "slim": true})
		} else {
			out = append(out, it)
		}
		if it.FullContent == "" && it.ExtractError == "" && it.URL != "" && it.URL != it.CommentsURL && len(extract) < 40 &&
			len(sanitize.Text(it.Content)) < 600 && offlineExtractable(it.Meta) {
			extract = append(extract, it.ID)
		}
	}
	if len(extract) > 0 {
		s.Fetcher.QueueExtract(extract)
	}
	writeJSON(w, map[string]any{"items": out})
}

// offlineExtractable mirrors the reader's rule for which kinds of item have
// an article worth downloading (not PRs, mailing-list threads, papers, …).
func offlineExtractable(meta string) bool {
	var m struct {
		Type string `json:"type"`
	}
	json.Unmarshal([]byte(meta), &m)
	switch m.Type {
	case "pr", "release", "issue", "commit", "mail", "paper", "saved":
		return false
	}
	return true
}
