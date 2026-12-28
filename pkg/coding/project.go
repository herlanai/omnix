package coding

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/herlanai/omnix/pkg/fs"
	"github.com/herlanai/omnix/pkg/instructions"
	"github.com/herlanai/omnix/pkg/tools"
)

// ReadOnlyPipeline registers only the three inspection tools. Add EditFileTool
// or WriteFileTool explicitly when the host authorizes that operation.
func (w *Workspace) ReadOnlyPipeline() *tools.Pipeline {
	return tools.NewPipeline().
		WithTool(w.ListFilesTool()).
		WithTool(w.SearchFilesTool()).
		WithTool(w.ReadFileTool())
}

// ProjectInstructions returns a snapshot of trusted project guidance from the
// workspace root to dir. The first nonempty AGENTS.override.md or AGENTS.md
// wins at each level. The caller decides whether to put it in a system prompt.
// Loading instructions does not grant an observation for editing a file.
func (w *Workspace) ProjectInstructions(ctx context.Context, dir string) (string, error) {
	const maxBytes = 32 << 10
	if err := ctx.Err(); err != nil {
		return "", err
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if err := w.checkPath(dir); err != nil {
		return "", err
	}
	info, err := w.root.Lstat(dir)
	if err != nil {
		return "", diskError(err)
	}
	if !info.IsDir() {
		return "", fileError(fs.FSErrNotDirectory, "%q is not a directory", dir)
	}
	root, err := filepath.Abs(w.root.Name())
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, ancestor := range instructions.AncestorChain(root, filepath.Join(root, filepath.FromSlash(dir))) {
		rel, err := filepath.Rel(root, ancestor)
		if err != nil {
			return "", err
		}
		for _, base := range []string{"AGENTS.override.md", "AGENTS.md"} {
			name := path.Join(filepath.ToSlash(rel), base)
			content, _, err := w.readText(ctx, name)
			if fs.Code(err) == fs.FSErrNotFound {
				continue
			}
			if err != nil {
				return "", err
			}
			content = strings.TrimSpace(content)
			if content == "" {
				continue
			}
			if out.Len() != 0 {
				out.WriteString("\n\n")
			}
			fmt.Fprintf(&out, "## %s\n%s", name, content)
			if out.Len() > maxBytes {
				return "", fileError(fs.FSErrTooLarge, "project instructions exceed %d bytes at %q", maxBytes, name)
			}
			break
		}
	}
	return out.String(), nil
}
