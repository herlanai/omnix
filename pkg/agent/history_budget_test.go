package agent

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/compaction"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

func visibleToolRunes(messages []llm.Message) (count, total int) {
	for _, m := range messages {
		for _, b := range m.Content {
			if b.ToolResult != nil {
				count++
				total += utf8.RuneCountInString(b.ToolResult.Content)
			}
		}
	}
	return
}

// Measure actual model-facing requests, including omission markers but
// excluding other fields. No provider tokenization, latency or API traffic.
func TestToolHistoryVisibleRunes(t *testing.T) {
	const steps, batch, size = 20, 5, 32 << 10
	output := strings.Repeat("x", size)
	for _, limit := range []int{0, 64 << 10} {
		t.Run(fmt.Sprintf("budget_%d", limit), func(t *testing.T) {
			p := tools.NewPipeline().WithTool(&tools.Tool{Name: "read", Execute: func(context.Context, map[string]any) (any, error) {
				return output, nil
			}})
			step, final, total := 0, 0, 0
			a := testAgent(sharedAdapter{func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
				count, n := visibleToolRunes(req.Messages)
				want := step * batch * size
				if limit > 0 {
					want = min(want, limit)
				}
				if count != step*batch || n != want {
					t.Errorf("step %d: got %d results, %d runes, want %d results, %d runes", step, count, n, step*batch, want)
				}
				final, total = n, total+n
				if step == steps {
					emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "done"})
				} else {
					for i := range batch {
						emitCall(emit, fmt.Sprintf("call-%d-%d", step, i), "read")
					}
				}
				step++
				return llm.Usage{}, nil
			}}, p, AgentOptions{MaxSteps: steps + 1, MaxToolResultRunes: size, MaxToolHistoryRunes: limit})
			defer a.Dispose()
			if err := a.Run("inspect"); err != nil {
				t.Fatal(err)
			}
			if err := a.WhenIdle(t.Context()); err != nil {
				t.Fatal(err)
			}
			if count, n := visibleToolRunes(deriveModelMessages(a.log.Events())); count != steps*batch || n != steps*batch*size || step != steps+1 {
				t.Fatalf("log had %d results, %d runes in %d requests", count, n, step)
			}
			t.Logf("%d requests, %d results: final request %d tool-result runes, cumulative %d", step, steps*batch, final, total)
		})
	}
}

