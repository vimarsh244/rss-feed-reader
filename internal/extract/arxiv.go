package extract

import (
	"bytes"
	"errors"
	"html"
	"net/url"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html/atom"

	"github.com/vimarsh244/rss-feed-reader/internal/sanitize"
)

// isArxivHTML reports whether u is arXiv's HTML rendering of a paper
// (arxiv.org/html/<id>), which is LaTeXML output and gets its own cleanup:
// readability flattens its equations and drops figures.
func isArxivHTML(u *url.URL) bool {
	return u != nil && (u.Host == "arxiv.org" || u.Host == "www.arxiv.org") && strings.HasPrefix(u.Path, "/html/")
}

var arxivIDRe = regexp.MustCompile(`^/(?:abs|pdf)/(\d{4}\.\d{4,5}(?:v\d+)?)(?:\.pdf)?/?$`)

// arxivHTMLFor maps an arXiv abstract or PDF link to the paper's HTML
// rendering, or returns "".
func arxivHTMLFor(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Host != "arxiv.org" && u.Host != "www.arxiv.org" && u.Host != "export.arxiv.org") {
		return ""
	}
	if m := arxivIDRe.FindStringSubmatch(u.Path); m != nil {
		return "https://arxiv.org/html/" + m[1]
	}
	return ""
}

