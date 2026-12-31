package research_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/herlanai/omnix/research"
)

type lookup func(context.Context, string, int) ([]research.Document, error)

func (f lookup) Search(ctx context.Context, q string, n int) ([]research.Document, error) {
	return f(ctx, q, n)
}

func TestLocalEvidence(t *testing.T) {
	docs := research.Local{
		{Title: "Alpha [a](unsafe) <script>", URL: "https://example.org/a", Excerpt: "report x"},
		{Title: "Beta", URL: "https://example.org/b", Excerpt: "report 中文"},
		{Title: "duplicate", URL: "https://EXAMPLE.org/a#section", Excerpt: "Go"},
		{Title: "bad", URL: "file:///private", Excerpt: "Go"},
	}
	e, err := research.Collect(t.Context(), docs, research.Request{Queries: []string{"alpha", "Go", "中文", "none"}})
	if err != nil || len(e.Sources) != 2 || !slices.Equal(e.Uncovered, []string{"none"}) || !slices.Equal(e.Sources[0].Queries, []string{"alpha", "Go"}) {
		t.Fatal(e, err)
	}
	for _, ids := range [][]string{nil, {"S1", "S1"}, {"S3"}} {
		if _, err = e.Cite(ids); err == nil {
			t.Fatal("bad reference", ids)
		}
	}
	md, err := e.Markdown("Report", []research.Section{{Heading: "Claim", Text: "[link](unsafe)", Sources: []string{"S1"}}})
	if err != nil || strings.Contains(string(md), "<script>") || strings.Contains(string(md), "[link](") || strings.Contains(string(md), "https://example.org/b") || !strings.Contains(string(md), "[S1](<https://example.org/a>)") {
		t.Fatal(string(md), err)
	}
	if _, err = research.Collect(t.Context(), docs, research.Request{Queries: []string{"zero"}}); !errors.Is(err, research.ErrNoEvidence) {
		t.Fatal(err)
	}
}

func TestFairMergeAndPreflight(t *testing.T) {
	var started atomic.Int32
	fn := lookup(func(_ context.Context, q string, n int) ([]research.Document, error) {
		started.Add(1)
		return []research.Document{{Title: q, URL: "https://example.org/" + q}, {Title: "next", URL: "https://example.org/z"}}, nil
	})
	for _, r := range []research.Request{{Queries: []string{"ok", " "}}, {Queries: []string{"ok", " OK "}}, {Queries: []string{"ok"}, Expand: 1}} {
		if _, err := research.Collect(t.Context(), fn, r); err == nil || started.Load() != 0 {
			t.Fatal(r, err)
		}
	}
	e, err := research.Collect(t.Context(), fn, research.Request{Queries: []string{"a", "b"}, MaxSources: 2})
	if err != nil || len(e.Sources) != 2 || e.Sources[0].Title != "a" || e.Sources[1].Title != "b" {
		t.Fatal(e, err)
	}
}

func TestHostedSearchAndFetch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("auth")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch r.URL.Path {
		case "/v1/tools/search":
			if body["query"] != "go" || body["count"] != float64(3) {
				t.Error(body)
			}
			fmt.Fprint(w, `{"results":[{"title":"Go","url":"https://go.dev","snippet":"language"}]}`)
		case "/v1/tools/fetch":
			if body["url"] != "https://go.dev" {
				t.Error(body)
			}
			fmt.Fprint(w, `{"title":"Go","content":"more details"}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	p := research.DeepSeek{APIKey: "secret", BaseURL: server.URL + "/v1"}
	e, err := research.Collect(t.Context(), p, research.Request{Queries: []string{"go"}, PerQuery: 3, Expand: 1})
	if err != nil || calls.Load() != 2 || len(e.Sources) != 1 || !e.Sources[0].Expanded || e.Sources[0].Excerpt != "more details" {
		t.Fatal(e, err)
	}
}

func TestMergeResearchRounds(t *testing.T) {
	first, err := research.Collect(t.Context(), research.Local{{Title: "A first", URL: "https://example.org/a", Excerpt: "sample"}}, research.Request{Queries: []string{"first", "second"}})
	if err != nil {
		t.Fatal(err)
	}
	next, err := research.Collect(t.Context(), research.Local{{Title: "B second", URL: "https://example.org/b"}, {Title: "A second", URL: "https://EXAMPLE.ORG/a#2", Excerpt: "an expanded excerpt"}}, research.Request{Queries: []string{"second", "third"}})
	if err != nil {
		t.Fatal(err)
	}
	merged, err := research.Merge(first, next)
	if err != nil || len(merged.Sources) != 2 || merged.Sources[1].ID != "S2" || merged.Sources[0].Excerpt != "an expanded excerpt" || !slices.Equal(merged.Sources[0].Queries, []string{"first", "second"}) || !slices.Equal(merged.Uncovered, []string{"third"}) || !merged.Collected.Equal(next.Collected) {
		t.Fatal(merged, err)
	}
	if len(first.Sources[0].Queries) != 1 || first.Sources[0].Excerpt != "sample" {
		t.Fatal("input mutated")
	}
	if _, err = research.Merge(first); err == nil {
		t.Fatal("needed a second round")
	}
	next.Sources[0].Queries = []string{"forged"}
	if _, err = research.Merge(first, next); err == nil {
		t.Fatal("unknown query")
	}
}

func TestEncyclopedia(t *testing.T) {
	var active atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if active.Add(1) != 1 {
			t.Error("Wikipedia requests overlapped")
		}
		defer active.Add(-1)
		q := r.URL.Query()
		if r.URL.Path != "/w/api.php" || q.Get("gsrsearch") == "" || q.Get("explaintext") != "1" || q.Get("gsrlimit") != "2" || r.Header.Get("Authorization") != "" {
			t.Error(r.URL)
		}
		fmt.Fprint(w, `{"batchcomplete":true,"query":{"pages":[{"index":2,"title":"two","fullurl":"https://example.org/two"},{"index":1,"title":"one","fullurl":"https://example.org/one","extract":"first"}]}}`)
	}))
	defer srv.Close()
	p := research.Wikipedia{BaseURL: srv.URL, Language: "zh"}
	e, err := research.Collect(t.Context(), p, research.Request{Queries: []string{"智能体", "数据"}, PerQuery: 2})
	if err != nil || len(e.Sources) != 2 || e.Sources[0].Excerpt != "first" || len(e.Sources[1].Queries) != 2 {
		t.Fatal(e, err)
	}
	p.Language = "foo.invalid"
	if _, err = p.Search(t.Context(), "foo", 2); err == nil {
		t.Fatal("unsafe language")
	}
}
