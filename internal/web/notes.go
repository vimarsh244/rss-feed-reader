package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

// Highlights and comments on an article, by its owner and (through a share
// link) by anyone they send the link to. Comment text is stored and sent
// as plain text; the browser formats it without ever parsing it as HTML.

const (
	maxNoteBody    = 10000
	maxNoteQuote   = 5000
	maxNoteContext = 64
	maxGuestName   = 60
	maxNotesItem   = 2000
)

var noteColors = map[string]bool{"yellow": true, "green": true, "blue": true, "pink": true, "purple": true}

type noteInput struct {
	ParentID int64  `json:"parent_id"`
	Quote    string `json:"quote"`
	Prefix   string `json:"prefix"`
	Suffix   string `json:"suffix"`
	Pos      int    `json:"pos"`
	Color    string `json:"color"`
	Body     string `json:"body"`
	Name     string `json:"name"`
}

// cleanText drops control characters (keeping line breaks and tabs when
// multiline) and invalid UTF-8, and trims.
func cleanText(s string, multiline bool) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if (r == '\n' || r == '\t') && multiline {
			return r
		}
		if r == '\r' {
			return -1
		}
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			if multiline {
				return -1
			}
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func (in *noteInput) toNote() (*store.Note, error) {
	n := &store.Note{
		ParentID: in.ParentID,
		Quote:    strings.Join(strings.Fields(cleanText(in.Quote, false)), " "),
		Prefix:   clip(strings.ToValidUTF8(in.Prefix, ""), maxNoteContext),
		Suffix:   clip(strings.ToValidUTF8(in.Suffix, ""), maxNoteContext),
		Pos:      in.Pos,
		Body:     cleanText(in.Body, true),
	}
	if utf8.RuneCountInString(n.Body) > maxNoteBody {
		return nil, errors.New("comment is too long")
	}
	if utf8.RuneCountInString(n.Quote) > maxNoteQuote {
		return nil, errors.New("highlight is too long")
	}
	if n.Pos < -1 {
		n.Pos = -1
	}
	if n.ParentID != 0 && n.Body == "" {
		return nil, errors.New("reply is empty")
	}
	if n.ParentID == 0 && n.Quote == "" && n.Body == "" {
		return nil, errors.New("comment is empty")
	}
	if n.Quote != "" {
		n.Color = in.Color
		if !noteColors[n.Color] {
			n.Color = "yellow"
		}
	} else {
		n.Prefix, n.Suffix, n.Pos = "", "", -1
	}
	return n, nil
}

// viewer is who is reading notes: the article's owner (signed in) or a
// guest, known only by the key their browser made up.
type viewer struct {
	userID   int64
	guestKey string
	owner    bool
}

func (v viewer) mine(n *store.Note) bool {
	if v.userID != 0 {
		return n.UserID == v.userID
	}
	return n.UserID == 0 && v.guestKey != "" && n.GuestKey == v.guestKey
}

func (v viewer) present(ns []*store.Note) []*store.Note {
	for _, n := range ns {
		n.Mine = v.mine(n)
	}
	return ns
}

func guestKey(r *http.Request) string {
	k := r.Header.Get("X-Guest-Key")
	if len(k) < 16 || len(k) > 128 {
		return ""
	}
	h := sha256.Sum256([]byte("guest:" + k))
	return hex.EncodeToString(h[:])
}

func noteID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("nid"), 10, 64)
	return id
}

// ---- owner API (signed in) ----

func (s *Server) apiNotes(w http.ResponseWriter, r *http.Request, u *store.User) {
	it, err := s.Store.GetItem(r.Context(), u.ID, pathID(r))
	if err != nil {
		apiErr(w, err)
		return
	}
	notes, err := s.Store.ListNotes(r.Context(), it.ID)
	if err != nil {
		apiErr(w, err)
		return
	}
	var share any
	if sh, err := s.Store.ShareForItem(r.Context(), u.ID, it.ID); err == nil {
		share = sh
	}
	writeJSON(w, map[string]any{"notes": viewer{userID: u.ID, owner: true}.present(notes), "share": share})
}

func (s *Server) apiAddNote(w http.ResponseWriter, r *http.Request, u *store.User) {
	it, err := s.Store.GetItem(r.Context(), u.ID, pathID(r))
	if err != nil {
		apiErr(w, err)
		return
	}
	var in noteInput
	if err := decode(r, &in); err != nil {
		apiErr(w, err)
		return
	}
	s.addNote(w, r, it.ID, u.ID, viewer{userID: u.ID, owner: true}, in)
}

