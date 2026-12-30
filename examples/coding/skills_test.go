package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/coding"
	"github.com/herlanai/omnix/pkg/llm"
)

type skillProbe struct {
	enabled bool
	name    string
	calls   int
}

func (*skillProbe) Name() string { return "offline" }

func (p *skillProbe) Chat(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	p.calls++
	want := []string{"list_files", "read_file", "search_files"}
	if p.enabled {
		want = append(want, "skill")
	}
	want = append(want, "symbols")
	var names []string
	for _, tool := range req.Tools {
		names = append(names, tool.Name)
	}
	if !slices.Equal(names, want) || strings.Contains(req.System, "Review changes") != p.enabled ||
		strings.Contains(req.System, "Hidden guidance") || strings.Contains(req.System, "private body") {
		return llm.Usage{}, fmt.Errorf("unexpected catalog or access: %v, %s", names, req.System)
	}
	if p.calls == 1 {
		// Request the tool even if it was not advertised. The first-step
		// scope and the registry independently enforce their restrictions.
		emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{
			ID: "load", Name: "skill", Input: map[string]any{"name": p.name},
		}})
		return llm.Usage{}, nil
	}
	last := req.Messages[len(req.Messages)-1].Content[0].ToolResult
	allowed := p.enabled && p.name == "review"
	if last == nil || last.ToolUseID != "load" || last.IsError == allowed || strings.Contains(last.Content, "private body") != allowed {
		return llm.Usage{}, fmt.Errorf("unexpected skill result: %+v", last)
	}
	emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "done"})
	return llm.Usage{}, nil
}

func TestExecuteProjectSkills(t *testing.T) {
	dir := t.TempDir()
	write := func(name, header string) {
		t.Helper()
		folder := filepath.Join(dir, ".agents", "skills", name)
		if err := os.MkdirAll(folder, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\n"+header+"\n---\nprivate body"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("review", "description: Review changes")
	write("manual", "description: Hidden guidance\nmodel-invocable: false")
	for _, probe := range []*skillProbe{
		{name: "review", enabled: true}, {name: "review"}, {name: "manual", enabled: true},
	} {
		if err := execute(t.Context(), dir, "Review", probe, coding.TaskOptions{LoadSkills: probe.enabled, Model: "offline"}); err != nil || probe.calls != 2 {
			t.Fatalf("probe %+v: %v", probe, err)
		}
	}
	write("malformed", "model-invocable: [")
	probe := &skillProbe{enabled: true}
	if err := execute(t.Context(), dir, "Review", probe, coding.TaskOptions{LoadSkills: true, Model: "offline"}); err == nil || probe.calls != 0 {
		t.Fatalf("invalid skill should stop before model invocation: calls=%d, err=%v", probe.calls, err)
	}
}
