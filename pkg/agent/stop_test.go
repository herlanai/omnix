package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/compaction"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

func TestBeforeStopResumesSameTurnThroughAdmission(t *testing.T) {
	ran, reviews, steps := 0, 0, 0
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "verify", Execute: func(context.Context, map[string]any) (any, error) {
		ran++
		return "ok", nil
	}})
	a := testAgent(adapterFunc(func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		steps++
		switch steps {
		case 1:
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "proposed"})
		case 2:
			if len(req.Tools) != 0 || len(req.Messages) != 3 || req.Messages[2].Content[0].Text != "verify first" {
				t.Errorf("feedback bypassed admission or history: %+v", req)
			}
			emitCall(emit, "forbidden", "verify")
		case 3:
			if r := req.Messages[len(req.Messages)-1].Content[0].ToolResult; r == nil || !r.IsError {
				t.Errorf("expected denied tool, got %+v", r)
			}
			emitCall(emit, "allowed", "verify")
		case 4:
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "verified"})
		}
		return llm.Usage{}, nil
	}), p, AgentOptions{MaxSteps: 4})
	defer a.Dispose()
	a.SetCompactor(compaction.New(compaction.Config{MaxTokens: 1, KeepTail: 1}, nil))
	a.SetPreStep(func(_ context.Context, _, step uint64, in []UserMessage) (PreStepDecision, error) {
		d := EnterPreStep(in...)
		if step == 2 {
			if len(in) != 1 || in[0].Source != "before_stop" {
				t.Errorf("unexpected source: %+v", in)
			}
			d.AllowedTools = []string{}
		}
		return d, nil
	})
	a.SetBeforeStop(func(_ context.Context, attempt StopAttempt) (string, error) {
		reviews++
		if reviews == 1 {
			if attempt != (StopAttempt{Step: 1, Answer: "proposed"}) {
				t.Errorf("first attempt: %+v", attempt)
			}
			return "verify first", nil
		}
		if attempt != (StopAttempt{Step: 4, Answer: "verified", Continuations: 1}) {
			t.Errorf("second attempt: %+v", attempt)
		}
		return "", nil
	}, 1)
	runAndCheck(t, a, "task", session.ReasonFinished)
	if steps != 4 || ran != 1 || reviews != 2 || a.log.NextTurn() != 1 {
		t.Fatalf("steps %d, tools %d, reviews %d, turns %d", steps, ran, reviews, a.log.NextTurn())
	}
}

func TestBeforeStopFailureBoundsAndCleanup(t *testing.T) {
	for _, tt := range []struct {
		name                   string
		limit, maxSteps, calls int
		want                   string
	}{
		{"no retries", 0, 0, 1, "completion rejected"},
		{"one retry", 1, 0, 2, "completion rejected"},
		{"step bound", 10, 2, 2, "step limit"},
		{"error", 3, 0, 1, "check failed"},
		{"panic", 3, 0, 1, "panicked"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			a := testAgent(adapterFunc(func(_ context.Context, _ llm.ChatRequest, _ func(llm.StreamChunk)) (llm.Usage, error) {
				calls++
				return llm.Usage{}, nil
			}), nil, AgentOptions{MaxSteps: tt.maxSteps})
			defer a.Dispose()
			a.SetBeforeStop(func(context.Context, StopAttempt) (string, error) {
				switch tt.name {
				case "error":
					return "", errors.New("check failed")
				case "panic":
					panic("invalid verifier")
				}
				return "retry", nil
			}, tt.limit)
			runAndCheck(t, a, "first", session.ReasonInterrupted)
			var failure string
			for _, ev := range a.log.Events() {
				if d, ok := ev.Data.(session.AgentErrorData); ok {
					failure = d.Message
				}
			}
			if calls != tt.calls || !strings.Contains(failure, tt.want) || NewInbox(a.log, InboxNotifications{}).HasPending() {
				t.Fatalf("calls=%d failure=%q", calls, failure)
			}
			a.SetBeforeStop(nil, 0)
			runAndCheck(t, a, "next", session.ReasonFinished)
		})
	}
}

func TestBeforeStopCancellation(t *testing.T) {
	a := testAgent(adapterFunc(func(context.Context, llm.ChatRequest, func(llm.StreamChunk)) (llm.Usage, error) {
		return llm.Usage{}, nil
	}), nil)
	defer a.Dispose()
	a.SetBeforeStop(func(ctx context.Context, _ StopAttempt) (string, error) {
		a.Cancel(CancelUser)
		return "never deliver", ctx.Err()
	}, 1)
	runAndCheck(t, a, "cancel", session.ReasonAborted)
	if a.Inbox().HasPending() {
		t.Fatal("feedback leaked to next turn")
	}
}