func (s *Server) addNote(w http.ResponseWriter, r *http.Request, itemID, ownerID int64, v viewer, in noteInput) {
	n, err := in.toNote()
	if err != nil {
		apiErr(w, err)
		return
	}
	if s.Store.CountNotes(r.Context(), itemID) >= maxNotesItem {
		jsonError(w, http.StatusTooManyRequests, "this article has too many comments")
		return
	}
	n.ItemID, n.OwnerID, n.UserID = itemID, ownerID, v.userID
	if v.userID == 0 {
		n.GuestKey = v.guestKey
		n.GuestName = clip(cleanText(in.Name, false), maxGuestName)
		if n.GuestName == "" {
			jsonError(w, http.StatusBadRequest, "add your name to comment")
			return
		}
		if n.Body == "" {
			jsonError(w, http.StatusBadRequest, "comment is empty")
			return
		}
	}
	if err := s.Store.AddNote(r.Context(), n); err != nil {
		apiErr(w, err)
		return
	}
	n, err = s.Store.GetNote(r.Context(), n.ID)
	if err != nil {
		apiErr(w, err)
		return
	}
	n.Mine = true
	writeJSON(w, n)
}

// ownNote loads a note on one of u's articles.
func (s *Server) ownNote(r *http.Request, u *store.User) (*store.Note, error) {
	n, err := s.Store.GetNote(r.Context(), noteID(r))
	if err != nil {
		return nil, err
	}
	if n.OwnerID != u.ID {
		return nil, store.ErrNotFound
	}
	return n, nil
}

func (s *Server) apiEditNote(w http.ResponseWriter, r *http.Request, u *store.User) {
	n, err := s.ownNote(r, u)
	if err != nil {
		apiErr(w, err)
		return
	}
	s.editNote(w, r, n, viewer{userID: u.ID, owner: true})
}

func (s *Server) editNote(w http.ResponseWriter, r *http.Request, n *store.Note, v viewer) {
	if !v.mine(n) {
		jsonError(w, http.StatusForbidden, "you can only edit your own comments")
		return
	}
	var in struct {
		Body  *string `json:"body"`
		Color *string `json:"color"`
	}
	if err := decode(r, &in); err != nil {
		apiErr(w, err)
		return
	}
	body, color := n.Body, n.Color
	if in.Body != nil {
		body = cleanText(*in.Body, true)
		if utf8.RuneCountInString(body) > maxNoteBody {
			jsonError(w, http.StatusBadRequest, "comment is too long")
			return
		}
	}
	if in.Color != nil && n.Quote != "" && noteColors[*in.Color] {
		color = *in.Color
	}
	if body == "" && (n.ParentID != 0 || n.Quote == "" || v.userID == 0) {
		jsonError(w, http.StatusBadRequest, "comment is empty")
		return
	}
	if err := s.Store.UpdateNote(r.Context(), n.ID, body, color); err != nil {
		apiErr(w, err)
		return
	}
	n, err := s.Store.GetNote(r.Context(), n.ID)
	if err != nil {
		apiErr(w, err)
		return
	}
	n.Mine = true
	writeJSON(w, n)
}

func (s *Server) apiDeleteNote(w http.ResponseWriter, r *http.Request, u *store.User) {
	n, err := s.ownNote(r, u)
	if err != nil {
		apiErr(w, err)
		return
	}
	// The article's owner can remove anyone's comment on it.
	if err := s.Store.DeleteNote(r.Context(), n.ID); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) apiShare(w http.ResponseWriter, r *http.Request, u *store.User) {
	var in struct {
		AllowComments bool `json:"allow_comments"`
		NewLink       bool `json:"new_link"`
	}
	if err := decode(r, &in); err != nil {
		apiErr(w, err)
		return
	}
	if _, err := s.Store.GetItem(r.Context(), u.ID, pathID(r)); err != nil {
		apiErr(w, err)
		return
	}
	sh, err := s.Store.ShareItem(r.Context(), u.ID, pathID(r), in.AllowComments, in.NewLink)
	if err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"share": sh, "counts": s.Store.Counts(r.Context(), u.ID)})
}

func (s *Server) apiUnshare(w http.ResponseWriter, r *http.Request, u *store.User) {
	if err := s.Store.Unshare(r.Context(), u.ID, pathID(r)); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "counts": s.Store.Counts(r.Context(), u.ID)})
}

// ---- shared article (public, by link) ----

// shareFor resolves the link and who is looking: the owner if they're
// signed in, otherwise a guest.
func (s *Server) shareFor(r *http.Request) (*store.Share, *store.Item, viewer, error) {
	sh, err := s.Store.ShareByToken(r.Context(), r.PathValue("token"))
	if err != nil {
		return nil, nil, viewer{}, err
	}
	it, err := s.Store.GetItem(r.Context(), sh.UserID, sh.ItemID)
	if err != nil {
		return nil, nil, viewer{}, err
	}
	v := viewer{guestKey: guestKey(r)}
	if u, _ := s.currentUser(r); u != nil && u.ID == sh.UserID {
		v = viewer{userID: u.ID, owner: true}
	}
	return sh, it, v, nil
}

