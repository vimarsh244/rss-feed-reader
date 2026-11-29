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
