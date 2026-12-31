package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/tools"
)

type clockChat struct {
	calls  int
	answer string
}

func (*clockChat) Name() string { return "offline" }

func (c *clockChat) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	c.calls++
	if _, ok := ctx.Deadline(); !ok || req.Model != "demo" || req.MaxTokens != 512 || req.Temperature != 0.7 ||
		len(req.Tools) != 1 || req.Tools[0].Name != tools.CurrentTimeName {
		return llm.Usage{}, fmt.Errorf("unexpected chat options or clock tool: %+v", req)
	}
	m := req.Messages
	switch c.calls {
	case 1:
		want := []llm.Message{llm.NewUserMessage("你好"), llm.NewAssistantText("你好！"),
			llm.NewUserMessage("请介绍自己"), llm.NewAssistantText("我是助手"), llm.NewUserMessage("UTC 现在几点？")}
		if !reflect.DeepEqual(m, want) {
			return llm.Usage{}, fmt.Errorf("missing conversation: %+v", m)
		}
		emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{
			Name: tools.CurrentTimeName, ID: "clock", Input: map[string]any{"timezone": "UTC"},
		}})
	case 2:
		result := m[len(m)-1].Content[0].ToolResult
		var reading tools.CurrentTime
		if result == nil || result.IsError || result.ToolUseID != "clock" ||
			json.Unmarshal([]byte(result.Content), &reading) != nil || reading.TimeZone != "UTC" || reading.DateTime == "" {
			return llm.Usage{}, fmt.Errorf("bad clock response: %+v", result)
		}
		c.answer = reading.DateTime
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: c.answer})
	case 3:
		if len(m) != 9 || m[5].Content[0].ToolCall == nil || m[6].Content[0].ToolResult == nil ||
			m[7].Content[0].Text != c.answer || m[8].Content[0].Text != "刚才用了哪个时区？" {
			return llm.Usage{}, fmt.Errorf("missing tool history: %+v", m)
		}
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "UTC"})
	default:
		return llm.Usage{}, fmt.Errorf("unexpected request %d", c.calls)
	}
	return llm.Usage{PromptTokens: 20, CompletionTokens: 4}, nil
}

func TestContinueChatWithClock(t *testing.T) {
	seed := llm.ChatRequest{Model: "demo", Temperature: 0.7, MaxTokens: 512, Messages: []llm.Message{
		llm.NewUserMessage("你好"), llm.NewAssistantText("你好！"),
		llm.NewUserMessage("请介绍自己"), llm.NewAssistantText("我是助手"),
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	adapter := &clockChat{}
	var out strings.Builder
	input := strings.NewReader("UTC 现在几点？\n刚才用了哪个时区？\nexit\n")
	if err := continueChat(ctx, adapter, seed, input, &out); err != nil {
		t.Fatal(err)
	}
	if adapter.calls != 3 || !strings.Contains(out.String(), adapter.answer) || !strings.Contains(out.String(), "UTC") {
		t.Fatalf("calls=%d output=%q", adapter.calls, out.String())
	}
	for _, want := range []string{"工具调用 1 次，输入 40 tokens，输出 8 tokens", "工具调用 0 次，输入 20 tokens，输出 4 tokens"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing turn totals %q in %q", want, out.String())
		}
	}
}
