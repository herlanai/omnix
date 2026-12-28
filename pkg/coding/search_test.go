package coding

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/tools"
)

func scanFixture(t *testing.T, files map[string]string) (*Workspace, *tools.Pipeline) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	w := openFileWorkspace(t, dir)
	p := tools.NewPipeline().WithTool(w.ListFilesTool()).WithTool(w.SearchFilesTool())
	for _, tool := range p.Tools() {
		if !tool.ParallelSafe {
			t.Errorf("%s is not parallel safe", tool.Name)
		}
	}
	return w, p
}

func runScan(t *testing.T, p *tools.Pipeline, name string, input map[string]any) string {
	t.Helper()
	r := p.Run(t.Context(), &tools.ToolCallRequest{Tool: name, Input: input}, nil)
	if r.IsError {
		t.Fatalf("%s: %s", name, r.Error)
	}
	return r.Value.(string)
}

func TestListAndSearchFiles(t *testing.T) {
	_, p := scanFixture(t, map[string]string{
		"z.go": "a.b\n", "src/main.go": "one\r\n你好 a.b\r\naxb\r\n", "src/notes.md": "a.b",
		"src/nested/lib.go": "a.b", "src/node_modules/a.go": "a.b", ".git/a.go": "a.b", "vendor/a.go": "a.b",
	})
	got := runScan(t, p, "list_files", map[string]any{})
	if want := "src/main.go\nsrc/nested/lib.go\nsrc/notes.md\nz.go"; got != want {
		t.Fatalf("list = %q, want %q", got, want)
	}
	got = runScan(t, p, "search_files", map[string]any{"query": "a.b", "path": "src", "glob": "*.go"})
	if want := "src/main.go:2: 你好 a.b\nsrc/nested/lib.go:1: a.b"; got != want {
		t.Fatalf("search = %q, want %q", got, want)
	}
	got = runScan(t, p, "list_files", map[string]any{"limit": 1.0})
	if !strings.HasPrefix(got, "src/main.go\n[truncated") || strings.Contains(got, "lib.go") {
		t.Fatalf("limit = %q", got)
	}
	if got := runScan(t, p, "search_files", map[string]any{"query": "absent"}); got != "No matches." {
		t.Fatalf("empty search = %q", got)
	}
}

func TestSearchSkipsSmallBinariesWithinBudget(t *testing.T) {
	files := map[string]string{"z.go": "needle"}
	for i := range 40 {
		files[fmt.Sprintf("images/%d.png", i)] = "\x00"
	}
	_, p := scanFixture(t, files)
	if got := runScan(t, p, "search_files", map[string]any{"query": "needle"}); !strings.HasPrefix(got, "z.go:1: needle") {
		t.Fatalf("search stopped too early: %s", got)
	}
}

func TestSearchFilesSkipsNonTextAndBoundsOutput(t *testing.T) {
	long := strings.Repeat("字", 600) + "needle" + strings.Repeat("字", 600)
	_, p := scanFixture(t, map[string]string{
		"a.bin": "needle\x00", "b.bin": "needle\xff", "c.txt": "needle" + strings.Repeat("c", maxFileBytes),
		"z.txt": strings.Repeat(long+"\n", 100),
	})
	got := runScan(t, p, "search_files", map[string]any{"query": "needle", "limit": 200})
	if !utf8.ValidString(got) || len(got) > maxScanOutput || !strings.HasPrefix(got, "z.txt:1: …") ||
		!strings.Contains(got, "needle") || !strings.Contains(got, "[truncated") || !strings.Contains(got, "[skipped 3") {
		t.Fatalf("unexpected search output (length %d): %.120q", len(got), got)
	}
}

func TestSearchFilesParallelWithoutAuthorizingEdits(t *testing.T) {
	w, p := scanFixture(t, map[string]string{"a": "abcd"})
	p.WithTool(w.EditFileTool())
	var wg sync.WaitGroup
	for _, query := range []string{"a", "ab", "cd", "d"} {
		wg.Go(func() {
			r := p.Run(t.Context(), &tools.ToolCallRequest{Tool: "search_files", Input: map[string]any{"query": query}}, nil)
			if r.IsError || r.Value != "a:1: abcd" {
				t.Errorf("query %q: %+v", query, r)
			}
		})
	}
	wg.Wait()
	r := p.Run(t.Context(), &tools.ToolCallRequest{Tool: "edit_file", Input: map[string]any{
		"path": "a", "old_string": "ab", "new_string": "x",
	}}, nil)
	if !r.IsError || !strings.Contains(r.Error, "FS_NOT_OBSERVED") {
		t.Fatalf("edit after search: %+v", r)
	}
}

func TestScanRejectsInvalidInputs(t *testing.T) {
	_, p := scanFixture(t, map[string]string{"file": "abc", ".git/config": "abc"})
	for _, input := range []map[string]any{
		{}, {"query": ""}, {"query": "a\nb"}, {"query": "a", "glob": "["}, {"query": "a", "path": ".."},
		{"query": "a", "path": "/tmp"}, {"query": "a", "path": ".git"}, {"query": "a", "path": "file"},
		{"query": "a", "limit": 0}, {"query": "a", "limit": 201}, {"query": "a", "unknown": true},
	} {
		if r := p.Run(t.Context(), &tools.ToolCallRequest{Tool: "search_files", Input: input}, nil); !r.IsError {
			t.Errorf("accepted %v", input)
		}
	}
}

func TestScanSkipsLinks(t *testing.T) {
	w, p := scanFixture(t, map[string]string{"src/file": "needle"})
	if err := w.root.Symlink("src", "alias"); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := w.root.Symlink(t.TempDir(), "outside"); err != nil {
		t.Fatal(err)
	}
	if got := runScan(t, p, "list_files", nil); got != "src/file" {
		t.Fatalf("listed links: %q", got)
	}
	for _, dir := range []string{"alias", "outside"} {
		r := p.Run(t.Context(), &tools.ToolCallRequest{Tool: "list_files", Input: map[string]any{"path": dir}}, nil)
		if !r.IsError {
			t.Errorf("allowed link %q", dir)
		}
	}
}

func TestScanWorkLimitsAndCancellation(t *testing.T) {
	w, _ := scanFixture(t, map[string]string{"x": "text"})
	s := fileScan{workspace: w, query: "absent", results: 1}
	if err := s.walk(t.Context(), "."); err != fs.SkipAll {
		t.Fatalf("entry budget: %v", err)
	}
	s.entries = maxScanEntries
	if err := s.walk(t.Context(), "."); err != fs.SkipAll {
		t.Fatalf("byte budget: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.ListFilesTool().Execute(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}
