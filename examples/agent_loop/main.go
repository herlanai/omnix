// Run go run ./examples/agent_loop -timezone Asia/Shanghai for a complete
// tool-call loop. The scripted model needs no API key and reads real results.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/sysprompt"
	"github.com/herlanai/omnix/pkg/tools"
)

type scriptedLLM struct{ timezone string }

func (scriptedLLM) Name() string { return "scripted-demo" }

func (d scriptedLLM) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	if err := ctx.Err(); err != nil {
		return llm.Usage{}, err
	}
	// Request a reading on the first step and use its value on the next.
	last := req.Messages[len(req.Messages)-1].Content[0]
	if last.ToolResult == nil {
		input := map[string]any{}
		if d.timezone != "" {
			input["timezone"] = d.timezone
		}
		emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{
			ID: "call-1", Name: tools.CurrentTimeName, Input: input,
		}})
	} else {
		if last.ToolResult.IsError {
			return llm.Usage{}, fmt.Errorf("clock: %s", last.ToolResult.Content)
		}
		var reading tools.CurrentTime
		if err := json.Unmarshal([]byte(last.ToolResult.Content), &reading); err != nil {
			return llm.Usage{}, err
		}
		now, err := time.Parse(time.RFC3339, reading.DateTime)
		if err != nil {
			return llm.Usage{}, err
		}
		zone := reading.TimeZone
		if zone == "Local" {
			zone = "本地"
		}
		if zone != "UTC" {
			zone += "，UTC" + reading.UTCOffset
		}
		weekday := [...]string{"日", "一", "二", "三", "四", "五", "六"}
		answer := fmt.Sprintf("当前时间为 %s，星期%s（%s）。", now.Format(time.DateTime), weekday[now.Weekday()], zone)
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: answer})
	}
	emit(llm.StreamChunk{Kind: llm.ChunkDone})
	return llm.Usage{}, nil
}

func main() {
	zone := flag.String("timezone", "", "IANA time zone, e.g. Asia/Shanghai (defaults to local time)")
	flag.Parse()
	if err := run(*zone); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(zone string) error {
	id := brand.NewSessionID("agent-loop-demo")
	sl := session.NewSessionLog(id)
	sys := sysprompt.New()
	sys.Register("persona", sysprompt.SectionOrderPersona, "你是一个使用 omnix 的演示 Agent。")

	// The pipeline provides both the model schema and the implementation.
	p := tools.NewPipeline().WithTool(tools.NewCurrentTimeTool())
	a := agent.NewAgent(id, sl, sys, p, scriptedLLM{timezone: zone}, agent.AgentOptions{MaxSteps: 2})
	defer a.Dispose()

	// Run is asynchronous. Use the same deadline for execution and waiting.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.SetRunContext(ctx, 0)
	if err := a.Run("现在几点？"); err != nil {
		return err
	}
	if err := a.WhenIdle(ctx); err != nil {
		return err
	}

	// Inspect the event sequence and print the model's final answer.
	for _, ev := range sl.Events() {
		fmt.Printf("  #%d %s\n", ev.Seq, ev.Type)
		switch data := ev.Data.(type) {
		case session.AssistantMessageData:
			if data.Content != "" {
				fmt.Println(data.Content)
			}
		case session.AgentErrorData:
			return fmt.Errorf("agent: %s", data.Message)
		case session.TurnEndData:
			if data.Reason != session.ReasonFinished {
				return fmt.Errorf("turn ended: %s", data.Reason)
			}
		}
	}
	return nil
}
