package provider_deepseek

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/llm"
)

func TestStreamingToolArgumentsAreAssembledByIndex(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"lookup","arguments":"{\"q\":"}},{"index":1,"id":"b","function":{"name":"lookup","arguments":"{\"q\":\"two\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"one\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: {"usage":{"prompt_tokens":7,"completion_tokens":3}}`,
		`data: [DONE]`,
		"",
	}, "\n")
	var chunks []llm.StreamChunk
	usage, err := (&DeepSeek{}).readSSE(context.Background(), strings.NewReader(stream), func(c llm.StreamChunk) { chunks = append(chunks, c) })
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 3 || chunks[2].Kind != llm.ChunkDone {
		t.Fatalf("chunks=%+v", chunks)
	}
	if chunks[0].ToolCall.ID != "a" || chunks[0].ToolCall.Input["q"] != "one" || chunks[1].ToolCall.ID != "b" || chunks[1].ToolCall.Input["q"] != "two" {
		t.Fatalf("calls=%+v %+v", chunks[0].ToolCall, chunks[1].ToolCall)
	}
	if usage.PromptTokens != 7 {
		t.Fatalf("usage=%+v", usage)
	}
}

func TestMalformedArgumentsNeverDispatch(t *testing.T) {
	for _, args := range []string{``, `{`, `null`, `[]`} {
		t.Run(args, func(t *testing.T) {
			stream := fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"a\",\"function\":{\"name\":\"lookup\",\"arguments\":%q}}]}}]}\ndata: [DONE]\n", args)
			emitted := 0
			_, err := (&DeepSeek{}).readSSE(context.Background(), strings.NewReader(stream), func(llm.StreamChunk) { emitted++ })
			if err == nil || emitted != 0 {
				t.Fatalf("error=%v emitted=%d", err, emitted)
			}
		})
	}
}

func TestStreamMustCommitEntireBatch(t *testing.T) {
	const first = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"write_file","arguments":"{\"path\":\"a.txt\",\"content\":\"ok\"}"}}]}}]}` + "\n"
	const done = "data: [DONE]\n"
	finish := func(reason string) string {
		return fmt.Sprintf("data: {\"choices\":[{\"finish_reason\":%q}]}\n", reason)
	}
	withNext := func(call string) string {
		return first + `data: {"choices":[{"delta":{"tool_calls":[` + call + `]}}]}` + "\n" + done
	}
	cases := []struct {
		name   string
		stream string
		kind   llm.LlmFailureKind
	}{
		{"early EOF", first, llm.FailOverload},
		{"filtered", first + finish("content_filter") + done, llm.FailResponseRefusal},
		{"resource exhaustion", first + finish("insufficient_system_resource") + done, llm.FailOverload},
		{"output truncated", first + finish("length") + done, "unknown"},
		{"context overflow", first + `data: {"error":{"code":"context_length_exceeded"}}` + "\n" + done, llm.FailContextOverflow},
		{"error string", first + `data: {"error":"Rate limit reached"}` + "\n" + done, llm.FailRateLimit},
		{"malformed frame", first + "data: null\n" + done, "unknown"},
		{"multiple choices", first + `data: {"choices":[{},{}]}` + "\n" + done, "unknown"},
		{"invalid UTF-8", first + "data: {\"choices\":[{\"delta\":{\"content\":\"\xff\"}}]}\n" + done, "unknown"},
		{"conflicting ID", withNext(`{"index":0,"id":"b"}`), "unknown"},
		{"duplicate ID", withNext(`{"index":1,"id":"a","function":{"name":"list_files","arguments":"{}"}}`), "unknown"},
		{"missing ID", withNext(`{"index":1,"function":{"name":"list_files","arguments":"{}"}}`), "unknown"},
		{"missing arguments", withNext(`{"index":1,"id":"b","function":{"name":"list_files"}}`), "unknown"},
		{"index gap", withNext(`{"index":2,"id":"b","function":{"name":"list_files","arguments":"{}"}}`), "unknown"},
		{"later tool", first + finish("tool_calls") + first + done, "unknown"},
		{"missing batch", finish("tool_calls") + done, "unknown"},
		{"empty completion", finish("stop") + done, llm.FailEmptyResponse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (&DeepSeek{}).readSSE(t.Context(), strings.NewReader(tc.stream), func(c llm.StreamChunk) {
				t.Errorf("unexpected output on failed stream: %+v", c)
			})
			if err == nil || llm.ClassifyLlmError(err).Kind != tc.kind {
				t.Fatalf("got %v, want %s", err, tc.kind)
			}
		})
	}
}

func TestTruncatedStreamRetainsTextWithoutDone(t *testing.T) {
	const stream = `data: {"choices":[{"delta":{"content":"partial"}}]}`
	var chunks []llm.StreamChunk
	_, err := (&DeepSeek{}).readSSE(t.Context(), strings.NewReader(stream), func(c llm.StreamChunk) {
		chunks = append(chunks, c)
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(chunks) != 1 || chunks[0].Text != "partial" {
		t.Fatalf("err=%v chunks=%+v", err, chunks)
	}
}

func TestLengthDistinguishesPartialToolCalls(t *testing.T) {
	for _, tool := range []bool{false, true} {
		delta := `{"content":"partial"}`
		if tool {
			delta = `{"content":"partial","tool_calls":[{"index":0,"id":"a","function":{"name":"write","arguments":"{"}}]}`
		}
		stream := fmt.Sprintf(`data: {"choices":[{"delta":%s,"finish_reason":"length"}],"usage":{"completion_tokens":9123}}`+"\n", delta)
		usage, err := (&DeepSeek{}).readSSE(t.Context(), strings.NewReader(stream), func(c llm.StreamChunk) {
			if c.Kind != llm.ChunkText {
				t.Fatal(c.Kind)
			}
		})
		var truncated *OutputTruncatedError
		if !errors.As(err, &truncated) || truncated.HasToolCalls != tool || usage.CompletionTokens != 9123 {
			t.Fatal(usage, err)
		}
	}
}
