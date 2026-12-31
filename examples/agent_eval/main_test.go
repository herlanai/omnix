package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/credentials"
	"github.com/herlanai/omnix/pkg/llm/provider_deepseek"
)

func TestOfflineSuite(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	t.Setenv("DEEPSEEK_API_KEY", "offline-unused-secret")
	if code := runCLI(t.Context(), []string{"-out", root}, &out); code != 0 {
		t.Fatal(out.String())
	}
	paths, err := filepath.Glob(filepath.Join(root, "*", "report.json"))
	if err != nil || len(paths) != 1 {
		t.Fatal(paths, err)
	}
	data, err := os.ReadFile(paths[0])
	var r report
	if err != nil || json.Unmarshal(data, &r) != nil || r.Planned != len(allCases()) || r.Passed != r.Planned || len(r.Groups) != len(categories) || r.Mode != "offline" || r.InputTokens+r.OutputTokens != 0 || strings.Contains(string(data), "offline-unused-secret") {
		t.Fatal("invalid offline report", out.String())
	}
	seen := map[string]bool{}
	for _, v := range r.Results {
		if seen[v.ID] || v.ID == "" || len(v.Checks) == 0 || len(v.Prompts) == 0 || v.Requests == 0 || categories[v.Category] == "" {
			t.Fatalf("invalid case %+v", v)
		}
		seen[v.ID] = true
	}
	out.Reset()
	if code := runCLI(t.Context(), []string{"-out", root, "-baseline", paths[0], "-suite", "smoke", "-repeat", "2"}, &out); code != 0 {
		t.Fatal(out.String())
	}
	paths, _ = filepath.Glob(filepath.Join(root, "*", "report.json"))
	if len(paths) != 2 {
		t.Fatal("previous run was overwritten")
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		var compare report
		if err != nil || json.Unmarshal(data, &compare) != nil {
			t.Fatal("invalid repeated report")
		}
		if compare.Baseline != "" && (compare.Matched != 6 || compare.Passed != 12) {
			t.Fatalf("bad matching %d, %d", compare.Matched, compare.Passed)
		}
	}
}

func TestInvalidConfigAndFilters(t *testing.T) {
	for _, key := range []string{"DEEPSEEK_API_KEY", "DEEPSEEK_MODEL", "APP_KEY", "app_key"} {
		t.Setenv(key, "")
	}
	file := filepath.Join(t.TempDir(), "private.json")
	if err := os.WriteFile(file, []byte(`{"app_key":"","model":"example"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-live", "-config", file}, {"-only", "coding,missing"}, {"-repeat", "0"}, {"-retry-failed"}, {"-suite", "other"}, {"-instructions", "test.txt"},
	} {
		if code := runCLI(t.Context(), args, io.Discard); code != 2 {
			t.Errorf("%v: code %d", args, code)
		}
	}
	if err := os.WriteFile(file, []byte(`{"app_key":"from-json","model":"example"}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readConfig(options{config: file})
	if err != nil || got.Key != "from-json" || got.Model != "example" {
		t.Fatal("file settings ignored")
	}
	t.Setenv("APP_KEY", "from-env")
	got, err = readConfig(options{config: file, model: "override"})
	if err != nil || got.Key != "from-env" || got.Model != "override" {
		t.Fatal("setting priority")
	}
}

func TestBaselineAndRetrySelection(t *testing.T) {
	before := report{Results: []result{
		{ID: "time-local", Trial: 1, Status: "fail"},
		{ID: "time-local", Trial: 2, Status: "pass"},
		{ID: "reason-plan", Trial: 1, Status: "error"},
		{ID: "code-patch", Trial: 1, Status: "pass"},
	}}
	cases, err := selected(options{retryFailed: true}, &before)
	if err != nil || len(cases) != 2 || cases[0].ID != "reason-plan" || cases[1].ID != "time-local" {
		t.Fatal(cases, err)
	}
	var after report
	for _, old := range before.Results {
		v := old
		v.Status = "pass"
		if old.Status == "pass" {
			v.Status = "fail"
		}
		after.add(v, &before)
	}
	if after.Improved != 1 || after.Regressed != 2 || after.Matched != 4 {
		t.Fatalf("unexpected deltas: %+v", after)
	}
}

func TestLiveAdapterWithLocalStream(t *testing.T) {
	const fakeKey = "local-eval-key-for-test"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+fakeKey || r.URL.Path != "/chat/completions" {
			t.Error("unexpected authorization or path")
		}
		var req struct {
			Model     string
			Messages  []struct{ Role, Content string }
			MaxTokens int `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "demo" || req.MaxTokens != 4096 || !strings.HasSuffix(req.Messages[0].Content, "A/B prompt") {
			t.Errorf("bad request: %+v, %v", req, err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"read","function":{"name":"get_order","arguments":"{\"order_id\":\"O-811\"}"}}]},"finish_reason":"tool_calls"}]}`)
		case 2:
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "tool" || !strings.Contains(last.Content, "PK-418") {
				t.Error("missing first tool result")
			}
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"track","function":{"name":"track_parcel","arguments":"{\"parcel_id\":\"PK-418\"}"}}]},"finish_reason":"tool_calls"}]}`)
		case 3:
			if !strings.Contains(req.Messages[len(req.Messages)-1].Content, "HUB-N4") {
				t.Error("missing second tool result")
			}
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"reasoning_content":"private reasoning","content":"HUB-N4"},"finish_reason":"stop"}]}`)
		default:
			t.Errorf("unexpected extra request %d", n)
		}
		fmt.Fprint(w, "\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":37,\"completion_tokens\":7,\"prompt_cache_hit_tokens\":18}}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	store := credentials.NewMemoryStore()
	if err := store.Set(t.Context(), brand.NewCredentialRef("DEEPSEEK_API_KEY"), fakeKey); err != nil {
		t.Fatal(err)
	}
	client := provider_deepseek.NewDeepSeek(store, provider_deepseek.WithBaseURL(server.URL))
	defer client.HTTPClient().CloseIdleConnections()
	cfg := options{live: true, repeat: 1, maxRequests: 3, timeout: 5 * time.Second}
	r := report{Version: suiteVersion, Mode: "live", Model: "demo", Started: time.Now(), Planned: 1}
	r.execute(t.Context(), cfg, toolCases()[:1], &limited{LLMAdapter: client, limit: 3, extra: "A/B prompt"}, nil, fakeKey, io.Discard)
	if r.Passed != 1 || r.Requests != 3 || r.ToolCalls != 2 || r.InputTokens != 111 || r.OutputTokens != 21 || r.CacheHits != 54 {
		t.Fatalf("unexpected live result %+v", r)
	}
	data, _ := json.Marshal(r)
	if strings.Contains(string(data), fakeKey) || strings.Contains(string(data), "private reasoning") {
		t.Error("private data in report")
	}
}

