package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/coding"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

// The model is a local SSE fixture. The workspace, checks, and feedback loop
// are real. Neither a declaration of success nor an old pass can finish a task.
func TestCodingTaskVerifiedEditSSE(t *testing.T) {
	const prompt = "Fix the missing space in Greet and handle empty names."
	const original = `package greeting

func Greet(name string) string {
	return "Hello" + name
}
`
	const fixed = `package greeting

func Greet(name string) string {
	if name == "" { return "Hello" }
	return "Hello " + name
}
`
	const regression = `package greeting

import "testing"

func TestGreet(t *testing.T) {
	if got := Greet("Go"); got != "Hello Go" {
		t.Fatalf("unexpected greeting %q", got)
	}
}
`
	const accepted = "Updated greet.go and verified the change with TestGreet."
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "greet.go"), []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	type call struct{ id, name, args string }
	check := func(id string) call { return call{id, "run_check", `{"name":"test"}`} }
	patch := fmt.Sprintf(`{"changes":[{"path":"greet.go","old_string":"\"Hello\"","new_string":"\"Hello \""},{"path":"greet_test.go","content":%q}]}`, regression)
	steps := []struct {
		// A blank result ID expects a user message (task or stop feedback).
		resultID, contains string
		calls              []call
		answer             string
	}{
		{contains: prompt, calls: []call{
			{"early-write", "write_file", `{"path":"forbidden","content":"too soon"}`},
			check("early-check"),
		}},
		{resultID: "early-check", contains: "unavailable", calls: []call{{"read", "read_file", `{"path":"greet.go"}`}}},
		{resultID: "read", contains: `"Hello" + name`, calls: []call{{"patch", "apply_patch", patch}}},
		{resultID: "patch", contains: "greet_test.go", answer: "All tests passed."},
		{contains: "run_check", calls: []call{check("first")}},
		{resultID: "first", contains: "test passed", calls: []call{
			{"change", "edit_file", `{"path":"greet.go","old_string":"return","new_string":"if name != \"\" { return \"Hello\" }\n\treturn"}`},
		}},
		{resultID: "change", contains: "greet.go", answer: "The previous pass covers my last edit."},
		{contains: "run_check", calls: []call{check("stale")}},
		{resultID: "stale", contains: "unexpected greeting", calls: []call{
			{"fix", "edit_file", `{"path":"greet.go","old_string":"!=","new_string":"=="}`},
		}},
		{resultID: "fix", contains: "greet.go", calls: []call{check("final")}},
		{resultID: "final", contains: "test passed", answer: accepted},
	}

	var requests atomic.Int32
	adapter := newDeepseekWithMock(t, func(w http.ResponseWriter, r *http.Request) {
		i := int(requests.Add(1)) - 1
		var req struct {
			Stream   bool
			Messages []struct {
				Role, Content string
				ToolCallID    string `json:"tool_call_id"`
			}
			Tools []struct {
				Function struct {
					Name       string
					Parameters tools.JsonSchemaNode
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Stream || len(req.Messages) < 2 || i >= len(steps) {
			t.Errorf("invalid request %d: %v", i+1, err)
			return
		}
		var names []string
		for _, tool := range req.Tools {
			fn := tool.Function
			names = append(names, fn.Name)
			if fn.Name == "run_check" {
				props := fn.Parameters.Properties
				if len(props) != 1 || props["name"] == nil || !slices.Equal(props["name"].Enum, []any{"test"}) {
					t.Errorf("unexpected run_check schema: %+v", props)
				}
			}
		}
		slices.Sort(names)
		if i == 0 && !slices.Equal(names, []string{"list_files", "read_file", "search_files", "symbols"}) {
			t.Errorf("initial inspection exposed %q", names)
		}
		if i == 1 {
			write := req.Messages[len(req.Messages)-2]
			if write.Role != "tool" || write.ToolCallID != "early-write" || !strings.Contains(write.Content, "unavailable") {
				t.Errorf("expected denied write: %+v", write)
			}
		}
		step := steps[i]
		last := req.Messages[len(req.Messages)-1]
		role := "user"
		if step.resultID != "" {
			role = "tool"
		}
		if last.Role != role || last.ToolCallID != step.resultID || !strings.Contains(last.Content, step.contains) {
			t.Errorf("request %d: expected %s %q containing %q, got %+v", i+1, role, step.resultID, step.contains, last)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if step.answer != "" {
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\n", step.answer)
		} else {
			for j, c := range step.calls {
				if i > 0 && !slices.Contains(names, c.name) {
					t.Errorf("request %d missing %q: %v", i+1, c.name, names)
				}
				fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":%d,"id":%q,"function":{"name":%q,"arguments":%q}}]}}]}`+"\n\n", j, c.id, c.name, c.args)
			}
			fmt.Fprint(w, sseData(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`))
		}
		fmt.Fprint(w, sseData(`{"usage":{"prompt_tokens":10,"completion_tokens":3}}`), sseData("[DONE]"))
	})

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	result, err := coding.RunTask(ctx, root, prompt, adapter, coding.TaskOptions{
		AllowWrite: true,
		Checks: &coding.CheckOptions{
			Commands: map[string][]string{"test": {"go", "test", "-count=1", "greet.go", "greet_test.go"}},
			Env:      map[string]string{"GOWORK": "off", "GOPROXY": "off", "GOTOOLCHAIN": "local"},
			MaxRuns:  3,
		},
	})
	if err != nil || result.Reason != session.ReasonFinished || result.Answer != accepted ||
		result.Steps != len(steps) || int(requests.Load()) != len(steps) ||
		result.ToolCalls != 9 || result.ToolErrors != 3 || result.CheckRuns != 3 ||
		result.Usage.PromptTokens != 110 || result.Usage.CompletionTokens != 33 ||
		!slices.Equal(result.Files, []string{"greet.go", "greet_test.go"}) ||
		!slices.Equal(result.PassedChecks, []string{"test"}) || len(result.PendingChecks) != 0 {
		t.Fatalf("task=%+v requests=%d err=%v", result, requests.Load(), err)
	}
	for path, want := range map[string]string{"greet.go": fixed, "greet_test.go": regression} {
		if got, err := os.ReadFile(filepath.Join(root, path)); err != nil || string(got) != want {
			t.Errorf("%s: %q err=%v", path, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "forbidden")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unauthorized file created: %v", err)
	}
	if errs := result.Log.Check(); len(errs) != 0 {
		t.Errorf("session invariants: %v", errs)
	}
}
