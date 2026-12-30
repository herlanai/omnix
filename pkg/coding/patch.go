package coding

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/herlanai/omnix/pkg/fs"
	"github.com/herlanai/omnix/pkg/tools"
)

const (
	maxPatchChanges = 64
	maxPatchFiles   = 16
)

// ApplyPatchTool validates a set of exact replacements and creations before
// publishing any file. Register only when both edits and creations are allowed.
// Files are published individually. A failed batch reports the files already
// written so the caller can inspect them before retrying.
func (w *Workspace) ApplyPatchTool() *tools.Tool {
	item := objectSchema(map[string]*tools.JsonSchemaNode{
		"path":       filePathSchema(),
		"old_string": {Type: tools.TypeString, MinLength: new(1), Description: "Unique original text for an edit."},
		"new_string": {Type: tools.TypeString, Description: "Replacement text. An empty string removes the match."},
		"content":    {Type: tools.TypeString, Description: "Full text of a new file in an existing directory."},
	}, "path")
	return &tools.Tool{
		Name: "apply_patch",
		Description: "Batch up to 64 changes across 16 files. Use {path,old_string,new_string} for edits or {path,content} for creation. " +
			"Read existing files with read_file first. All edits match the original text and must be unique and non-overlapping. " +
			"Validates the entire batch before writing, then publishes one file at a time. Check partial failures before retrying.",
		Schema: objectSchema(map[string]*tools.JsonSchemaNode{
			"changes": {Type: tools.TypeArray, MinItems: new(1), MaxItems: new(maxPatchChanges), Items: item},
			"preview": {Type: tools.TypeBoolean, Default: false, Description: "Validate and show excerpts without writing."},
		}, "changes"),
		Execute: w.applyPatch,
	}
}

func (w *Workspace) applyPatch(ctx context.Context, input map[string]any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for key := range input {
		if key != "preview" && key != "changes" {
			return nil, fmt.Errorf("unsupported patch option %q", key)
		}
	}
	var preview bool
	if v, present := input["preview"]; present {
		var ok bool
		if preview, ok = v.(bool); !ok {
			return nil, fmt.Errorf("preview must be a boolean")
		}
	}
	files, err := groupChanges(input["changes"])
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(file.edits) > 0 {
			if err := w.prepareEdit(ctx, file); err != nil {
				return nil, err
			}
			continue
		}
		if err := w.checkPath(file.name); err != nil {
			return nil, err
		}
		if _, err := w.root.Lstat(file.name); err == nil {
			return nil, fileError(fs.FSErrNotObserved, "%q already exists. Use read_file then supply an edit", file.name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, diskError(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !preview {
		if err := w.publishPatch(ctx, files); err != nil {
			return nil, err
		}
	}
	return patchSummary(files, preview), nil
}

// Group by path while preserving the order of first appearance. Tool calls
// decoded from JSON contain []any. Go hosts can also pass []map[string]any.
func groupChanges(raw any) ([]*fileChange, error) {
	var rows []map[string]any
	switch changes := raw.(type) {
	case []map[string]any:
		rows = changes
	case []any:
		for i, v := range changes {
			row, ok := v.(map[string]any)
			if !ok || i >= maxPatchChanges {
				return nil, fmt.Errorf("expected up to %d change objects", maxPatchChanges)
			}
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 || len(rows) > maxPatchChanges {
		return nil, fmt.Errorf("expected 1 to %d changes", maxPatchChanges)
	}
	var files []*fileChange
	byName := make(map[string]*fileChange)
	for i, row := range rows {
		name, _ := row["path"].(string)
		if name == "" {
			return nil, fmt.Errorf("missing path in change %d", i+1)
		}
		content, create := row["content"]
		file := byName[name]
		if file == nil {
			if len(files) == maxPatchFiles {
				return nil, fmt.Errorf("at most %d files per patch", maxPatchFiles)
			}
			file = &fileChange{name: name, mode: 0o666}
			files = append(files, file)
			byName[name] = file
		} else if create || len(file.edits) == 0 {
			return nil, fmt.Errorf("cannot combine creation with other changes for %q", name)
		}
		if create {
			text, ok := content.(string)
			if !ok || len(row) != 2 {
				return nil, fmt.Errorf("creation requires only path and content in change %d", i+1)
			}
			if err := validText(text); err != nil {
				return nil, err
			}
			file.after = text
			continue
		}
		edit, err := parseEdit(row)
		if err != nil {
			return nil, err
		}
		if len(row) != 3 {
			return nil, fmt.Errorf("edit requires only path, old_string and new_string in change %d", i+1)
		}
		file.edits = append(file.edits, edit)
	}
	return files, nil
}

func (w *Workspace) publishPatch(ctx context.Context, files []*fileChange) error {
	written := make([]string, 0, len(files))
	for _, file := range files {
		if err := w.publishChange(ctx, file); err != nil {
			return fmt.Errorf("patch stopped at %q after writing %d/%d files %q: %w", file.name, len(written), len(files), written, err)
		}
		written = append(written, file.name)
	}
	return nil
}

func patchSummary(files []*fileChange, preview bool) string {
	var out strings.Builder
	if preview {
		out.WriteString("Preview only. No files written.\n")
	} else {
		fmt.Fprintf(&out, "Applied patch to %d file(s).\n", len(files))
	}
	for _, file := range files {
		if len(file.edits) == 0 {
			fmt.Fprintf(&out, "A %q (%d bytes)\n", file.name, len(file.after))
			if preview {
				fmt.Fprintf(&out, "+ %q\n", snippet(file.after, 0, 0))
			}
			continue
		}
		fmt.Fprintf(&out, "M %q (%d edits, %d bytes)\n", file.name, len(file.edits), len(file.after))
		if preview {
			for _, edit := range file.edits {
				// Show the first difference even with long disambiguating context.
				i := 0
				for i < len(edit.old) && i < len(edit.replacement) && edit.old[i] == edit.replacement[i] {
					i++
				}
				line := edit.line + strings.Count(edit.old[:i], "\n")
				fmt.Fprintf(&out, "@@ line %d @@\n- %q\n+ %q\n", line, snippet(edit.old, i, 0), snippet(edit.replacement, i, 0))
			}
		}
	}
	if out.Len() > maxReadOutput {
		head := out.String()[:maxReadOutput-32]
		return head[:strings.LastIndexByte(head, '\n')] + "\n[summary truncated]"
	}
	return strings.TrimSuffix(out.String(), "\n")
}
