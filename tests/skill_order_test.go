package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/coding"
	"github.com/herlanai/omnix/pkg/skills"
	"github.com/herlanai/omnix/pkg/tools"
	"github.com/herlanai/omnix/pkg/workflow"
)

func TestSkillOrderDeepSeekStream(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".agents", "skills")
	writeSkill(t, dir, "manual-only", "private-manual")
	for _, name := range []string{"inspect", "review", "unrouted"} {
		body := fmt.Sprintf("---\nname: %s\nschedule: when needed\n---\nprivate-%s", name, name)
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reg := skills.NewProject(root)
	if err := reg.ScanChecked(); err != nil {
		t.Fatal(err)
	}
	ws, err := coding.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	adapter := newDeepseekWithMock(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Stream   bool
			Messages []struct{ Role, Content string }
			Tools    []struct {
				Function struct {
					Name       string
					Parameters tools.JsonSchemaNode
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Stream || len(req.Messages) != 2 ||
			req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
			t.Errorf("invalid request: %+v err=%v", req, err)
			return
		}
		system, input := req.Messages[0].Content, req.Messages[1].Content
		w.Header().Set("Content-Type", "text/event-stream")
		var report string
		switch req.Model {
		case "planner":
			for _, hidden := range []string{"private-", ".agents", "unrouted", "manual-only"} {
				if strings.Contains(system+input, hidden) {
					t.Errorf("planner received %q", hidden)
				}
			}
			if !strings.Contains(input, "when needed") || len(req.Tools) != 1 || req.Tools[0].Function.Name != "submit_order" {
				t.Errorf("planner catalog or tools: %+v", req)
				return
			}
			stages := req.Tools[0].Function.Parameters.Properties["stages"]
			if stages == nil || stages.Items == nil || stages.Items.Properties["do"] == nil ||
				!slices.Equal(stages.Items.Properties["do"].Enum, []any{"inspect", "review"}) {
				t.Errorf("unexpected stage schema: %+v", stages)
			}
			fmt.Fprint(w, sseData(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"plan","function":{"name":"submit_order","arguments":"{\"stages\":["}}]}}]}`))
			fmt.Fprint(w, sseData(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"do\":\"inspect\"},{\"do\":\"review\"}]}"}}]},"finish_reason":"tool_calls"}]}`))
		case "inspector":
			if !strings.Contains(system, "private-inspect") || strings.Contains(system+input, "private-review") ||
				len(req.Tools) != 1 || req.Tools[0].Function.Name != "read_file" {
				t.Errorf("inspector scope: %+v", req)
			}
			report = `{"status":"complete","summary":"port 8080","evidence":"config.go:7"}`
		case "reviewer":
			type finding struct{ Skill, Summary, Evidence string }
			var handoff struct{ Previous []finding }
			if !strings.Contains(system, "private-review") || strings.Contains(system+input, "private-inspect") || len(req.Tools) != 0 ||
				json.Unmarshal([]byte(input), &handoff) != nil || !slices.Equal(handoff.Previous, []finding{{"inspect", "port 8080", "config.go:7"}}) {
				t.Errorf("reviewer scope or handoff: %+v", req)
			}
			report = `{"status":"complete","summary":"confirmed","evidence":"matches expected port"}`
		default:
			t.Errorf("unexpected model %q", req.Model)
		}
		if report != "" {
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\n", report)
		}
		fmt.Fprint(w, sseData("[DONE]"))
	})
	scheduler := workflow.Scheduler{Registry: reg, Routes: map[string]workflow.SkillRoute{
		"inspect": {
			Adapter: adapter, Options: agent.AgentOptions{Model: "inspector"},
			Pipeline: ws.ReadOnlyPipeline(), AllowedTools: []string{"read_file"},
		},
		"review":      {Adapter: adapter, Options: agent.AgentOptions{Model: "reviewer"}},
		"manual-only": {Adapter: adapter},
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	order, err := scheduler.Propose(ctx, adapter, "planner", "Confirm the configured port.")
	if err != nil {
		t.Fatal(err)
	}
	results, err := order.Run(ctx)
	if err != nil || len(results) != 2 || results[0].Skill != "inspect" || results[1].Skill != "review" || results[1].Report.Summary != "confirmed" {
		t.Fatalf("results=%+v err=%v", results, err)
	}
}
