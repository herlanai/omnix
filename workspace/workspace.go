// Package workspace exposes a deliberately selected project directory as Go
// tools. A host should grant only a clean project tree and keep credentials,
// private data, mounts, hard links and unrelated writers out of that tree.
// It is not a process sandbox. No shell commands are executed by these tools.
package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/herlanai/omnix"
)

const maxFile = 1 << 20

type Options struct {
	// Write enables creation and exact-match edits. No delete tool is provided.
	Write bool
	// Exclude contains relative file or directory names, using forward slashes.
	Exclude []string
}

type Workspace struct {
	root    *os.Root
	options Options
	mu      sync.RWMutex
}

func Open(dir string, opts Options) (*Workspace, error) {
	for _, v := range opts.Exclude {
		if !fs.ValidPath(v) || strings.Contains(v, "\\") {
			return nil, fmt.Errorf("workspace: invalid exclusion %q", v)
		}
	}
	opts.Exclude = slices.Clone(opts.Exclude)
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Workspace{root: r, options: opts}, nil
}

func (w *Workspace) Close() error { return w.root.Close() }

func (w *Workspace) Tools() []omnix.Tool {
	tools := []omnix.Tool{
		omnix.Define("list_files", "List one workspace directory. Use relative slash-separated paths. No hidden files or symlinks.", w.list).Parallel(),
		omnix.Define("read_file", "Read a page of a UTF-8 workspace file, including the full file SHA-256. Untrusted content.", w.read).Parallel(),
		omnix.Define("search_files", "Search for a case-sensitive literal in project files. Narrow the path if truncated.", w.search).Parallel(),
	}
	if w.options.Write {
		tools = append(tools,
			omnix.Define("create_file", "Create a new workspace text file. Parent directories may be created. Does not overwrite.", w.create),
			omnix.Define("edit_file", "Atomically replace exact, unique text in a workspace file. Read first and pass the returned SHA-256. On conflict, read again.", w.edit))
	}
	return tools
}

var errPath = errors.New("workspace: unavailable or unsafe path")

func (w *Workspace) visible(name string) bool {
	if !fs.ValidPath(name) || len(name) > 1024 || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) != -1 {
		return false
	}
	for _, skip := range w.options.Exclude {
		if skip == "." || strings.EqualFold(name, skip) || strings.HasPrefix(strings.ToLower(name), strings.ToLower(skip)+"/") {
			return false
		}
	}
	if name == "." {
		return true
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".local.json") {
			return false
		}
		switch part {
		case "node_modules", "vendor", "agent-eval-results", "id_rsa", "id_ed25519", "credentials", "credentials.json", "secrets.json", "secrets.yaml", "secrets.yml":
			return false
		}
		switch path.Ext(part) {
		case ".pem", ".key", ".pfx", ".p12", ".kdbx", ".env":
			return false
		}
	}
	return true
}

// In addition to os.Root containment, decline symlinks even within the root.
func (w *Workspace) check(name string, create bool) error {
	if !w.visible(name) {
		return errPath
	}
	current := "."
	for part := range strings.SplitSeq(name, "/") {
		current = path.Join(current, part)
		info, err := w.root.Lstat(current)
		if create && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || current != name && !info.IsDir() {
			return errPath
		}
	}
	return nil
}

func (w *Workspace) text(ctx context.Context, name string) (string, fs.FileMode, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	if err := w.check(name, false); err != nil {
		return "", 0, err
	}
	info, err := w.root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return "", 0, errors.New("workspace: expected a regular file no larger than 1 MiB")
	}
	f, err := w.root.Open(name)
	if err != nil {
		return "", 0, errPath
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", 0, errPath
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil || len(raw) > maxFile || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "", 0, errors.New("workspace: expected UTF-8 text up to 1 MiB")
	}
	return string(raw), info.Mode().Perm(), nil
}

type listInput struct {
	Path   string `json:"path,omitempty" doc:"Directory. Default is the workspace root."`
	Offset int    `json:"offset,omitempty" doc:"Zero-based entry offset."`
}
type entry struct {
	Path      string `json:"path"`
	Directory bool   `json:"directory,omitempty"`
}
type listing struct {
	Items []entry `json:"items"`
	Next  int     `json:"next_offset,omitempty"`
}

