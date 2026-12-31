package agent

import (
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
)

func TestFailureGuardCountsOnlyFullyFailedBatches(t *testing.T) {
	var g failureGuard
	fail := invocation{result: session.ToolResultData{IsError: true}}
	ok := invocation{}
	for i, step := range []struct {
		batch []invocation
		limit int
		want  string
	}{
		{[]invocation{fail}, 0, ""},
		{[]invocation{fail}, 0, ""},
		{nil, 3, ""},
		{[]invocation{fail, fail, fail}, 3, ""},
		{[]invocation{fail}, 3, failureRepairPrompt},
		{[]invocation{fail, ok}, 3, ""},
		{[]invocation{fail}, 3, ""},
		{[]invocation{fail, fail}, 3, failureRepairPrompt},
		{[]invocation{fail}, 3, failureSummaryPrompt},
		{nil, 3, failureSummaryPrompt},
		{[]invocation{ok}, 3, ""},
		{[]invocation{fail}, 1, failureSummaryPrompt},
	} {
		g.observe(step.batch, step.limit)
		if got := g.feedback(); got != step.want || g.exhausted() != (step.want == failureSummaryPrompt) {
			t.Fatalf("step %d: exhausted=%v, feedback=%q, want %q", i, g.exhausted(), got, step.want)
		}
	}
}

func TestFailureGuardUsesStableArgumentsAndTrustedFeedback(t *testing.T) {
	a := testAgent(nil, nil)
	defer a.Dispose()
	failed := func(id, name string, input map[string]any) invocation {
		t.Helper()
		batch, _, err := a.prepareCalls([]*llm.ToolCall{{ID: id, Name: name, Input: input}})
		if err != nil {
			t.Fatal(err)
		}
		batch[0].result = session.ToolResultData{IsError: true, Output: "private error"}
		return batch[0]
	}
	first := failed("one", "private tool", map[string]any{"q": "private argument", "page": 1})
	first.input["page"] = 2 // Model arguments must survive middleware edits.
	same := failed("two", "private tool", map[string]any{"page": 1, "q": "private argument"})
	other := failed("three", "other", same.input)
	changed := failed("four", "private tool", first.input)

	var g failureGuard
	g.observe([]invocation{first}, 5)
	g.observe([]invocation{other, same}, 5)
	if got := g.feedback(); got == "" || strings.Contains(got, "private") || g.exhausted() {
		t.Fatalf("missing or unsafe feedback: %q", got)
	}
	g.observe([]invocation{changed}, 5)
	g.observe([]invocation{same}, 5)
	if got := g.feedback(); got != "" {
		t.Fatalf("different arguments or nonadjacent calls triggered warning: %q", got)
	}
	g.observe([]invocation{other}, 5)
	if !g.exhausted() || strings.Contains(g.feedback(), "private") {
		t.Fatal("different calls must still count toward the batch limit without leaking data")
	}
}
