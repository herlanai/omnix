package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

func TestAgentDiscoversOnlyAfterSearchStep(t *testing.T) {
	n := 0
	p := tools.NewPipeline()
	for _, name := range []string{"stock", "secret_stock"} {
		p.WithTool(&tools.Tool{Name: name, Description: "仓库库存查询", Execute: func(context.Context, map[string]any) (any, error) {
			if name != "stock" {
				t.Error("unauthorized execution")
			}
			n++
			return "observed", nil
		}})
	}
	opts := AgentOptions{MaxSteps: 3, DeferredTools: []string{"stock", "secret_stock"}}
	step := 0
	a := testAgent(sharedAdapter{func(_ context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		step++
		if len(r.Tools) != 1 {
			t.Errorf("step %d, tools %+v", step, r.Tools)
			return llm.Usage{}, nil
		}
		switch step {
		case 1, 4:
			if r.Tools[0].Name != SearchToolsName {
				t.Errorf("unexpected initial schema %s", r.Tools[0].Name)
			}
			if step == 1 {
				emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: "discovery", Name: SearchToolsName, Input: map[string]any{"query": "库存"}}})
				emitCall(emit, "guessed", "stock")
			}
		case 2:
			var outputs []string
			for _, m := range r.Messages {
				for _, b := range m.Content {
					if b.ToolResult != nil {
						outputs = append(outputs, b.ToolResult.Content)
					}
				}
			}
			if r.Tools[0].Name != "stock" || n != 0 || len(outputs) != 2 || !strings.Contains(outputs[0], "stock") || strings.Contains(outputs[0], "secret") || !strings.Contains(outputs[1], "unavailable") {
				t.Errorf("incorrect admission %d %v", n, outputs)
			}
			emitCall(emit, "actual", "stock")
		case 3:
			if n != 1 {
				t.Errorf("call count %d", n)
			}
		}
		return llm.Usage{}, nil
	}}, p, opts)
	defer a.Dispose()
	opts.DeferredTools[0] = "secret_stock"
	a.Options().DeferredTools[0] = "secret_stock"
	a.SetPreStep(func(_ context.Context, _, _ uint64, msg []UserMessage) (PreStepDecision, error) {
		d := EnterPreStep(msg...)
		d.AllowedTools = []string{SearchToolsName, "stock"}
		return d, nil
	})
	runAndCheck(t, a, "find stock", session.ReasonFinished)
	runAndCheck(t, a, "fresh turn", session.ReasonFinished)
	if step != 4 || n != 1 || p.Lookup(SearchToolsName) != nil {
		t.Fatalf("step=%d executions=%d", step, n)
	}
}

func TestAgentFailureBudgetEnforcedAtDispatch(t *testing.T) {
	for _, ignore := range []bool{false, true} {
		t.Run(fmt.Sprintf("ignore=%v", ignore), func(t *testing.T) {
			var count, step int
			p := tools.NewPipeline().WithTool(&tools.Tool{Name: "query", Execute: func(context.Context, map[string]any) (any, error) {
				count++
				return nil, errors.New("private failure")
			}})
			a := testAgent(adapterFunc(func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
				step++
				if strings.Contains(req.System, "private failure") {
					t.Error("copied failure into system instructions")
				}
				if (step == 3) != strings.Contains(req.System, failureRepairPrompt) {
					t.Errorf("bad repair prompt on step %d", step)
				}
				if step == 4 {
					if len(req.Tools) != 0 || !strings.Contains(req.System, failureSummaryPrompt) {
						t.Error("no final summary guard")
					}
					if !ignore {
						emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "blocked"})
						return llm.Usage{}, nil
					}
				} else if len(req.Tools) != 1 {
					t.Error("tools disabled too soon")
				}
				emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: fmt.Sprint(step), Name: "query", Input: map[string]any{"q": "same"}}})
				return llm.Usage{}, nil
			}), p, AgentOptions{MaxSteps: 6, MaxConsecutiveToolFailures: 3})
			defer a.Dispose()
			want := session.ReasonFinished
			if ignore {
				want = session.ReasonInterrupted
			}
			runAndCheck(t, a, "try", want)
			if count != 3 || step != 4 {
				t.Fatalf("calls=%d steps=%d", count, step)
			}
		})
	}
}

func TestStopBatchOnlyOnPolicyDenial(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		ran := []string{}
		p := tools.NewPipeline().UsePre(tools.PreDecisionMiddleware(func(r *tools.ToolCallRequest) (tools.PreToolDecision, error) {
			if r.Tool == "denied" {
				return tools.PreDeny, nil
			}
			return tools.PreAllow, nil
		}, nil))
		for _, name := range []string{"failed", "read", "denied", "write"} {
			p.WithTool(&tools.Tool{Name: name, Execute: func(context.Context, map[string]any) (any, error) {
				ran = append(ran, name)
				if name == "failed" {
					return nil, errors.New("denied by pre-execute middleware")
				}
				return "ok", nil
			}})
		}
		step := 0
		a := testAgent(adapterFunc(func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
			step++
			if step == 1 {
				for _, name := range []string{"failed", "read", "denied", "write"} {
					emitCall(emit, name, name)
				}
			} else {
				last := req.Messages[len(req.Messages)-1].Content[0].ToolResult
				if last == nil || last.ToolUseID != "write" || last.IsError != enabled {
					t.Errorf("missing paired result %v", last)
				}
			}
			return llm.Usage{}, nil
		}), p, AgentOptions{StopBatchOnDenial: enabled, MaxParallelToolCalls: 3, MaxSteps: 2})
		runAndCheck(t, a, "attempt", session.ReasonFinished)
		a.Dispose()
		want := []string{"failed", "read"}
		if !enabled {
			want = append(want, "write")
		}
		if !slices.Equal(ran, want) {
			t.Errorf("ran %v, want %v", ran, want)
		}
	}
}
