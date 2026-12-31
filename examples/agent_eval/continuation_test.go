package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/tools"
)

func TestLiveModelRevisionRestoresOnlyVerifiedBuild(t *testing.T) {
	n := 0
	s := testChatService(t, func(r *http.Request) (*http.Response, error) {
		n++
		raw, _ := io.ReadAll(r.Body)
		if n >= 3 {
			var req struct {
				Messages []struct {
					Role, Content string
					ID            string `json:"tool_call_id"`
					Calls         []struct {
						ID       string
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
			}
			if err := json.Unmarshal(raw, &req); err != nil || len(req.Messages) < 6 {
				t.Error("missing paired history")
				return chatResponse(400, ""), nil
			}
			m := req.Messages
			if m[1].Content != "生成盒子" || m[2].Role != "assistant" || len(m[2].Calls) != 1 || m[2].Calls[0].Function.Name != "create_3d_model" ||
				!strings.Contains(m[2].Calls[0].Function.Arguments, "#aa4411") ||
				m[3].Role != "tool" || m[3].ID == "" || m[3].ID != m[2].Calls[0].ID || !strings.Contains(m[3].Content, `"volume_mm3":192`) ||
				m[4].Content != "已生成" || m[5].Content != "高度减半" || strings.Contains(string(raw), "hidden-draft-1") {
				t.Errorf("request %d has wrong history or a draft from another turn", n)
			}
		}
		switch n {
		case 1, 3:
			spec := boxSpec3D
			if n == 3 {
				spec = strings.Replace(spec, "8,6,4", "8,3,4", 1)
			}
			return chatResponse(200, fmt.Sprintf(`data: {"choices":[{"delta":{"reasoning_content":"hidden-draft-%d","tool_calls":[{"index":0,"id":"box%d","function":{"name":"create_3d_model","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, n, n, spec)+"\n"+chatUsage), nil
		case 2, 4:
			return chatResponse(200, `data: {"choices":[{"delta":{"content":"已生成"},"finish_reason":"stop"}]}`+"\n"+chatUsage), nil
		default:
			t.Error("unplanned model request")
			return chatResponse(400, ""), nil
		}
	})
	s.memory = new(continuationCache)
	if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	first := chatPost(t, s, "/api/chat", `{"mode":"live","model3d":true,"messages":[{"role":"user","content":"生成盒子"}]}`, 200)
	token := first[len(first)-1].Continuation
	if token == "" {
		t.Fatal("no server continuation")
	}
	second := chatPost(t, s, "/api/chat", `{"mode":"live","model3d":true,"previous":"`+token+`","messages":[{"role":"user","content":"生成盒子"},{"role":"assistant","content":"已生成"},{"role":"user","content":"高度减半"}]}`, 200)
	last := second[len(second)-1]
	if n != 4 || len(second) != 3 || second[0].Type != "tool" || last.Continuation == "" || token == last.Continuation || last.Artifact == nil || last.Artifact.Report.VolumeMM3 != 96 {
		t.Fatalf("failed to revise model, requests %d, events %d, last %s %s", n, len(second), last.Type, last.Text)
	}
}

func TestContinuationIsolationAndExpiry(t *testing.T) {
	cache := new(continuationCache)
	r := chatRequest{Model: "demo", Messages: []chatMessage{{"user", "时间"}}}
	calls := []toolCall{{Name: tools.CurrentTimeName, Input: map[string]any{"timezone": "UTC"}, Output: "then"}}
	token := cache.remember(r, "secret", "答", continuation{}, calls)
	r.Previous = token
	r.Messages = append(r.Messages, chatMessage{"assistant", "答"}, chatMessage{"user", "继续"})
	prev := cache.resume(r, "secret")
	if prev.output != "then" || cache.resume(r, "changed").name != "" {
		t.Fatal("key isolation")
	}
	for _, alter := range []func(*chatRequest){
		func(q *chatRequest) { q.Model = "other" }, func(q *chatRequest) { q.Model3D = true },
		func(q *chatRequest) { q.Instructions = "other" }, func(q *chatRequest) { q.Previous = "invalid" },
		func(q *chatRequest) {
			q.Messages = []chatMessage{{"user", "other"}, {"assistant", "答"}, {"user", "继续"}}
		},
	} {
		q := r
		alter(&q)
		if cache.resume(q, "secret").name != "" {
			t.Fatal("mismatched continuation accepted")
		}
	}
	r.Previous = cache.remember(r, "secret", "答2", prev, nil)
	r.Messages = append(r.Messages, chatMessage{"assistant", "答2"}, chatMessage{"user", "继续"})
	var msgs []llm.Message
	for _, m := range r.Messages {
		a := llm.NewUserMessage(m.Content)
		if m.Role == "assistant" {
			a.Role = llm.RoleAssistant
		}
		msgs = append(msgs, a)
	}
	got := cache.resume(r, "secret").restore(msgs, 4)
	if len(got) != 7 || got[1].Content[0].ToolCall == nil || got[2].Content[0].ToolResult == nil || got[2].Content[0].ToolResult.Content != "then" {
		t.Fatal("lost time result on intervening text-only turn")
	}
	prev.expires = time.Now().Add(-time.Second)
	prev.fingerprint = r.fingerprint("secret", r.Messages[:4])
	cache.entries[r.Previous] = prev
	if cache.resume(r, "secret").name != "" {
		t.Fatal("expired continuation accepted")
	}
	for range 70 {
		cache.remember(r, "secret", "ok", continuation{}, calls)
	}
	if len(cache.entries) != 64 {
		t.Error("cache not bounded")
	}
}
