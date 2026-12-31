package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/herlanai/omnix"
)

func invoke(t *testing.T, stdin string, argv ...string) (string, string, error) {
	t.Helper()
	var out, log bytes.Buffer
	err := (terminal{strings.NewReader(stdin), &out, &log}).run(t.Context(), argv)
	return out.String(), log.String(), err
}

func eventKinds(t *testing.T, log string) []string {
	t.Helper()
	var kinds []string
	for line := range strings.Lines(log) {
		var e omnix.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil || e.Kind == "" {
			t.Fatalf("invalid JSON line %q (%v)", line, err)
		}
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

func TestEventDiagnostics(t *testing.T) {
	for _, opts := range [][]string{{"-steps", "0"}, {"-calls", "0"}, {"-parallel", "-1"}, {"-unknown"}, {"-timeout", "0s"}, {"-allow", "missing\nname", "prompt"}} {
		args := append([]string{"run", "-events", "-out", t.TempDir()}, opts...)
		_, log, err := invoke(t, "", args...)
		if err == nil || !slices.Equal(eventKinds(t, log), []string{"cli_error"}) {
			t.Fatalf("%q %q %v", opts, log, err)
		}
	}
	_, log, err := invoke(t, "/approve missing\n/quit\n", "chat", "-out", t.TempDir(), "-model", "local", "-base-url", "http://127.0.0.1:8080/v1", "-events")
	if err != nil || !slices.Equal(eventKinds(t, log), []string{"cli_error"}) {
		t.Fatal(log, err)
	}
}

func TestToolsAndDirectData(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OMNIX_API_KEY", "never-printed")
	t.Setenv("ARK_API_KEY", "never-printed")
	for _, opt := range [][]string{{"tools", "-out", dir, "-catalog", "-search", "catalog", "-images", "ark", "-video", "-workspace", dir + "/project", "-write"}, {"tools", "-out", dir, "-allow", ""}} {
		if err := os.MkdirAll(filepath.Join(dir, "project"), 0700); err != nil {
			t.Fatal(err)
		}
		out, log, err := invoke(t, "", opt...)
		if err != nil || strings.Contains(out+log, "never-printed") {
			t.Fatal(err)
		}
		var got []omnix.Spec
		if err = json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		if opt[len(opt)-1] == "" {
			if len(got) > 0 {
				t.Fatal("deny all scope ignored")
			}
			continue
		}
		if len(got) != 22 {
			t.Fatal(len(got))
		}
		for _, s := range got {
			if s.Name == "list_data" && !bytes.Contains(s.Parameters, []byte(`"properties": {}`)) {
				t.Fatal("missing empty properties", string(s.Parameters))
			}
		}
	}
	out, _, err := invoke(t, `{"table":"agents","query":{"op":"count","group":"category"}}`, "call", "-catalog", "-out", dir, "analyze_data", "-")
	if err != nil {
		t.Fatal(err)
	}
	var result omnix.Delivery
	if err = json.Unmarshal([]byte(out), &result); err != nil || len(result.Artifacts) != 1 {
		t.Fatal(out, err)
	}
	f := result.Artifacts[0]
	out, _, err = invoke(t, "", "call", "-out", dir, "-catalog", "export_workbook", fmt.Sprintf(`{"analysis":%q}`, f.Location))
	if err != nil || !strings.Contains(out, ".xlsx") {
		t.Fatal(out, err)
	}
	out, _, err = invoke(t, "", "call", "-out", dir, "-search", "catalog", "search", `{"queries":["google/adk-go"]}`)
	if err != nil || !strings.Contains(out, "google/adk-go/blob/") {
		t.Fatal(out, err)
	}
	for _, args := range [][]string{{"call", "-out", dir, "-allow", "", "current_time"}, {"call", "-out", dir, "-write", "list_files"}, {"call", "-out", dir, "-allow", "no_such", "current_time"}, {"call", "-out", dir, "current_time", `{"zone":"UTC","zone":"UTC"}`}, {"call", "-out", dir, "-data", "x=absent", "list_data"}, {"run", "-out", dir, "-events", "-stream", "x"}, {"resume"}, {"chat", "-out", dir, "extra"}, {"demo", "-timeout", "-1s"}, {"bogus"}} {
		if _, _, err = invoke(t, "", args...); err == nil {
			t.Fatal(args)
		}
	}
}

func TestCLIModelCheckpoint(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "should-stay-local")
	t.Setenv("OMNIX_API_KEY", "")
	t.Setenv("OMNIX_PROVIDER", "openai")
	root := t.TempDir()
	dir := filepath.Join(root, "out")
	session := filepath.Join(root, "state.json")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.URL.Path != "/v1/chat/completions" {
			t.Error("leaked API key or wrong request path")
		}
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function struct{ Name string } }
			Stream   bool
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Stream || len(req.Tools) != 1 || req.Tools[0].Function.Name != "write_document" {
			t.Error("request", err)
		}
		switch calls.Add(1) {
		case 1:
			if req.Messages[len(req.Messages)-1].Content != "写报告" {
				t.Error("stdin")
			}
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"write_document","arguments":"{\"markdown\":\"# First\"}"}}]},"finish_reason":"tool_calls"}]}`)
			fmt.Fprint(w, "\ndata: [DONE]\n\n")
		case 2:
			http.Error(w, "sensitive echo", 503)
		case 3:
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "tool" || !strings.Contains(last.Content, "document-") {
				t.Error("missing receipt", last)
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ready\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		case 4:
			if len(req.Messages) != 6 || req.Messages[4].Content != "ready" {
				t.Errorf("lost history %#v", req.Messages)
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"next\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			t.Error("duplicate request")
		}
	}))
	defer server.Close()
	flags := []string{"-out", dir, "-model", "local", "-base-url", server.URL + "/v1", "-session", session, "-allow", "write_document", "-events", "-json"}
	args := func(cmd string, extra ...string) []string { return slices.Concat([]string{cmd}, flags, extra) }
	out, log, err := invoke(t, "写报告", args("run", "-deliver", "document", "-")...)
	if !errors.Is(err, omnix.ErrTransient) || !strings.Contains(out, "document-") || !strings.Contains(log, "interrupted") || strings.Contains(err.Error(), "sensitive echo") {
		t.Fatal(out, log, err)
	}
	if kinds := eventKinds(t, log); !slices.Contains(kinds, "hint") || kinds[len(kinds)-1] != "cli_error" {
		t.Fatal(kinds)
	}
	status, _, err := invoke(t, "", "status", "-session", session)
	if err != nil || !strings.Contains(status, `"pending": true`) || strings.Contains(status, "写报告") {
		t.Fatal(status, err)
	}
	out, log, err = invoke(t, "", args("resume")...)
	if err != nil || !strings.Contains(out, "ready") || !strings.Contains(log, "done") {
		t.Fatal(out, log, err)
	}
	out, log, err = invoke(t, "/status\ncontinue\n/quit\n", args("chat")...)
	if !slices.Contains(eventKinds(t, log), "done") {
		t.Fatal(log)
	}
	if err != nil || !strings.Contains(out, "next") || !strings.Contains(out, `"retained_turns": 1`) || calls.Load() != 4 {
		t.Fatal(out, err, calls.Load())
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("duplicate document", err)
	}
}

func TestProjectExclusions(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "out")
	state := filepath.Join(root, "checkpoint.json")
	o := options{project: root, dir: dir, session: state, write: true}
	p, err := o.openProject()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(state, []byte("hidden"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tool := range p.Tools() {
		switch tool.Spec().Name {
		case "read_file":
			if _, err = tool.Invoke(t.Context(), json.RawMessage(`{"path":"checkpoint.json"}`)); err == nil {
				t.Fatal("read state")
			}
		case "create_file":
			if _, err = tool.Invoke(t.Context(), json.RawMessage(`{"path":"out/fake","text":"file"}`)); err == nil {
				t.Fatal("forged output")
			}
		}
	}
}

func TestAdminCommands(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "s.json")
	raw := `{"revision":3,"data":{"format":1,"work":{"task":{"prompt":"private","allow":["act"]},"messages":[{"role":"user","text":"private"}],"result":{"steps":1},"queue":[{"id":"i","name":"act","input":{}}],"admitted":["act"],"in_flight":1}}}`
	if err := os.WriteFile(state, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := invoke(t, "", "uncertain", "-session", state); err != nil || !strings.Contains(out, `"name": "act"`) || !strings.Contains(out, `"input": {}`) || strings.Contains(out, "private") {
		t.Fatal(out, err)
	}
	for _, payload := range []string{`[]`, `[{"id":"wrong","error":"noop"}]`, `[{"id":"i","error":"noop","value":{}}]`} {
		if _, _, err := invoke(t, payload, "reconcile", "-session", state, "-"); err == nil {
			t.Fatal(payload)
		}
	}
	if out, _, err := invoke(t, `[{"id":"i","error":"independently checked"}]`, "reconcile", "-session", state, "-"); err != nil || !strings.Contains(out, `"completed_calls": 1`) {
		t.Fatal(out, err)
	}
	if out, _, err := invoke(t, "", "uncertain", "-session", state); err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatal(out, err)
	}
	if out, _, err := invoke(t, "", "discard", "-session", state); err != nil || !strings.Contains(out, `"pending": false`) {
		t.Fatal(out, err)
	}
}

func TestAnalyzeCLI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "example.csv")
	if err := os.WriteFile(path, []byte("区域,收入\n华北,120\n华东,100\n华东,90\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, log, err := invoke(t, "", "analyze", "-out", dir, "-json", "-events", "-lang", "zh", "-group", "区域", "-op", "sum", "-column", "收入", "-filter", "收入,ge,100", path)
	var r omnix.Result
	if err != nil || json.Unmarshal([]byte(out), &r) != nil || !strings.Contains(r.Answer, "匹配 2 行") || len(r.Artifacts) != 3 || !slices.Contains(eventKinds(t, log), "done") {
		t.Fatal(out, log, err)
	}
	book := filepath.Join(dir, r.Artifacts[1].Location)
	out, _, err = invoke(t, "", "analyze", "-out", dir, "-formats", "json", "-sheet", "Data", "-op", "sum", "-column", "sum (收入)", book)
	if err != nil || !strings.Contains(out, "2 of 2 rows") {
		t.Fatal(out, err)
	}
	for _, a := range [][]string{{}, {"-sheet", "Data", path}, {"-filter", "bad", path}, {"-formats", "", path}, {"-formats", "bad", path}, {"-seconds", "0", path}, {path, path}} {
		if _, _, err := invoke(t, "", append([]string{"analyze", "-out", dir}, a...)...); err == nil {
			t.Error(a)
		}
	}
}
