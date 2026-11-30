package extract

import (
	"encoding/base64"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
)

// Vector figures in arXiv papers come two ways, and neither survives HTML
// sanitizing as is: plots saved as .svg files are embedded with <object>,
// and diagrams drawn in LaTeX (TikZ) are inline <svg>. Both become plain
// images. An SVG shown through <img> is inert: it can't run scripts or load
// anything, so it's safe to keep whatever the paper drew.

// objectFigures turns <object data="figure.svg"> into <img src="figure.svg">.
func objectFigures(art *goquery.Selection) {
	art.Find("object[data]").Each(func(_ int, o *goquery.Selection) {
		data, _ := o.Attr("data")
		typ, _ := o.Attr("type")
		l := strings.ToLower(data)
		if !strings.HasPrefix(typ, "image/") && !strings.HasSuffix(l, ".svg") && !strings.HasSuffix(l, ".png") && !strings.HasSuffix(l, ".jpg") {
			return
		}
		img := &html.Node{Type: html.ElementNode, Data: "img", Attr: []html.Attribute{{Key: "src", Val: data}, {Key: "alt", Val: "Figure"}, {Key: "class", Val: "vec"}}}
		if id, ok := o.Attr("id"); ok {
			img.Attr = append(img.Attr, html.Attribute{Key: "id", Val: id})
		}
		n := o.Nodes[0]
		n.Parent.InsertBefore(img, n)
		n.Parent.RemoveChild(n)
	})
}

// inlineSVGFigures turns each top-level inline <svg> into an <img> holding
// the drawing as a data: URL, except LaTeX text boxes (tcolorbox and the
// like): LaTeXML draws those as an SVG frame around a block of HTML. Their
// text stays text, in a plain box, so it can be read, selected, highlighted
// and typeset like the rest of the paper.
func inlineSVGFigures(art *goquery.Selection, base *url.URL, fetch FetchImage) {
	budget := 30 // pictures fetched per paper
	art.Find("svg").Each(func(_ int, s *goquery.Selection) {
		if s.ParentsFiltered("svg").Length() > 0 {
			return
		}
		n := s.Nodes[0]
		// (Selectors lower-case tag names, and foreignObject isn't.)
		fos := s.FindMatcher(goquery.Single("*")).Slice(0, 0)
		s.Find("*").Each(func(_ int, e *goquery.Selection) {
			if strings.EqualFold(goquery.NodeName(e), "foreignObject") {
				fos = fos.AddSelection(e)
			}
		})
		// A text box is a frame around a few blocks of text, at least one of
		// them long; a diagram has many short labels.
		longest := 0
		fos.Each(func(_ int, fo *goquery.Selection) { longest = max(longest, len(strings.TrimSpace(fo.Text()))) })
		if fos.Length() > 0 && fos.Length() <= 4 && longest >= 160 {
			box := &html.Node{Type: html.ElementNode, Data: "div", Attr: []html.Attribute{{Key: "class", Val: "tbox"}}}
			fos.Each(func(_ int, fo *goquery.Selection) {
				for c := fo.Nodes[0].FirstChild; c != nil; {
					next := c.NextSibling
					fo.Nodes[0].RemoveChild(c)
					box.AppendChild(c)
					c = next
				}
			})
			blockify(goquery.NewDocumentFromNode(box).Selection)
			// The box sits in LaTeX's inline wrappers; put it where a block goes.
			anchor := n
			for p := n.Parent; p != nil && p.Type == html.ElementNode && (p.Data == "span" || p.Data == "div") && hasLtxInline(p); p = p.Parent {
				anchor = p
			}
			anchor.Parent.InsertBefore(box, anchor)
			anchor.Parent.RemoveChild(anchor)
			return
		}
		// Pictures inside a drawing (a logo, a thumbnail) can't load from an
		// image, so they travel inside it; ones that can't are left out
		// rather than shown broken.
		var pics []*html.Node
		var walk func(*html.Node)
		walk = func(c *html.Node) {
			if c.Type == html.ElementNode && (c.Data == "img" || c.Data == "image") {
				pics = append(pics, c)
			}
			for k := c.FirstChild; k != nil; k = k.NextSibling {
				walk(k)
			}
		}
		walk(n)
		for _, p := range pics {
			src := ""
			for _, a := range p.Attr {
				if a.Key == "src" || a.Key == "href" {
					src = a.Val
				}
			}
			var data string
			if u, err := base.Parse(src); err == nil && src != "" && !strings.HasPrefix(src, "data:") && fetch != nil && budget > 0 {
				budget--
				if b, typ, ok := fetch(u.String()); ok {
					data = "data:" + typ + ";base64," + base64.StdEncoding.EncodeToString(b)
				}
			}
			if data == "" {
				p.Parent.RemoveChild(p)
				continue
			}
			var attrs []html.Attribute
			for _, a := range p.Attr {
				if a.Key != "src" && a.Key != "href" && a.Key != "alt" {
					attrs = append(attrs, a)
				}
			}
			if p.Data == "img" {
				attrs = append(attrs, html.Attribute{Key: "src", Val: data})
			} else {
				attrs = append(attrs, html.Attribute{Key: "href", Val: data}, html.Attribute{Namespace: "xlink", Key: "href", Val: data})
			}
			p.Attr = attrs
		}
		var b strings.Builder
		writeXML(&b, n, true)
		src := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(b.String()))
		if !sanitize.DataImage(src) {
			s.Remove()
			return
		}
		cls := "vec"
		if len(src) < 2000 && fos.Length() == 0 {
			cls = "swatch" // a colour key or symbol in running text or a table
		}
		img := &html.Node{Type: html.ElementNode, Data: "img", Attr: []html.Attribute{{Key: "src", Val: src}, {Key: "alt", Val: "Diagram"}, {Key: "class", Val: cls}}}
		n.Parent.InsertBefore(img, n)
		n.Parent.RemoveChild(n)
	})
}