func TestToolHistoryBudgetPreservesSnapshotsAndPairing(t *testing.T) {
	log := session.NewSessionLog(brand.NewSessionID("budget"))
	appendEvent := func(d session.EventData) {
		t.Helper()
		if _, err := log.Append(d); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent(session.TurnStartData{})
	appendEvent(session.UserMessageData{Content: "keep"})
	appendEvent(session.StepStartData{Step: 1})
	var earlier []llm.Message
	var first, last uint64
	h := requestHistory{maxResultRunes: 40, maxHistoryRunes: 64}
	for i, id := range []string{"x", "y", "z"} {
		call := brand.NewToolCallID(id)
		appendEvent(session.AssistantMessageData{ToolCallIDs: []string{id}})
		if i == 0 {
			first = log.LastSeq()
		}
		appendEvent(session.ToolCallData{CallID: call, Tool: "read"})
		text := strings.Repeat(id+"🙂", 30)
		if i == 0 {
			appendEvent(session.ToolErrorData{CallID: call, Error: text})
			last = log.LastSeq()
		} else {
			if i == 1 {
				// Read before the result arrives to force a late-result rebuild.
				h.read(log, true)
			}
			appendEvent(session.ToolResultData{CallID: call, Output: text, IsError: i == 1})
		}
		result := h.read(log, true)
		if i == 1 {
			earlier = result
		}
	}
	if old := earlier[2].Content[0].ToolResult; !old.IsError || utf8.RuneCountInString(old.Content) != 24 ||
		!strings.HasPrefix(old.Content, "x") || !strings.HasSuffix(old.Content, "🙂") {
		t.Fatalf("previous request changed: %+v", old)
	}
	if n := h.messages[2].Content[0].ToolResult.Content; utf8.RuneCountInString(n) != 40 {
		t.Fatalf("cached per-result preview changed: %q", n)
	}
	got := h.read(log, false)
	if got[0].Content[0].Text != "keep" {
		t.Fatal("lost instruction")
	}
	for i, expected := range []int{1, 23, 40} {
		call, result := got[1+2*i].Content[0].ToolCall, got[2+2*i].Content[0].ToolResult
		if result.ToolUseID != call.ID || result.IsError != (i < 2) || utf8.RuneCountInString(result.Content) != expected ||
			!utf8.ValidString(result.Content) || !(result.Content == "…" || strings.Contains(result.Content, compaction.PruneMarker)) {
			t.Fatalf("bad result %d: %+v", i, result)
		}
	}
	events := log.Events()
	h.limitResults(events)
	if !reflect.DeepEqual(deriveModelMessages(events), got) || compaction.EstimateTokens(events) != h.tokens {
		t.Fatal("overflow compaction saw a different projection")
	}
	got[2].Content[0].ToolResult.Content = "mutated"
	got[3].Content[0].ToolCall.Name = "mutated"
	fresh := requestHistory{maxResultRunes: 40, maxHistoryRunes: 64}
	if !reflect.DeepEqual(h.read(log, true), fresh.read(log, true)) {
		t.Fatal("cache changed through legacy adapter")
	}
	if _, err := log.AppendWithSurface(session.AssistantMessageData{Content: "summary"}, session.NewReplaceOp(first, last, nil)); err != nil {
		t.Fatal(err)
	}
	// Replacing the oldest pair frees its marker for the next oldest result.
	after := h.read(log, true)
	if count, n := visibleToolRunes(after); count != 2 || n != 64 || after[3].Content[0].ToolResult.ToolUseID != "y" ||
		utf8.RuneCountInString(after[3].Content[0].ToolResult.Content) != 24 {
		t.Fatalf("replacement left stale budget: %+v", after)
	}
	appendEvent(session.AgentPreStepData{StartsRequestSeries: true})
	appendEvent(session.UserMessageData{Content: "new"})
	if now := h.read(log, true); len(now) != 1 || now[0].Content[0].Text != "new" || h.window.used != 0 {
		t.Fatalf("series reset failed: %+v", now)
	}
}

func TestToolHistoryTinyBudgets(t *testing.T) {
	var messages []llm.Message
	for i := range 15 {
		messages = append(messages, resultMessage(fmt.Sprint(i), strings.Repeat("界", i%5), false))
	}
	for limit := 1; limit < 30; limit++ {
		var w resultWindow
		for i := range messages {
			w.append(messages[:i+1], i, limit)
		}
		var rebuilt resultWindow
		rebuilt.append(messages, 0, limit)
		count, n := visibleToolRunes(w.view)
		if !reflect.DeepEqual(w.view, rebuilt.view) || n != limit || count != len(messages) || w.view[count-1].Content[0].ToolResult.Content == "" {
			t.Fatalf("budget %d: %d results, %d runes", limit, count, n)
		}
	}
}

func TestToolHistoryBudgetAppliesToOverflowRetry(t *testing.T) {
	const limit = 2500
	calls, requests := 0, 0
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "read", Execute: func(context.Context, map[string]any) (any, error) {
		calls++
		return strings.Repeat("文", 2000), nil
	}})
	a := testAgent(adapterFunc(func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		requests++
		count, n := visibleToolRunes(req.Messages)
		switch requests {
		case 1:
			emitCall(emit, "first", "read")
			emitCall(emit, "last", "read")
		case 2:
			if count != 2 || n != limit {
				t.Error(count, n)
			}
			req.Messages[2].Content[0].ToolResult.Content = "mutated"
			return llm.Usage{}, overflow()
		case 3:
			if count != 2 || n != 500+1024 || req.Messages[2].Content[0].ToolResult.Content == "mutated" {
				t.Error(count, n)
			}
		case 4:
			if count != 2 || n != limit {
				t.Error(count, n)
			}
		}
		return llm.Usage{}, nil
	}), p, AgentOptions{MaxSteps: 2, MaxToolHistoryRunes: limit, RecoverContextOverflow: true})
	defer a.Dispose()
	runAndCheck(t, a, "inspect", session.ReasonFinished)
	runAndCheck(t, a, "again", session.ReasonFinished)
	if calls != 2 || requests != 4 {
		t.Fatal(calls, requests)
	}
}

func TestToolHistoryTransientRetryIsolatesMutations(t *testing.T) {
	requests, calls := 0, 0
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "read", Execute: func(context.Context, map[string]any) (any, error) {
		calls++
		return strings.Repeat("x", 80), nil
	}})
	cfg := llm.RetryConfig{MaxAttempts: 3, BaseBackoff: time.Microsecond}
	a := testAgent(adapterFunc(func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		requests++
		if requests == 1 {
			emitCall(emit, "id", "read")
			return llm.Usage{}, nil
		}
		result := req.Messages[2].Content[0].ToolResult
		args := req.Messages[1].Content[0].ToolCall.Input
		if args["id"] != "id" || utf8.RuneCountInString(result.Content) != 32 ||
			req.Tools[0].Name != "read" || req.Tools[0].Parameters["type"] != "object" {
			t.Errorf("attempt %d inherited mutations", requests-1)
		}
		if requests < 4 {
			args["id"] = "changed"
			result.Content = strings.Repeat("x", 1000)
			req.Tools[0].Name = "changed"
			req.Tools[0].Parameters["type"] = "changed"
			return llm.Usage{}, &llm.LlmFailure{Kind: llm.FailRateLimit}
		}
		return llm.Usage{}, nil
	}), p, AgentOptions{MaxSteps: 2, MaxToolHistoryRunes: 32, Retry: &cfg})
	defer a.Dispose()
	runAndCheck(t, a, "inspect", session.ReasonFinished)
	if calls != 1 || requests != 4 {
		t.Fatal(calls, requests)
	}
}
