package extract

import (
	"encoding/base64"
	"encoding/xml"
	"net/url"
	"strings"
	"testing"
)

const latexmlPage = `<html><body><nav>menu</nav><article class="ltx_document">
<h1 class="ltx_title ltx_title_document">A Paper</h1>
<div class="ltx_authors">Someone</div>
<div class="ltx_abstract"><h6 class="ltx_title ltx_title_abstract">Abstract</h6><p class="ltx_p">We study things in depth and at length so the text is long enough to count as an article for the extractor, which wants a few hundred characters before it believes a page is real.</p></div>
<section id="S1" class="ltx_section"><h2 class="ltx_title ltx_title_section"><span class="ltx_tag ltx_tag_section">1 </span>Intro</h2>
<p class="ltx_p">Let <math id="S1.m1" class="ltx_Math" alttext="x^{2}" display="inline"><semantics><msup><mi>x</mi><mn>2</mn></msup><annotation encoding="application/x-tex">x^{2}</annotation></semantics></math> be given, see <cite class="ltx_cite">[<a href="#bib.bib1" class="ltx_ref">1</a>]</cite>.<span class="ltx_note ltx_role_footnote"><sup class="ltx_note_mark">1</sup><span class="ltx_note_outer"><span class="ltx_note_content"><sup class="ltx_note_mark">1</sup><span class="ltx_tag ltx_tag_note">1</span>A note.</span></span></span></p>
<table id="S1.E1" class="ltx_equation ltx_eqn_table"><tbody><tr class="ltx_equation ltx_eqn_row">
<td class="ltx_eqn_cell ltx_eqn_center_padleft"></td>
<td class="ltx_eqn_cell ltx_align_center"><math alttext="E=mc^{2}" display="block"><semantics><mrow><mi>E</mi><mo>=</mo><mi>m</mi></mrow><annotation encoding="application/x-tex">E=mc^{2}</annotation></semantics></math></td>
<td class="ltx_eqn_cell ltx_eqn_center_padright"></td>
<td rowspan="1" class="ltx_eqn_cell ltx_eqn_eqno"><span class="ltx_tag">(1)</span></td></tr></tbody></table>
<figure class="ltx_figure"><div class="ltx_flex_figure"><div class="ltx_flex_cell ltx_flex_size_2"><img src="2401.00001v1/a.png" width="110" height="100"></div><div class="ltx_flex_break"></div></div>
<figcaption class="ltx_caption"><span class="ltx_tag ltx_tag_figure">Figure 1: </span>Pictures.</figcaption></figure>
</section>
<ul class="ltx_itemize"><li class="ltx_item" style="list-style-type:none;"><span class="ltx_tag ltx_tag_item">•</span>
<div class="ltx_para"><p class="ltx_p">First point.</p></div></li></ul>
<ol class="ltx_enumerate"><li class="ltx_item"><span class="ltx_tag ltx_tag_item">(a)</span><div class="ltx_para"><p class="ltx_p">Alpha.</p></div></li></ol>
<section class="ltx_paragraph"><h5 class="ltx_title ltx_title_paragraph">Tasks.</h5><div class="ltx_para"><p class="ltx_p">For each sample.</p></div></section>
<table class="ltx_tabular ltx_centering"><tr><th class="ltx_td ltx_align_left ltx_border_tt">Name</th><td class="ltx_td ltx_align_center ltx_border_tt ltx_border_r">Value</td></tr></table>
<section class="ltx_bibliography"><ul class="ltx_biblist"><li id="bib.bib1" class="ltx_bibitem"><span class="ltx_tag">[1]</span> A. Author, A book.</li></ul></section>
</article></body></html>`

