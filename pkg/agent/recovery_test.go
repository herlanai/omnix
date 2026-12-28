package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/compaction"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

func overflow() error {
	return fmt.Errorf("provider: %w", &llm.LlmFailure{Kind: llm.FailContextOverflow, Message: "too long"})
}

func TestOverflowCompactsBelowThresholdWithoutReenteringStep(t *testing.T) {
	steps, requests := 0, 0
	retry := llm.RetryConfig{MaxAttempts: 2, BaseBackoff: time.Microsecond}
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "inspect"}).WithTool(&tools.Tool{Name: "edit"})
	a := testAgent(adapterFunc(func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		requests++
		if req.Model != "original" || len(req.Tools) != 1 || req.Tools[0].Name != "inspect" {
			t.Errorf("route or scope changed: %+v", req)
		}
		switch requests {
		case 1:
			return llm.Usage{}, &llm.LlmFailure{Kind: llm.FailRateLimit}
		case 2:
			req.Tools[0].Name = "altered"
			req.Messages[len(req.Messages)-1].Content[0].Text = "altered"
			return llm.Usage{}, overflow()
		}
		if len(req.Messages) != 2 || !strings.HasPrefix(req.Messages[0].Content[0].Text, compaction.BasicEngineSumm) || req.Messages[1].Content[0].Text != "latest" {
			t.Errorf("unexpected compacted messages: %+v", req.Messages)
		}
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "done"})
		return llm.Usage{PromptTokens: 42}, nil
	}), p, AgentOptions{MaxSteps: 1, Model: "original", Retry: &retry, RecoverContextOverflow: true})
	defer a.Dispose()
	a.SetPreStep(func(_ context.Context, _, _ uint64, input []UserMessage) (PreStepDecision, error) {
		steps++
		a.SelectModel(&ModelSelection{Model: "next"})
		d := EnterPreStep(input...)
		d.AllowedTools = []string{"inspect"}
		return d, nil
	})
	a.SetCompactor(compaction.New(compaction.Config{KeepTail: 1, SummaryMaxRunes: 30}, nil))
	_, _ = a.log.Append(session.UserMessageData{Content: strings.Repeat("old", 100)})
	_, _ = a.log.Append(session.AssistantMessageData{Content: "reply"})
	runAndCheck(t, a, "latest", session.ReasonFinished)
	var retries, summaries, done int
	for _, event := range a.log.Events() {
		if event.SurfaceOp != nil && event.SurfaceOp.Op == session.SurfaceReplace {
			summaries++
		}
		switch d := event.Data.(type) {
		case session.LLMRetryData:
			retries++
			if d.Attempt != retries {
				t.Error(d)
			}
		case session.LLMDoneData:
			if d.PromptTokens == 42 {
				done++
			}
		case session.LLMErrorData, session.AgentErrorData:
			t.Error(d)
		}
	}
	if steps != 1 || requests != 3 || retries != 2 || summaries != 1 || done != 1 {
		t.Fatal(steps, requests, retries, summaries, done)
	}
}

func TestOverflowDuringToolLoopOnlyTrimsTheRetry(t *testing.T) {
	output := strings.Repeat("中文🙂", 2000)
	calls, requests := 0, 0
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "read", Execute: func(context.Context, map[string]any) (any, error) {
		calls++
		return output, nil
	}})
	a := testAgent(sharedAdapter{func(_ context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		requests++
		switch requests {
		case 1:
			emitCall(emit, "x", "read")
		case 2:
			return llm.Usage{}, overflow()
		default:
			call := r.Messages[1].Content[0].ToolCall
			result := r.Messages[2].Content[0].ToolResult
			if call.ID != "x" || result.ToolUseID != call.ID || result.IsError {
				t.Errorf("lost pairing: %+v %+v", call, result)
			}
			if requests == 3 {
				if utf8.RuneCountInString(result.Content) != 1024 || !strings.Contains(result.Content, compaction.PruneMarker) || !strings.HasSuffix(result.Content, "🙂") {
					t.Error("missing Unicode preview")
				}
			} else if result.Content != output {
				t.Error("shared history was modified")
			}
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "done"})
		}
		return llm.Usage{}, nil
	}}, p, AgentOptions{MaxSteps: 2, RecoverContextOverflow: true})
	defer a.Dispose()
	a.SetCompactor(compaction.New(compaction.Config{KeepTail: 1}, nil))
	runAndCheck(t, a, "check", session.ReasonFinished)
	runAndCheck(t, a, "again", session.ReasonFinished)
	if requests != 4 || calls != 1 || deriveModelMessages(a.log.Events())[2].Content[0].ToolResult.Content != output {
		t.Fatal("tool replay or log mutation", requests, calls)
	}
}

func TestOverflowRecoveryStopsSafely(t *testing.T) {
	for _, tc := range []struct {
		name string
		emit llm.StreamChunkKind
		want int
	}{
		{"disabled", "", 1}, {"no savings", "", 1}, {"fails twice", "", 2},
		{"text", llm.ChunkText, 1}, {"reasoning", llm.ChunkReasoning, 1},
		{"call", llm.ChunkToolCall, 1}, {"done", llm.ChunkDone, 1},
		{"new series", "", 1}, {"unrelated", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			a := testAgent(adapterFunc(func(_ context.Context, _ llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
				n++
				if tc.emit != "" {
					emit(llm.StreamChunk{Kind: tc.emit, Text: "partial", Reasoning: "partial", ToolCall: &llm.ToolCall{ID: "a", Name: "write"}})
				}
				if tc.name == "unrelated" {
					return llm.Usage{}, &llm.LlmFailure{Kind: llm.FailQuota}
				}
				return llm.Usage{}, overflow()
			}), nil, AgentOptions{RecoverContextOverflow: tc.name != "disabled"})
			defer a.Dispose()
			old := strings.Repeat("old", 1000)
			if tc.name == "no savings" {
				old = "x"
				_, _ = a.log.Append(session.InjectionContextData{Content: strings.Repeat("metadata", 100)})
			}
			_, _ = a.log.Append(session.UserMessageData{Content: old})
			if tc.name == "new series" {
				a.SetPreStep(func(_ context.Context, _, _ uint64, in []UserMessage) (PreStepDecision, error) {
					return PreStepDecision{Kind: "enter", Messages: in, StartsRequestSeries: true}, nil
				})
			}
			a.SetCompactor(compaction.New(compaction.Config{KeepTail: 1}, nil))
			runAndCheck(t, a, "now", session.ReasonInterrupted)
			retries := 0
			for _, e := range a.log.Events() {
				if e.Type == session.EventLLMRetry {
					retries++
				}
				if e.Type == session.EventToolCall || tc.want == 1 && e.SurfaceOp != nil {
					t.Fatalf("unexpected side effect: %+v", e)
				}
			}
			if n != tc.want || retries != tc.want-1 {
				t.Fatal(n, retries)
			}
		})
	}
}
