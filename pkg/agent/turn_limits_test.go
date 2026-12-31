package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

func TestHistoryTurnsKeepWholeToolExchanges(t *testing.T) {
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "read", Execute: func(_ context.Context, args map[string]any) (any, error) {
		return "result-" + args["id"].(string), nil
	}})
	var requests [][]llm.Message
	model := sharedAdapter{func(_ context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		requests = append(requests, r.Messages)
		last := r.Messages[len(r.Messages)-1].Content[0]
		if last.ToolResult == nil {
			emitCall(emit, last.Text+"-a", "read")
			emitCall(emit, last.Text+"-b", "read")
		} else {
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "done-" + last.ToolResult.ToolUseID})
		}
		return llm.Usage{}, nil
	}}
	opts := AgentOptions{MaxHistoryTurns: 1, MaxSteps: 2}
	a := testAgent(model, p, opts)
	defer a.Dispose()
	for _, q := range []string{"first", "second", "third"} {
		runAndCheck(t, a, q, session.ReasonFinished)
	}
	// Restoring a log must yield the same window as an incremental driver.
	resumed := NewAgent(a.ID, a.Log(), nil, p, model, opts)
	defer resumed.Dispose()
	runAndCheck(t, resumed, "fourth", session.ReasonFinished)
	full := deriveModelMessages(a.Log().Events())
	const perTurn = 5 // prompt, two-call declaration, two results, final text
	if len(full) != 4*perTurn || len(requests) != 8 {
		t.Fatal("durable history lost", len(full), len(requests))
	}
	for i, got := range requests {
		turn, step := i/2, i%2
		want := full[max(turn-1, 0)*perTurn : turn*perTurn+1+step*3]
		if !reflect.DeepEqual(got, want) {
			t.Errorf("request %d window split, mutated, or kept stale messages: got %+v want %+v", i, got, want)
		}
	}
}

func TestTurnToolBudgetRejectsEntireOverflowBatch(t *testing.T) {
	var ran []string
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "write", Execute: func(_ context.Context, args map[string]any) (any, error) {
		ran = append(ran, args["id"].(string))
		return "done", nil
	}})
	requests := 0
	a := testAgent(adapterFunc(func(_ context.Context, _ llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		requests++
		switch requests {
		case 1:
			emitCall(emit, "first", "write")
		case 2:
			emitCall(emit, "would-fit", "write")
			emitCall(emit, "overflow", "write")
		}
		return llm.Usage{}, nil
	}), p, AgentOptions{MaxToolCallsPerTurn: 2, MaxToolCallsPerStep: 3, MaxSteps: 3})
	defer a.Dispose()
	runAndCheck(t, a, "write", session.ReasonInterrupted)
	if requests != 2 || !slices.Equal(ran, []string{"first"}) || a.Log().HasToolCall("would-fit") || a.Log().HasToolCall("overflow") {
		t.Fatalf("over-budget calls dispatched or logged: %v", ran)
	}
}

func TestTurnToolBudgetAllowsOnlySummaryThenResets(t *testing.T) {
	requests, calls := 0, 0
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "lookup", Execute: func(context.Context, map[string]any) (any, error) {
		calls++
		return nil, errors.New("no match")
	}})
	a := testAgent(adapterFunc(func(ctx context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		requests++
		if requests%2 == 1 {
			if len(r.Tools) != 1 || !tools.ToolAllowed(ctx, "lookup") {
				t.Error("budget leaked across turns")
			}
			emitCall(emit, fmt.Sprint(requests), "lookup")
		} else {
			if len(r.Tools) != 0 || tools.ToolAllowed(ctx, "lookup") || !strings.Contains(r.System, "budget") {
				t.Error("summary step still allows tools")
			}
			if requests == 2 {
				emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "incomplete"})
			} else {
				emitCall(emit, "unauthorized", "lookup")
			}
		}
		return llm.Usage{}, nil
	}), p, AgentOptions{MaxToolCallsPerTurn: 1, MaxSteps: 2})
	defer a.Dispose()
	runAndCheck(t, a, "one", session.ReasonFinished)
	runAndCheck(t, a, "two", session.ReasonInterrupted)
	if requests != 4 || calls != 2 || a.Log().HasToolCall("unauthorized") {
		t.Fatal("over-budget summary call executed", requests, calls)
	}
}

func TestRunContextAdmissionAndCancellation(t *testing.T) {
	started := make(chan struct{})
	a := testAgent(adapterFunc(func(ctx context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		if r.Messages[len(r.Messages)-1].Content[0].Text == "wait" {
			close(started)
			<-ctx.Done()
			return llm.Usage{}, ctx.Err()
		}
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "ok"})
		return llm.Usage{}, nil
	}), nil)
	defer a.Dispose()
	if err := a.Inject("pending"); err != nil {
		t.Fatal(err)
	}
	if err := a.RunContext(t.Context(), "skip"); !errors.Is(err, ErrBusy) || len(a.Inbox().NextStep()) != 1 || len(a.Inbox().NextTurn()) != 0 {
		t.Fatal("pending inbox was consumed", err)
	}
	a.Cancel(CancelUser)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := a.RunContext(ctx, "wait"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("driver did not start")
	}
	if err := a.RunContext(t.Context(), "skip"); !errors.Is(err, ErrBusy) || a.Inbox().HasPending() {
		t.Fatal("busy turn accepted", err)
	}
	cancel()
	awaitIdle(t, a)
	seq := a.Log().LastSeq()
	if err := a.RunContext(ctx, "skip"); !errors.Is(err, context.Canceled) || a.Log().LastSeq() != seq {
		t.Fatal("canceled prompt enqueued", err)
	}
	runAndCheck(t, a, "next", session.ReasonFinished)
	var reasons []session.TurnEndReason
	for _, ev := range a.Log().Events() {
		if end, ok := ev.Data.(session.TurnEndData); ok {
			reasons = append(reasons, end.Reason)
		}
	}
	if !slices.Equal(reasons, []session.TurnEndReason{session.ReasonAborted, session.ReasonFinished}) {
		t.Fatal(reasons)
	}
}

