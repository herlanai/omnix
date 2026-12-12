package agent

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/compaction"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

func runAndCheck(t *testing.T, a *Agent, input string, want session.TurnEndReason) {
	t.Helper()
	if err := a.Run(input); err != nil {
		t.Fatal(err)
	}
	awaitIdle(t, a)
	events := a.log.Events()
	if failures := session.VerifyInvariants(events); len(failures) > 0 {
		t.Fatal(failures)
	}
	var reason session.TurnEndReason
	for _, ev := range events {
		if d, ok := ev.Data.(session.TurnEndData); ok {
			reason = d.Reason
		}
	}
	if reason != want {
		t.Fatalf("reason=%s want %s", reason, want)
	}
}

func TestSteeringAtStepBoundaryAndResume(t *testing.T) {
	var a *Agent
	var prompts []string
	a = testAgent(adapterFunc(func(ctx context.Context, req llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
		for _, m := range req.Messages {
			if m.Role == llm.RoleUser {
				prompts = append(prompts, m.Content[0].Text)
			}
		}
		if len(prompts) == 2 {
			if err := a.Steer("correction"); err != nil {
				t.Error(err)
			}
			if err := a.Followup("later"); err != nil {
				t.Error(err)
			}
		}
		cb(llm.StreamChunk{Kind: llm.ChunkText, Text: "ok"})
		return llm.Usage{}, nil
	}), nil)
	defer a.Dispose()
	if err := a.Inject("context"); err != nil || a.Status() != StatusIdle {
		t.Fatal("inject woke driver", err)
	}
	runAndCheck(t, a, "start", session.ReasonFinished)
	if a.log.NextTurn() != 2 || strings.Join(prompts, ",") != "context,start,context,start,correction,context,start,correction,later" {
		t.Fatal(prompts)
	}
	if NewInbox(a.log, InboxNotifications{}).HasPending() {
		t.Fatal("replay resurrected input")
	}
	a.inbox.Push(a.log, session.InboxNextStep, UserMessage{Content: "parked", Source: "inject"})
	a.inbox.Push(a.log, session.InboxNextTurn, UserMessage{Content: "resume", Source: "followup"})
	resumed := NewAgent(a.ID, a.log, nil, nil, a.adapter)
	defer resumed.Dispose()
	if err := resumed.Resume(); err != nil {
		t.Fatal(err)
	}
	awaitIdle(t, resumed)
	if a.log.NextTurn() != 3 || NewInbox(a.log, InboxNotifications{}).HasPending() {
		t.Fatal("pending input was not consumed exactly once")
	}
	if !strings.HasSuffix(strings.Join(prompts, ","), "parked,resume") {
		t.Fatal(prompts)
	}
}

func TestAdmissionModelCaptureAndSeries(t *testing.T) {
	var requests []llm.ChatRequest
	f := adapterFunc(func(_ context.Context, r llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
		requests = append(requests, r)
		cb(llm.StreamChunk{Kind: llm.ChunkText, Text: "reply"})
		return llm.Usage{}, nil
	})
	a := testAgent(f, nil, AgentOptions{Model: "first", ReasoningEffort: "high"})
	defer a.Dispose()
	a.RegisterProvider("second", f)
	a.SetPreStep(func(_ context.Context, turn, step uint64, in []UserMessage) (PreStepDecision, error) {
		switch turn {
		case 0:
			a.SelectModel(&ModelSelection{Provider: "second", Model: "other"})
		case 1:
			return RejectPreStep(), nil
		case 2:
			return PreStepDecision{Kind: "enter", StartsRequestSeries: true, Messages: []UserMessage{{Content: "fresh"}}}, nil
		}
		return EnterPreStep(in...), nil
	})
	runAndCheck(t, a, "original", session.ReasonFinished)
	runAndCheck(t, a, "blocked", session.ReasonBlocked)
	runAndCheck(t, a, "rewritten", session.ReasonFinished)
	if len(requests) != 2 || requests[0].Model != "first" || requests[1].Model != "other" || requests[1].ReasoningEffort != "" || len(requests[1].Messages) != 1 || requests[1].Messages[0].Content[0].Text != "fresh" {
		t.Fatal(requests)
	}
	resumed := NewAgent(a.ID, a.log, nil, nil, f)
	defer resumed.Dispose()
	runAndCheck(t, resumed, "again", session.ReasonFinished)
	if len(requests[2].Messages) != 3 {
		t.Fatal("series boundary lost on replay")
	}
	a.SelectModel(&ModelSelection{Provider: "unknown"})
	runAndCheck(t, a, "private", session.ReasonInterrupted)
	if len(requests) != 3 {
		t.Fatal("unknown route fell back to another provider")
	}
}

