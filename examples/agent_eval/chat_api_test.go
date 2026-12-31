package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/knowledge"
	"github.com/herlanai/omnix/pkg/llm/provider_deepseek"
	"github.com/herlanai/omnix/pkg/tools"
)

// Exercise the actual DeepSeek encoder and SSE decoder without opening a
// socket. Never use a developer's credentials or the default config path.
type chatTransport func(*http.Request) (*http.Response, error)

func (fn chatTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func testChatService(t *testing.T, transport chatTransport) chatService {
	t.Helper()
	for _, name := range []string{"DEEPSEEK_API_KEY", "DEEPSEEK_MODEL", "APP_KEY", "app_key"} {
		t.Setenv(name, "")
	}
	if transport == nil {
		transport = func(*http.Request) (*http.Response, error) {
			t.Error("unexpected model request")
			return chatResponse(401, ""), nil
		}
	}
	client := &http.Client{Transport: transport}
	return chatService{
		op:       options{config: filepath.Join(t.TempDir(), "local.json"), timeout: 5 * time.Second},
		provider: []provider_deepseek.Option{provider_deepseek.WithHTTPClient(client)},
	}
}

func chatResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

type apiEvent struct {
	Continuation                        string
	Artifact                            *artifact3D
	Sources                             []knowledge.Source
	Type, Text                          string
	Requests, InputTokens, OutputTokens int
	Tool                                traceEntry
	Modified                            bool
	Result                              result
}

func chatPost(t *testing.T, h http.Handler, path, body string, status int) []apiEvent {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	h.ServeHTTP(w, req)
	if w.Code != status || status == 200 && (!w.Flushed || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/x-ndjson")) {
		t.Fatalf("unexpected response %d %s", w.Code, w.Body)
	}
	var events []apiEvent
	for line := range strings.Lines(w.Body.String()) {
		var e apiEvent
		if json.Unmarshal([]byte(line), &e) != nil || e.Type == "" || strings.Contains(line, "private-reasoning") || strings.Contains(line, "fake-secret") {
			t.Fatalf("malformed or private event %q", line)
		}
		events = append(events, e)
	}
	if len(events) == 0 || status != 200 && events[0].Type != "error" {
		t.Fatal("missing expected event", events)
	}
	return events
}

func TestChatAPIConfigReloadAndValidation(t *testing.T) {
	s := testChatService(t, nil)
	check := func(configured bool, model string) {
		t.Helper()
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/config", nil))
		var cfg struct {
			Configured bool
			Model      string
			Cases      []struct {
				ID, CategoryName string
				Prompts          []string
			}
		}
		if strings.Contains(w.Body.String(), "fake-secret") || json.Unmarshal(w.Body.Bytes(), &cfg) != nil ||
			cfg.Configured != configured || cfg.Model != model || len(cfg.Cases) != len(allCases()) {
			t.Fatal("unexpected config response")
		}
		for i, c := range allCases() {
			got := cfg.Cases[i]
			if c.ID != got.ID || got.CategoryName != categories[c.Category] || !slices.Equal(c.Prompts, got.Prompts) {
				t.Errorf("bad case metadata for %s", c.ID)
			}
		}
	}
	check(false, "deepseek-flash")
	const user = `"messages":[{"role":"user","content":"hello"}]`
	chatPost(t, s, "/api/chat", `{"mode":"live",`+user+`}`, 400)
	for _, cfg := range []string{`{"app_key":"fake-secret","model":"fake-secret"}`, `{"app_key":"fake-secret","model":"custom"}`} {
		if err := os.WriteFile(s.op.config, []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(cfg, "custom") {
			check(true, "custom")
		} else {
			check(false, "deepseek-flash")
		}
	}
	for _, bad := range []string{
		`{"mode":"live"}`, `{"mode":"auto",` + user + `}`, `{"mode":"live","model":"unknown",` + user + `}`,
		`{"mode":"live","messages":[{"role":"assistant","content":"hi"}]}`,
		`{"mode":"live","messages":[{"role":"system","content":"hi"},{"role":"user","content":"ok"}]}`,
		`{"mode":"live","messages":[{"role":"user","content":" "}]}`,
		`{"mode":"live","instructions":"fake-secret",` + user + `}`,
		`{"mode":"live","messages":[{"role":"user","content":"fake-secret"}]}`,
		`{"mode":"live","app_key":"bad",` + user + `}`, `{"mode":"live",` + user + `}{}`,
		`{"mode":"live","messages":[{"role":"user","content":"` + strings.Repeat("a", 512<<10) + `"}]}`,
	} {
		chatPost(t, s, "/api/chat", bad, 400)
	}
	for _, bad := range []string{
		`{"mode":"live","caseId":"does-not-exist"}`,
		`{"mode":"offline","caseId":"reason-plan","prompts":["modified"]}`,
		`{"mode":"live","caseId":"memory-update","prompts":["missing-turns"]}`,
		`{"mode":"live","caseId":"reason-plan","prompts":["fake-secret"]}`,
	} {
		chatPost(t, s, "/api/eval", bad, 400)
	}
}

func TestChatAPIOffline(t *testing.T) {
	s := testChatService(t, nil)
	events := chatPost(t, s, "/api/chat", `{"mode":"offline","messages":[{"role":"user","content":"现在北京时间是几点？"}]}`, 200)
	var clock tools.CurrentTime
	if len(events) != 3 || events[0].Type != "tool" || events[0].Tool.Tool != tools.CurrentTimeName ||
		json.Unmarshal([]byte(events[0].Tool.Output), &clock) != nil || clock.TimeZone != "Asia/Shanghai" ||
		time.Since(time.Unix(clock.UnixSeconds, 0)).Abs() > 10*time.Second || !strings.Contains(events[1].Text, "北京时间") ||
		!strings.Contains(events[1].Text, time.Unix(clock.UnixSeconds, 0).In(time.FixedZone("CST", 8*3600)).Format(time.DateTime)) ||
		events[2].Type != "done" || events[2].Requests != 0 {
		t.Fatalf("unexpected clock result %+v", events)
	}
	t.Setenv("APP_KEY", "fake-secret")
	events = chatPost(t, s, "/api/chat", `{"mode":"offline","messages":[{"role":"user","content":"hello"}]}`, 200)
	if len(events) != 2 || !strings.Contains(events[0].Text, "离线演示") || events[1].Requests != 0 {
		t.Fatalf("unexpected offline answer %+v", events)
	}
	for _, c := range allCases() {
		input, _ := json.Marshal(chatRequest{Mode: "offline", CaseID: c.ID, Prompts: c.Prompts})
		events := chatPost(t, s, "/api/eval", string(input), 200)
		last := events[len(events)-1]
		if last.Type != "done" || last.Result.ID != c.ID || last.Result.Status != "pass" ||
			last.Modified || last.Requests != last.Result.Requests || len(last.Result.Checks) == 0 || len(last.Result.Answers) == 0 {
			t.Fatalf("bad offline result %+v", last)
		}
	}
}

const chatUsage = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":17,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"

func TestChatAPIStreamingAgent(t *testing.T) {
	var requests int
	s := testChatService(t, func(r *http.Request) (*http.Response, error) {
		var req struct {
			Model    string
			Messages []chatMessage
			Tools    []struct{ Function struct{ Name string } }
		}
		if r.Header.Get("Authorization") != "Bearer fake-secret" || json.NewDecoder(r.Body).Decode(&req) != nil ||
			req.Model != "deepseek-v4-pro" || len(req.Tools) != 1 || req.Tools[0].Function.Name != tools.CurrentTimeName ||
			len(req.Messages) < 4 || !strings.HasSuffix(req.Messages[0].Content, "custom-instructions") ||
			req.Messages[1].Content != "我在东京" || req.Messages[2].Role != "assistant" || req.Messages[2].Content != "收到" || req.Messages[3].Content != "几点？" {
			t.Error("bad upstream request", req)
		}
		requests++
		if requests == 1 {
			return chatResponse(200, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"clock","function":{"name":"get_current_time","arguments":"{\"timezone\":\"Asia/Tokyo\"}"}}]},"finish_reason":"tool_calls"}]}
`+chatUsage), nil
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Role != "tool" || !strings.Contains(last.Content, "Asia/Tokyo") {
			t.Error("clock result not passed to model", last)
		}
		return chatResponse(200, `data: {"choices":[{"delta":{"reasoning_content":"private-reasoning","content":"查询成功 "}}]}
data: {"choices":[{"delta":{"content":"fake-"}}]}
data: {"choices":[{"delta":{"content":"secret 完成"},"finish_reason":"stop"}]}
`+chatUsage), nil
	})
	if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	events := chatPost(t, s, "/api/chat", `{"mode":"live","model":"deepseek-v4-pro","instructions":"custom-instructions",
		"messages":[{"role":"user","content":"我在东京"},{"role":"assistant","content":"收到"},{"role":"user","content":"几点？"}]}`, 200)
	if len(events) != 4 || events[0].Type != "tool" || events[0].Tool.Tool != tools.CurrentTimeName || events[0].Tool.Failed ||
		events[1].Type != "text" || events[1].Text+events[2].Text != "查询成功 [redacted] 完成" ||
		events[3].Type != "done" || events[3].Requests != 2 || events[3].InputTokens != 34 || events[3].OutputTokens != 4 {
		t.Fatalf("bad stream %+v", events)
	}
}

func TestChatAPIOnlineEvaluation(t *testing.T) {
	s := testChatService(t, func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "modified-task") || !strings.Contains(string(body), "custom-model") || strings.Contains(string(body), "fake-secret") {
			t.Error("unexpected model input", string(body))
		}
		return chatResponse(200, `data: {"choices":[{"delta":{"reasoning_content":"private-reasoning","content":"wrong fake-secret"},"finish_reason":"stop"}]}
`+chatUsage), nil
	})
	s.op.model = "custom-model"
	if err := os.WriteFile(s.op.config, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "fake-secret")
	events := chatPost(t, s, "/api/eval", `{"mode":"live","caseId":"reason-plan","prompts":["modified-task"]}`, 200)
	last := events[len(events)-1]
	if events[0].Type != "progress" || last.Type != "done" || !last.Modified || last.Requests != 1 ||
		last.Result.Status != "fail" || last.Result.Prompts[0] != "modified-task" || last.Result.Answers[0] != "wrong [redacted]" ||
		len(last.Result.Checks) != 1 || !strings.Contains(last.Result.Checks[0].Detail, "24|A>C>D>E") {
		t.Fatalf("wrong evaluation %+v", events)
	}
}

func TestChatAPIProviderError(t *testing.T) {
	s := testChatService(t, func(*http.Request) (*http.Response, error) {
		return chatResponse(401, "upstream-body fake-secret"), nil
	})
	if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	events := chatPost(t, s, "/api/chat", `{"mode":"live","messages":[{"role":"user","content":"hello"}]}`, 200)
	if len(events) != 1 || events[0].Type != "error" || !strings.Contains(events[0].Text, "401") || strings.Contains(events[0].Text, "upstream-body") {
		t.Fatalf("bad provider error %+v", events)
	}
}

func TestChatAPIRequestLimit(t *testing.T) {
	s := testChatService(t, func(*http.Request) (*http.Response, error) {
		return chatResponse(200, `data: {"choices":[{"delta":{"content":"OK"},"finish_reason":"stop"}]}
`+chatUsage), nil
	})
	if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	s.op.maxRequests = 1
	events := chatPost(t, s, "/api/eval", `{"mode":"live","caseId":"memory-update"}`, 200)
	if len(events) != 2 || events[0].Type != "progress" || events[1].Type != "done" ||
		events[1].Requests != 1 || events[1].Result.FailureKind != "budget" {
		t.Fatalf("budget not applied to multi-turn evaluation %+v", events)
	}
}

type abortChat struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w abortChat) Flush() {
	w.ResponseRecorder.Flush()
	w.cancel()
}

func TestChatAPIAbortDuringStream(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := testChatService(t, func(r *http.Request) (*http.Response, error) {
		reader, writer := io.Pipe()
		go func() {
			// The stream remains open until the caller gets the first chunk
			// and aborts. This also catches accidental buffering until EOF.
			_, _ = io.WriteString(writer, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n")
			<-r.Context().Done()
			_ = writer.Close()
		}()
		return &http.Response{StatusCode: 200, Body: reader}, nil
	})
	if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	w := abortChat{httptest.NewRecorder(), cancel}
	body := strings.NewReader(`{"mode":"live","messages":[{"role":"user","content":"hello"}]}`)
	s.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/chat", body))
	if !strings.Contains(w.Body.String(), `"text":"hello"`) || !strings.Contains(w.Body.String(), "已取消") || strings.Contains(w.Body.String(), `"type":"done"`) {
		t.Fatal("stream did not stop on user cancellation", w.Body.String())
	}
}