// arxivPaper turns an arXiv HTML paper into clean article HTML. Formulas stay
// as MathML carrying their LaTeX in alttext; the reader typesets them.
func arxivPaper(body []byte, base *url.URL, fetch FetchImage) (*Result, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	art := doc.Find("article.ltx_document").First()
	if art.Length() == 0 {
		return nil, errors.New("not a LaTeXML paper")
	}
	title := strings.Join(strings.Fields(art.Find(".ltx_title_document").First().Text()), " ")
	abstract := strings.Join(strings.Fields(art.Find(".ltx_abstract p").First().Text()), " ")

	art.Find(".ltx_title_document, .ltx_authors, .ltx_dates, .ltx_page_footer, .ltx_ERROR, .ltx_rdf, .package-alerts, button, .sr-only").Remove()
	art.Find("h6.ltx_title_abstract").ReplaceWithHtml("<h2>Abstract</h2>")

	// Display equations are tables (number cell, padding cells, one cell per
	// aligned column). Make each row a centred line with its number on the
	// right. Innermost first, so nested groups come out right.
	eqs := art.Find("table.ltx_equation, table.ltx_equationgroup, table.ltx_eqn_table")
	for i := eqs.Length() - 1; i >= 0; i-- {
		t := eqs.Eq(i)
		var b strings.Builder
		t.Find("tr").Each(func(_ int, tr *goquery.Selection) {
			no := strings.TrimSpace(tr.Find("td.ltx_eqn_eqno").Text())
			tr.Find("td.ltx_eqn_eqno").Remove()
			var parts []string
			tr.Children().Each(func(_ int, td *goquery.Selection) {
				if h, _ := td.Html(); strings.TrimSpace(h) != "" {
					parts = append(parts, h)
				}
			})
			if len(parts) == 0 {
				return
			}
			b.WriteString(`<div class="eq"><span class="eq-body">` + strings.Join(parts, " ") + `</span>`)
			if no != "" {
				b.WriteString(`<span class="eqno">` + html.EscapeString(no) + `</span>`)
			}
			b.WriteString(`</div>`)
		})
		t.ReplaceWithHtml(b.String())
	}

	// Lists: each item carries its bullet or number as text (LaTeXML hides
	// the browser's marker with an inline style the sanitizer drops), and its
	// body is a block paragraph, so the text would start on a new line.
	art.Find("ul.ltx_itemize > li > .ltx_tag_item").Remove()
	art.Find("ol.ltx_enumerate").Each(func(_ int, ol *goquery.Selection) {
		ol.SetAttr("class", "plain") // keep the author's labels: (a), i., 1.
		ol.Children().Each(func(_ int, li *goquery.Selection) {
			tag := li.ChildrenFiltered(".ltx_tag_item")
			if tag.Length() == 0 {
				return
			}
			h, _ := tag.Html()
			tag.Remove()
			runIn(li, `<b>`+strings.TrimSpace(h)+`</b> `)
		})
	})
	art.Find("li > div.ltx_para").Each(func(_ int, d *goquery.Selection) { d.ReplaceWithSelection(d.Contents()) })

	// \paragraph{} and theorem titles are run-in headings in LaTeX.
	art.Find(".ltx_title_paragraph, .ltx_title_theorem").Each(func(_ int, h *goquery.Selection) {
		p := h.Parent().Find("p.ltx_p").First()
		if p.Length() == 0 {
			return
		}
		inner, _ := h.Html()
		h.Remove()
		p.PrependHtml(`<b>` + strings.TrimSpace(inner) + `</b> `)
	})

	// Tables: keep LaTeX's horizontal rules (booktabs) and alignment instead
	// of a full grid.
	art.Find("table.ltx_tabular").Each(func(_ int, t *goquery.Selection) {
		t.SetAttr("class", "tab")
		t.Find("td, th").Each(func(_ int, c *goquery.Selection) {
			var out []string
			cls, _ := c.Attr("class")
			has := func(names ...string) bool {
				for _, f := range strings.Fields(cls) {
					for _, n := range names {
						if f == n {
							return true
						}
					}
				}
				return false
			}
			if has("ltx_border_t", "ltx_border_tt") {
				out = append(out, "bt")
			}
			if has("ltx_border_b", "ltx_border_bb") {
				out = append(out, "bb")
			}
			if has("ltx_align_center") {
				out = append(out, "c")
			} else if has("ltx_align_right") {
				out = append(out, "r")
			}
			if len(out) > 0 {
				c.SetAttr("class", strings.Join(out, " "))
			} else {
				c.RemoveAttr("class")
			}
		})
	})

	// Footnotes: LaTeXML repeats the mark inside the note; keep one mark and
	// show the note inline.
	art.Find(".ltx_note_content .ltx_note_mark, .ltx_note_content .ltx_tag_note").Remove()
	art.Find(".ltx_note_outer").Each(func(_ int, s *goquery.Selection) {
		h, _ := s.Find(".ltx_note_content").Html()
		s.ReplaceWithHtml(`<span class="fn">` + strings.TrimSpace(h) + `</span>`)
	})

	objectFigures(art)
	inlineSVGFigures(art, base, fetch)

	// Sub-figures sit in flex rows; their images carry LaTeX point sizes
	// that would make them tiny.
	art.Find(".ltx_flex_break").Remove()
	setClass(art.Find("div.ltx_flex_figure"), "fig-row")
	setClass(art.Find("div.ltx_flex_cell.ltx_flex_size_1"), "fig-full")
	setClass(art.Find("div.ltx_flex_cell"), "fig-cell")
	art.Find("img").RemoveAttr("width").RemoveAttr("height").RemoveAttr("style")
	setClass(art.Find("ul.ltx_biblist"), "refs")

	// Keep emphasis that LaTeXML expresses only with classes.
	rename(art.Find("span.ltx_font_bold, .ltx_tag_figure, .ltx_tag_table"), "b", atom.B)
	rename(art.Find("span.ltx_font_italic"), "i", atom.I)
	rename(art.Find("span.ltx_font_typewriter"), "code", atom.Code)

	// Citations and cross-references jump within the article; prefix ids so
	// they can't collide with the app's own.
	art.Find("[id]").Each(func(_ int, s *goquery.Selection) {
		id, _ := s.Attr("id")
		s.SetAttr("id", "ax-"+id)
	})
	art.Find(`a[href^="#"]`).Each(func(_ int, s *goquery.Selection) {
		h, _ := s.Attr("href")
		if len(h) > 1 {
			s.SetAttr("href", "#ax-"+h[1:])
		}
	})

	raw, err := goquery.OuterHtml(art)
	if err != nil {
		return nil, err
	}
	clean := sanitize.HTML(raw, base.String())
	if len(strings.TrimSpace(sanitize.Text(clean))) < minTextLen {
		return nil, errTooShort
	}
	return &Result{
		HTML:    clean,
		Source:  "direct",
		Title:   title,
		Image:   sanitize.FirstImage(clean),
		Excerpt: sanitize.Truncate(abstract, 300),
	}, nil
}

// setClass replaces the classes of every element in s that still has
// LaTeXML ones (so an earlier, more specific call wins).
// runIn puts html at the start of the item's first paragraph.
func runIn(s *goquery.Selection, html string) {
	if p := s.Find("p").First(); p.Length() > 0 {
		p.PrependHtml(html)
	} else {
		s.PrependHtml(html)
	}
}

func setClass(s *goquery.Selection, class string) {
	s.Each(func(_ int, e *goquery.Selection) {
		if c, _ := e.Attr("class"); strings.Contains(c, "ltx_") {
			e.SetAttr("class", class)
		}
	})
}

func rename(s *goquery.Selection, tag string, a atom.Atom) {
	for _, n := range s.Nodes {
		n.Data, n.DataAtom = tag, a
	}
}