func TestRetryAndUsage(t *testing.T) {
	cfg := llm.RetryConfig{MaxAttempts: 3, BaseBackoff: time.Microsecond}
	count := 0
	a := testAgent(adapterFunc(func(_ context.Context, _ llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
		count++
		if count == 2 {
			cb(llm.StreamChunk{Kind: llm.ChunkText, Text: "ok"})
			return llm.Usage{PromptTokens: 42, CompletionTokens: 3, PromptCacheHitTokens: 20}, nil
		}
		if count == 3 {
			cb(llm.StreamChunk{Kind: llm.ChunkText, Text: "partial"})
		}
		return llm.Usage{}, fmt.Errorf("wrapped: %w", &llm.LlmFailure{Kind: llm.FailRateLimit})
	}), nil, AgentOptions{Retry: &cfg})
	defer a.Dispose()
	cfg.MaxAttempts = 1
	runAndCheck(t, a, "first", session.ReasonFinished)
	runAndCheck(t, a, "second", session.ReasonInterrupted)
	var retries, done, failed int
	for _, ev := range a.log.Events() {
		switch d := ev.Data.(type) {
		case session.LLMRetryData:
			retries++
		case session.LLMDoneData:
			if d.PromptTokens == 42 && d.CompletionTokens == 3 && d.PromptCacheHitTokens == 20 {
				done++
			}
		case session.LLMErrorData:
			if d.Kind == string(llm.FailRateLimit) {
				failed++
			}
		}
	}
	if count != 3 || retries != 1 || done != 1 || failed != 1 {
		t.Fatal(count, retries, done, failed)
	}
}

func emitCall(cb func(llm.StreamChunk), id, name string) {
	cb(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: id, Name: name, Input: map[string]any{"id": id}}})
}

func TestParallelBatchesAndSerialBarrier(t *testing.T) {
	var active, peak, completed atomic.Int32
	var once sync.Once
	ready := make(chan struct{})
	read := &tools.Tool{Name: "read", ParallelSafe: true, Execute: func(ctx context.Context, m map[string]any) (any, error) {
		n := active.Add(1)
		defer active.Add(-1)
		if n == 2 {
			peak.Store(2)
			once.Do(func() { close(ready) })
		}
		if n > 2 {
			t.Error("concurrency exceeded")
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		completed.Add(1)
		return m["id"], nil
	}}
	barrier := &tools.Tool{Name: "write", Execute: func(context.Context, map[string]any) (any, error) {
		if active.Load() != 0 || completed.Load() != 3 {
			t.Error("barrier crossed")
		}
		return "w", nil
	}}
	steps := 0
	a := testAgent(adapterFunc(func(_ context.Context, r llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
		steps++
		if steps == 1 {
			for _, id := range []string{"a", "b", "c"} {
				emitCall(cb, id, "read")
			}
			emitCall(cb, "w", "write")
			emitCall(cb, "d", "read")
		} else {
			var order string
			for _, m := range r.Messages {
				for _, b := range m.Content {
					if b.ToolResult != nil {
						order += b.ToolResult.Content
					}
				}
			}
			if order != "abcwd" {
				t.Errorf("results %s", order)
			}
		}
		return llm.Usage{}, nil
	}), tools.NewPipeline().WithTool(read).WithTool(barrier), AgentOptions{MaxParallelToolCalls: 2, DefaultTimeout: 500 * time.Millisecond})
	defer a.Dispose()
	runAndCheck(t, a, "go", session.ReasonFinished)
	if peak.Load() != 2 || steps != 2 {
		t.Fatal(peak.Load(), steps)
	}
}

func TestCancelParallelBatchPairsAllResults(t *testing.T) {
	started := make(chan struct{}, 4)
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "wait", ParallelSafe: true, Execute: func(ctx context.Context, _ map[string]any) (any, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	a := testAgent(adapterFunc(func(_ context.Context, _ llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
		for _, id := range []string{"a", "b", "c", "d"} {
			emitCall(cb, id, "wait")
		}
		return llm.Usage{}, nil
	}), p, AgentOptions{MaxParallelToolCalls: 2})
	defer a.Dispose()
	if err := a.Run("cancel"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("tool did not start")
		}
	}
	_ = a.Steer("discard")
	a.Cancel(CancelUser)
	awaitIdle(t, a)
	count := 0
	for _, ev := range a.log.Events() {
		if d, ok := ev.Data.(session.ToolResultData); ok && d.IsError {
			count++
		}
	}
	if count != 4 || len(started) != 0 || NewInbox(a.log, InboxNotifications{}).HasPending() {
		t.Fatal(count, len(started))
	}
	if failures := session.VerifyInvariants(a.log.Events()); len(failures) > 0 {
		t.Fatal(failures)
	}
}

func TestBatchLimitsAndDuplicateIDs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limit  int
		second string
		want   int
	}{{"duplicate", 0, "a", 0}, {"oversized", 1, "b", 0}, {"step-limit", 2, "b", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			ran := 0
			p := tools.NewPipeline().WithTool(&tools.Tool{Name: "tool", Execute: func(context.Context, map[string]any) (any, error) { ran++; return "ok", nil }})
			a := testAgent(adapterFunc(func(_ context.Context, _ llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
				emitCall(cb, "a", "tool")
				emitCall(cb, tc.second, "tool")
				return llm.Usage{}, nil
			}), p, AgentOptions{MaxSteps: 1, MaxToolCallsPerStep: tc.limit})
			defer a.Dispose()
			runAndCheck(t, a, "go", session.ReasonInterrupted)
			if ran != tc.want {
				t.Fatal(ran)
			}
		})
	}
}

