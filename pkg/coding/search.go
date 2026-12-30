package coding

import (
	"context"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path"
	"regexp"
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
	maxQueryRunes  = 256
)

type scanKind int

const (
	scanText scanKind = iota
	scanPaths
	scanGoSymbols
)

var errPageFull = errors.New("result page full")

func scanProperties() map[string]*tools.JsonSchemaNode {
	return map[string]*tools.JsonSchemaNode{
		"path":   {Type: tools.TypeString, MinLength: new(1), Default: ".", Description: "Workspace-relative directory, using / separators."},
		"glob":   {Type: tools.TypeString, MinLength: new(1), MaxLength: new(256), Description: "Optional file name pattern, e.g. *.go, matched in every visited directory."},
		"limit":  {Type: tools.TypeInteger, Minimum: new(1.0), Maximum: new(200.0), Default: 50},
		"offset": {Type: tools.TypeInteger, Minimum: new(1.0), Maximum: new(float64(maxScanBytes)), Default: 1, Description: "First matching result, starting at 1. To continue, reuse the same filters with the suggested offset."},
	}
}

func queryProperties(description string) map[string]*tools.JsonSchemaNode {
	props := scanProperties()
	props["query"] = &tools.JsonSchemaNode{Type: tools.TypeString, MinLength: new(1), MaxLength: new(maxQueryRunes), Description: description}
	props["ignore_case"] = &tools.JsonSchemaNode{Type: tools.TypeBoolean, Default: false, Description: "Match without case distinctions."}
	return props
}

// ListFilesTool lists regular files without reading their contents.
func (w *Workspace) ListFilesTool() *tools.Tool {
	return &tools.Tool{
		Name: "list_files", ParallelSafe: true,
		Description: "List workspace file paths recursively in stable order. Skips symlinks, version control and dependency directories.",
		Schema:      objectSchema(scanProperties()),
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			return w.scan(ctx, input, scanPaths)
		},
	}
}

// SearchFilesTool finds matching lines without recording file observations.
func (w *Workspace) SearchFilesTool() *tools.Tool {
	props := queryProperties("Single-line query, case-sensitive literal by default.")
	props["regex"] = &tools.JsonSchemaNode{Type: tools.TypeBoolean, Default: false, Description: "Interpret query as a Go regular expression, matched per line."}
	return &tools.Tool{
		Name: "search_files", ParallelSafe: true,
		Description: "Search UTF-8 files up to 1 MiB recursively. Returns path:line: text. Skips symlinks, version control and dependency directories. Use read_file before editing.",
		Schema:      objectSchema(props, "query"),
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			return w.scan(ctx, input, scanText)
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
	kind                    scanKind
	glob, query             string
	pattern                 *regexp.Regexp
	entries, bytes, results int
	offset, matched         int
	skipped, invalidGo      int
	out                     strings.Builder
}

func (s *fileScan) prepareQuery(input map[string]any) error {
	query, ok := input["query"].(string)
	if !ok && s.kind == scanGoSymbols {
		return nil
	}
	if query == "" || strings.ContainsAny(query, "\r\n") || utf8.RuneCountInString(query) > maxQueryRunes {
		return fmt.Errorf("query must be a single line of 1 to %d characters", maxQueryRunes)
	}
	s.query = query
	regex, _ := input["regex"].(bool)
	fold, _ := input["ignore_case"].(bool)
	if !regex && !fold {
		return nil
	}
	if !regex {
		query = regexp.QuoteMeta(query)
	}
	if fold {
		query = "(?i)" + query
	}
	pattern, err := regexp.Compile(query)
	if err != nil {
		return fmt.Errorf("invalid query: %w", err)
	}
	s.pattern = pattern
	return nil
}

func (w *Workspace) scan(ctx context.Context, input map[string]any, kind scanKind) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := fileScan{
		workspace: w, kind: kind, results: intArg(input, "limit", 50),
		offset: intArg(input, "offset", 1), entries: maxScanEntries, bytes: maxScanBytes,
	}
	if s.results < 1 || s.results > 200 || s.offset < 1 || s.offset > maxScanBytes {
		return nil, fmt.Errorf("invalid offset or limit")
	}
	if kind != scanPaths {
		if err := s.prepareQuery(input); err != nil {
			return nil, err
		}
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
	s.glob, _ = input["glob"].(string)
	if _, err := path.Match(s.glob, ""); err != nil || strings.Contains(s.glob, "/") {
		return nil, fmt.Errorf("invalid file name glob %q, use path to select a directory", s.glob)
	}
	switch err := s.walk(ctx, dir); err {
	case errPageFull:
		fmt.Fprintf(&s.out, "[truncated, continue with offset=%d]\n", s.matched)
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
	if s.invalidGo > 0 {
		fmt.Fprintf(&s.out, "[skipped %d Go files with syntax errors]\n", s.invalidGo)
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
		if s.kind == scanGoSymbols && !strings.HasSuffix(name, ".go") {
			continue
		}
		if s.kind == scanPaths {
			if err := s.add(file, 0, "", ""); err != nil {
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
	if s.kind == scanGoSymbols {
		return s.symbols(ctx, file, content)
	}
	if s.pattern == nil && !strings.Contains(content, s.query) {
		return ctx.Err()
	}
	number := 0
	for line := range strings.Lines(content) {
		if err := ctx.Err(); err != nil {
			return err
		}
		number++
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if err := s.add(file, number, "", line); err != nil {
			return err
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
	// A regex can match the entire file on one line. Bound even that match
	// so a single result cannot prevent the next page from making progress.
	end := min(len(line), max(start+512, match+min(length, maxQueryRunes*utf8.UTFMax)))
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

// add filters before counting matches. Only format results on this page.
// A zero line denotes a path listing, which has no query.
func (s *fileScan) add(file string, line int, prefix, text string) error {
	start, length := 0, len(s.query)
	if s.pattern != nil {
		loc := s.pattern.FindStringIndex(text)
		if loc == nil {
			return nil
		}
		start, length = loc[0], loc[1]-loc[0]
	} else if s.query != "" {
		start = strings.Index(text, s.query)
		if start < 0 {
			return nil
		}
	}
	s.matched++
	if s.matched < s.offset {
		return nil
	}
	if s.results <= 0 {
		return errPageFull
	}
	result := file
	if line > 0 {
		result = fmt.Sprintf("%s:%d: %s%s", file, line, prefix, snippet(text, start, length))
	}
	// Reserve space for truncation and skipped-file notices.
	if s.out.Len()+len(result)+1 > maxScanOutput-192 {
		return errPageFull
	}
	s.results--
	s.out.WriteString(result)
	s.out.WriteByte('\n')
	return nil
}
