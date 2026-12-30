// Run go run ./examples/skill_order to diagnose a route mismatch offline.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/coding"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/skills"
	"github.com/herlanai/omnix/pkg/workflow"
)

//go:embed .agents/skills/*/SKILL.md
var fixtures embed.FS

func main() {
	results, err := demo(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("Offline order · two parallel inspections followed by a tool-free review")
	for _, result := range results {
		fmt.Printf("%s  %s (%s)\n", result.Skill, result.Report.Summary, result.Report.Evidence)
	}
}

func demo(ctx context.Context) ([]workflow.StageResult, error) {
	dir, err := os.MkdirTemp("", "omnix-order-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.CopyFS(dir, fixtures); err != nil {
		return nil, err
	}
	for role, path := range map[string]string{"client": "/v1/items", "server": "/v2/items"} {
		src := fmt.Sprintf("package api\n\nconst %sPath = %q\n", role, path)
		if err := os.WriteFile(filepath.Join(dir, role+".go"), []byte(src), 0600); err != nil {
			return nil, err
		}
	}
	registry := skills.NewProject(dir)
	if err := registry.ScanChecked(); err != nil {
		return nil, err
	}
	w, err := coding.Open(dir)
	if err != nil {
		return nil, err
	}
	defer w.Close()
	pipeline := w.ReadOnlyPipeline()
	inspect := func(role string) workflow.SkillRoute {
		return workflow.SkillRoute{
			Adapter: script{}, Pipeline: pipeline, AllowedTools: []string{"read_file"},
			Options: agent.AgentOptions{Model: role, MaxSteps: 2},
			Verify:  verifyRoute(dir, role),
		}
	}
	scheduler := workflow.Scheduler{
		Registry: registry, MaxParallel: 2,
		Routes: map[string]workflow.SkillRoute{
			"inspect-client": inspect("client"),
			"inspect-server": inspect("server"),
			"review":         {Adapter: script{}, Options: agent.AgentOptions{Model: "reviewer"}, AllowedTools: []string{}},
		},
	}
	order, err := scheduler.Propose(ctx, script{}, "planner", "Check if the client and server use the same HTTP route.")
	if err != nil {
		return nil, err
	}
	return order.Run(ctx)
}

// The host chooses the file independently of the inspector's citation.
func verifyRoute(dir, role string) func(context.Context, workflow.StageResult) error {
	return func(_ context.Context, result workflow.StageResult) error {
		name := role + ".go"
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		report := result.Report
		declaration := fmt.Sprintf("const %sPath = %q", role, report.Summary)
		for i, line := range strings.Split(string(src), "\n") {
			if line == declaration && report.Evidence == fmt.Sprintf("%s:%d", name, i+1) {
				return nil
			}
		}
		return fmt.Errorf("cannot verify %q at %s in %s", report.Summary, report.Evidence, name)
	}
}

// Only the model is scripted. The scheduler creates real Agent sessions and
// the inspectors derive their evidence from numbered read_file results.
type script struct{}

func (script) Name() string { return "offline" }
func (script) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	if err := ctx.Err(); err != nil {
		return llm.Usage{}, err
	}
	report := workflow.RoundReport{Status: workflow.StatusComplete}
	switch req.Model {
	case "planner":
		emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{
			ID: "plan", Name: "submit_order", Input: map[string]any{"stages": []any{
				map[string]any{"do": "inspect-client", "prompt": "Read client.go", "group": 0.0},
				map[string]any{"do": "inspect-server", "prompt": "Read server.go", "group": 0.0},
				map[string]any{"do": "review", "prompt": "Compare the routes."},
			}},
		}})
		return llm.Usage{}, nil
	case "client", "server":
		if len(req.Tools) != 1 || req.Tools[0].Name != "read_file" {
			return llm.Usage{}, fmt.Errorf("expected read_file only")
		}
		last := req.Messages[len(req.Messages)-1].Content[0]
		path := req.Model + ".go"
		if last.ToolResult == nil {
			emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{
				ID: "read", Name: "read_file", Input: map[string]any{"path": path, "offset": 3},
			}})
			return llm.Usage{}, nil
		}
		if last.ToolResult.IsError {
			return llm.Usage{}, fmt.Errorf("read_file failed: %s", last.ToolResult.Content)
		}
		var line int
		if _, err := fmt.Sscanf(last.ToolResult.Content, "%d const "+req.Model+"Path = %q", &line, &report.Summary); err != nil {
			return llm.Usage{}, err
		}
		report.Evidence = fmt.Sprintf("%s:%d", path, line)
	case "reviewer":
		var input struct {
			Previous []struct{ Skill, Summary, Evidence string }
		}
		if err := json.Unmarshal([]byte(req.Messages[0].Content[0].Text), &input); err != nil {
			return llm.Usage{}, err
		}
		if len(req.Tools) != 0 || len(input.Previous) != 2 ||
			input.Previous[0].Skill != "inspect-client" || input.Previous[1].Skill != "inspect-server" {
			return llm.Usage{}, fmt.Errorf("review needs two reports and no tools")
		}
		client, server := input.Previous[0], input.Previous[1]
		report.Summary = "Routes match at " + client.Summary
		if client.Summary != server.Summary {
			report.Summary = fmt.Sprintf("Route mismatch. Client requests %s, server serves %s.", client.Summary, server.Summary)
		}
		report.Evidence = client.Evidence + ", " + server.Evidence
	default:
		return llm.Usage{}, fmt.Errorf("unknown model %q", req.Model)
	}
	data, err := json.Marshal(report)
	if err != nil {
		return llm.Usage{}, err
	}
	emit(llm.StreamChunk{Kind: llm.ChunkText, Text: string(data)})
	return llm.Usage{}, nil
}