func TestHistoryIsolationAndPreview(t *testing.T) {
	full := strings.Repeat("中文🙂", 100)
	steps := 0
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "lookup", Execute: func(context.Context, map[string]any) (any, error) { return full, nil }})
	a := testAgent(adapterFunc(func(_ context.Context, r llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
		steps++
		if steps == 1 {
			emitCall(cb, "x", "lookup")
			return llm.Usage{}, nil
		}
		call := r.Messages[1].Content[0].ToolCall
		result := r.Messages[2].Content[0].ToolResult
		if call.Input["id"] != "x" || utf8.RuneCountInString(result.Content) != 32 || !strings.HasSuffix(result.Content, "🙂") {
			t.Error("history corrupted")
		}
		call.Input["id"] = "bad"
		result.Content = "bad"
		return llm.Usage{}, nil
	}), p, AgentOptions{MaxToolResultRunes: 32})
	defer a.Dispose()
	runAndCheck(t, a, "preview", session.ReasonFinished)
	runAndCheck(t, a, "again", session.ReasonFinished)
	raw := deriveModelMessages(a.log.Events())
	if raw[2].Content[0].ToolResult.Content != full {
		t.Fatal("durable result was pruned")
	}
}

func TestHistoryLateResultAndCompaction(t *testing.T) {
	log := session.NewSessionLog(brand.NewSessionID("history"))
	var h requestHistory
	check := func() {
		got := h.read(log, true)
		if want := deriveModelMessages(log.Events()); !reflect.DeepEqual(got, want) {
			t.Fatalf("history=%+v want %+v", got, want)
		}
	}
	id := brand.NewToolCallID("x")
	for _, data := range []session.EventData{
		session.TurnStartData{}, session.UserMessageData{Content: strings.Repeat("old", 80)}, session.StepStartData{Step: 1},
		session.AssistantMessageData{ToolCallIDs: []string{"x"}}, session.ToolCallData{CallID: id, Tool: "lookup"}, session.ToolErrorData{CallID: id, Error: "failed"},
		session.StepEndData{Step: 1}, session.TurnEndData{}, session.UserMessageData{Content: "latest"},
	} {
		if _, err := log.Append(data); err != nil {
			t.Fatal(err)
		}
		check()
	}
	a := NewAgent(log.SessionID(), log, nil, nil, nil)
	defer a.Dispose()
	a.SetCompactor(compaction.New(compaction.Config{KeepTail: 1, MaxTokens: 40, SummaryMaxRunes: 20}, nil))
	if !a.maybeCompact(t.Context()) || a.maybeCompact(t.Context()) {
		t.Fatal("unexpected compaction count")
	}
	check()
	if len(h.messages) != 2 || h.messages[1].Content[0].Text != "latest" {
		t.Fatal(h.messages)
	}
	if failures := session.VerifyInvariants(log.Events()); len(failures) > 0 {
		t.Fatal(failures)
	}
}

func TestAdapterPanicLeavesDriverUsable(t *testing.T) {
	first := true
	a := testAgent(adapterFunc(func(_ context.Context, _ llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
		if first {
			first = false
			panic("injected failure")
		}
		cb(llm.StreamChunk{Kind: llm.ChunkText, Text: "ok"})
		return llm.Usage{}, nil
	}), nil)
	defer a.Dispose()
	runAndCheck(t, a, "panic", session.ReasonInterrupted)
	runAndCheck(t, a, "retry", session.ReasonFinished)
}

func TestModelSummaryOnlyReceivesTranscript(t *testing.T) {
	model := adapterFunc(func(_ context.Context, req llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
		if len(req.Tools) != 0 || req.Model != "summary" || req.MaxTokens != 30 {
			t.Error(req)
		}
		text := req.Messages[0].Content[0].Text
		if strings.Contains(text, "hidden") || !strings.Contains(text, "finding") {
			t.Error(text)
		}
		cb(llm.StreamChunk{Kind: llm.ChunkText, Text: "保留发现"})
		return llm.Usage{}, nil
	})
	e := compaction.LLMEngine{Adapter: model, Model: "summary", MaxTokens: 30}
	summary, err := e.Summarize(t.Context(), []session.SessionEvent{
		{Data: session.AssistantChunkData{Text: "hidden"}},
		{Data: session.AssistantMessageData{Reasoning: "hidden", Content: "finding"}},
	}, 3)
	if err != nil || summary != "保留发" {
		t.Fatal(summary, err)
	}
}
