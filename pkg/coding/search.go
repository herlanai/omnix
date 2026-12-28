package coding

import (
	"context"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/fs"
	"github.com/herlanai/omnix/pkg/tools"
)

const (
	maxScanEntries = 20_000
	maxScanBytes   = 32 << 20
	maxScanOutput  = 16 << 10
)

func scanProperties() map[string]*tools.JsonSchemaNode {
	return map[string]*tools.JsonSchemaNode{
		"path":  {Type: tools.TypeString, MinLength: new(1), Default: ".", Description: "Workspace-relative directory, using / separators."},
		"glob":  {Type: tools.TypeString, MinLength: new(1), MaxLength: new(256), Description: "Optional file name pattern, e.g. *.go, matched in every visited directory."},
		"limit": {Type: tools.TypeInteger, Minimum: new(1.0), Maximum: new(200.0), Default: 50},
	}
}

// ListFilesTool lists regular files without reading their contents.
func (w *Workspace) ListFilesTool() *tools.Tool {
	return &tools.Tool{
		Name: "list_files", ParallelSafe: true,
		Description: "List workspace file paths recursively in stable order. Skips symlinks, version control and dependency directories.",
		Schema:      objectSchema(scanProperties()),
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			return w.scan(ctx, input, "")
		},
	}
}

// SearchFilesTool finds literal matches without recording file observations.
func (w *Workspace) SearchFilesTool() *tools.Tool {
	props := scanProperties()
	props["query"] = &tools.JsonSchemaNode{Type: tools.TypeString, MinLength: new(1), MaxLength: new(256), Description: "Case-sensitive literal text within a line."}
	return &tools.Tool{
		Name: "search_files", ParallelSafe: true,
		Description: "Search UTF-8 files up to 1 MiB recursively. Returns path:line: text. Skips symlinks, version control and dependency directories. Use read_file before editing.",
		Schema:      objectSchema(props, "query"),
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			query, _ := input["query"].(string)
			if query == "" || strings.ContainsAny(query, "\r\n") || utf8.RuneCountInString(query) > 256 {
				return nil, fmt.Errorf("query must be a single line of 1 to 256 characters")
			}
			return w.scan(ctx, input, query)
		},
	}
}

func ignoredName(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".hg", ".svn", "node_modules", "vendor", ".venv", "__pycache__":
		return true
	}
	return false
}

// Each invocation owns all traversal and output state, including work budgets.
type fileScan struct {
	workspace               *Workspace
	glob, query             string
	entries, bytes, results int
	skipped                 int
	out                     strings.Builder
}

func (w *Workspace) scan(ctx context.Context, input map[string]any, query string) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	dir, ok := input["path"].(string)
	if !ok {
		dir = "."
	}
	if err := w.checkPath(dir); err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(dir, "/") {
		if ignoredName(name) {
			return nil, fmt.Errorf("excluded directory %q", name)
		}
	}
	s := fileScan{
		workspace: w, query: query, results: min(200, intArg(input, "limit", 50)),
		entries: maxScanEntries, bytes: maxScanBytes,
	}
	s.glob, _ = input["glob"].(string)
	if _, err := path.Match(s.glob, ""); err != nil || strings.Contains(s.glob, "/") {
		return nil, fmt.Errorf("invalid file name glob %q, use path to select a directory", s.glob)
	}
	switch err := s.walk(ctx, dir); err {
	case iofs.SkipAll:
		s.out.WriteString("[truncated, narrow the path or glob]\n")
	case nil:
		if s.out.Len() == 0 {
			s.out.WriteString("No matches.\n")
		}
	default:
		return nil, err
	}
	if s.skipped > 0 {
		fmt.Fprintf(&s.out, "[skipped %d unreadable, binary or oversized files]\n", s.skipped)
	}
	return strings.TrimSuffix(s.out.String(), "\n"), nil
}

// Limit the directory read itself. WalkDir reads an entire directory before
// invoking its callback, even when very few results have been requested.
func (s *fileScan) walk(ctx context.Context, dir string) error {
	if strings.Count(dir, "/") >= 64 {
		return iofs.SkipAll
	}
	info, err := s.workspace.root.Lstat(dir)
	if err != nil {
		return diskError(err)
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a workspace directory, got %q", dir)
	}
	f, err := s.workspace.root.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return diskError(err)
	}
	entries, err := f.ReadDir(s.entries + 1)
	f.Close()
	if err != nil && err != io.EOF {
		return diskError(err)
	}
	s.entries -= len(entries)
	if s.entries < 0 {
		return iofs.SkipAll
	}
	slices.SortFunc(entries, func(a, b iofs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if ignoredName(name) || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n\\:") {
			continue
		}
		file := path.Join(dir, name)
		if entry.IsDir() {
			if err := s.walk(ctx, file); err != nil {
				return err
			}
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		if match, _ := path.Match(s.glob, name); s.glob != "" && !match {
			continue
		}
		if s.query == "" {
			if err := s.add(file); err != nil {
				return err
			}
		} else if err := s.search(ctx, file); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (s *fileScan) search(ctx context.Context, file string) error {
	if s.bytes < maxFileBytes {
		return iofs.SkipAll
	}
	content, _, err := s.workspace.readBounded(ctx, file)
	s.bytes -= len(content)
	if err != nil && fs.Code(err) != fs.FSErrTooLarge {
		// A failed read may have consumed part of the file.
		s.bytes -= maxFileBytes
	}
	if err != nil || validText(content) != nil {
		s.skipped++
		return ctx.Err()
	}
	if !strings.Contains(content, s.query) {
		return ctx.Err()
	}
	number := 0
	for line := range strings.SplitSeq(content, "\n") {
		if err := ctx.Err(); err != nil {
			return err
		}
		number++
		line = strings.TrimSuffix(line, "\r")
		if i := strings.Index(line, s.query); i >= 0 {
			if err := s.add(fmt.Sprintf("%s:%d: %s", file, number, snippet(line, i, len(s.query)))); err != nil {
				return err
			}
		}
	}
	return nil
}

// Show the matching region even when the line is minified or generated.
func snippet(line string, match, length int) string {
	if len(line) <= 512 {
		return line
	}
	start := max(0, match-96)
	for !utf8.RuneStart(line[start]) {
		start++
	}
	end := min(len(line), max(start+512, match+length))
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	text := line[start:end]
	if start > 0 {
		text = "…" + text
	}
	if end < len(line) {
		text += "…"
	}
	return text
}

func (s *fileScan) add(text string) error {
	// Reserve space for truncation and skipped-file notices.
	if s.results <= 0 || s.out.Len()+len(text)+1 > maxScanOutput-128 {
		return iofs.SkipAll
	}
	s.results--
	s.out.WriteString(text)
	s.out.WriteByte('\n')
	return nil
}
