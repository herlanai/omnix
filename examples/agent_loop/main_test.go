package main

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/tools"
)

func TestConversationReusesToolResult(t *testing.T) {
	var out strings.Builder
	if err := run(t.Context(), "UTC", false, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	times := regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}`).FindAllString(text, -1)
	if len(times) != 2 || !strings.Contains(text, "工具调用 1 次") || !strings.Contains(text, "工具调用 0 次") {
		t.Fatal(text)
	}
	now, err := time.Parse(time.DateTime, times[0])
	if err != nil || now.Add(90*time.Minute).Format(time.DateTime) != times[1] {
		t.Fatal(text)
	}
}

func TestClockUsesDeclaredToolAndZoneAcrossDST(t *testing.T) {
	reading := `{"datetime":"2026-03-08T01:45:00-05:00","timezone":"America/New_York"}`
	req := llm.ChatRequest{Messages: []llm.Message{
		llm.NewUserMessage(currentQuestion),
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.ToolUse(&llm.ToolCall{Name: tools.CurrentTimeName, ID: clockCall})}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResult(&llm.ToolResultContent{ToolUseID: clockCall, Content: reading})}},
		llm.NewAssistantText("2020-01-01 00:00:00"),
		llm.NewUserMessage(nextQuestion),
	}}
	var answer strings.Builder
	_, err := (scriptedLLM{}).Chat(t.Context(), req, func(c llm.StreamChunk) {
		if c.ToolCall != nil {
			t.Fatal("follow-up called the clock again")
		}
		answer.WriteString(c.Text)
	})
	if err != nil || !strings.Contains(answer.String(), "2026-03-08 04:15:00") || !strings.Contains(answer.String(), "UTC-04:00") {
		t.Fatalf("%s, %v", answer.String(), err)
	}
	req.Messages[1].Content[0].ToolCall.Name = "other"
	if _, err := clockReading(req.Messages); err == nil {
		t.Fatal("accepted an unrelated tool result")
	}
}

func TestClockSingleTurnAndErrors(t *testing.T) {
	var out strings.Builder
	if err := run(t.Context(), "Asia/Kathmandu", true, &out); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, "tool/result") || !strings.Contains(text, "UTC+05:45") || strings.Contains(text, nextQuestion) {
		t.Fatal(text)
	}
	if err := run(t.Context(), "Invalid/Location", false, io.Discard); err == nil || !strings.Contains(err.Error(), "unknown timezone") {
		t.Fatalf("clock failure %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, "", false, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
