package coding

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/herlanai/omnix/pkg/tools"
)

func TestSymbolsGoDeclarations(t *testing.T) {
	w, p := scanFixture(t, map[string]string{
		"pkg/a.go": `package pkg
import "x"
type (
	Cache[K, V any] struct{ Field V }
	Alias = string
)
const (
	Key = 1
	_ = 2
)
var first, second = 1, 2
//line generated.go:900
func Open() { type Local struct{}; var local string }
func (c *Cache[K, V]) Get(k K) V { panic(k) }
type Box[T any] struct{}
func (Box[T]) String() string { return "func Fake()" }
`,
		"pkg/b.txt":           "package pkg\ntype Ignore int",
		"pkg/vendor/dep.go":   "package dep\ntype Ignore int",
		"pkg/sub/pkg_test.go": "package sub\nfunc TestThing() {}",
		"other.go":            "package other\ntype Hidden int",
	})
	got := runScan(t, p, "symbols", map[string]any{"path": "pkg"})
	const want = `pkg/a.go:4: type Cache
pkg/a.go:5: type Alias
pkg/a.go:8: const Key
pkg/a.go:11: var first
pkg/a.go:11: var second
pkg/a.go:13: func Open
pkg/a.go:14: method Cache.Get
pkg/a.go:15: type Box
pkg/a.go:16: method Box.String
pkg/sub/pkg_test.go:2: func TestThing`
	if got != want {
		t.Fatalf("unexpected declarations:\n%s", got)
	}
	got = runScan(t, p, "symbols", map[string]any{"query": "cache.g", "ignore_case": true})
	if got != "pkg/a.go:14: method Cache.Get" {
		t.Fatalf("method query = %q", got)
	}
	got = runScan(t, p, "symbols", map[string]any{"glob": "*_test.go"})
	if got != "pkg/sub/pkg_test.go:2: func TestThing" {
		t.Fatalf("glob = %q", got)
	}
	p.WithTool(w.EditFileTool())
	r := p.Run(t.Context(), &tools.ToolCallRequest{Tool: "edit_file", Input: map[string]any{
		"path": "pkg/a.go", "old_string": "Open", "new_string": "Create",
	}}, nil)
	if !r.IsError || !strings.Contains(r.Error, "FS_NOT_OBSERVED") {
		t.Fatalf("edit after symbols: %+v", r)
	}
}

func TestSymbolsSkipInvalidFilesAndLinks(t *testing.T) {
	w, p := scanFixture(t, map[string]string{
		"a.go": "package p\nfunc Broken(",
		"b.go": "package p\n\x00",
		"c.go": "package p\nfunc Valid() {}",
	})
	if err := w.root.Symlink("c.go", "alias.go"); err != nil {
		t.Logf("symlink unavailable: %v", err)
	}
	got := runScan(t, p, "symbols", nil)
	if !strings.HasPrefix(got, "c.go:2: func Valid\n") || strings.Contains(got, "Broken") ||
		!strings.Contains(got, "syntax errors") || !strings.Contains(got, "binary") || strings.Contains(got, "alias.go") {
		t.Fatalf("invalid files: %q", got)
	}
	for _, input := range []map[string]any{{"query": ""}, {"query": "A\nB"}, {"path": ".."}, {"path": ".git"}, {"regex": true}} {
		if r := p.Run(t.Context(), &tools.ToolCallRequest{Tool: "symbols", Input: input}, nil); !r.IsError {
			t.Errorf("invalid arguments accepted: %v", input)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.SymbolsTool().Execute(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestSymbolsParallelPages(t *testing.T) {
	_, p := scanFixture(t, map[string]string{
		"a.go": "package p\nvar A1, B1, A2 int",
		"b.go": "package p\nvar A3, B2 int",
	})
	var wg sync.WaitGroup
	for i, want := range []string{
		"a.go:2: var A1\n[truncated, continue with offset=2]",
		"a.go:2: var A2\n[truncated, continue with offset=3]",
		"b.go:2: var A3",
	} {
		wg.Go(func() {
			input := map[string]any{"query": "A", "limit": 1, "offset": i + 1}
			r := p.Run(t.Context(), &tools.ToolCallRequest{Tool: "symbols", Input: input}, nil)
			if r.IsError || r.Value != want {
				t.Errorf("page %d: %+v", i+1, r)
			}
		})
	}
	wg.Wait()
}
