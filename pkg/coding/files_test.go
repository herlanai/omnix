package coding

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/fs"
	"github.com/herlanai/omnix/pkg/tools"
)

func openFileWorkspace(t *testing.T, dir string) *Workspace {
	t.Helper()
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	return w
}

func fileCall(t *testing.T, tool *tools.Tool, input map[string]any, wantError string) string {
	t.Helper()
	p := tools.NewPipeline().WithTool(tool)
	out := p.Run(t.Context(), &tools.ToolCallRequest{Tool: tool.Name, Input: input}, nil)
	if out.IsError != (wantError != "") || !strings.Contains(out.Error, wantError) {
		t.Fatalf("%s: got %+v, want error containing %q", tool.Name, out, wantError)
	}
	value, _ := out.Value.(string)
	return value
}

func TestFileReadPages(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	if !w.ReadFileTool().ParallelSafe || w.EditFileTool().ParallelSafe || w.WriteFileTool().ParallelSafe {
		t.Fatal("only read_file should allow parallel execution")
	}
	if err := w.root.WriteFile("pages", []byte("first\r\n中�\r\nlast"), 0600); err != nil {
		t.Fatal(err)
	}
	read := w.ReadFileTool()
	got := fileCall(t, read, map[string]any{"path": "pages", "offset": float64(2), "limit": json.Number("1")}, "")
	if got != "2\t中�\n[continue with offset=3]" {
		t.Fatalf("unexpected page %q", got)
	}
	if got := fileCall(t, read, map[string]any{"path": "pages", "offset": 3}, ""); got != "3\tlast\n" {
		t.Fatalf("last page %q", got)
	}
	fileCall(t, read, map[string]any{"path": "pages", "offset": 4}, "past the end")
	fileCall(t, read, map[string]any{"path": "pages", "limit": 501}, "schema")
	fileCall(t, read, map[string]any{"path": "pages", "offset": 0}, "schema")
	fileCall(t, read, map[string]any{"path": "pages", "unknown": true}, "schema")
	if err := w.root.WriteFile("long", []byte("a"+strings.Repeat("字", maxReadOutput)+"\nlast"), 0600); err != nil {
		t.Fatal(err)
	}
	got = fileCall(t, read, map[string]any{"path": "long"}, "")
	if len(got) > maxReadOutput || !utf8.ValidString(got) || !strings.Contains(got, "truncated") || !strings.Contains(got, "offset=2") {
		t.Fatalf("invalid long-line page, len=%d", len(got))
	}
}

func TestFileEditGuardsAndLineEndings(t *testing.T) {
	dir := t.TempDir()
	w := openFileWorkspace(t, dir)
	const name = "script"
	const original = "aaa\r\none\r\ntwo\r\n"
	if err := w.root.WriteFile(name, []byte(original), 0751); err != nil {
		t.Fatal(err)
	}
	info, err := w.root.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"path": name, "old_string": "one\ntwo", "new_string": "three\nfour"}
	edit := w.EditFileTool()
	fileCall(t, edit, input, string(fs.FSErrNotObserved))
	fileCall(t, w.ReadFileTool(), map[string]any{"path": name}, "")
	fileCall(t, openFileWorkspace(t, dir).EditFileTool(), input, string(fs.FSErrNotObserved))
	fileCall(t, edit, map[string]any{"path": name, "old_string": "aa", "new_string": "bb"}, string(fs.FSErrAmbiguousEdit))
	fileCall(t, edit, map[string]any{"path": name, "old_string": "none", "new_string": ""}, string(fs.FSErrEditNotFound))
	fileCall(t, edit, map[string]any{"path": name, "old_string": "", "new_string": "x"}, "schema")
	fileCall(t, edit, map[string]any{"path": name, "old_string": "one", "new_string": "\x00"}, string(fs.FSErrNotText))

	// A timestamp and size check alone would miss this concurrent change.
	changed := strings.Replace(original, "aaa", "abc", 1)
	if err := w.root.WriteFile(name, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	if err := w.root.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	fileCall(t, edit, input, string(fs.FSErrStaleVersion))
	if got, err := w.root.ReadFile(name); err != nil || string(got) != changed {
		t.Fatalf("stale edit: %q %v", got, err)
	}

	fileCall(t, w.ReadFileTool(), map[string]any{"path": name}, "")
	fileCall(t, edit, input, "")
	fileCall(t, edit, map[string]any{"path": name, "old_string": "abc\n", "new_string": ""}, "")
	if got, err := w.root.ReadFile(name); err != nil || string(got) != "three\r\nfour\r\n" {
		t.Fatalf("after edit: %q %v", got, err)
	}
	if after, err := w.root.Stat(name); err != nil || after.Mode().Perm() != info.Mode().Perm() {
		t.Fatalf("permissions changed: %v %v", after, err)
	}
}

