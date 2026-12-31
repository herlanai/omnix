package model_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	x "github.com/herlanai/omnix"
	"github.com/herlanai/omnix/model"
)

func calculator(counter *atomic.Int32) x.Tool {
	type addition struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	return x.Define("add", "Sum numbers", func(_ context.Context, q addition) (int, error) { counter.Add(1); return q.A + q.B, nil })
}

func TestChatToolRoundTrip(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		t.Run(fmt.Sprint(jsonMode), func(t *testing.T) {
			var calls, requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test" || !strings.Contains(string(body), `"parameters":{"type":"object"`) {
					t.Errorf("unexpected request %s", body)
				}
				if requests.Add(1) == 1 {
					if jsonMode {
						fmt.Fprint(w, `{"choices":[{"message":{"tool_calls":[{"id":"t","function":{"name":"add","arguments":"{\"a\":2,\"b\":3}"}}]},"finish_reason":"tool_calls"}]}`)
					} else {
						fmt.Fprint(w, `: ping

data: {"choices":[{"delta":{"reasoning_content":"opaque","tool_calls":[{"index":0,"id":"t","function":{"name":"ad","arguments":"{\"a\":2"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"d","arguments":",\"b\":3}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":4,"prompt_cache_hit_tokens":7}}

data: [DONE]

`)
					}
					return
				}
				for _, s := range []string{`"role":"tool"`, `"tool_call_id":"t"`, `"content":"5"`} {
					if !strings.Contains(string(body), s) {
						t.Error("missing", s, string(body))
					}
				}
				if !jsonMode && !strings.Contains(string(body), `"reasoning_content":"opaque"`) {
					t.Error("lost opaque provider context")
				}
				if jsonMode {
					fmt.Fprint(w, `{"choices":[{"message":{"content":"5"},"finish_reason":"stop"}]}`)
				} else {
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"5\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				}
			}))
			defer server.Close()
			cfg := model.Config{BaseURL: server.URL + "/v1/", Model: "test", APIKey: "test", JSON: jsonMode}
			m := model.DeepSeek(cfg)
			if jsonMode {
				m = model.OpenAI(cfg)
			}
			result, err := x.Run(t.Context(), m, "sum", calculator(&calls))
			if err != nil || result.Answer != "5" || calls.Load() != 1 || requests.Load() != 2 {
				t.Fatal(result, calls.Load(), requests.Load(), err)
			}
			if !jsonMode && (result.Usage.Input != 11 || result.Usage.Output != 4 || result.Usage.Cached != 7) {
				t.Fatal(result)
			}
		})
	}
}

func TestMalformedChatNeverExecutes(t *testing.T) {
	frame := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"add","arguments":"{\"a\":1,\"b\":2}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"
	done := "data: [DONE]\n\n"
	for _, wire := range []string{frame, frame + "data: {bad}\n\n" + done, frame + frame + done, strings.Replace(frame, `"index":0`, `"index":1`, 1) + done, strings.Replace(frame, `"finish_reason":"tool_calls"`, `"finish_reason":"length"`, 1) + done} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, wire) }))
		var n atomic.Int32
		result, err := x.Run(t.Context(), model.OpenAI(model.Config{BaseURL: server.URL, Model: "test"}), "sum", calculator(&n))
		server.Close()
		if err == nil || n.Load() != 0 || result.Answer != "" {
			t.Fatalf("%v %v n=%d", result, err, n.Load())
		}
	}
}

func TestMessagesStream(t *testing.T) {
	var requests, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "key" || !strings.Contains(string(body), `"input_schema"`) {
			t.Errorf("bad messages request %s", body)
		}
		send := func(data string) { fmt.Fprint(w, "data: "+data+"\n\n") }
		send(`{"type":"message_start","message":{"usage":{"input_tokens":5,"cache_read_input_tokens":1}}}`)
		send(`{"type":"ping"}`)
		if requests.Add(1) == 1 {
			send(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"add","input":{}}}`)
			send(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\":9,"}}`)
			send(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"b\":1}"}}`)
			send(`{"type":"content_block_stop","index":0}`)
			send(`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":10}}`)
		} else {
			if !strings.Contains(string(body), `"tool_use_id":"t"`) || !strings.Contains(string(body), `"content":"10"`) {
				t.Errorf("missing result %s", body)
			}
			send(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
			send(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"十"}}`)
			send(`{"type":"content_block_stop","index":0}`)
			send(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`)
		}
		send(`{"type":"message_stop"}`)
	}))
	defer server.Close()
	m := model.Anthropic(model.Config{BaseURL: server.URL + "/v1", Model: "test", APIKey: "key"})
	result, err := x.Run(t.Context(), m, "add", calculator(&calls))
	if err != nil || calls.Load() != 1 || result.Answer != "十" || result.Usage != (x.Usage{Input: 12, Output: 11, Cached: 2}) {
		t.Fatal(result, err)
	}
}

func TestClassifyWithoutLeaking(t *testing.T) {
	for code, want := range map[int]error{429: x.ErrTransient, 500: x.ErrTransient, 400: x.ErrContextFull, 401: nil} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(map[string]string{"error": "context_length_exceeded: secret"})
		}))
		m := model.OpenAI(model.Config{BaseURL: server.URL, APIKey: "secret", Model: "test"})
		_, err := m.Complete(t.Context(), x.Request{})
		server.Close()
		if err == nil || strings.Contains(err.Error(), "secret") || (want != nil && !errors.Is(err, want)) || (want == nil && errors.Is(err, x.ErrTransient)) {
			t.Errorf("status %d: %v", code, err)
		}
	}
}
