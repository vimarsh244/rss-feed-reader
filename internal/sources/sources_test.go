package sources

import (
	"testing"
	"time"
)

func TestParseGitHubRepo(t *testing.T) {
	cases := map[string][2]string{
		"golang/go":                           {"golang", "go"},
		"https://github.com/duckdb/duckdb":    {"duckdb", "duckdb"},
		"github.com/astral-sh/uv/pulls":       {"astral-sh", "uv"},
		"https://github.com/apache/arrow.git": {"apache", "arrow"},
	}
	for in, want := range cases {
		o, r, ok := ParseGitHubRepo(in)
		if !ok || o != want[0] || r != want[1] {
			t.Errorf("%s: got %s/%s ok=%v", in, o, r, ok)
		}
	}
}

func TestParseApacheList(t *testing.T) {
	for _, in := range []string{"dev@kafka.apache.org", "https://lists.apache.org/list.html?dev@kafka.apache.org"} {
		c, ok := ParseApacheList(in)
		if !ok || c.List != "dev" || c.Domain != "kafka.apache.org" {
			t.Errorf("%s: got %+v ok=%v", in, c, ok)
		}
	}
}

func TestParseArxivInput(t *testing.T) {
	c, ok := ParseArxivInput("arxiv:cs.LG+cs.CL")
	if !ok || len(c.Categories) != 2 || c.Categories[1] != "cs.CL" {
		t.Fatalf("got %+v ok=%v", c, ok)
	}
	if q := (ArxivConfig{Categories: []string{"cs.LG"}, Keywords: "diffusion model"}).searchQuery(); q != "cat:cs.LG AND (all:diffusion AND all:model)" {
		t.Errorf("query = %q", q)
	}
}

func TestBotThreads(t *testing.T) {
	if !isBotThread("[jira] [Created] (KAFKA-1) x", "") || !isBotThread("Re: thing", "Someone (Jira) via dev") {
		t.Error("expected bot")
	}
	if isBotThread("[DISCUSS] KIP-1398: Extending telemetry", "Jane <j@x.org>") {
		t.Error("human discussion flagged as bot")
	}
}

func TestNormSubject(t *testing.T) {
	if normSubject("Re: RE: Fwd: [VOTE] Release 1.0") != "[vote] release 1.0" {
		t.Error(normSubject("Re: RE: Fwd: [VOTE] Release 1.0"))
	}
}

func TestLooseDate(t *testing.T) {
	for in, want := range map[string]string{
		"Fri, 14 Jul 2023, 13:15:00 -0600": "2023-07-14T13:15:00-06:00",
		"Mon, 20 Mar 2023, 9:50:00 -0600":  "2023-03-20T09:50:00-06:00",
		"Fri, 18 Sept 2020 10:30:00 -0600": "2020-09-18T10:30:00-06:00",
		"2024-02-03":                       "2024-02-03T00:00:00Z",
	} {
		if got := looseDate(in); got.Format(time.RFC3339) != want {
			t.Errorf("looseDate(%q) = %v, want %s", in, got, want)
		}
	}
	if !looseDate("not a date").IsZero() {
		t.Error("expected zero time")
	}
}

func TestMergeDuplicates(t *testing.T) {
	reply := func() *Comment { return &Comment{Author: "B", HTML: "<p>re</p>"} }
	cs := []*Comment{
		{Author: "A", HTML: "<p>hi</p>", Children: []*Comment{reply()}},
		{Author: "A", HTML: "<p>hi</p>", Children: []*Comment{reply(), {Author: "C", HTML: "<p>x</p>"}}},
		{Author: "D", HTML: "<p>hi</p>"},
	}
	got := mergeDuplicates(cs)
	if len(got) != 2 || len(got[0].Children) != 2 || got[0].Children[0].Author != "B" || got[0].Children[1].Author != "C" {
		t.Fatalf("unexpected merge result: %+v", got)
	}
}
