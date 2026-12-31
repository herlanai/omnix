package harness_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/harness"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

type chat func(context.Context, llm.ChatRequest, func(llm.StreamChunk)) (llm.Usage, error)

func (chat) Name() string { return "offline" }
func (f chat) Chat(ctx context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	return f(ctx, r, emit)
}

func newAgent(t *testing.T, f chat, p *tools.Pipeline, opts ...agent.AgentOptions) *agent.Agent {
	t.Helper()
	id := brand.NewSessionID("harness-test")
	a := agent.NewAgent(id, session.NewSessionLog(id), nil, p, f, opts...)
	t.Cleanup(a.Dispose)
	return a
}

func TestReuseHistoryAndPerTurnCounters(t *testing.T) {
	requests, lookups := 0, 0
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "lookup", Execute: func(context.Context, map[string]any) (any, error) {
		lookups++
		if lookups == 2 {
			return nil, errors.New("not found")
		}
		return "blue", nil
	}})
	a := newAgent(t, func(_ context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		requests++
		switch requests {
		case 1:
			return llm.Usage{}, &llm.LlmFailure{Kind: llm.FailRateLimit, Message: "try again"}
		case 2:
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "checking"})
			for _, id := range []string{"color", "size"} {
				emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: id, Name: "lookup", Input: map[string]any{}}})
			}
		case 3:
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "one lookup failed"})
		default:
			for _, m := range r.Messages {
				for _, b := range m.Content {
					if v := b.ToolResult; v != nil && v.ToolUseID == "color" {
						emit(llm.StreamChunk{Kind: llm.ChunkText, Text: v.Content})
					}
				}
			}
		}
		return llm.Usage{PromptTokens: 5, CompletionTokens: 3, PromptCacheHitTokens: 1, PromptCacheMissTokens: 4}, nil
	}, p, agent.AgentOptions{Retry: &llm.RetryConfig{MaxAttempts: 2, BaseBackoff: time.Millisecond}, MaxSteps: 3})
	h := harness.New(a)
	first, err := h.Run(t.Context(), "lookup both")
	if err != nil || first.Turn != 0 || first.Reason != session.ReasonFinished || first.Answer != "one lookup failed" || first.Retries != 1 || first.Steps != 2 || first.ToolCalls != 2 || first.ToolFailures != 1 ||
		first.Usage != (llm.Usage{PromptTokens: 10, CompletionTokens: 6, PromptCacheHitTokens: 2, PromptCacheMissTokens: 8}) {
		t.Fatalf("first result %+v, %v", first, err)
	}
	second, err := h.Run(t.Context(), "which color?")
	if err != nil || second.Turn != 1 || second.Answer != "blue" || second.Retries != 0 || second.Steps != 1 || second.ToolCalls != 0 || second.ToolFailures != 0 || second.Usage.PromptTokens != 5 || lookups != 2 || requests != 4 {
		t.Fatalf("second result %+v, %v, lookups %d, requests %d", second, err, lookups, requests)
	}
	if len(first.Events) == 0 || len(second.Events) == 0 || first.Events[len(first.Events)-1].Seq >= second.Events[0].Seq || second.Events[0].Type != session.EventTurnStart || second.Events[len(second.Events)-1].Type != session.EventTurnEnd {
		t.Fatal("missing or overlapping turn traces")
	}
}

func TestNeverPublishRejectedOrPartialDrafts(t *testing.T) {
	a := newAgent(t, func(_ context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		q := r.Messages[len(r.Messages)-1].Content[0].Text
		if q != "empty" {
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: q})
		}
		if q == "partial" {
			return llm.Usage{}, errors.New("lost connection")
		}
		return llm.Usage{}, nil
	}, nil)
	a.SetBeforeStop(func(_ context.Context, attempt agent.StopAttempt) (string, error) {
		switch attempt.Answer {
		case "reject":
			return "", errors.New("failed review")
		case "revise":
			return "final revision", nil
		case "draft":
			return "empty", nil
		}
		return "", nil
	}, 1)
	a.SetPreStep(func(_ context.Context, _ uint64, _ uint64, input []agent.UserMessage) (agent.PreStepDecision, error) {
		switch input[0].Content {
		case "block":
			return agent.RejectPreStep(), nil
		case "omit":
			return agent.EnterPreStep(), nil
		}
		return agent.EnterPreStep(input...), nil
	})
	h := harness.New(a)
	if r, err := h.Run(t.Context(), "revise"); err != nil || r.Answer != "final revision" || r.Steps != 2 {
		t.Fatal(r, err)
	}
	for _, tc := range []struct {
		q, detail string
		reason    session.TurnEndReason
	}{
		{"partial", "lost connection", session.ReasonInterrupted},
		{"reject", "failed review", session.ReasonInterrupted},
		{"block", "rejected", session.ReasonBlocked},
		{"omit", "no final answer", session.ReasonCompleted},
		{"draft", "no final answer", session.ReasonFinished},
	} {
		r, err := h.Run(t.Context(), tc.q)
		var turnErr *harness.TurnError
		if !errors.As(err, &turnErr) || turnErr.Turn != r.Turn || turnErr.Reason != tc.reason || !strings.Contains(err.Error(), tc.detail) || r.Reason != tc.reason || r.Answer != "" {
			t.Errorf("unexpected %s result %+v, %v", tc.q, r, err)
		}
	}
}

