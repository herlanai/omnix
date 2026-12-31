package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/computeruse"
	"github.com/herlanai/omnix/pkg/tools"
)

// Replay expected inputs against the SDK driver contract. An extra or
// missing action must not silently advance the board to a passing state.
type computerFrame struct {
	Image, Text string
	Elements    []computeruse.Element
	Tasks       []computerTask
}

type browserStep struct {
	command tools.ComputerAction
	frame   computerFrame
}

type replayBrowser struct {
	t      *testing.T
	steps  []browserStep
	tasks  []computerTask
	closed bool
}

func (b *replayBrowser) Size() (int, int)       { return 900, 560 }
func (b *replayBrowser) State() json.RawMessage { state, _ := json.Marshal(b.tasks); return state }
func (b *replayBrowser) Perform(_ context.Context, command tools.ComputerAction) (computeruse.Frame, error) {
	if b.closed || len(b.steps) == 0 || command != b.steps[0].command {
		b.t.Errorf("unexpected browser command %+v", command)
		return computeruse.Frame{}, errors.New("unexpected browser command")
	}
	f := b.steps[0].frame
	b.steps = b.steps[1:]
	b.tasks = f.Tasks
	return computeruse.Frame{JPEG: []byte(f.Image), Text: f.Text, Elements: f.Elements}, nil
}
func (b *replayBrowser) Close() error { b.closed = true; return nil }

func replayComputer(t *testing.T, s *chatService, restore []computerTask, steps ...browserStep) {
	t.Helper()
	b := &replayBrowser{t: t, steps: steps, tasks: steps[0].frame.Tasks}
	s.browser = func(_ context.Context, initial []computerTask) (computerBrowser, error) {
		if !reflect.DeepEqual(initial, restore) {
			t.Error("wrong initial board", initial)
		}
		return b, nil
	}
	t.Cleanup(func() {
		if !b.closed || len(b.steps) != 0 {
			t.Errorf("browser closed=%v, missing %d commands", b.closed, len(b.steps))
		}
	})
}

