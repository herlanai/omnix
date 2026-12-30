package coding

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/fs"
)

func patchEdit(path, old, replacement string) map[string]any {
	return map[string]any{"path": path, "old_string": old, "new_string": replacement}
}

func patchCreate(path, text string) map[string]any {
	return map[string]any{"path": path, "content": text}
}

func checkPatchFile(t *testing.T, w *Workspace, name, want string) {
	t.Helper()
	if got, err := w.root.ReadFile(name); err != nil || string(got) != want {
		t.Fatalf("unexpected content for %q: %q, %v", name, got, err)
	}
}

func TestApplyPatchPreviewAndPublish(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	if err := w.root.Mkdir("pkg", 0700); err != nil {
		t.Fatal(err)
	}
	const original = "hello\r\nfirst\r\nsecond\nthird\nend"
	if err := w.root.WriteFile("pkg/source", []byte(original), 0750); err != nil {
		t.Fatal(err)
	}
	before, err := w.root.Stat("pkg/source")
	if err != nil {
		t.Fatal(err)
	}
	fileCall(t, w.ReadFileTool(), map[string]any{"path": "pkg/source"}, "")
	patch := w.ApplyPatchTool()
	if patch.ParallelSafe || w.ReadOnlyPipeline().Lookup(patch.Name) != nil {
		t.Fatal("apply_patch must be serial and opt-in")
	}
	// Input order differs from source order. The first replacement duplicates
	// the second match, which must still be unique in the original snapshot.
	input := map[string]any{"preview": true, "changes": []any{
		patchEdit("pkg/source", "second\nthird", "first\n末"),
		patchCreate("pkg/test", "test text"),
		patchEdit("pkg/source", "first\n", "one\ntwo\n"),
		patchEdit("pkg/source", "end", ""),
	}}
	preview := fileCall(t, patch, input, "")
	for _, expected := range []string{"No files written", "line 2", "line 3", "line 5", "pkg/test", "one", "末"} {
		if !strings.Contains(preview, expected) {
			t.Fatalf("expected %q in %q", expected, preview)
		}
	}
	checkPatchFile(t, w, "pkg/source", original)
	if _, err := w.root.Stat("pkg/test"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview created a file", err)
	}
	delete(input, "preview")
	got := fileCall(t, patch, input, "")
	if !strings.Contains(got, "2 file") || !strings.Contains(got, "3 edits") {
		t.Fatalf("unexpected patch summary %q", got)
	}
	checkPatchFile(t, w, "pkg/source", "hello\r\none\r\ntwo\r\nfirst\n末\n")
	checkPatchFile(t, w, "pkg/test", "test text")
	if after, err := w.root.Stat("pkg/source"); err != nil || after.Mode().Perm() != before.Mode().Perm() {
		t.Fatalf("permissions changed: %v %v", after, err)
	}
	// Existing observations follow published edits. New files still require a read.
	fileCall(t, w.EditFileTool(), patchEdit("pkg/source", "one", "1"), "")
	fileCall(t, w.EditFileTool(), patchEdit("pkg/test", "test", "more"), string(fs.FSErrNotObserved))
}

