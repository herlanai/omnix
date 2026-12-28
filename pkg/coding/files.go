package coding

import (
	"context"
	"encoding/json"
	"fmt"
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
	old, _ := input["old_string"].(string)
	replacement, ok := input["new_string"].(string)
	if old == "" || !ok {
		return nil, fmt.Errorf("edit_file requires nonempty old_string and a new_string")
	}
	if err := validText(old); err != nil {
		return nil, err
	}
	if err := validText(replacement); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	guard := w.observed.DecideEdit("", fs.FsTargetKey(name))
	if guard.Deny {
		return nil, fileError(guard.DenyCode, "use read_file on %q before editing", name)
	}
	content, mode, err := w.readText(ctx, name)
	if err != nil {
		return nil, err
	}
	if version(content) != *guard.EditVersion {
		return nil, stale(name)
	}
	// Match the view shown by read_file. Preserve untouched bytes even when
	// LF and CRLF coexist, and use the edited line's ending for inserted text.
	view := strings.ReplaceAll(content, "\r\n", "\n")
	old = strings.ReplaceAll(old, "\r\n", "\n")
	replacement = strings.ReplaceAll(replacement, "\r\n", "\n")
	i := strings.Index(view, old)
	if i < 0 {
		return nil, fileError(fs.FSErrEditNotFound, "old_string not found in %q", name)
	}
	if strings.Contains(view[i+1:], old) {
		return nil, fileError(fs.FSErrAmbiguousEdit, "multiple matches in %q. Include more surrounding text", name)
	}
	if old == replacement {
		return nil, fmt.Errorf("edit would leave %q unchanged", name)
	}
	start, end := i, i+len(old)
	if len(content) != len(view) {
		start, end = rawOffset(content, start), rawOffset(content, end)
		lineEnd := strings.IndexByte(content[start:], '\n')
		if lineEnd < 0 {
			lineEnd = strings.LastIndexByte(content, '\n')
		} else {
			lineEnd += start
		}
		if lineEnd > 0 && content[lineEnd-1] == '\r' {
			replacement = strings.ReplaceAll(replacement, "\n", "\r\n")
		}
	}
	after := content[:start] + replacement + content[end:]
	if err := w.publish(ctx, name, after, mode, guard.EditVersion); err != nil {
		return nil, err
	}
	w.observe(name, after)
	return fmt.Sprintf("Edited %q at line %d.", name, 1+strings.Count(view[:i], "\n")), nil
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