func TestComputerOfflineRestoreAddAndComplete(t *testing.T) {
	s := testChatService(t, nil)
	before := []computerTask{{Title: "原有任务", Done: true}}
	after := []computerTask{before[0], {Title: "写测试", Done: true}}
	replayComputer(t, &s, before,
		browserStep{tools.ComputerAction{Action: "screenshot"}, computerFrame{Tasks: before, Image: "first", Elements: []computeruse.Element{{Name: "新任务", X: 53, Y: 110}}}},
		browserStep{tools.ComputerAction{Action: "click", X: 53, Y: 110}, computerFrame{Tasks: before, Image: "focus"}},
		browserStep{tools.ComputerAction{Action: "type", Text: "写测试"}, computerFrame{Tasks: before, Image: "typed"}},
		browserStep{tools.ComputerAction{Action: "key", Key: "Enter"}, computerFrame{Tasks: []computerTask{before[0], {Title: "写测试"}}, Image: "added", Elements: []computeruse.Element{{Name: "完成 写测试", X: 72, Y: 273}}}},
		browserStep{tools.ComputerAction{Action: "click", X: 72, Y: 273}, computerFrame{Tasks: after, Image: "final"}},
	)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"mode":"offline","computer":{"tasks":[{"title":"原有任务","done":true}]},"messages":[{"role":"user","content":"添加并完成「写测试」"}]}`)))
	var actions []string
	var tasks []computerTask
	var last apiEvent
	count := 0
	for line := range strings.Lines(w.Body.String()) {
		var event struct {
			apiEvent
			Action tools.ComputerAction
			Image  string
			Tasks  []computerTask
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		last = event.apiEvent
		switch event.Type {
		case "screen":
			if event.Image == "" {
				t.Fatal("missing screenshot")
			}
			actions = append(actions, event.Action.Action)
			tasks = event.Tasks
		case "tool":
			if event.Tool.Tool != tools.ComputerUseName || event.Tool.Failed || strings.Contains(event.Tool.Output, "image") {
				t.Fatalf("unexpected trace %+v", event.Tool)
			}
			count++
		}
	}
	if !slices.Equal(actions, []string{"screenshot", "click", "type", "key", "click"}) || count != 5 || !slices.Equal(tasks, after) ||
		last.Type != "done" || last.Result.Status != "pass" || len(last.Result.Checks) != 3 {
		t.Fatalf("bad offline computer stream: %s", w.Body)
	}
}

func TestComputerDeepSeek(t *testing.T) {
	for _, model := range []string{"deepseek-flash", "deepseek-v4-pro"} {
		t.Run(model, func(t *testing.T) {
			var requests int
			s := testChatService(t, func(r *http.Request) (*http.Response, error) {
				payload, err := io.ReadAll(r.Body)
				var req struct {
					Model    string
					Tools    []struct{ Function struct{ Name string } }
					Messages []struct {
						Role    string
						ToolID  string `json:"tool_call_id"`
						Content json.RawMessage
					}
				}
				if err != nil || json.Unmarshal(payload, &req) != nil || req.Model != model || len(req.Messages) == 0 {
					t.Error("bad model request")
					return chatResponse(400, ""), nil
				}
				var found bool
				for _, tool := range req.Tools {
					found = found || tool.Function.Name == tools.ComputerUseName
				}
				if !found {
					t.Error("computer_use tool absent")
				}
				// Only the current Flash tool result should carry a screenshot,
				// even when the previous result remains in the message history.
				if requests > 0 && requests <= 2 {
					last := req.Messages[len(req.Messages)-1]
					if last.Role != "tool" || last.ToolID != []string{"observe", "finish"}[requests-1] || !strings.Contains(string(last.Content), "清单") {
						t.Errorf("last message is not the expected tool observation: %+v", last)
					}
					if model == "deepseek-flash" {
						var parts []struct {
							Type  string
							Image struct{ URL string } `json:"image_url"`
						}
						want := "data:image/jpeg;base64," + []string{"Zmlyc3Q=", "bGFzdA=="}[requests-1]
						if json.Unmarshal(last.Content, &parts) != nil || len(parts) != 2 || parts[0].Type != "text" || parts[1].Type != "image_url" ||
							parts[1].Image.URL != want || strings.Count(string(payload), "data:image/") != 1 {
							t.Errorf("expected exactly the current image %q, got %s", want, last.Content)
						}
					}
				}
				if (model != "deepseek-flash" || requests == 0) && strings.Contains(string(payload), "image_url") {
					t.Error("unexpected image in text-only request")
				}
				requests++
				switch requests {
				case 1:
					return chatResponse(200, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"observe","function":{"name":"computer_use","arguments":"{\"action\":\"screenshot\"}"}}]},"finish_reason":"tool_calls"}]}
`+chatUsage), nil
				case 2:
					return chatResponse(200, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"finish","function":{"name":"computer_use","arguments":"{\"action\":\"click\",\"x\":130,\"y\":201}"}}]},"finish_reason":"tool_calls"}]}
`+chatUsage), nil
				default:
					return chatResponse(200, `data: {"choices":[{"delta":{"content":"已完成"},"finish_reason":"stop"}]}
`+chatUsage), nil
				}
			})
			if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0600); err != nil {
				t.Fatal(err)
			}
			replayComputer(t, &s, nil,
				browserStep{tools.ComputerAction{Action: "screenshot"}, computerFrame{Text: "清单", Image: "first", Tasks: []computerTask{{Title: "写测试"}}, Elements: []computeruse.Element{{Name: "完成 写测试", X: 130, Y: 201}}}},
				browserStep{tools.ComputerAction{Action: "click", X: 130, Y: 201}, computerFrame{Text: "清单已完成", Image: "last", Tasks: []computerTask{{Title: "写测试", Done: true}}}},
			)
			events := chatPost(t, s, "/api/chat", fmt.Sprintf(`{"mode":"live","model":%q,"computer":{},"messages":[{"role":"user","content":"完成「写测试」"}]}`, model), 200)
			last := events[len(events)-1]
			if requests != 3 || last.Type != "done" || last.Requests != 3 || last.Result.Status != "pass" {
				t.Fatalf("unexpected computer result: %+v", events)
			}
		})
	}
}

func TestComputerRejectsUnverifiedSuccess(t *testing.T) {
	s := testChatService(t, func(*http.Request) (*http.Response, error) {
		return chatResponse(200, `data: {"choices":[{"delta":{"content":"已完成"},"finish_reason":"stop"}]}