// FetchImage downloads a small picture used inside a paper's drawing,
// returning its bytes and image type.
type FetchImage func(url string) (data []byte, mediaType string, ok bool)

// blockify restores the structure LaTeXML writes as spans inside an SVG
// (paragraphs, lists, tables), which would otherwise run together.
func blockify(box *goquery.Selection) {
	box.Find("span.ltx_tag_item").Each(func(_ int, t *goquery.Selection) {
		if t.ParentsFiltered(".ltx_enumerate").Length() > 0 {
			h, _ := t.Html()
			t.ReplaceWithHtml(`<b>` + strings.TrimSpace(h) + `</b> `)
		} else {
			t.Remove()
		}
	})
	for _, m := range []struct{ sel, tag string }{
		{"span.ltx_itemize", "ul"}, {"span.ltx_enumerate", "ol"}, {"span.ltx_item", "li"},
		{"span.ltx_tabular", "table"}, {"span.ltx_thead", "thead"}, {"span.ltx_tbody", "tbody"}, {"span.ltx_tr", "tr"},
		{"span.ltx_td.ltx_th", "th"}, {"span.ltx_td", "td"},
		{"span.ltx_p", "p"}, {"span.ltx_para", "div"}, {"span.ltx_minipage", "div"}, {"span.ltx_block", "div"},
		{"span.ltx_foreignobject_container", "div"}, {"span.ltx_foreignobject_content", "div"},
	} {
		box.Find(m.sel).Each(func(_ int, e *goquery.Selection) {
			n := e.Nodes[0]
			n.Data, n.DataAtom = m.tag, atomOf(m.tag)
		})
	}
	box.Find("ol").SetAttr("class", "plain")
}

func atomOf(tag string) atom.Atom { return atom.Lookup([]byte(tag)) }

// hasLtxInline reports whether a LaTeXML wrapper only exists to place or
// scale its content inline.
func hasLtxInline(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Key == "class" && (strings.Contains(a.Val, "ltx_inline-block") || strings.Contains(a.Val, "ltx_transformed")) {
			return true
		}
	}
	for _, a := range n.Attr {
		if a.Key == "class" {
			return false
		}
	}
	return n.Data == "span" // a bare span around the picture
}

var xmlEsc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

const (
	nsSVG   = "http://www.w3.org/2000/svg"
	nsHTML  = "http://www.w3.org/1999/xhtml"
	nsMath  = "http://www.w3.org/1998/Math/MathML"
	nsXLink = "http://www.w3.org/1999/xlink"
)

// writeXML serializes an HTML-parsed SVG subtree as well-formed XML with the
// namespaces a standalone SVG file needs (HTML and MathML appear inside
// <foreignObject>).
func writeXML(b *strings.Builder, n *html.Node, root bool) {
	switch n.Type {
	case html.TextNode:
		b.WriteString(xmlEsc.Replace(n.Data))
		return
	case html.ElementNode:
	default:
		return
	}
	name := n.Data
	if strings.HasPrefix(strings.ToLower(name), "script") || name == "iframe" || name == "object" || name == "embed" {
		return // inert in an image anyway; no need to carry them
	}
	b.WriteString("<" + name)
	parentNS := ""
	if n.Parent != nil && n.Parent.Type == html.ElementNode {
		parentNS = n.Parent.Namespace
		if parentNS == "" {
			parentNS = "html"
		}
	}
	switch {
	case root:
		b.WriteString(` xmlns="` + nsSVG + `" xmlns:xlink="` + nsXLink + `"`)
	case n.Namespace == "" && parentNS != "html":
		b.WriteString(` xmlns="` + nsHTML + `"`)
	case n.Namespace == "math" && parentNS != "math":
		b.WriteString(` xmlns="` + nsMath + `"`)
	}
	for _, a := range n.Attr {
		k := a.Key
		if strings.HasPrefix(strings.ToLower(k), "on") || k == "xmlns" || strings.HasPrefix(k, "xmlns:") || strings.ContainsAny(k, ` "'<>/=`) {
			continue
		}
		if a.Namespace == "xlink" {
			k = "xlink:" + k
		} else if a.Namespace == "xml" {
			k = "xml:" + k
		} else if a.Namespace != "" {
			continue
		}
		b.WriteString(" " + k + `="` + xmlEsc.Replace(a.Val) + `"`)
	}
	if n.FirstChild == nil {
		b.WriteString("/>")
		return
	}
	b.WriteString(">")
	if root {
		// The browser's fonts are a little wider than LaTeX's: let labels
		// run past their boxes rather than be cut off.
		b.WriteString("<style>foreignObject{overflow:visible}</style>")
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		writeXML(b, c, false)
	}
	b.WriteString("</" + name + ">")
}
