package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/herlanai/omnix/pkg/knowledge"
)

func TestKnowledgeSourceBoundary(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/api/v1/retrieval" || r.Header.Get("Authorization") != "Bearer fake-secret" {
			t.Error("bad retrieval request")
		}
		io.WriteString(w, `{"code":0,"data":{"chunks":[{"id":"a","dataset_id":"host-private","document_id":"d","document_keyword":"remote-doc","content":"remote-evidence","similarity":0.73}]}}`)
	}))
	defer srv.Close()
	t.Setenv("RAGFLOW_API_KEY", "fake-secret")
	t.Setenv("RAGFLOW_BASE_URL", srv.URL)
	t.Setenv("RAGFLOW_DATASET_IDS", "host-private")
	t.Setenv("RAGFLOW_DOCUMENT_IDS", "")
	stub := testChatService(t, nil)
	h, err := chatAPI(stub.op)
	if err != nil {
		t.Fatal(err)
	}
	h.provider = stub.provider
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	for _, v := range []string{"fake-secret", "host-private", srv.URL} {
		if strings.Contains(w.Body.String(), v) {
			t.Fatal("private config in response")
		}
	}
	if !strings.Contains(w.Body.String(), `"ragflow":true`) {
		t.Fatal("missing availability signal")
	}
	const local = `{"knowledge":"local","mode":"offline","messages":[{"role":"user","content":"设备借用期限是多少天？"}]}`
	events := chatPost(t, h, "/api/chat", local, 200)
	last := events[len(events)-1]
	if last.Type != "done" || last.Requests != 0 || len(last.Sources) == 0 || last.Sources[0].Ref != "K1" || !strings.Contains(last.Sources[0].Preview, "14 天") {
		t.Fatalf("bad local result %+v", last)
	}
	for _, extra := range []string{`"dataset_ids":["other"],`, `"computer":{},`, `"baseUrl":"http://other",`} {
		chatPost(t, h, "/api/chat", "{"+extra+local[1:], 400)
	}
	chatPost(t, h, "/api/eval", local, 400)
	remote := strings.Replace(local, "local", "ragflow", 1)
	chatPost(t, stub, "/api/chat", remote, 400)
	if hits.Load() != 0 {
		t.Fatal("unexpected remote search")
	}
	events = chatPost(t, h, "/api/chat", remote, 200)
	last = events[len(events)-1]
	if last.Type != "done" || last.Requests != 0 || len(last.Sources) != 1 || last.Sources[0].Preview != "remote-evidence" || hits.Load() != 1 {
		t.Fatalf("bad remote result %+v", last)
	}
}

func TestKnowledgeChecksBeforePublishing(t *testing.T) {
	for _, correct := range []bool{true, false} {
		count := 0
		s := testChatService(t, func(r *http.Request) (*http.Response, error) {
			count++
			raw, _ := io.ReadAll(r.Body)
			if count == 1 {
				if !strings.Contains(string(raw), knowledge.SearchName) || !strings.Contains(string(raw), knowledge.ReadName) {
					t.Error("missing tools")
				}
				return chatResponse(200, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"search","function":{"name":"search_knowledge","arguments":"{\"query\":\"设备借用\"}"}}]},"finish_reason":"tool_calls"}]}
`+chatUsage), nil
			}
			if !strings.Contains(string(raw), "14 天") {
				t.Error("missing evidence")
			}
			draft := "错误草稿 [K99]"
			if count == 3 && correct {
				draft = "14 天 [K1]"
			}
			return chatResponse(200, `data: {"choices":[{"delta":{"content":"`+draft+`"},"finish_reason":"stop"}]}
`+chatUsage), nil
		})
		s.local, _ = demoKnowledge()
		if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0600); err != nil {
			t.Fatal(err)
		}
		events := chatPost(t, s, "/api/chat", `{"mode":"live","knowledge":"local","messages":[{"role":"user","content":"设备借用期限？"}]}`, 200)
		last := events[len(events)-1]
		if count != 3 || correct && (last.Type != "done" || len(last.Sources) == 0 || events[len(events)-2].Text != "14 天 [K1]") || !correct && last.Type != "error" {
			t.Fatalf("bad review count=%d, events %+v", count, events)
		}
		for _, ev := range events {
			if strings.Contains(ev.Text, "K99") {
				t.Error("unverified draft leaked")
			}
		}
	}
}

func TestKnowledgeCasesRejectUnverifiedAnswers(t *testing.T) {
	for _, c := range knowledgeCases() {
		o := observation{Answers: []string{"14 天 [K1]"}}
		if c.ID == "knowledge-absent" {
			o.Answers = []string{noEvidence}
		}
		fails := func() bool {
			for _, check := range c.Judge(o) {
				if !check.Pass {
					return true
				}
			}
			return false
		}
		if !fails() {
			t.Fatal(c.ID, "accepted answer without tools")
		}
		if c.ID == "knowledge-absent" {
			continue
		}
		preview, _ := json.Marshal([]knowledge.Source{{Ref: "K1", Title: "蓝杉设备使用指南", Preview: "借用期限为 14 天。"}})
		o.Calls = []toolCall{{Name: knowledge.SearchName, Step: 1, Output: string(preview)}}
		if c.ID != "knowledge-evidence" && !fails() {
			t.Fatal(c.ID, "ignored missing discovery/read")
		}
		o.Answers = []string{"14 天 [K2]"}
		if !fails() {
			t.Fatal(c.ID, "accepted invented source")
		}
	}
}
