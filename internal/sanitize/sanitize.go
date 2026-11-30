// Package sanitize cleans untrusted HTML from feeds and web pages.
package sanitize

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"github.com/microcosm-cc/bluemonday"
	nethtml "golang.org/x/net/html"
)

var policy = func() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AllowElements("figure", "figcaption", "picture", "source", "mark", "details", "summary", "video", "audio", "time")
	p.AllowAttrs("src", "srcset", "alt", "title", "width", "height").OnElements("img")
	p.AllowAttrs("srcset", "type", "media", "src").OnElements("source")
	p.AllowAttrs("src", "poster", "controls", "width", "height").OnElements("video")
	p.AllowAttrs("src", "controls").OnElements("audio")
	p.AllowAttrs("datetime").OnElements("time")
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^(language-[\w-]+|hljs[\w -]*|highlight[\w -]*)$`)).OnElements("code", "pre", "div", "span")
	// Layout hooks set by the arXiv extractor (equations, figure rows, footnotes, references).
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^(eq|eq-body|eqno|fig-row|fig-cell|fig-full|fn|refs|plain|tbox)$`)).OnElements("div", "span", "ul", "ol")
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^tab$`)).OnElements("table")
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^(vec|swatch)$`)).OnElements("img")
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^(bt|bb|c|r)( (bt|bb|c|r))*$`)).OnElements("td", "th")
	// MathML, so formulas survive (the reader renders them with KaTeX from
	// alttext, falling back to the browser's own MathML rendering).
	p.AllowElements(mathElements...)
	p.AllowNoAttrs().OnElements(mathElements...)
	p.AllowAttrs("alttext", "display").OnElements("math")
	p.AllowAttrs("mathvariant", "displaystyle", "scriptlevel", "dir").OnElements(mathElements...)
	p.AllowAttrs("stretchy", "fence", "separator", "lspace", "rspace", "form", "largeop", "movablelimits",
		"symmetric", "minsize", "maxsize", "accent", "accentunder", "linethickness", "width", "height", "depth",
		"voffset", "notation", "columnalign", "rowalign", "columnspacing", "rowspacing", "columnlines", "rowlines",
		"frame", "rowspan", "columnspan").OnElements(mathElements...)
	p.SkipElementsContent("annotation", "annotation-xml")
	p.AllowAttrs("src", "allowfullscreen", "frameborder", "width", "height").
		Matching(regexp.MustCompile(`^https://(www\.)?(youtube\.com|youtube-nocookie\.com|player\.vimeo\.com|www\.youtube-nocookie\.com)/`)).OnElements("iframe")
	p.AllowElements("iframe")
	p.RequireNoReferrerOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	p.AllowURLSchemes("http", "https", "mailto")
	// data: images; postprocess removes data: URLs from anything but <img src>.
	p.AllowURLSchemeWithCustomPolicy("data", func(u *url.URL) bool { return DataImage(u.String()) })
	return p
}()

var mathElements = []string{"math", "semantics", "mrow", "mi", "mo", "mn", "ms", "mtext", "mspace", "msup", "msub",
	"msubsup", "mfrac", "msqrt", "mroot", "mover", "munder", "munderover", "mtable", "mtr", "mtd", "mlabeledtr",
	"mstyle", "mpadded", "mphantom", "menclose", "mmultiscripts", "mprescripts", "none", "merror"}

var mathAllowed = func() map[string]bool {
	m := map[string]bool{}
	for _, e := range mathElements {
		m[e] = true
	}
	return m
}()

// HTML sanitizes html and resolves relative URLs against base.
func HTML(raw, base string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	raw = preprocess(raw, base)
	out := policy.Sanitize(raw)
	return postprocess(out)
}

func preprocess(raw, base string) string {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(raw))
	if err != nil {
		return raw
	}
	b, _ := url.Parse(base)
	abs := func(v string) string {
		v = strings.TrimSpace(v)
		if v == "" || b == nil {
			return v
		}
		if strings.HasPrefix(v, "data:") {
			return ""
		}
		u, err := url.Parse(v)
		if err != nil {
			return v
		}
		return b.ResolveReference(u).String()
	}
	doc.Find("script, style, noscript, form, input, button, svg, nav, footer").Remove()
	doc.Find("img").Each(func(_ int, s *goquery.Selection) {
		for _, attr := range []string{"data-src", "data-lazy-src", "data-original", "data-url"} {
			if v, ok := s.Attr(attr); ok && v != "" {
				if src, _ := s.Attr("src"); src == "" || strings.HasPrefix(src, "data:") {
					s.SetAttr("src", v)
				}
			}
		}
		if v, ok := s.Attr("data-srcset"); ok && v != "" {
			s.SetAttr("srcset", v)
		}
		// Drop tracking pixels.
		if w, _ := s.Attr("width"); w == "1" {
			s.Remove()
		}
	})
	doc.Find("[src]").Each(func(_ int, s *goquery.Selection) {
		v, _ := s.Attr("src")
		if goquery.NodeName(s) == "img" && DataImage(v) {
			return // an image carried inline, e.g. a paper's vector diagram
		}
		s.SetAttr("src", abs(v))
	})
	doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		v, _ := s.Attr("href")
		if strings.HasPrefix(v, "#") {
			return
		}
		s.SetAttr("href", abs(v))
	})
	doc.Find("[srcset]").Each(func(_ int, s *goquery.Selection) {
		v, _ := s.Attr("srcset")
		parts := strings.Split(v, ",")
		for i, p := range parts {
			f := strings.Fields(strings.TrimSpace(p))
			if len(f) > 0 {
				f[0] = abs(f[0])
				parts[i] = strings.Join(f, " ")
			}
		}
		s.SetAttr("srcset", strings.Join(parts, ", "))
	})
	h, err := doc.Find("body").Html()
	if err != nil {
		return raw
	}
	return h
}

