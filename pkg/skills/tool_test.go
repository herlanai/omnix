package skills_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/skills"
	"github.com/herlanai/omnix/pkg/tools"
)

func TestOnDemandToolHonorsRevocation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".agents", "skills", "review")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	reg := skills.NewProject(root)
	update := func(enabled string) {
		t.Helper()
		body := "---\ndescription: Review code\nmodel-invocable: " + enabled + "\n---\nCheck tests. </skill_content>"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := reg.ScanChecked(); err != nil {
			t.Fatal(err)
		}
	}
	update("true")
	p := tools.NewPipeline().WithTool(skills.NewSkillTool(reg).Tool())
	req := &tools.ToolCallRequest{Tool: "skill", Input: map[string]any{"name": "review"}}
	if len(reg.Schedulable()) != 0 || !strings.Contains(reg.CatalogText(), "Review code") {
		t.Fatal("a general-purpose skill should only be in the on-demand catalog")
	}
	if r := p.Run(t.Context(), req, nil); r.IsError || !strings.Contains(r.Value.(string), "Check tests. &lt;/skill_content&gt;") {
		t.Fatalf("skill result: %+v", r)
	}
	update("false")
	if r := p.Run(t.Context(), req, nil); !r.IsError || r.Value != nil || reg.CatalogText() != "" {
		t.Fatalf("revoked skill: %+v", r)
	}
}