func TestApplyPatchPreflight(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	const original = "aaabbb"
	for _, name := range []string{"x", "y", "unread", "stale"} {
		if err := w.root.WriteFile(name, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		if name != "unread" {
			fileCall(t, w.ReadFileTool(), map[string]any{"path": name}, "")
		}
	}
	if err := w.root.WriteFile("stale", []byte("newer!"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		last       map[string]any
	}{
		{"unread", string(fs.FSErrNotObserved), patchEdit("unread", "aaa", "1")},
		{"stale", string(fs.FSErrStaleVersion), patchEdit("stale", "aaa", "1")},
		{"overlap", "overlapping", patchEdit("x", "ab", "2")},
		{"ambiguous", string(fs.FSErrAmbiguousEdit), patchEdit("y", "aa", "1")},
		{"missing", string(fs.FSErrEditNotFound), patchEdit("y", "c", "1")},
		{"unchanged", "unchanged", patchEdit("y", "aaa", "aaa")},
		{"oversized result", string(fs.FSErrTooLarge), patchEdit("y", "aaa", strings.Repeat("a", maxFileBytes))},
		{"duplicate create", "cannot combine", patchCreate("new", "again")},
		{"mixed operations", "cannot combine", patchEdit("new", "text", "other")},
		{"existing", "already exists", patchCreate("y", "overwrite")},
		{"binary", string(fs.FSErrNotText), patchCreate("other", "binary\x00")},
		{"outside", string(fs.FSErrSandboxDenied), patchCreate("../escape", "text")},
		{"missing parent", string(fs.FSErrNotFound), patchCreate("missing/new", "text")},
		{"invalid fields", "creation requires", map[string]any{"path": "z", "new_string": "z", "content": "q"}},
		{"missing replacement", "new_string", map[string]any{"path": "y", "old_string": "aaa"}},
		{"unsupported operation", "schema", map[string]any{"path": "y", "delete": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := map[string]any{"changes": []map[string]any{
				patchEdit("x", "aaa", "other"), patchCreate("new", "text"), tc.last,
			}}
			fileCall(t, w.ApplyPatchTool(), input, tc.want)
			checkPatchFile(t, w, "x", original)
			checkPatchFile(t, w, "y", original)
			checkPatchFile(t, w, "stale", "newer!")
			if _, err := w.root.Stat("new"); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("partial publication on validation failure", err)
			}
		})
	}
}

func TestApplyPatchBudgetsAndCancellation(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	patch := w.ApplyPatchTool()
	fileCall(t, patch, map[string]any{"changes": []any{}}, "schema")
	var changes []any
	for i := range maxPatchChanges + 1 {
		changes = append(changes, patchCreate(fmt.Sprint(i), ""))
	}
	fileCall(t, patch, map[string]any{"changes": changes}, "schema")
	fileCall(t, patch, map[string]any{"changes": changes[:maxPatchFiles+1]}, "at most")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := patch.Execute(ctx, map[string]any{"changes": changes[:1]}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := patch.Execute(t.Context(), map[string]any{"changes": changes[:1], "preview": "true"}); err == nil {
		t.Fatal("invalid preview flag accepted")
	}
	if _, err := patch.Execute(t.Context(), map[string]any{"changes": changes[:1], "dry_run": true}); err == nil {
		t.Fatal("misspelled preview flag accepted")
	}
	if _, err := w.root.Stat("0"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	long := "a" + strings.Repeat("文", 300)
	got := fileCall(t, patch, map[string]any{"changes": []any{patchCreate("file", long)}, "preview": true}, "")
	if len(got) > maxReadOutput || !utf8.ValidString(got) || !strings.Contains(got, "…") {
		t.Fatalf("bad excerpt: %q", got)
	}
	if err := w.root.WriteFile("long", []byte(long+"\nold"), 0600); err != nil {
		t.Fatal(err)
	}
	fileCall(t, w.ReadFileTool(), map[string]any{"path": "long"}, "")
	edit := patchEdit("long", long+"\nold", long+"\nnew")
	got = fileCall(t, patch, map[string]any{"changes": []any{edit}, "preview": true}, "")
	if !strings.Contains(got, "line 2") || !strings.Contains(got, "old") || !strings.Contains(got, "new") {
		t.Fatalf("first difference missing: %q", got)
	}
}

func TestPublishPatchReportsPartialFailure(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	files, err := groupChanges([]any{patchCreate("one", "one"), patchCreate("two", "two"), patchCreate("three", "three")})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a competing writer creating a file between preflight and publication.
	if err := w.root.WriteFile("two", []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	err = w.publishPatch(t.Context(), files)
	w.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "1/3") || !strings.Contains(err.Error(), "one") || !strings.Contains(err.Error(), "two") {
		t.Fatalf("expected partial publication report, got %v", err)
	}
	checkPatchFile(t, w, "one", "one")
	checkPatchFile(t, w, "two", "external")
	if _, err := w.root.Stat("three"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestConcurrentPatchesShareOneWorkspace(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	for _, name := range []string{"a", "b"} {
		if err := w.root.WriteFile(name, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
		fileCall(t, w.ReadFileTool(), map[string]any{"path": name}, "")
	}
	patch := w.ApplyPatchTool()
	var group sync.WaitGroup
	var results [2]error
	for i, value := range []string{"left", "right"} {
		group.Go(func() {
			_, results[i] = patch.Execute(t.Context(), map[string]any{"changes": []any{
				patchEdit("a", "original", value),
				patchEdit("b", "original", value),
			}})
		})
	}
	group.Wait()
	winner := "left"
	if results[0] != nil {
		winner = "right"
		results[0], results[1] = results[1], results[0]
	}
	if results[0] != nil || fs.Code(results[1]) != fs.FSErrEditNotFound {
		t.Fatalf("expected exactly one successful patch: %v", results)
	}
	checkPatchFile(t, w, "a", winner)
	checkPatchFile(t, w, "b", winner)
}