func TestArxivPaper(t *testing.T) {
	u, _ := url.Parse("https://arxiv.org/html/2401.00001")
	if !isArxivHTML(u) {
		t.Fatal("arxiv html url not recognised")
	}
	r, err := arxivPaper([]byte(latexmlPage), u, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := r.HTML
	for _, want := range []string{
		`<h2>Abstract</h2>`,
		`<math id="ax-S1.m1" alttext="x^{2}" display="inline"><semantics><msup><mi>x</mi><mn>2</mn></msup></semantics></math>`,
		`<div class="eq"><span class="eq-body"><math alttext="E=mc^{2}" display="block">`,
		`<span class="eqno">(1)</span>`,
		`<a href="#ax-bib.bib1"`,
		`id="ax-bib.bib1"`,
		`<sup>1</sup><span class="fn">A note.</span>`,
		`<div class="fig-row"><div class="fig-cell"><img src="https://arxiv.org/html/2401.00001v1/a.png"`,
		`<b>Figure 1: </b>`,
		`<ul class="refs">`,
		`<p>First point.</p></li></ul>`,
		`<ol class="plain"><li><p><b>(a)</b> Alpha.</p></li></ol>`,
		`<p><b>Tasks.</b> For each sample.</p>`,
		`<table class="tab"><tbody><tr><th class="bt">Name</th><td class="bt c">Value</td></tr></tbody></table>`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("missing %s\n---\n%s", want, h)
		}
	}
	for _, bad := range []string{"annotation", "A Paper", "Someone", "menu", "width=", "target=", "•", "<h5"} {
		if strings.Contains(h, bad) {
			t.Errorf("should not contain %q", bad)
		}
	}
	if r.Title != "A Paper" || !strings.HasPrefix(r.Excerpt, "We study") {
		t.Errorf("title %q excerpt %q", r.Title, r.Excerpt)
	}
}

// Vector figures: an SVG plot embedded with <object>, a TikZ diagram as
// inline SVG with labels in <foreignObject>, a colour swatch, and a LaTeX
// text box (an SVG frame around a block of text).
var latexmlVectors = `<html><body><article class="ltx_document">
<div class="ltx_para"><p class="ltx_p">` + strings.Repeat("Words that make this long enough to count as a real paper for the extractor. ", 8) + `Model <svg class="ltx_picture" width="9" height="9" viewBox="0 0 9 9"><rect width="9" height="9" fill="#167"></rect></svg> wins.</p></div>
<figure class="ltx_figure"><object type="image/svg+xml" data="2611.00001v1/fig01.svg" class="ltx_graphics" width="381" height="313"></object><figcaption>Figure 1: Plot.</figcaption></figure>
<figure class="ltx_figure"><svg class="ltx_picture" width="300" height="100" viewBox="0 0 300 100" onload="alert(1)"><g><path d="M 0 0 L 10 10"></path><foreignObject width="80" height="20"><span class="ltx_text">Collect &amp; <b>sort</b></span><br><math><mi>x</mi></math><img src="2611.00001v1/logo.png" alt="Refer to caption"></foreignObject><image href="2611.00001v1/missing.png" width="9" height="9"></image><script>alert(1)</script></g></svg><figcaption>Figure 2: Pipeline.</figcaption></figure>
<div class="ltx_para"><span class="ltx_inline-block ltx_transformed_outer"><svg class="ltx_picture" width="400" height="300"><path d="M 0 0"></path><g><foreignObject width="380" height="20"><span class="ltx_foreignobject_container"><span class="ltx_p"><span class="ltx_text ltx_font_bold">Solver prompt</span></span></span></foreignObject><foreignObject width="380" height="260"><span class="ltx_foreignobject_container"><span class="ltx_para"><span class="ltx_p">You are given a pretrained neural network and a budget of forward passes; find what was changed in its weights and undo it, using only the forward passes you are given.</span><span class="ltx_itemize"><span class="ltx_item"><span class="ltx_tag ltx_tag_item">•</span><span class="ltx_para"><span class="ltx_p">Architecture: the model card.</span></span></span><span class="ltx_item"><span class="ltx_tag ltx_tag_item">•</span><span class="ltx_para"><span class="ltx_p">Task: the dataset it was trained on, with its metric.</span></span></span></span></span></span></foreignObject></g></svg></span></div>
</article></body></html>`