func TestFileCreateOnly(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	if err := w.root.Mkdir("lib", 0700); err != nil {
		t.Fatal(err)
	}
	write := w.WriteFileTool()
	fileCall(t, write, map[string]any{"path": "lib/new.txt", "content": "original"}, "")
	fileCall(t, write, map[string]any{"path": "lib/new.txt", "content": "overwrite"}, "already exists")
	fileCall(t, write, map[string]any{"path": "lib/binary", "content": "x\x00z"}, string(fs.FSErrNotText))
	fileCall(t, write, map[string]any{"path": "lib/huge", "content": strings.Repeat("x", maxFileBytes+1)}, string(fs.FSErrTooLarge))
	if got, err := w.root.ReadFile("lib/new.txt"); err != nil || string(got) != "original" {
		t.Fatalf("new file: %q %v", got, err)
	}
	if entries, err := os.ReadDir(filepath.Join(w.root.Name(), "lib")); err != nil || len(entries) != 1 {
		t.Fatalf("unexpected files: %v %v", entries, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := write.Execute(ctx, map[string]any{"path": "cancelled", "content": "x"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := w.root.Stat("cancelled"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestFileMixedEndings(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	const before = "a\r\nb\r\na\nb\nlast"
	if err := w.root.WriteFile("mixed", []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	fileCall(t, w.ReadFileTool(), map[string]any{"path": "mixed"}, "")
	fileCall(t, w.EditFileTool(), map[string]any{"path": "mixed", "old_string": "a\nb", "new_string": "other"}, string(fs.FSErrAmbiguousEdit))
	fileCall(t, w.EditFileTool(), map[string]any{"path": "mixed", "old_string": "b\nlast", "new_string": "末\n尾"}, "")
	if got, err := w.root.ReadFile("mixed"); err != nil || string(got) != "a\r\nb\r\na\n末\n尾" {
		t.Fatalf("mixed endings: %q %v", got, err)
	}
}

func TestFileReadAndWriteConfinement(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	outside := t.TempDir()
	for _, name := range []string{"../escape", "a/../b", "./name", "a\\b", filepath.Join(outside, "other")} {
		fileCall(t, w.ReadFileTool(), map[string]any{"path": name}, string(fs.FSErrSandboxDenied))
		fileCall(t, w.WriteFileTool(), map[string]any{"path": name, "content": "no"}, string(fs.FSErrSandboxDenied))
	}
	fileCall(t, w.ReadFileTool(), map[string]any{"path": "."}, string(fs.FSErrNotRegularFile))
	for name, content := range map[string]string{"nul": "a\x00b", "invalid": "\xff", "large": strings.Repeat("z", maxFileBytes+1)} {
		if err := w.root.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		want := fs.FSErrNotText
		if name == "large" {
			want = fs.FSErrTooLarge
		}
		fileCall(t, w.ReadFileTool(), map[string]any{"path": name}, string(want))
	}
	if err := w.root.Symlink(outside, "link"); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
	fileCall(t, w.ReadFileTool(), map[string]any{"path": "link"}, string(fs.FSErrSandboxDenied))
	fileCall(t, w.WriteFileTool(), map[string]any{"path": "link/escape", "content": "no"}, string(fs.FSErrSandboxDenied))
	if entries, err := os.ReadDir(outside); err != nil || len(entries) > 0 {
		t.Fatalf("outside workspace: %v %v", entries, err)
	}
}

func TestFileConcurrentReadsAndEdits(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	if err := w.root.WriteFile("data", []byte("start"), 0600); err != nil {
		t.Fatal(err)
	}
	read := w.ReadFileTool()
	fileCall(t, read, map[string]any{"path": "data"}, "")
	var group sync.WaitGroup
	for i := range 8 {
		group.Go(func() {
			if i%2 == 0 {
				if _, err := read.Execute(t.Context(), map[string]any{"path": "data"}); err != nil {
					t.Error(err)
				}
				return
			}
			_, err := w.EditFileTool().Execute(t.Context(), map[string]any{"path": "data", "old_string": "start", "new_string": "end"})
			if err != nil && fs.Code(err) != fs.FSErrEditNotFound {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if got, err := w.root.ReadFile("data"); err != nil || string(got) != "end" {
		t.Fatalf("final file: %q %v", got, err)
	}
}