func (s *Server) sharePage(w http.ResponseWriter, r *http.Request) {
	sh, it, v, err := s.shareFor(r)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex")
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "share.html", map[string]any{"Missing": true})
		return
	}
	owner, err := s.Store.UserByID(r.Context(), sh.UserID)
	if err != nil {
		apiErr(w, err)
		return
	}
	var meta struct {
		Type string `json:"type"`
	}
	json.Unmarshal([]byte(it.Meta), &meta)
	body, full := it.FullContent, true
	if body == "" {
		body, full = it.Content, false
	}
	viewerName := ""
	if u, _ := s.currentUser(r); u != nil {
		viewerName = u.Username
	}
	base := s.Settings.BaseURL()
	image := it.ImageURL
	if !strings.HasPrefix(image, "https://") && !strings.HasPrefix(image, "http://") {
		image = ""
	}
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	s.render(w, "share.html", map[string]any{
		"Item":       it,
		"HTML":       template.HTML(sanitize.HTML(body, it.URL)),
		"Host":       hostOf(it.URL),
		"Owner":      owner.Username,
		"Token":      sh.Token,
		"Allow":      sh.AllowComments,
		"IsOwner":    v.owner,
		"ViewerName": viewerName,
		"Paper":      meta.Type == "paper",
		"TextMath":   meta.Type == "paper" && !full,
		"Excerpt":    sanitize.Truncate(it.Summary, 200),
		"Image":      image,
		"ShareURL":   base + "/s/" + sh.Token,
	})
}

func hostOf(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	return strings.TrimPrefix(u, "www.")
}

// publicAPI wraps the share-link API: same-origin scripts only for changes.
func (s *Server) publicAPI(h func(http.ResponseWriter, *http.Request, *store.Share, *store.Item, viewer)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Header.Get("X-Requested-With") != "feedreader" {
			jsonError(w, http.StatusForbidden, "missing X-Requested-With header")
			return
		}
		sh, it, v, err := s.shareFor(r)
		if err != nil {
			jsonError(w, http.StatusNotFound, "this link doesn't work any more")
			return
		}
		if r.Method != http.MethodGet && !v.owner {
			if !sh.AllowComments {
				jsonError(w, http.StatusForbidden, "comments are turned off for this link")
				return
			}
			if v.guestKey == "" {
				jsonError(w, http.StatusBadRequest, "missing guest key")
				return
			}
			if !s.guestLimiter.Allow(clientIP(r)) {
				jsonError(w, http.StatusTooManyRequests, "too many comments, try again in a few minutes")
				return
			}
		}
		h(w, r, sh, it, v)
	}
}

func (s *Server) publicNotes(w http.ResponseWriter, r *http.Request, sh *store.Share, it *store.Item, v viewer) {
	notes, err := s.Store.ListNotes(r.Context(), it.ID)
	if err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"notes": v.present(notes), "allow_comments": sh.AllowComments})
}

func (s *Server) publicAddNote(w http.ResponseWriter, r *http.Request, sh *store.Share, it *store.Item, v viewer) {
	var in noteInput
	if err := decode(r, &in); err != nil {
		apiErr(w, err)
		return
	}
	s.addNote(w, r, it.ID, sh.UserID, v, in)
}

func (s *Server) publicNote(r *http.Request, it *store.Item) (*store.Note, error) {
	n, err := s.Store.GetNote(r.Context(), noteID(r))
	if err != nil {
		return nil, err
	}
	if n.ItemID != it.ID {
		return nil, store.ErrNotFound
	}
	return n, nil
}

func (s *Server) publicEditNote(w http.ResponseWriter, r *http.Request, sh *store.Share, it *store.Item, v viewer) {
	n, err := s.publicNote(r, it)
	if err != nil {
		apiErr(w, err)
		return
	}
	s.editNote(w, r, n, v)
}

func (s *Server) publicDeleteNote(w http.ResponseWriter, r *http.Request, sh *store.Share, it *store.Item, v viewer) {
	n, err := s.publicNote(r, it)
	if err != nil {
		apiErr(w, err)
		return
	}
	if !v.owner && !v.mine(n) {
		jsonError(w, http.StatusForbidden, "you can only delete your own comments")
		return
	}
	if err := s.Store.DeleteNote(r.Context(), n.ID); err != nil {
		apiErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}