func TestArxivVectorFigures(t *testing.T) {
	u, _ := url.Parse("https://arxiv.org/html/2611.00001")
	var asked []string
	fetch := func(u string) ([]byte, string, bool) {
		asked = append(asked, u)
		return []byte("PNG!"), "image/png", strings.HasSuffix(u, "logo.png")
	}
	r, err := arxivPaper([]byte(latexmlVectors), u, fetch)
	if err != nil {
		t.Fatal(err)
	}
	h := r.HTML
	for _, want := range []string{
		`<img src="https://arxiv.org/html/2611.00001v1/fig01.svg" alt="Figure" class="vec"`, // <object> plot
		`class="swatch"`,                                                                             // the colour key
		`<div class="tbox">`, `<p><b>Solver prompt</b></p>`, `<ul>`, `<li>`, "find what was changed", // text box kept as text
	} {
		if !strings.Contains(h, want) {
			t.Errorf("missing %q in\n%s", want, h)
		}
	}
	if strings.Contains(h, "<svg") || strings.Contains(h, "<object") || strings.Contains(h, "•") {
		t.Errorf("leftovers in\n%s", h)
	}
	// The diagram is an image whose SVG is well-formed XML, with its labels
	// and math in the right namespaces and nothing executable.
	const pre = `<figure><img src="data:image/svg+xml;base64,`
	i := strings.Index(h, pre)
	if i < 0 {
		t.Fatalf("diagram not an image:\n%s", h)
	}
	b64 := h[i+len(pre):]
	b64 = b64[:strings.IndexByte(b64, '"')]
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	svg := string(raw)
	if err := xml.Unmarshal(raw, new(struct{})); err != nil {
		t.Fatalf("not well-formed: %v\n%s", err, svg)
	}
	for _, want := range []string{`xmlns="http://www.w3.org/2000/svg"`, `viewBox="0 0 300 100"`, `<foreignObject`, `<span xmlns="http://www.w3.org/1999/xhtml"`, `Collect &amp; <b>sort</b>`, `<br xmlns="http://www.w3.org/1999/xhtml"/>`, `<math xmlns="http://www.w3.org/1998/Math/MathML"><mi>x</mi></math>`} {
		if !strings.Contains(svg, want) {
			t.Errorf("svg missing %q:\n%s", want, svg)
		}
	}
	// Its pictures travel inside it; one that couldn't be fetched is left out.
	if !strings.Contains(svg, `src="data:image/png;base64,UE5HIQ=="`) || strings.Contains(svg, "missing.png") || strings.Contains(svg, "Refer to") {
		t.Errorf("nested pictures: %v\n%s", asked, svg)
	}
	if len(asked) != 2 || asked[0] != "https://arxiv.org/html/2611.00001v1/logo.png" {
		t.Errorf("fetched %v", asked)
	}
	if !strings.Contains(svg, "<style>foreignObject{overflow:visible}</style>") {
		t.Error("labels may be clipped")
	}
	if strings.Contains(svg, "script") || strings.Contains(svg, "onload") {
		t.Errorf("svg kept script:\n%s", svg)
	}
}

func TestArxivHTMLFor(t *testing.T) {
	for in, want := range map[string]string{
		"https://arxiv.org/abs/2611.27425":       "https://arxiv.org/html/2611.27425",
		"https://arxiv.org/abs/2611.27425v2":     "https://arxiv.org/html/2611.27425v2",
		"https://www.arxiv.org/pdf/2611.27425":   "https://arxiv.org/html/2611.27425",
		"https://arxiv.org/pdf/2611.27425v1.pdf": "https://arxiv.org/html/2611.27425v1",
		"https://arxiv.org/html/2611.27425":      "",
		"https://arxiv.org/abs/hep-th/9901001":   "",
		"https://evil.example/abs/2611.27425":    "",
		"https://arxiv.org/list/cs.AI/recent":    "",
	} {
		if got := arxivHTMLFor(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	if unsupported("https://arxiv.org/pdf/2611.27425.pdf") != "" {
		t.Error("arXiv PDF links should try the HTML version")
	}
}
