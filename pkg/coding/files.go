package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/fs"
	"github.com/herlanai/omnix/pkg/tools"
)

const maxReadOutput = 32 << 10

func objectSchema(properties map[string]*tools.JsonSchemaNode, required ...string) *tools.JsonSchemaNode {
	return &tools.JsonSchemaNode{
		Type: tools.TypeObject, Properties: properties, Required: required, AdditionalProperties: new(false),
	}
}

func filePathSchema() *tools.JsonSchemaNode {
	return &tools.JsonSchemaNode{Type: tools.TypeString, MinLength: new(1), Description: "Workspace-relative file path using / separators. No symlinks or .. components."}
}

// intArg accepts the numeric representations validated by tools.JsonSchemaNode.
func intArg(input map[string]any, name string, fallback int) int {
	switch n := input[name].(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	case float32:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		v, _ := n.Float64()
		return int(v)
	}
	return fallback
}

// ReadFileTool reports numbered lines and records the file's content version.
func (w *Workspace) ReadFileTool() *tools.Tool {
	return &tools.Tool{
		Name: "read_file", ParallelSafe: true,
		Description: "Read numbered lines of a UTF-8 file up to 1 MiB before editing. Output is limited to 32 KiB. Use offset to continue.",
		Schema: objectSchema(map[string]*tools.JsonSchemaNode{
			"path":   filePathSchema(),
			"offset": {Type: tools.TypeInteger, Minimum: new(1.0), Maximum: new(float64(maxFileBytes)), Default: 1, Description: "First line to read, starting at 1."},
			"limit":  {Type: tools.TypeInteger, Minimum: new(1.0), Maximum: new(500.0), Default: 200, Description: "Maximum number of lines."},
		}, "path"),
		Execute: w.readFile,
	}
}

