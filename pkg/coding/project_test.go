package coding

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/fs"
)

func TestProjectInstructions(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	if s, err := w.ProjectInstructions(t.Context(), "."); s != "" || err != nil {
		t.Fatalf("empty project: %q, %v", s, err)
	}
	if err := w.root.MkdirAll("pkg/web", 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"AGENTS.md":              "  root  ",
		"AGENTS.override.md":     " \n",
		"pkg/AGENTS.md":          "ignored",
		"pkg/AGENTS.override.md": "overridden",
		"pkg/web/AGENTS.md":      "具体规则",
	} {
		if err := w.root.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	want := "## AGENTS.md\nroot\n\n## pkg/AGENTS.override.md\noverridden\n\n## pkg/web/AGENTS.md\n具体规则"
	if got, err := w.ProjectInstructions(t.Context(), "pkg/web"); err != nil || got != want {
		t.Fatalf("got %q, %v", got, err)
	}
	fileCall(t, w.EditFileTool(), map[string]any{"path": "AGENTS.md", "old_string": "root", "new_string": "changed"}, string(fs.FSErrNotObserved))
	if _, err := w.ProjectInstructions(t.Context(), "../outside"); fs.Code(err) != fs.FSErrSandboxDenied {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.ProjectInstructions(ctx, "."); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := w.root.WriteFile("pkg/AGENTS.override.md", []byte(strings.Repeat("a", 32<<10)), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := w.ProjectInstructions(t.Context(), "pkg"); got != "" || fs.Code(err) != fs.FSErrTooLarge {
		t.Fatalf("oversize instructions: len=%d err=%v", len(got), err)
	}
}

func TestProjectInstructionsRejectSymlinks(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	if err := w.root.Symlink("../outside", "AGENTS.md"); err != nil {
		t.Skip(err)
	}
	if _, err := w.ProjectInstructions(t.Context(), "."); fs.Code(err) != fs.FSErrSandboxDenied {
		t.Fatal(err)
	}
}
