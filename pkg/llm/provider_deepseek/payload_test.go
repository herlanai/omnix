package provider_deepseek

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/herlanai/omnix/pkg/llm"
)

func TestPayloadToolRoundTrip(t *testing.T) {
	d := &DeepSeek{}
	p := d.buildPayload(llm.ChatRequest{Messages: []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.Reasoning("reason"), llm.Text("checking"), llm.ToolUse(&llm.ToolCall{ID: "a", Name: "lookup", Input: map[string]any{"q": "x"}}), llm.ToolUse(&llm.ToolCall{ID: "b", Name: "lookup", Input: map[string]any{}})}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResult(&llm.ToolResultContent{ToolUseID: "a", Content: "first"}), llm.ToolResult(&llm.ToolResultContent{ToolUseID: "b", Content: "second"})}},
	}})
	if len(p.Messages) != 3 {
		t.Fatalf("messages=%+v", p.Messages)
	}
	m := p.Messages[0]
	if len(m.ToolCalls) != 2 || m.ReasoningContent != "reason" || m.Content != "checking" {
		t.Fatalf("assistant=%+v", m)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(m.ToolCalls[0].Function.Arguments), &args); err != nil || args["q"] != "x" {
		t.Fatalf("arguments=%v err=%v", args, err)
	}
	for i, id := range []string{"a", "b"} {
		if m := p.Messages[i+1]; m.Role != "tool" || m.ToolCallID != id {
			t.Fatalf("result=%+v", m)
		}
	}
}

func TestPayloadImageOnlyOnExplicitToolResult(t *testing.T) {
	const imageURL = "data:image/jpeg;base64,/9j/2Q=="
	payload := (&DeepSeek{}).buildPayload(llm.ChatRequest{Messages: []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			llm.ToolUse(&llm.ToolCall{ID: "screen", Name: "computer_use"}),
		}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			llm.Text("before"),
			llm.ToolResult(&llm.ToolResultContent{ToolUseID: "plain", Content: "plain"}),
			llm.ToolResult(&llm.ToolResultContent{
				ToolUseID: "screen", Content: "visible controls",
				Image: &llm.ImageContent{URL: imageURL, Attachment: "private"},
			}),
			llm.ToolResult(&llm.ToolResultContent{ToolUseID: "local", Content: "local only", Image: &llm.ImageContent{Attachment: "private"}}),
			llm.Text("after"),
		}},
	}})
	data, err := json.Marshal(payload.Messages)
	if err != nil {
		t.Fatal(err)
	}
	var messages []struct {
		Role       string
		ToolCallID string `json:"tool_call_id"`
		Content    any
	}
	if err := json.Unmarshal(data, &messages); err != nil {
		t.Fatal(err)
	}
	if len(messages) != 6 || messages[0].Content != "" || messages[1].Content != "before" ||
		messages[2].Content != "plain" || messages[4].Content != "local only" || messages[5].Content != "after" {
		t.Fatalf("unexpected text encoding: %s", data)
	}
	want := []any{
		map[string]any{"type": "text", "text": "visible controls"},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": imageURL}},
	}
	if msg := messages[3]; msg.Role != "tool" || msg.ToolCallID != "screen" || !reflect.DeepEqual(msg.Content, want) {
		t.Fatalf("unexpected screenshot encoding: %s", data)
	}
}