`+chatUsage), nil
	})
	if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	// A textual claim without a screenshot must not receive credit.
	b := &replayBrowser{t: t, tasks: []computerTask{{Title: "写测试"}}}
	s.browser = func(context.Context, []computerTask) (computerBrowser, error) { return b, nil }
	events := chatPost(t, s, "/api/chat", `{"mode":"live","computer":{},"messages":[{"role":"user","content":"完成「写测试」"}]}`, 200)
	last := events[len(events)-1]
	if last.Type != "done" || last.Result.Status != "fail" || last.Result.Hint == "" || len(last.Result.Checks) != 3 || last.Result.Checks[0].Pass || last.Result.Checks[1].Pass {
		t.Fatalf("unverified claim passed: %+v", events)
	}
	// The requested task changed correctly, but so did an unrelated one.
	session := computerSession{goal: parseComputerGoal("完成「写测试」"), steps: 2,
		before: []computerTask{{Title: "写测试"}, {Title: "其他任务"}},
		tasks:  []computerTask{{Title: "写测试", Done: true}, {Title: "其他任务", Done: true}},
	}
	if r := session.score(); r == nil || r.Status != "fail" || !r.Checks[1].Pass || r.Checks[2].Pass {
		t.Fatalf("failed to detect unrelated edit: %+v", r)
	}
}

func TestComputerRejectsUntrustedSettings(t *testing.T) {
	s := testChatService(t, nil)
	s.browser = func(context.Context, []computerTask) (computerBrowser, error) {
		t.Error("invalid request opened a browser")
		return nil, errors.New("unexpected")
	}
	if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	const prefix = `{"mode":"live","messages":[{"role":"user","content":"查看清单"}],"computer":`
	for _, c := range []string{
		`{"url":"https://example.invalid"}`, `{"executable":"browser"}`, `{"action":"restore"}`,
		`{"tasks":[{"title":"test","script":"foo"}]}`, `{"tasks":[{"title":"fake-secret"}]}`,
		`{"tasks":[{"title":"重复"},{"title":"重复"}]}`, `{"tasks":[{"title":" "}]}`,
		`{"tasks":[{"title":"换\n行"}]}`, `{"tasks":[{"title":"` + strings.Repeat("长", 81) + `"}]}`,
	} {
		chatPost(t, s, "/api/chat", prefix+c+"}", 400)
	}
	chatPost(t, s, "/api/eval", `{"mode":"offline","caseId":"reason-plan","computer":{}}`, 400)
	events := chatPost(t, s, "/api/chat", `{"mode":"offline","computer":{},"messages":[{"role":"user","content":"打开网址"}]}`, 200)
	if len(events) != 1 || events[0].Type != "error" {
		t.Fatalf("unsupported offline instruction: %+v", events)
	}
}

func TestComputerDemoFindsOffscreenTask(t *testing.T) {
	s := testChatService(t, nil)
	tasks := []computerTask{{Title: "远处任务"}}
	replayComputer(t, &s, tasks,
		browserStep{tools.ComputerAction{Action: "screenshot"}, computerFrame{Tasks: tasks, Text: "下方还有内容"}},
		browserStep{tools.ComputerAction{Action: "scroll", DeltaY: 380}, computerFrame{
			Tasks: tasks, Elements: []computeruse.Element{{Name: "完成 远处任务", X: 142, Y: 330}},
		}},
		browserStep{tools.ComputerAction{Action: "click", X: 142, Y: 330}, computerFrame{
			Tasks: []computerTask{{Title: "远处任务", Done: true}},
		}},
	)
	events := chatPost(t, s, "/api/chat", `{"mode":"offline","computer":{"tasks":[{"title":"远处任务","done":false}]},"messages":[{"role":"user","content":"完成「远处任务」"}]}`, 200)
	if last := events[len(events)-1]; last.Type != "done" || last.Result.Status != "pass" {
		t.Fatalf("failed to verify task after scrolling: %+v", last)
	}
}
