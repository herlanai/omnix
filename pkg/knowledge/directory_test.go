package knowledge_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/knowledge"
)

func writeDoc(t *testing.T, root, path, content string) {
	t.Helper()
	name := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDirectorySelectionAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "sub/faq.MD", "退款申请")
	writeDoc(t, dir, "hello.txt", "营业时间")
	for _, name := range []string{".private/index.md", ".env.txt", "sub/.hidden.TXT", "other.csv", "notes.md.bak"} {
		writeDoc(t, dir, name, "secret")
	}
	store, err := knowledge.LoadDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeDoc(t, dir, "hello.txt", "secret")
	for q, id := range map[string]string{"退款": "sub/faq.MD", "营业": "hello.txt"} {
		got, err := store.Search(t.Context(), q, 5)
		if err != nil || len(got) != 1 || got[0].DocumentID != id || got[0].Title != id {
			t.Fatal(got, err)
		}
	}
	if got, err := store.Search(t.Context(), "secret", 5); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestDirectorySkipsLinkedFilesAndDirectories(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "corpus")
	writeDoc(t, dir, "public.txt", "hello")
	writeDoc(t, dir, ".hidden/private.txt", "secret")
	writeDoc(t, root, "outside/file.txt", "secret")
	for link, target := range map[string]string{
		"linked.txt": "../outside/file.txt", "external": "../outside", "hidden.txt": ".hidden/private.txt", "loop": ".",
	} {
		if err := os.Symlink(filepath.FromSlash(target), filepath.Join(dir, link)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	store, err := knowledge.LoadDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Search(t.Context(), "secret", 5); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestDirectoryRejectsInvalidOrOversizedCorpora(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		n          int
	}{
		{"empty", "", 0}, {"blank", "  ", 1}, {"encoding", "\xff", 1},
		{"file", strings.Repeat("x", (1<<20)+1), 1}, {"count", "text", 257},
		{"total", strings.Repeat("x", 1<<20), 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for i := range tc.n {
				writeDoc(t, dir, fmt.Sprintf("%d.md", i), tc.body)
			}
			if store, err := knowledge.LoadDirectory(dir); err == nil || store != nil {
				t.Error("accepted invalid corpus")
			}
		})
	}
}
