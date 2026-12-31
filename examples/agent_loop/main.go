// Run go run ./examples/agent_loop -timezone Asia/Shanghai to see a clock
// lookup and a follow-up using that reading. Add -single for an event trace.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/harness"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/sysprompt"
	"github.com/herlanai/omnix/pkg/tools"
)

type scriptedLLM struct{ timezone string }

const (
	currentQuestion = "现在几点？"
	nextQuestion    = "从刚才的时间算起，90 分钟后是几点？"
	clockCall       = "call-1"
)

func (scriptedLLM) Name() string { return "scripted-demo" }

func (d scriptedLLM) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	if err := ctx.Err(); err != nil {
		return llm.Usage{}, err
	}
	if len(req.Messages) == 0 || len(req.Messages[len(req.Messages)-1].Content) == 0 {
		return llm.Usage{}, fmt.Errorf("clock: missing message")
	}
	last := req.Messages[len(req.Messages)-1].Content[0]
	if last.Text == currentQuestion {
		input := map[string]any{}
		if d.timezone != "" {
			input["timezone"] = d.timezone
		}
		emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{
			ID: clockCall, Name: tools.CurrentTimeName, Input: input,
		}})
	} else {
		// The adapter has no mutable state. For the follow-up it must find
		// the actual tool result in the request's earlier turn.
		now, err := clockReading(req.Messages)
		if err != nil {
			return llm.Usage{}, err
		}
		prefix := "当前时间为"
		if last.Text == nextQuestion {
			now = now.Add(90 * time.Minute)
			prefix = "90 分钟后是"
		}
		zone := now.Location().String()
		if zone == "Local" {
			zone = "本地"
		}
		if zone != "UTC" {
			zone += "，UTC" + now.Format("-07:00")
		}
		weekday := [...]string{"日", "一", "二", "三", "四", "五", "六"}
		answer := fmt.Sprintf("%s %s，星期%s（%s）。", prefix, now.Format(time.DateTime), weekday[now.Weekday()], zone)
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: answer})
	}
	emit(llm.StreamChunk{Kind: llm.ChunkDone})
	return llm.Usage{}, nil
}

func clockReading(messages []llm.Message) (time.Time, error) {
	declared := false
	for _, msg := range messages {
		for _, block := range msg.Content {
			if call := block.ToolCall; msg.Role == llm.RoleAssistant && block.Kind == llm.BlockToolUse && call != nil && call.ID == clockCall {
				declared = call.Name == tools.CurrentTimeName
			}
			r := block.ToolResult
			if !declared || block.Kind != llm.BlockToolResult || r == nil || r.ToolUseID != clockCall {
				continue
			}
			if r.IsError {
				return time.Time{}, fmt.Errorf("clock: %s", r.Content)
			}
			var reading tools.CurrentTime
			if err := json.Unmarshal([]byte(r.Content), &reading); err != nil {
				return time.Time{}, err
			}
			// Retain the IANA location so duration arithmetic crosses DST
			// boundaries correctly even when the offset changes mid-turn.
			loc, err := time.LoadLocation(reading.TimeZone)
			if err != nil {
				return time.Time{}, err
			}
			instant, err := time.Parse(time.RFC3339, reading.DateTime)
			if err != nil {
				return time.Time{}, err
			}
			return instant.In(loc), nil
		}
	}
	return time.Time{}, fmt.Errorf("clock: no reading in the conversation")
}

func main() {
	zone := flag.String("timezone", "", "IANA time zone, e.g. Asia/Shanghai (defaults to local time)")
	single := flag.Bool("single", false, "show the first turn and its event trace only")
	flag.Parse()
	if err := run(context.Background(), *zone, *single, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, zone string, single bool, out io.Writer) error {
	id := brand.NewSessionID("agent-loop-demo")
	sl := session.NewSessionLog(id)
	sys := sysprompt.New()
	sys.Register("persona", sysprompt.SectionOrderPersona, "你是一个使用 omnix 的演示 Agent。")

	// The pipeline provides both the model schema and the implementation.
	p := tools.NewPipeline().WithTool(tools.NewCurrentTimeTool())
	a := agent.NewAgent(id, sl, sys, p, scriptedLLM{timezone: zone}, agent.AgentOptions{
		MaxSteps: 2, MaxHistoryTurns: 1, MaxToolCallsPerTurn: 1, DefaultTimeout: 5 * time.Second,
	})
	defer a.Dispose()
	chat := harness.New(a)
	for _, question := range []string{currentQuestion, nextQuestion} {
		result, err := chat.Run(ctx, question)
		if err != nil {
			return err
		}
		if single {
			for _, ev := range result.Events {
				fmt.Fprintf(out, "  #%d %s\n", ev.Seq, ev.Type)
			}
			fmt.Fprintln(out, result.Answer)
			return nil
		}
		fmt.Fprintf(out, "你> %s\nOmniX> %s\n本轮模型请求 %d 次，工具调用 %d 次。\n", question, result.Answer, result.Steps, result.ToolCalls)
	}
	return nil
}
