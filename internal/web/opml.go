package web

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/vimarsh244/rss-feed-reader/internal/sources"
	"github.com/vimarsh244/rss-feed-reader/internal/store"
)

type opmlDoc struct {
	XMLName xml.Name    `xml:"opml"`
	Version string      `xml:"version,attr"`
	Head    opmlHead    `xml:"head"`
	Body    []*opmlNode `xml:"body>outline"`
}

type opmlHead struct {
	Title       string `xml:"title"`
	DateCreated string `xml:"dateCreated,omitempty"`
}

type opmlNode struct {
	Text     string      `xml:"text,attr"`
	Title    string      `xml:"title,attr,omitempty"`
	Type     string      `xml:"type,attr,omitempty"`
	XMLURL   string      `xml:"xmlUrl,attr,omitempty"`
	HTMLURL  string      `xml:"htmlUrl,attr,omitempty"`
	Kind     string      `xml:"feedreaderKind,attr,omitempty"`
	Config   string      `xml:"feedreaderConfig,attr,omitempty"`
	Children []*opmlNode `xml:"outline"`
}

func (s *Server) exportOPML(w http.ResponseWriter, r *http.Request, u *store.User, csrf string) {
	ctx := r.Context()
	folders, _ := s.Store.ListFolders(ctx, u.ID)
	feeds, _ := s.Store.ListFeeds(ctx, u.ID)
	nodes := map[int64]*opmlNode{}
	for _, f := range folders {
		nodes[f.ID] = &opmlNode{Text: f.Name, Title: f.Name}
	}
	doc := opmlDoc{Version: "2.0", Head: opmlHead{Title: s.Settings.SiteName() + " subscriptions", DateCreated: time.Now().Format(time.RFC1123Z)}}
	for _, f := range folders {
		n := nodes[f.ID]
		if f.ParentID != nil && nodes[*f.ParentID] != nil {
			nodes[*f.ParentID].Children = append(nodes[*f.ParentID].Children, n)
		} else {
			doc.Body = append(doc.Body, n)
		}
	}
	for _, f := range feeds {
		if f.Kind == sources.KindSaved {
			continue
		}
		n := &opmlNode{Text: f.DisplayTitle(), Title: f.DisplayTitle(), Type: "rss", HTMLURL: f.SiteURL}
		if f.Kind == sources.KindRSS {
			n.XMLURL = f.URL
		} else {
			// Non-RSS sources keep their configuration so they can be re-imported here.
			n.Kind, n.Config = f.Kind, f.Config
			n.Type = "feedreader"
			if f.Kind == sources.KindGitHub {
				n.XMLURL = "https://github.com/" + strings.TrimPrefix(f.URL, "github:") + "/releases.atom"
			}
		}
		if f.FolderID != nil && nodes[*f.FolderID] != nil {
			nodes[*f.FolderID].Children = append(nodes[*f.FolderID].Children, n)
		} else {
			doc.Body = append(doc.Body, n)
		}
	}
	w.Header().Set("Content-Type", "text/x-opml; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="subscriptions-%s.opml"`, time.Now().Format("2006-01-02")))
	w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	enc.Encode(doc)
}

func (s *Server) importOPML(ctx context.Context, u *store.User, rd io.Reader) (int, error) {
	var doc opmlDoc
	dec := xml.NewDecoder(io.LimitReader(rd, 10<<20))
	dec.Strict = false
	if err := dec.Decode(&doc); err != nil {
		return 0, errors.New("that file isn't valid OPML")
	}
	count := 0
	var walk func(nodes []*opmlNode, path string)
	walk = func(nodes []*opmlNode, path string) {
		for _, n := range nodes {
			name := strings.TrimSpace(n.Title)
			if name == "" {
				name = strings.TrimSpace(n.Text)
			}
			if n.XMLURL == "" && n.Kind == "" {
				p := name
				if path != "" {
					p = path + "/" + name
				}
				walk(n.Children, p)
				continue
			}
			var folderID *int64
			if path != "" {
				folderID, _ = s.Store.FindOrCreateFolderPath(ctx, u.ID, path)
			}
			req := createFeedReq{Kind: sources.KindRSS, URL: n.XMLURL, FolderID: folderID}
			if n.Kind != "" && n.Kind != sources.KindRSS {
				req.Kind = n.Kind
				req.Config = []byte(fmt.Sprintf("%q", n.Config))
			}
			f, err := s.createFeed(ctx, u, req)
			if err != nil {
				continue
			}
			if name != "" && f.Title == "" {
				s.Store.DB.ExecContext(ctx, `UPDATE feeds SET title = ? WHERE id = ?`, name, f.ID)
			}
			count++
		}
	}
	walk(doc.Body, "")
	return count, nil
}

func (s *Server) apiImportOPML(w http.ResponseWriter, r *http.Request, u *store.User) {
	file, _, err := r.FormFile("opml")
	if err != nil {
		jsonError(w, 400, "upload an OPML file in the 'opml' field")
		return
	}
	defer file.Close()
	n, err := s.importOPML(r.Context(), u, file)
	if err != nil {
		apiErr(w, err)
		return
	}
	s.Fetcher.Wake()
	writeJSON(w, map[string]any{"imported": n})
}