func TestRunContextIntersectsToolPoliciesForOneTurn(t *testing.T) {
	type key string
	host := tools.WithAllowedTools(context.WithValue(t.Context(), key("host"), "base"), []string{"host", "both"})
	request := tools.WithAllowedTools(context.WithValue(t.Context(), key("request"), "once"), []string{"request", "both"})
	var ran []string
	p := tools.NewPipeline()
	for _, name := range []string{"host", "request", "both"} {
		p.WithTool(&tools.Tool{Name: name, Execute: func(_ context.Context, _ map[string]any) (any, error) {
			ran = append(ran, name)
			return "ok", nil
		}})
	}
	steps := 0
	a := testAgent(sharedAdapter{func(ctx context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		steps++
		var names []string
		for _, s := range r.Tools {
			names = append(names, s.Name)
		}
		want := []string{"both"}
		if steps > 2 {
			want = append(want, "host")
		}
		if !slices.Equal(names, want) || ctx.Value(key("host")) != "base" || (ctx.Value(key("request")) == "once") != (steps <= 2) {
			t.Errorf("step %d lost context or widened scope: %v", steps, names)
		}
		if steps%2 == 1 {
			for _, name := range []string{"host", "request", "both"} {
				emitCall(emit, fmt.Sprintf("%s-%d", name, steps), name)
			}
		} else {
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "ok"})
		}
		return llm.Usage{}, nil
	}}, p, AgentOptions{MaxSteps: 2})
	defer a.Dispose()
	a.SetRunContext(host, 0)
	if err := a.RunContext(request, "both policies"); err != nil {
		t.Fatal(err)
	}
	awaitIdle(t, a)
	runAndCheck(t, a, "host only", session.ReasonFinished)
	if steps != 4 || !slices.Equal(ran, []string{"both", "host", "both"}) || !tools.ToolAllowed(request, "request") || !tools.ToolAllowed(host, "host") {
		t.Fatal(steps, ran)
	}
}

func TestMutableRetryRetainsDiscoveryAndDoesNotReplayTools(t *testing.T) {
	for _, kind := range []llm.LlmFailureKind{llm.FailRateLimit, llm.FailContextOverflow} {
		t.Run(string(kind), func(t *testing.T) {
			var ran []string
			p := tools.NewPipeline()
			for _, name := range []string{"eager", "deferred"} {
				p.WithTool(&tools.Tool{Name: name, Execute: func(context.Context, map[string]any) (any, error) {
					ran = append(ran, name)
					return strings.Repeat("x", 2000), nil
				}})
			}
			attempt := 0
			a := testAgent(adapterFunc(func(_ context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
				attempt++
				switch attempt {
				case 1:
					emitCall(emit, "early", "eager")
				case 2, 3:
					if len(r.Tools) != 2 || r.Tools[0].Name != "eager" || r.Tools[1].Name != SearchToolsName || r.Tools[1].Parameters["type"] != "object" || r.Messages[0].Content[0].Text != "inspect" {
						t.Errorf("attempt %d lost or mutated discovery schema: %+v", attempt, r.Tools)
						return llm.Usage{}, errors.New("unexpected request")
					}
					if attempt == 2 {
						r.Tools[1].Name = "mutated"
						r.Tools[1].Parameters["type"] = "mutated"
						r.Messages[0].Content[0].Text = "mutated"
						return llm.Usage{}, &llm.LlmFailure{Kind: kind}
					}
					emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: "discover", Name: SearchToolsName, Input: map[string]any{"query": "deferred"}}})
				case 4:
					if len(r.Tools) != 2 || r.Tools[0].Name != "deferred" || r.Tools[1].Name != "eager" {
						t.Error("discovery result did not activate tool")
					}
					emitCall(emit, "later", "deferred")
				case 5:
					if len(r.Tools) != 0 {
						t.Error("discovery must count against the turn budget")
					}
					emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "done"})
				}
				return llm.Usage{}, nil
			}), p, AgentOptions{MaxSteps: 4, MaxToolCallsPerTurn: 3, DeferredTools: []string{"deferred"}, Retry: &llm.RetryConfig{MaxAttempts: 2, BaseBackoff: time.Microsecond}, RecoverContextOverflow: true})
			defer a.Dispose()
			runAndCheck(t, a, "inspect", session.ReasonFinished)
			if attempt != 5 || !slices.Equal(ran, []string{"eager", "deferred"}) {
				t.Fatal(attempt, ran)
			}
		})
	}
}
