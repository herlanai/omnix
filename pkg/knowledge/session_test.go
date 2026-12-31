package knowledge_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/knowledge"
	"github.com/herlanai/omnix/pkg/tools"
)

type searchFunc func(context.Context, string, int) ([]knowledge.Chunk, error)

func (f searchFunc) Search(ctx context.Context, q string, n int) ([]knowledge.Chunk, error) {
	return f(ctx, q, n)
}

func newSession(t *testing.T, f searchFunc, opts knowledge.Options) *knowledge.Session {
	t.Helper()
	s, err := knowledge.NewSession(f, opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func passage(id string) knowledge.Chunk {
	return knowledge.Chunk{ID: id, DatasetID: "kb", DocumentID: "doc", Title: "说明", Content: "内容" + id, Score: 0.7}
}

func TestStableReferencesAcrossSearches(t *testing.T) {
	a, b := passage("a"), passage("b")
	reordered, changed, elsewhere := a, a, a
	reordered.Score = 0.3
	changed.Content = "更新后的内容"
	elsewhere.DatasetID = "other"
	s := newSession(t, func(_ context.Context, q string, n int) ([]knowledge.Chunk, error) {
		if n != 5 {
			t.Errorf("unexpected default limit %d", n)
		}
		if q == "first" {
			return []knowledge.Chunk{a, reordered, b}, nil
		}
		return []knowledge.Chunk{b, changed, reordered, elsewhere}, nil
	}, knowledge.Options{})
	first, err := s.Search(t.Context(), " first ")
	if err != nil || len(first) != 2 || first[0].Ref != "K1" || first[0].Score != a.Score || first[1].Ref != "K2" {
		t.Fatal(first, err)
	}
	second, err := s.Search(t.Context(), "second")
	if err != nil || len(second) != 4 || second[2].Score != reordered.Score {
		t.Fatal(second, err)
	}
	for i, want := range []string{"K2", "K3", "K1", "K4"} {
		if second[i].Ref != want {
			t.Fatalf("unstable ranking or ref at %d: %+v", i, second)
		}
	}
	first[0].Preview = "caller changed search result"
	s.Sources()[0].Preview = "caller changed snapshot"
	if got := s.Sources(); len(got) != 4 || got[0].Preview != a.Content {
		t.Fatal(got)
	}
	for ref, want := range map[string]knowledge.Chunk{"K1": a, "K2": b, "K3": changed, "K4": elsewhere} {
		if got, ok := s.Resolve(ref); !ok || got != want {
			t.Fatalf("%s = %+v, %t", ref, got, ok)
		}
	}
}

func TestRuneOffsetsAndCitationScope(t *testing.T) {
	c := passage("text")
	c.Content = "你✨好𠮷🙂abc"
	c.Title = strings.Repeat("🧭", 170)
	get := func(context.Context, string, int) ([]knowledge.Chunk, error) { return []knowledge.Chunk{c}, nil }
	s := newSession(t, get, knowledge.Options{PreviewRunes: 2, PageRunes: 3})
	hits, err := s.Search(t.Context(), "test")
	if err != nil || len(hits) != 1 || hits[0].Preview != "你✨" || !hits[0].Truncated || hits[0].NextOffset != 2 || utf8.RuneCountInString(hits[0].Title) != 160 {
		t.Fatal(hits, err)
	}
	for _, want := range []struct {
		offset, next int
		content      string
	}{{0, 3, "你✨好"}, {2, 5, "好𠮷🙂"}, {5, 0, "abc"}, {7, 0, "c"}} {
		p, err := s.Read("K1", want.offset)
		if err != nil || p.Ref != "K1" || p.Title != hits[0].Title || p.Offset != want.offset || p.NextOffset != want.next || p.Content != want.content {
			t.Fatal(p, err)
		}
	}
	for _, offset := range []int{-1, 8, 9} {
		if _, err := s.Read("K1", offset); err == nil {
			t.Errorf("accepted offset %d", offset)
		}
	}
	if s.CheckCitations("说明 [K1] 和 [K1]", true) != nil || s.CheckCitations("无资料", false) != nil {
		t.Error("rejected valid citation or abstention")
	}
	if s.CheckCitations("无引用", true) == nil {
		t.Error("missing required citation")
	}
	for _, bad := range []string{"[K0]", "[K01]", "[K2]", "[K1] + [K99]"} {
		if s.CheckCitations(bad, false) == nil {
			t.Errorf("accepted fabricated citation %s", bad)
		}
	}
	other := newSession(t, get, knowledge.Options{})
	if _, ok := other.Resolve("K1"); ok || other.CheckCitations("[K1]", false) == nil {
		t.Error("reference crossed sessions")
	}
	if _, err := other.Read("K1", 0); err == nil {
		t.Error("unretrieved passage was readable")
	}
}

func TestSessionValidationAndAtomicPublication(t *testing.T) {
	var hits []knowledge.Chunk
	var calls int
	f := searchFunc(func(context.Context, string, int) ([]knowledge.Chunk, error) { calls++; return hits, nil })
	if _, err := knowledge.NewSession(nil, knowledge.Options{}); err == nil {
		t.Error("accepted missing retriever")
	}
	for _, opts := range []knowledge.Options{{TopK: -1}, {TopK: 11}, {PageRunes: -1}, {PageRunes: 8001}, {PreviewRunes: -1}, {PreviewRunes: 2001}} {
		if _, err := knowledge.NewSession(f, opts); err == nil {
			t.Errorf("accepted bad limits %+v", opts)
		}
	}
	s := newSession(t, f, knowledge.Options{TopK: 2})
	for _, q := range []string{" ", "", "\xff", strings.Repeat("字", 4097)} {
		if _, err := s.Search(t.Context(), q); err == nil || calls != 0 {
			t.Errorf("invalid query reached retriever: %v", err)
		}
	}
	hits = []knowledge.Chunk{{Content: "\t "}}
	if got, err := s.Search(t.Context(), "empty"); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, corrupt := range []func(*knowledge.Chunk){
		func(c *knowledge.Chunk) { c.ID = "" },
		func(c *knowledge.Chunk) { c.DocumentID = "" },
		func(c *knowledge.Chunk) { c.DocumentID = " " },
		func(c *knowledge.Chunk) { c.ID = "\xff" },
		func(c *knowledge.Chunk) { c.DocumentID = "\xff" },
		func(c *knowledge.Chunk) { c.DatasetID = "\xff" },
		func(c *knowledge.Chunk) { c.Title = "\xff" },
		func(c *knowledge.Chunk) { c.Score = math.NaN() },
		func(c *knowledge.Chunk) { c.Score = math.Inf(-1) },
		func(c *knowledge.Chunk) { c.Content = "\xff" },
		func(c *knowledge.Chunk) { c.Content = strings.Repeat("x", (256<<10)+1) },
		func(c *knowledge.Chunk) { c.Title = strings.Repeat("x", 8193) },
	} {
		hits = []knowledge.Chunk{passage("good"), passage("bad")}
		corrupt(&hits[1])
		if _, err := s.Search(t.Context(), "bad"); err == nil || len(s.Sources()) != 0 {
			t.Error("invalid page was partially published")
		}
	}
	hits = []knowledge.Chunk{passage("a"), passage("b"), passage("c")}
	if got, err := s.Search(t.Context(), "ok"); err != nil || len(got) != 2 || got[0].Ref != "K1" || len(s.Sources()) != 2 {
		t.Fatal(got, err)
	}
}

func TestSessionLimitDoesNotRecycleReferences(t *testing.T) {
	s := newSession(t, func(_ context.Context, q string, _ int) ([]knowledge.Chunk, error) {
		return []knowledge.Chunk{passage(q)}, nil
	}, knowledge.Options{})
	for i := 1; i <= 64; i++ {
		if _, err := s.Search(t.Context(), fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	before := s.Sources()
	if _, err := s.Search(t.Context(), "overflow"); err == nil || !slices.Equal(before, s.Sources()) {
		t.Error("source budget not enforced atomically")
	}
	if got, err := s.Search(t.Context(), "1"); err != nil || len(got) != 1 || got[0].Ref != "K1" {
		t.Fatal(got, err)
	}
}

func TestToolPolicyAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	s := newSession(t, func(_ context.Context, q string, _ int) ([]knowledge.Chunk, error) {
		calls++
		if q == "stop" {
			cancel()
		}
		return []knowledge.Chunk{passage(q)}, nil
	}, knowledge.Options{})
	if _, err := s.Search(ctx, "stop"); !errors.Is(err, context.Canceled) || len(s.Sources()) != 0 {
		t.Fatal("canceled search published results", err)
	}
	if _, err := s.Search(ctx, "again"); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("canceled request reached retriever", err)
	}
	p := s.Register(tools.NewPipeline())
	run := func(ctx context.Context, name string, args map[string]any) *tools.ToolCallResult {
		return p.Run(ctx, &tools.ToolCallRequest{Tool: name, Input: args}, p.Lookup(name))
	}
	search, read := knowledge.SearchName, knowledge.ReadName
	all := tools.WithAllowedTools(t.Context(), []string{search, read})
	for _, args := range []map[string]any{{}, {"query": 42}, {"query": "q", "dataset_ids": []string{"secret"}}} {
		if !run(all, search, args).IsError {
			t.Error("accepted invalid or expanded search scope")
		}
	}
	if got := run(all, search, map[string]any{"query": "q"}); got.IsError || calls != 2 {
		t.Fatal(got)
	}
	readArgs := map[string]any{"ref": "K1", "offset": float64(1)}
	if got := run(all, read, readArgs); got.IsError || got.Value.(knowledge.Page).Content != "容q" {
		t.Fatal(got)
	}
	for _, scope := range [][]string{{read}, {search}, {}} {
		if !run(tools.WithAllowedTools(all, scope), read, readArgs).IsError {
			t.Errorf("read escaped scope %v", scope)
		}
	}
	if !run(ctx, read, readArgs).IsError || calls != 2 {
		t.Error("canceled read succeeded or retriggered retrieval")
	}
}

func TestSharedSessionConcurrency(t *testing.T) {
	s := newSession(t, func(context.Context, string, int) ([]knowledge.Chunk, error) {
		return []knowledge.Chunk{passage("shared")}, nil
	}, knowledge.Options{})
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			got, err := s.Search(t.Context(), "same")
			if err != nil || len(got) != 1 || got[0].Ref != "K1" || len(s.Sources()) != 1 {
				t.Errorf("duplicate publication %v %v", got, err)
			}
		})
	}
	wg.Wait()
}
