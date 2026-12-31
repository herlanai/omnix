package knowledge

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// LoadDirectory indexes a host-selected directory of plain UTF-8 .md and
// .txt documents once. It skips symlink entries and hidden paths within
// that directory. Supply a dedicated, trusted, static corpus directory.
func LoadDirectory(dir string) (*Local, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("knowledge: open corpus: %w", err)
	}
	defer root.Close()
	const maxFile = 1 << 20
	remaining := 8 << 20
	var docs []Document
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if !d.Type().IsRegular() || (ext != ".md" && ext != ".txt") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		limit := min(maxFile, remaining)
		if info.Size() > int64(limit) || len(docs) >= 256 {
			return errors.New("knowledge: corpus exceeds 256 documents, 1 MiB per document or 8 MiB total")
		}
		f, err := root.Open(filepath.FromSlash(path))
		if err != nil {
			return err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, int64(limit+1)))
		if err != nil {
			return err
		}
		if len(b) > limit || !utf8.Valid(b) {
			return fmt.Errorf("knowledge: oversized or invalid UTF-8 document %q", path)
		}
		remaining -= len(b)
		text := strings.TrimSpace(string(b))
		if text != "" {
			docs = append(docs, Document{ID: path, Title: path, Content: text})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return nil, errors.New("knowledge: no visible, nonempty .txt or .md documents")
	}
	return NewLocal(docs)
}