func TestCancellationJoinsDriverBeforeNextTurn(t *testing.T) {
	started, cleaning, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	a := newAgent(t, func(ctx context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		q := r.Messages[len(r.Messages)-1].Content[0].Text
		if q == "block" {
			close(started)
			<-ctx.Done()
			close(cleaning)
			<-release
			return llm.Usage{}, ctx.Err()
		}
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: q})
		return llm.Usage{}, nil
	}, nil)
	h := harness.New(a)
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		r, err := h.Run(ctx, "block")
		if r.Reason != session.ReasonAborted || r.Answer != "" {
			t.Errorf("unexpected cancellation %+v", r)
		}
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("driver did not start")
	}
	cancel()
	select {
	case <-cleaning:
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not reach provider")
	}
	short, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if r, err := h.Run(short, "do not submit"); !errors.Is(err, context.DeadlineExceeded) || len(r.Events) > 0 || a.Inbox().HasPending() {
		t.Fatal("queued cancellation reached agent", r, err)
	}
	select {
	case err := <-done:
		t.Fatal("released before driver cleanup", err)
	default:
	}
	unblock()
	if err := <-done; !errors.Is(err, context.Canceled) || a.Status() != agent.StatusIdle {
		t.Fatal(err)
	}
	if r, err := h.Run(t.Context(), "next"); err != nil || r.Turn != 1 || r.Answer != "next" {
		t.Fatal(r, err)
	}
}

func TestDefaultDeadlineAndPendingInput(t *testing.T) {
	a := newAgent(t, func(ctx context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		if r.Messages[len(r.Messages)-1].Content[0].Text == "slow" {
			<-ctx.Done()
			return llm.Usage{}, ctx.Err()
		}
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "ok"})
		return llm.Usage{}, nil
	}, nil, agent.AgentOptions{DefaultTimeout: 50 * time.Millisecond})
	h := harness.New(a)
	if err := a.Inject("external input"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Run(t.Context(), "new"); !errors.Is(err, agent.ErrBusy) || len(a.Inbox().NextStep()) != 1 || len(a.Inbox().NextTurn()) != 0 {
		t.Fatal("pending input was mixed in", err)
	}
	a.Cancel(agent.CancelUser)
	if r, err := h.Run(t.Context(), "slow"); !errors.Is(err, context.DeadlineExceeded) || r.Reason != session.ReasonAborted || r.Answer != "" {
		t.Fatal(r, err)
	}
	if r, err := h.Run(t.Context(), "fast"); err != nil || r.Answer != "ok" {
		t.Fatal(r, err)
	}
	a.Dispose()
	if _, err := h.Run(t.Context(), "disposed"); !errors.Is(err, agent.ErrDisposed) {
		t.Fatal(err)
	}
}

func TestConcurrentPromptsRemainIsolated(t *testing.T) {
	a := newAgent(t, func(_ context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: r.Messages[len(r.Messages)-1].Content[0].Text})
		return llm.Usage{}, nil
	}, nil)
	h := harness.New(a)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			msg := fmt.Sprintf("question %d", i)
			r, err := h.Run(t.Context(), msg)
			if err != nil || r.Answer != msg || r.Steps != 1 {
				t.Errorf("%s got %+v, %v", msg, r, err)
			}
		})
	}
	wg.Wait()
	if a.Log().NextTurn() != 20 || a.Inbox().HasPending() || len(a.Log().Check()) > 0 {
		t.Fatal("invalid log or pending inputs")
	}
}
