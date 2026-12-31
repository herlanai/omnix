package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOfflineExample(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "[K1] 示例图书馆开放时间\n图书馆周末上午九点开放"},
		{[]string{"-query", "借阅"}, "每位读者可同时借阅五本"},
		{[]string{"-query", "高铁票价"}, "未找到匹配的资料"},
	} {
		var out bytes.Buffer
		if err := run(t.Context(), tc.args, &out); err != nil || !strings.Contains(out.String(), tc.want) {
			t.Fatal(out.String(), err)
		}
	}
}

func TestDirectoryPagesPreserveUnicode(t *testing.T) {
	dir := t.TempDir()
	body := "验收规则 " + strings.Repeat("分段📚", 128) + "完毕。"
	if err := os.WriteFile(filepath.Join(dir, "guide.md"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-dir", dir, "-query", "验收"}
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil || !strings.Contains(out.String(), "-full") || strings.Contains(out.String(), "完毕") {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := run(t.Context(), append(args, "-full"), &out); err != nil || out.String() != "[K1] guide.md\n"+body+"\n" {
		t.Fatal(out.String(), err)
	}
}

func TestRAGFlowOptIn(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var payload struct {
			Datasets  []string `json:"dataset_ids"`
			Documents []string `json:"document_ids"`
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || strings.Join(payload.Datasets, ",") != "kb1,kb2" || strings.Join(payload.Documents, ",") != "doc1,doc2" {
			t.Error("incorrect retrieval scope")
		}
		fmt.Fprintf(w, `{"code":0,"data":{"chunks":[{"id":"1","dataset_id":"kb1","document_id":"doc2","document_keyword":"guide","content":"%s","similarity":0.7}]}}`, strings.Repeat("test", 120))
	}))
	defer server.Close()
	t.Setenv("RAGFLOW_BASE_URL", server.URL)
	t.Setenv("RAGFLOW_API_KEY", "fixture-key")
	t.Setenv("RAGFLOW_DATASET_IDS", "kb1, kb2")
	t.Setenv("RAGFLOW_DOCUMENT_IDS", "doc1, doc2")
	var out bytes.Buffer
	for _, args := range [][]string{{"-dir", "test", "-ragflow"}, {"-query", "", "-ragflow"}} {
		if err := run(t.Context(), args, &out); err == nil {
			t.Error("invalid flags accepted")
		}
	}
	if err := run(t.Context(), nil, &out); err != nil || calls.Load() != 0 {
		t.Fatal("unexpected remote search", err)
	}
	out.Reset()
	if err := run(t.Context(), []string{"-ragflow", "-query", "test", "-full"}, &out); err != nil || calls.Load() != 1 || out.String() != "[K1] guide\n"+strings.Repeat("test", 120)+"\n" {
		t.Fatal("expected one retrieval and local reads", err)
	}
}
