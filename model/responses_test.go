package model_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	x "github.com/herlanai/omnix"
	"github.com/herlanai/omnix/model"
)

const responseBatch = `{"id":"resp_1","status":"completed","output":[{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"opaque-atom"},{"type":"message","id":"msg_1","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"adding"}]},{"type":"function_call","status":"completed","id":"fc_1","call_id":"the-call","name":"add","arguments":"{\"a\":20,\"b\":22}"}],"usage":{"input_tokens":12,"output_tokens":8,"input_tokens_details":{"cached_tokens":4}}}`
const responseDone = `{"id":"resp_2","status":"completed","output":[{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"42"}]}],"usage":{"input_tokens":10,"output_tokens":3}}`

func TestResponsesReplayWithRestart(t *testing.T) {
	for _, plain := range []bool{false, true} {
		t.Run(fmt.Sprintf("json=%t", plain), func(t *testing.T) {
			var requests, calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("wire contract")
				}
				for _, match := range []string{`"type":"function"`, `"max_output_tokens":512`, `"strict":false`, `"store":false`, `"instructions"`} {
					if !bytes.Contains(raw, []byte(match)) {
						t.Errorf("missing %s", match)
					}
				}
				index := requests.Add(1)
				result := responseBatch
				if index > 1 {
					result = responseDone
					for _, match := range []string{`"encrypted_content":"opaque-atom"`, `"type":"function_call_output"`, `"phase":"commentary"`, `"output":"42"`} {
						if !bytes.Contains(raw, []byte(match)) {
							t.Errorf("lost %s", match)
						}
					}
					if bytes.Count(raw, []byte(`"call_id":"the-call"`)) != 2 {
						t.Error("incorrect replay")
					}
				}
				if plain {
					fmt.Fprint(w, result)
					return
				}
				if index == 1 {
					fmt.Fprint(w, "data: {\"type\":\"response.function_call_arguments.delta\",\"delta\":\"partial\"}\n\n")
				} else {
					fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"42\"}\n\n")
				}
				fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":%s}\n\n", result)
			}))
			defer server.Close()
			var events strings.Builder
			cfg := x.Config{Model: model.Responses(model.Config{Model: "fixture", APIKey: "test", BaseURL: server.URL + "/v1", JSON: plain}), Tools: []x.Tool{calculator(&calls)}, Limits: x.Limits{OutputTokens: 512}, Store: x.FileStore(filepath.Join(t.TempDir(), "state.json")), Observe: func(e x.Event) { events.WriteString(e.Text) }}
			a, err := x.New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = a.Do(t.Context(), x.Task{Prompt: "sum", Require: []string{"add"}, Review: []string{"add"}}); !errors.Is(err, x.ErrReview) || calls.Load() != 0 {
				t.Fatal(err)
			}
			b, err := x.New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			items, err := b.Reviews(t.Context())
			if err != nil || len(items) != 1 {
				t.Fatal(err)
			}
			if err = b.Decide(t.Context(), items[0].Ticket, true); err != nil {
				t.Fatal(err)
			}
			result, err := b.Resume(t.Context())
			if err != nil || calls.Load() != 1 || result.Answer != "42" || result.Usage != (x.Usage{Input: 22, Output: 11, Cached: 4}) {
				t.Fatal(result, err)
			}
			if strings.Contains(events.String(), "opaque-atom") || !strings.HasSuffix(events.String(), "42") {
				t.Fatal(events.String())
			}
			encoded, _ := json.Marshal(result)
			if bytes.Contains(encoded, []byte("opaque")) {
				t.Fatal("context leaked")
			}
		})
	}
}

func TestResponsesNeverCommitPartialStream(t *testing.T) {
	for _, event := range []string{"", `{"type":"response.failed"}`, `{"type":"response.incomplete"}`, `{"type":"error"}`, `{"type":"response.completed","response":{"status":"incomplete"}}`, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","status":"in_progress","call_id":"a","name":"add","arguments":"{\"a\":1,\"b\":1}"}]}}`} {
		var effect atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\",\"call_id\":\"a\",\"name\":\"add\",\"arguments\":\"{}\"}}\n\n")
			if event != "" {
				fmt.Fprint(w, "data: "+event+"\n\n")
			}
		}))
		_, err := x.Run(t.Context(), model.Responses(model.Config{BaseURL: s.URL, Model: "fixture"}), "sum", calculator(&effect))
		s.Close()
		if err == nil || effect.Load() != 0 {
			t.Fatal(event, err)
		}
	}
}