func TestStopOnCredentialError(t *testing.T) {
	const fakeKey = "test-private-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Error(w, fakeKey, http.StatusUnauthorized)
	}))
	defer server.Close()
	store := credentials.NewMemoryStore()
	if err := store.Set(t.Context(), brand.NewCredentialRef("DEEPSEEK_API_KEY"), fakeKey); err != nil {
		t.Fatal(err)
	}
	provider := provider_deepseek.NewDeepSeek(store, provider_deepseek.WithBaseURL(server.URL))
	defer provider.HTTPClient().CloseIdleConnections()
	op := options{live: true, repeat: 1, maxRequests: 30, timeout: 5 * time.Second}
	r := report{Mode: "live", Started: time.Now()}
	var out bytes.Buffer
	r.execute(t.Context(), op, coreCases(), provider, nil, fakeKey, &out)
	data, _ := json.Marshal(r)
	if len(r.Results) != 1 || r.Stopped == "" || r.Errors != 1 || strings.Contains(out.String()+string(data), fakeKey) {
		t.Fatalf("auth handling: %s", data)
	}
}

func TestBudgetAndCancellation(t *testing.T) {
	s := toolCases()[0]
	got := evaluate(t.Context(), s, &limited{LLMAdapter: &scripted{replies: s.Script}, limit: 1}, "demo")
	if got.Requests != 1 || got.Status != "error" || got.FailureKind != "budget" {
		t.Fatalf("budget: %+v", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got = evaluate(ctx, s, nil, "demo")
	if got.Requests != 0 || got.Status != "error" {
		t.Fatalf("cancel: %+v", got)
	}
}

func TestReportEscapesModelOutput(t *testing.T) {
	dir := t.TempDir()
	const injection = "<script>alert(1)</script>"
	const fakeKey = "test-private-key"
	v := result{Answers: []string{fakeKey + injection}, Trace: []traceEntry{{Tool: "test", Input: fakeKey, Output: injection}}}
	v.redact(fakeKey)
	r := report{Planned: 1, Results: []result{v}}
	if err := saveReports(dir, r); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"report.json", "report.html"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || strings.Contains(string(data), fakeKey) || strings.Contains(string(data), injection) || !strings.Contains(string(data), "alert(1)") {
			t.Errorf("unescaped or missing content in %s", name)
		}
	}
}