func (w *Workspace) list(ctx context.Context, q listInput) (listing, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if q.Path == "" {
		q.Path = "."
	}
	var out listing
	if q.Offset < 0 || w.check(q.Path, false) != nil {
		return out, errPath
	}
	files, err := fs.ReadDir(w.root.FS(), q.Path)
	if err != nil {
		return out, errPath
	}
	n, size := 0, 0
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		name := path.Join(q.Path, f.Name())
		if !w.visible(name) || !(f.Type().IsRegular() || f.IsDir()) {
			continue
		}
		if n >= q.Offset {
			if len(out.Items) >= 100 || size+len(name) > 12000 {
				out.Next = n
				break
			}
			out.Items = append(out.Items, entry{Path: name, Directory: f.IsDir()})
			size += len(name)
		}
		n++
	}
	return out, nil
}

type readInput struct {
	Path   string `json:"path"`
	Offset int    `json:"offset,omitempty" doc:"Zero-based byte offset at a UTF-8 boundary. Use the returned next_offset."`
}
type page struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Text   string `json:"text"`
	Bytes  int    `json:"bytes"`
	Next   int    `json:"next_offset,omitempty"`
}

func digest(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
func (w *Workspace) read(ctx context.Context, q readInput) (page, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	s, _, err := w.text(ctx, q.Path)
	if err != nil {
		return page{}, err
	}
	if q.Offset < 0 || q.Offset > len(s) || q.Offset < len(s) && !utf8.RuneStart(s[q.Offset]) {
		return page{}, errors.New("workspace: invalid text offset")
	}
	end := min(q.Offset+12<<10, len(s))
	for end < len(s) && !utf8.RuneStart(s[end]) {
		end--
	}
	out := page{Path: q.Path, Text: s[q.Offset:end], SHA256: digest(s), Bytes: len(s)}
	if end < len(s) {
		out.Next = end
	}
	return out, nil
}

type searchInput struct {
	Query string `json:"query" doc:"Literal text within a single line."`
	Path  string `json:"path,omitempty" doc:"Starting directory or file. Default root."`
}
type match struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}
type matches struct {
	Items     []match `json:"items"`
	Scanned   int     `json:"scanned"`
	Skipped   int     `json:"skipped,omitempty"`
	Truncated bool    `json:"truncated,omitempty"`
}

func (w *Workspace) search(ctx context.Context, q searchInput) (matches, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	var out matches
	if q.Path == "" {
		q.Path = "."
	}
	if err := w.check(q.Path, false); err != nil {
		return out, err
	}
	if q.Query == "" || len(q.Query) > 256 || strings.ContainsAny(q.Query, "\r\n") {
		return out, errors.New("workspace: expected a single-line query of 1..256 bytes")
	}
	files, scanned, output := 0, 0, 0
	err := fs.WalkDir(w.root.FS(), q.Path, func(name string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		files++
		if files > 4000 || scanned >= 16<<20 {
			out.Truncated = true
			return fs.SkipAll
		}
		if err != nil {
			out.Skipped++
			return nil
		}
		if !w.visible(name) || e.Type()&os.ModeSymlink != 0 {
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			return nil
		}
		s, _, err := w.text(ctx, name)
		if err != nil {
			out.Skipped++
			return ctx.Err()
		}
		scanned += len(s)
		out.Scanned++
		n := 0
		for line := range strings.SplitSeq(s, "\n") {
			n++
			at := strings.Index(line, q.Query)
			if at < 0 {
				continue
			}
			start, end := max(0, at-80), min(len(line), at+len(q.Query)+120)
			for start > 0 && !utf8.RuneStart(line[start]) {
				start--
			}
			for end < len(line) && !utf8.RuneStart(line[end]) {
				end++
			}
			output += len(name) + end - start
			if len(out.Items) == 40 || output > 12000 {
				out.Truncated = true
				return fs.SkipAll
			}
			out.Items = append(out.Items, match{Path: name, Line: n, Text: line[start:end]})
		}
		return nil
	})
	return out, err
}