func postprocess(s string) string {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(s))
	if err != nil {
		return s
	}
	// data: URLs are images for <img> only: never a link, poster, frame or srcset.
	doc.Find("*").Each(func(_ int, e *goquery.Selection) {
		for _, a := range e.Nodes[0].Attr {
			if a.Key == "src" && goquery.NodeName(e) == "img" {
				continue
			}
			if strings.Contains(strings.ToLower(a.Val), "data:") && (a.Key == "href" || a.Key == "src" || a.Key == "srcset" || a.Key == "poster") {
				e.RemoveAttr(a.Key)
			}
		}
	})
	// Inside <math> keep only MathML elements and text. HTML elements there
	// (via <mtext>, or after namespace tricks) are what mutation-XSS payloads
	// rely on, so they are flattened to their text.
	doc.Find("math").Each(func(_ int, m *goquery.Selection) {
		m.Find("*").Each(func(_ int, e *goquery.Selection) {
			n := e.Nodes[0]
			if n.Parent == nil || (n.Namespace == "math" && mathAllowed[n.Data]) {
				return
			}
			n.Parent.InsertBefore(&nethtml.Node{Type: nethtml.TextNode, Data: e.Text()}, n)
			n.Parent.RemoveChild(n)
		})
	})
	doc.Find("img").SetAttr("loading", "lazy")
	doc.Find("img").SetAttr("decoding", "async")
	doc.Find("iframe").Each(func(_ int, s *goquery.Selection) {
		if src, _ := s.Attr("src"); src == "" {
			s.Remove()
			return
		}
		s.SetAttr("loading", "lazy")
		s.SetAttr("allowfullscreen", "")
	})
	doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		if h, _ := s.Attr("href"); strings.HasPrefix(h, "#") {
			s.RemoveAttr("target")
			return // in-page link (citations, footnotes)
		}
		s.SetAttr("target", "_blank")
		s.SetAttr("rel", "noopener noreferrer")
	})
	// Remove empty paragraphs.
	doc.Find("p").Each(func(_ int, s *goquery.Selection) {
		if strings.TrimSpace(s.Text()) == "" && s.Find("img,iframe,video,picture").Length() == 0 {
			s.Remove()
		}
	})
	h, err := doc.Find("body").Html()
	if err != nil {
		return s
	}
	return h
}

// MaxDataImage caps an image carried inside the page as a data: URL.
const MaxDataImage = 768 << 10

var dataImageRe = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp|svg\+xml);base64,[A-Za-z0-9+/]+={0,2}$`)

// DataImage reports whether v is a base64 data: URL of an image small enough
// to keep. They're allowed only as an <img> source: an image, SVG included,
// can't run scripts or load anything else when shown that way.
func DataImage(v string) bool {
	return len(v) <= MaxDataImage && dataImageRe.MatchString(v)
}

var wsRe = regexp.MustCompile(`\s+`)

// Text extracts plain text from HTML, collapsing whitespace.
func Text(raw string) string {
	if raw == "" {
		return ""
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(raw))
	if err != nil {
		return strings.TrimSpace(html.UnescapeString(raw))
	}
	doc.Find("script, style, noscript, annotation, annotation-xml").Remove()
	doc.Find("p, br, div, li, h1, h2, h3, h4, h5, h6").Each(func(_ int, s *goquery.Selection) { s.AppendHtml(" ") })
	return strings.TrimSpace(wsRe.ReplaceAllString(doc.Text(), " "))
}

// Summary returns the first n characters of text extracted from html.
func Summary(raw string, n int) string {
	return Truncate(Text(raw), n)
}

func Truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)[:n]
	cut := string(r)
	if i := strings.LastIndex(cut, " "); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:-") + "…"
}

// FirstImage returns the first image src in html (absolute URLs only).
func FirstImage(raw string) string {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(raw))
	if err != nil {
		return ""
	}
	var out string
	doc.Find("img[src]").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		src, _ := s.Attr("src")
		if strings.HasPrefix(src, "http") && !strings.Contains(src, "pixel") && !strings.Contains(src, "feeds.feedburner") && !strings.HasSuffix(src, ".gif") {
			if w, ok := s.Attr("width"); ok && (w == "1" || w == "0") {
				return true
			}
			out = src
			return false
		}
		return true
	})
	return out
}

// PlainToHTML converts plain text (e.g. emails) into simple escaped HTML paragraphs with links.
func PlainToHTML(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var b strings.Builder
	paras := strings.Split(text, "\n\n")
	quoteRe := regexp.MustCompile(`^\s*>`)
	for _, p := range paras {
		p = strings.TrimRight(p, "\n ")
		if strings.TrimSpace(p) == "" {
			continue
		}
		lines := strings.Split(p, "\n")
		isQuote := true
		for _, l := range lines {
			if !quoteRe.MatchString(l) {
				isQuote = false
				break
			}
		}
		esc := linkify(html.EscapeString(p))
		esc = strings.ReplaceAll(esc, "\n", "<br>")
		if isQuote {
			b.WriteString("<blockquote>" + esc + "</blockquote>")
		} else {
			b.WriteString("<p>" + esc + "</p>")
		}
	}
	return b.String()
}

var urlRe = regexp.MustCompile(`https?://[^\s<>"']+[^\s<>"'.,;:)\]]`)

func linkify(s string) string {
	return urlRe.ReplaceAllStringFunc(s, func(u string) string {
		return `<a href="` + u + `" target="_blank" rel="noopener noreferrer">` + u + `</a>`
	})
}
