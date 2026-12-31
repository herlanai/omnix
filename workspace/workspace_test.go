package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func setup(t *testing.T) (string, *Workspace) {
	t.Helper()
	root := t.TempDir()
	w, err := Open(root, Options{Write: true, Exclude: []string{"reserved", "session.json"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return root, w
}
func TestBoundaries(t *testing.T) {
	ctx := t.Context()
	root, w := setup(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "private.txt"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{".env", "credentials.json", "config.local.json", "test.pem", "session.json"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("credentials.json", filepath.Join(root, "alias.txt")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../private.txt", "a/../b", "/dev/null", ".git/config", "c:\\foo", "outside/private.txt", "alias.txt", "reserved/file", "RESERVED/file", "session.json", "test.pem", "config.local.json", ".env", "a//b", "foo:key"} {
		if _, err := w.read(ctx, readInput{Path: p}); err == nil {
			t.Fatal("read", p)
		}
		if _, err := w.create(ctx, createInput{Path: p, Text: "overwrite"}); err == nil {
			t.Fatal("write", p)
		}
	}
	if _, err := w.create(ctx, createInput{Path: "visible/readme.txt", Text: "find this\nprivate copy"}); err != nil {
		t.Fatal(err)
	}
	list, err := w.list(ctx, listInput{})
	if err != nil || len(list.Items) != 1 || list.Items[0].Path != "visible" || !list.Items[0].Directory {
		t.Fatal(list, err)
	}
	found, err := w.search(ctx, searchInput{Query: "private"})
	if err != nil || len(found.Items) != 1 || found.Items[0].Path != "visible/readme.txt" || found.Items[0].Line != 2 {
		t.Fatal(found, err)
	}
	if s, err := os.ReadFile(filepath.Join(outside, "private.txt")); err != nil || string(s) != "private" {
		t.Fatal("changed outside root")
	}
	ro, err := Open(root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if len(ro.Tools()) != 3 || len(w.Tools()) != 5 {
		t.Fatal("tools")
	}
	if _, err := ro.create(ctx, createInput{Path: "x"}); err == nil {
		t.Fatal("read-only")
	}
}

func TestEdits(t *testing.T) {
	ctx := t.Context()
	root, w := setup(t)
	const p = "src/main.go"
	before, err := w.create(ctx, createInput{Path: p, Text: "foo foo abc aaa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.create(ctx, createInput{Path: p, Text: "q"}); err == nil {
		t.Fatal("overwrote")
	}
	q := editInput{Path: p, SHA256: before.SHA256}
	for _, bad := range [][]replacement{nil, {{"foo", "bar"}}, {{"aa", "bar"}}, {{"", "bar"}}, {{"abc", "a"}, {"missing", "x"}}} {
		q.Edits = bad
		if _, err = w.edit(ctx, q); err == nil {
			t.Fatal(bad)
		}
		if got, _ := w.read(ctx, readInput{Path: p}); got.SHA256 != before.SHA256 {
			t.Fatal("partial update", bad)
		}
	}
	q.Edits = []replacement{{"abc", "xyz"}, {"aaa", "新"}}
	if err = os.Chmod(filepath.Join(root, p), 0750); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() { _, err := w.edit(ctx, q); results <- err })
	}
	wg.Wait()
	var changed, stale int
	for range 2 {
		switch err := <-results; {
		case errors.Is(err, ErrChanged):
			stale++
		case err == nil:
			changed++
		default:
			t.Fatal(err)
		}
	}
	if stale != 1 || changed != 1 {
		t.Fatal(changed, stale)
	}
	got, err := w.read(ctx, readInput{Path: p})
	if err != nil || got.Text != "foo foo xyz 新" || got.SHA256 == before.SHA256 {
		t.Fatal(got, err)
	}
	info, err := os.Stat(filepath.Join(root, p))
	if err != nil || info.Mode().Perm() != 0750 {
		t.Fatal(info, err)
	}
}

func TestUTF8PagingAndLimits(t *testing.T) {
	ctx := t.Context()
	_, w := setup(t)
	const name = "long.txt"
	text := "x" + strings.Repeat("数据", 4000)
	if _, err := w.create(ctx, createInput{name, text}); err != nil {
		t.Fatal(err)
	}
	var acc strings.Builder
	for i := 0; ; {
		got, err := w.read(ctx, readInput{name, i})
		if err != nil || !utf8.ValidString(got.Text) {
			t.Fatal(err)
		}
		acc.WriteString(got.Text)
		if got.Next == 0 {
			break
		}
		if got.Next <= i {
			t.Fatal("no progress")
		}
		i = got.Next
	}
	if acc.String() != text {
		t.Fatal("lossy pages")
	}
	if _, err := w.read(ctx, readInput{name, 2}); err == nil {
		t.Fatal("split rune")
	}
	if _, err := w.create(ctx, createInput{"large", strings.Repeat("A", maxFile+1)}); err == nil {
		t.Fatal("size")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := w.search(canceled, searchInput{Query: "数据"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
