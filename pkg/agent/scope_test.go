package agent

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

type sharedAdapter struct{ adapterFunc }

func (sharedAdapter) ReadOnlyRequests() bool { return true }

func TestStepToolsControlBothSchemasAndExecution(t *testing.T) {
	var resolved, ran []string
	p := tools.NewPipeline()
	for _, name := range []string{"write", "read"} {
		p.WithTool(&tools.Tool{Name: name, Execute: func(context.Context, map[string]any) (any, error) {
			ran = append(ran, name)
			return "ok", nil
		}})
	}
	step := 0
	a := testAgent(sharedAdapter{func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		step++
		var names []string
		for _, tool := range req.Tools {
			names = append(names, tool.Name)
		}
		want := [][]string{{"read"}, {}, {"read", "write"}}[step-1]
		if !slices.Equal(names, want) {
			t.Errorf("step %d tools %v, want %v", step, names, want)
		}
		switch step {
		case 1:
			emitCall(emit, "denied", "write")
			emitCall(emit, "ok", "read")
		case 2:
			if result := req.Messages[2].Content[0].ToolResult; !result.IsError || result.ToolUseID != "denied" {
				t.Errorf("missing denial: %+v", result)
			}
			emitCall(emit, "hidden", "read")
		case 3:
			last := req.Messages[len(req.Messages)-1].Content[0].ToolResult
			if !last.IsError || last.ToolUseID != "hidden" {
				t.Errorf("unexpected result: %+v", last)
			}
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "done"})
		}
		return llm.Usage{}, nil
	}}, p, AgentOptions{MaxSteps: 3})
	defer a.Dispose()
	a.SetToolProvider(func(name string) *tools.Tool {
		resolved = append(resolved, name)
		return p.Lookup(name)
	})
	a.SetPreStep(func(_ context.Context, _ uint64, step uint64, in []UserMessage) (PreStepDecision, error) {
		d := EnterPreStep(in...)
		d.AllowedTools = [][]string{{"read"}, {}, nil}[step-1]
		return d, nil
	})
	runAndCheck(t, a, "inspect", session.ReasonFinished)
	if step != 3 || !slices.Equal(resolved, []string{"read"}) || !slices.Equal(ran, resolved) {
		t.Fatalf("steps=%d resolved=%v executed=%v", step, resolved, ran)
	}
}

func TestStepToolsRejectConfigurationErrors(t *testing.T) {
	a := testAgent(adapterFunc(func(_ context.Context, req llm.ChatRequest, _ func(llm.StreamChunk)) (llm.Usage, error) {
		if len(req.Messages) != 2 || req.Messages[0].Content[0].Text != "prior" || req.Messages[1].Content[0].Text != "later" {
			t.Errorf("unexpected history: %+v", req.Messages)
		}
		return llm.Usage{}, nil
	}), tools.NewPipeline())
	defer a.Dispose()
	_, _ = a.log.Append(session.UserMessageData{Content: "prior"})
	a.SetPreStep(func(_ context.Context, _, _ uint64, in []UserMessage) (PreStepDecision, error) {
		d := EnterPreStep(in...)
		d.StartsRequestSeries = true
		d.AllowedTools = []string{"typo"}
		return d, nil
	})
	runAndCheck(t, a, "inspect", session.ReasonInterrupted)
	a.SetPreStep(nil)
	runAndCheck(t, a, "later", session.ReasonFinished)
	for _, names := range [][]string{nil, {}, {"read"}} {
		b, err := json.Marshal(PreStepDecision{AllowedTools: names})
		var got PreStepDecision
		if err != nil || json.Unmarshal(b, &got) != nil || (got.AllowedTools == nil) != (names == nil) || !slices.Equal(got.AllowedTools, names) {
			t.Fatalf("scope changed after round trip: %s", b)
		}
	}
}

func TestStepToolsNarrowCachedRegistry(t *testing.T) {
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "read"}).WithTool(&tools.Tool{Name: "write"})
	a := testAgent(nil, p)
	defer a.Dispose()
	full, err := a.stepSchemas(t.Context(), true)
	if err != nil || len(full) != 2 {
		t.Fatal(full, err)
	}
	parent := tools.WithAllowedTools(t.Context(), []string{"write"})
	scoped, err := a.stepSchemas(tools.WithAllowedTools(parent, []string{"read", "write"}), true)
	if err != nil || len(scoped) != 1 || scoped[0].Name != "write" {
		t.Fatal(scoped, err)
	}
	if full[0].Name != "read" || full[1].Name != "write" {
		t.Fatalf("mutated shared registry: %v", full)
	}
}
