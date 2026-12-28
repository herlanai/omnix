package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/coding"
	"github.com/herlanai/omnix/pkg/session"
)

func TestCodingAgentStreamedEdit(t *testing.T) {
	steps := []struct{ id, tool, arguments, feedback string }{
		{"read-1", "read_file", `{"path":"app.txt"}`, "port=80"},
		{"edit-1", "edit_file", `{"path":"app.txt","old_string":"port=80","new_string":"port=8080"}`, "app.txt"},
	}
	for _, tc := range []struct {
		name     string
		requests int32
		content  string
		reason   session.TurnEndReason
	}{
		{"complete", 3, "port=8080\n", session.ReasonFinished},
		{"truncated edit", 2, "port=80\n", session.ReasonInterrupted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "app.txt")
			if err := os.WriteFile(path, []byte("port=80\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			ws, err := coding.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer ws.Close()

			var requests atomic.Int32
			adapter := newDeepseekWithMock(t, func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Messages []struct {
						Role, Content string
						ToolCallID    string                `json:"tool_call_id"`
						Calls         []struct{ ID string } `json:"tool_calls"`
					}
				}
				i := int(requests.Add(1)) - 1
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || i > len(steps) || len(req.Messages) != 1+2*i {
					t.Errorf("request %d: messages=%+v err=%v", i+1, req.Messages, err)
					return
				}
				for j, s := range steps[:i] {
					call, result := req.Messages[1+2*j], req.Messages[2+2*j]
					if call.Role != "assistant" || len(call.Calls) != 1 || call.Calls[0].ID != s.id ||
						result.Role != "tool" || result.ToolCallID != s.id || !strings.Contains(result.Content, s.feedback) {
						t.Errorf("invalid history for %s: %+v %+v", s.tool, call, result)
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if i < len(steps) {
					s := steps[i]
					fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"id":%q,"function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", s.id, s.tool, s.arguments)
					if i == 1 && tc.reason == session.ReasonInterrupted {
						return // Even a complete JSON edit must wait for the stream to commit.
					}
				} else {
					fmt.Fprint(w, sseData(`{"choices":[{"delta":{"content":"Updated."},"finish_reason":"stop"}]}`))
				}
				fmt.Fprint(w, sseData("[DONE]"))
			})
			id := brand.NewSessionID("coding")
			log := session.NewSessionLog(id)
			a := agent.NewAgent(id, log, nil, ws.ReadOnlyPipeline().WithTool(ws.EditFileTool()), adapter, agent.AgentOptions{MaxSteps: 3})
			defer a.Dispose()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			a.SetRunContext(ctx, 0)
			if err := a.Run("Set the port in app.txt to 8080."); err != nil {
				t.Fatal(err)
			}
			if err := a.WhenIdle(ctx); err != nil {
				t.Fatal(err)
			}
			var reason session.TurnEndReason
			for _, ev := range log.Events() {
				if end, ok := ev.Data.(session.TurnEndData); ok {
					reason = end.Reason
				}
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != tc.content || requests.Load() != tc.requests || reason != tc.reason {
				t.Fatalf("file=%q err=%v requests=%d reason=%s", data, err, requests.Load(), reason)
			}
			if !log.HasToolCall("read-1") || log.HasToolCall("edit-1") != (tc.reason == session.ReasonFinished) {
				t.Fatal("unexpected tool dispatch history")
			}
			if errs := log.Check(); len(errs) != 0 {
				t.Fatalf("session invariants: %v", errs)
			}
		})
	}
}
