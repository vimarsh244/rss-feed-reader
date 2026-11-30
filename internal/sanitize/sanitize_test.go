package sanitize

import (
	"strings"
	"testing"
)

func TestHTMLStripsScriptsAndResolvesURLs(t *testing.T) {
	out := HTML(`<p onclick="x()">Hi <a href="/post">link</a><script>alert(1)</script><img data-src="/a.png"></p>`, "https://example.com/blog/")
	for _, bad := range []string{"<script", "onclick", "alert("} {
		if strings.Contains(out, bad) {
			t.Errorf("output contains %q: %s", bad, out)
		}
	}
	for _, want := range []string{`href="https://example.com/post"`, `src="https://example.com/a.png"`, `target="_blank"`, `loading="lazy"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q: %s", want, out)
		}
	}
}

func TestSummaryTruncates(t *testing.T) {
	s := Summary("<p>"+strings.Repeat("word ", 100)+"</p>", 40)
	if len([]rune(s)) > 41 || !strings.HasSuffix(s, "…") {
		t.Errorf("bad summary %q", s)
	}
}

func TestPlainToHTML(t *testing.T) {
	out := PlainToHTML("Hello <b>\n\n> quoted\n\nsee https://example.com/x.")
	if !strings.Contains(out, "&lt;b&gt;") || !strings.Contains(out, "<blockquote>") || !strings.Contains(out, `href="https://example.com/x"`) {
		t.Error(out)
	}
}

func TestMathML(t *testing.T) {
	in := `<p>Let <math alttext="x^2" display="inline" onclick="x()"><semantics><msup><mi mathvariant="bold">x</mi><mn>2</mn></msup><annotation encoding="application/x-tex">x^2</annotation></semantics></math>.</p>`
	got := HTML(in, "https://example.com/")
	want := `<p>Let <math alttext="x^2" display="inline"><semantics><msup><mi mathvariant="bold">x</mi><mn>2</mn></msup></semantics></math>.</p>`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if txt := Text(in); txt != "Let x2." {
		t.Errorf("text %q", txt)
	}
}

func TestMathMLNoMutationXSS(t *testing.T) {
	for _, in := range []string{
		`<math><mtext><table><mglyph><style><!--</style><img title="--&gt;&lt;img src=1 onerror=alert(1)&gt;">`,
		`<math><mtext><h1><a><h6></a></h6><mglyph><svg><mtext><style><a title="</style><img src onerror=alert(1)>"></style></h1>`,
		`<math><mi><img src=x onerror=alert(1)></mi><mtext><iframe srcdoc="<script>alert(1)</script>"></iframe></mtext></math>`,
		`<math href="javascript:alert(1)"><mi xlink:href="javascript:alert(1)">x</mi><maction actiontype="statusline">y</maction></math>`,
	} {
		out := HTML(in, "https://example.com/")
		low := strings.ToLower(out)
		for _, bad := range []string{"onerror=", "<img", "<style", "<iframe", "javascript:", "srcdoc", "<svg", "<mglyph", "<maction", "href="} {
			if strings.Contains(low, bad) {
				t.Errorf("%q survived in %s", bad, out)
			}
		}
	}
}

func TestDataImagesOnlyInImg(t *testing.T) {
	svg := "data:image/svg+xml;base64,PHN2Zy8+"
	if out := HTML(`<img src="`+svg+`">`, "https://x.org/"); !strings.Contains(out, `src="`+svg+`"`) {
		t.Errorf("data image dropped: %s", out)
	}
	for _, in := range []string{
		`<a href="` + svg + `">x</a>`,
		`<video poster="` + svg + `"></video>`,
		`<iframe src="` + svg + `"></iframe>`,
		`<img src="data:text/html;base64,PHN2Zy8+">`,
		`<img src="data:image/svg+xml,<svg onload=alert(1)>">`,
		`<img src="data:image/svg+xml;base64,` + strings.Repeat("A", MaxDataImage) + `">`,
	} {
		if out := HTML(in, "https://x.org/"); strings.Contains(out, "data:") {
			t.Errorf("%s\n  kept: %s", in, out)
		}
	}
}
