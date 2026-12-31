package artifact_test

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/herlanai/omnix/artifact"
)

func TestContentAddressed(t *testing.T) {
	dir := t.TempDir()
	s, err := artifact.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	put := func() {
		if _, err := s.Put(ctx, "report", "md", "text/markdown", []byte("hello")); err != nil {
			t.Error(err)
		}
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(put)
	}
	group.Wait()
	files, _ := os.ReadDir(dir)
	if len(files) != 1 {
		t.Fatal(files)
	}
	a, err := s.Put(ctx, "report", "md", "text/markdown", []byte("hello"))
	if err != nil || a.Bytes != 5 || s.Verify(ctx, a) != nil {
		t.Fatal(a, err)
	}
	if _, err = s.Read(ctx, "report", "../"+a.Location, 10); err == nil {
		t.Fatal("traversal")
	}
	if _, err = s.Read(ctx, "video", a.Location, 10); err == nil {
		t.Fatal("type confusion")
	}
	if _, err = s.Read(ctx, "report", a.Location, 4); err == nil {
		t.Fatal("size")
	}
	if err = os.WriteFile(filepath.Join(dir, a.Location), []byte("spoof"), 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.Verify(ctx, a), artifact.ErrIntegrity) {
		t.Fatal("tampering undetected")
	}
	if _, err = s.Put(ctx, "report", "md", "text/markdown", []byte("hello")); !errors.Is(err, artifact.ErrIntegrity) {
		t.Fatal(err)
	}
}