func (w *Workspace) readFile(ctx context.Context, input map[string]any) (any, error) {
	name, _ := input["path"].(string)
	offset, limit := intArg(input, "offset", 1), intArg(input, "limit", 200)
	if offset < 1 || offset > maxFileBytes || limit < 1 || limit > 500 {
		return nil, fmt.Errorf("invalid offset or limit")
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	content, _, err := w.readText(ctx, name)
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	n := 0
	for line := range strings.Lines(strings.ReplaceAll(content, "\r\n", "\n")) {
		n++
		if n < offset {
			continue
		}
		line = strings.TrimSuffix(line, "\n")
		// Reserve room for line numbers, truncation, and the next page hint.
		if n >= offset+limit || out.Len() > 0 && out.Len()+len(line) > maxReadOutput-128 {
			fmt.Fprintf(&out, "[continue with offset=%d]", n)
			break
		}
		if len(line) > maxReadOutput-128 {
			end := maxReadOutput - 128
			for !utf8.RuneStart(line[end]) {
				end--
			}
			line = line[:end] + "… [line truncated]"
		}
		fmt.Fprintf(&out, "%d\t%s\n", n, line)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if n == 0 && offset == 1 {
		out.WriteString("[empty file]")
	} else if n < offset {
		return nil, fmt.Errorf("offset %d is past the end of %q (%d lines)", offset, name, n)
	}
	w.observe(name, content)
	return out.String(), nil
}

// EditFileTool replaces one unique literal in a previously read version.
func (w *Workspace) EditFileTool() *tools.Tool {
	return &tools.Tool{
		Name:        "edit_file",
		Description: "Replace a unique exact text match in a file previously read with read_file. Omit line numbers and include enough surrounding text to disambiguate. Use an empty new_string to delete the match.",
		Schema: objectSchema(map[string]*tools.JsonSchemaNode{
			"path":       filePathSchema(),
			"old_string": {Type: tools.TypeString, MinLength: new(1)},
			"new_string": {Type: tools.TypeString},
		}, "path", "old_string", "new_string"),
		Execute: w.editFile,
	}
}

func (w *Workspace) editFile(ctx context.Context, input map[string]any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, _ := input["path"].(string)
	edit, err := parseEdit(input)
	if err != nil {
		return nil, err
	}
	change := fileChange{name: name, edits: []textEdit{edit}}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.prepareEdit(ctx, &change); err != nil {
		return nil, err
	}
	if err := w.publishChange(ctx, &change); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Edited %q at line %d.", name, change.edits[0].line), nil
}

type textEdit struct {
	old, replacement string
	start, end, line int
}

type fileChange struct {
	name, after string
	edits       []textEdit // Empty for a new file.
	mode        os.FileMode
	expected    *fs.FsVersion
}

func parseEdit(input map[string]any) (textEdit, error) {
	old, _ := input["old_string"].(string)
	replacement, ok := input["new_string"].(string)
	if old == "" || !ok {
		return textEdit{}, fmt.Errorf("edit requires nonempty old_string and a new_string")
	}
	if err := validText(old); err != nil {
		return textEdit{}, err
	}
	if err := validText(replacement); err != nil {
		return textEdit{}, err
	}
	return textEdit{
		old:         strings.ReplaceAll(old, "\r\n", "\n"),
		replacement: strings.ReplaceAll(replacement, "\r\n", "\n"),
	}, nil
}

// prepareEdit resolves every match against the same observed snapshot. Callers
// hold w.mu across preparation and publication, including for a multi-file patch.
func (w *Workspace) prepareEdit(ctx context.Context, change *fileChange) error {
	name := change.name
	guard := w.observed.DecideEdit("", fs.FsTargetKey(name))
	if guard.Deny {
		return fileError(guard.DenyCode, "use read_file on %q before editing", name)
	}
	content, mode, err := w.readText(ctx, name)
	if err != nil {
		return err
	}
	if version(content) != *guard.EditVersion {
		return stale(name)
	}
	view := strings.ReplaceAll(content, "\r\n", "\n")
	for i := range change.edits {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := &change.edits[i]
		e.start = strings.Index(view, e.old)
		if e.start < 0 {
			return fileError(fs.FSErrEditNotFound, "old_string not found in %q (edit %d)", name, i+1)
		}
		if strings.Contains(view[e.start+1:], e.old) {
			return fileError(fs.FSErrAmbiguousEdit, "multiple matches in %q (edit %d). Include more surrounding text", name, i+1)
		}
		if e.old == e.replacement {
			return fmt.Errorf("edit would leave %q unchanged", name)
		}
		e.end = e.start + len(e.old)
		e.line = 1 + strings.Count(view[:e.start], "\n")
	}
	slices.SortFunc(change.edits, func(a, b textEdit) int { return a.start - b.start })
	var result strings.Builder
	raw, normalized := 0, 0
	for _, e := range change.edits {
		if e.start < normalized {
			return fileError(fs.FSErrAmbiguousEdit, "overlapping edits in %q at line %d", name, e.line)
		}
		// Map only the next span, preserving mixed line endings in untouched text.
		start, end := e.start, e.end
		if len(content) != len(view) {
			start = raw + rawOffset(content[raw:], e.start-normalized)
			end = start + rawOffset(content[start:], len(e.old))
			e.replacement = matchLineEnding(content, start, e.replacement)
		}
		result.WriteString(content[raw:start])
		result.WriteString(e.replacement)
		if result.Len() > maxFileBytes {
			return fileError(fs.FSErrTooLarge, "%q exceeds %d bytes", name, maxFileBytes)
		}
		raw, normalized = end, e.end
	}
	result.WriteString(content[raw:])
	change.after, change.mode, change.expected = result.String(), mode, guard.EditVersion
	if change.after == content {
		return fmt.Errorf("edits would leave %q unchanged", name)
	}
	return validText(change.after)
}

func matchLineEnding(content string, start int, replacement string) string {
	lineEnd := strings.IndexByte(content[start:], '\n')
	if lineEnd < 0 {
		lineEnd = strings.LastIndexByte(content, '\n')
	} else {
		lineEnd += start
	}
	if lineEnd > 0 && content[lineEnd-1] == '\r' {
		return strings.ReplaceAll(replacement, "\n", "\r\n")
	}
	return replacement
}

func (w *Workspace) publishChange(ctx context.Context, change *fileChange) error {
	if err := w.publish(ctx, change.name, change.after, change.mode, change.expected); err != nil {
		return err
	}
	if change.expected != nil {
		w.observe(change.name, change.after)
	}
	return nil
}

// rawOffset maps a byte offset in the LF-normalized view to the source.
func rawOffset(content string, offset int) int {
	for pos := 0; pos < offset; {
		i := strings.Index(content[pos:], "\r\n")
		if i < 0 || pos+i >= offset {
			break
		}
		offset++
		pos += i + 2
	}
	return offset
}

// WriteFileTool creates a new text file. Existing files are never overwritten.
func (w *Workspace) WriteFileTool() *tools.Tool {
	return &tools.Tool{
		Name:        "write_file",
		Description: "Create a new UTF-8 text file up to 1 MiB in an existing directory. For an existing file, use read_file then edit_file.",
		Schema: objectSchema(map[string]*tools.JsonSchemaNode{
			"path":    filePathSchema(),
			"content": {Type: tools.TypeString},
		}, "path", "content"),
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			name, _ := input["path"].(string)
			content, ok := input["content"].(string)
			if !ok {
				return nil, fmt.Errorf("write_file requires content")
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			if err := w.publish(ctx, name, content, 0o666, nil); err != nil {
				return nil, err
			}
			return fmt.Sprintf("Created %q (%d bytes).", name, len(content)), nil
		},
	}
}
