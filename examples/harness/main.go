// Run with go run ./examples/harness. Both providers are offline.
package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/compaction"
	"github.com/herlanai/omnix/pkg/harness"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

type planner struct{ attempts int }

func (*planner) Name() string { return "planner" }
func (p *planner) Chat(_ context.Context, _ llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
	p.attempts++
	if p.attempts == 1 {
		return llm.Usage{}, &llm.LlmFailure{Kind: llm.FailRateLimit, Message: "simulated rate limit"}
	}
	for _, key := range []string{"build", "tests"} {
		cb(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: key, Name: "status", Input: map[string]any{"key": key}}})
	}
	return llm.Usage{}, nil
}

type reporter struct{}

func (reporter) Name() string { return "reporter" }
func (reporter) Chat(_ context.Context, r llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
	var facts []string
	var passed int
	for _, m := range r.Messages {
		for _, block := range m.Content {
			if result := block.ToolResult; result != nil {
				if result.IsError {
					return llm.Usage{}, fmt.Errorf("status lookup failed: %s", result.Content)
				}
				facts = append(facts, result.ToolUseID+" "+result.Content)
				if result.Content == "passed" {
					passed++
				}
			}
		}
	}
	answer := strings.Join(facts, ", ")
	// A follow-up ends in a user question. Count the previous tool results
	// from the request history without running status again.
	if last := r.Messages[len(r.Messages)-1].Content; last[0].Kind == llm.BlockText {
		answer = fmt.Sprintf("%d of %d checks passed", passed, len(facts))
	}
	cb(llm.StreamChunk{Kind: llm.ChunkText, Text: answer})
	return llm.Usage{}, nil
}

func main() {
	id := brand.NewSessionID("demo")
	history := session.NewSessionLog(id)
	statuses := map[string]string{"build": "passed", "tests": "passed"}
	pipeline := tools.NewPipeline().WithTool(&tools.Tool{
		Name: "status", Description: "Read a build or test status", ParallelSafe: true,
		Schema: &tools.JsonSchemaNode{Type: tools.TypeObject, Required: []string{"key"}, Properties: map[string]*tools.JsonSchemaNode{"key": {Type: tools.TypeString}}},
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			key, _ := input["key"].(string)
			value, ok := statuses[key]
			if !ok {
				return nil, fmt.Errorf("unknown check %q", key)
			}
			return value, ctx.Err()
		},
	})
	retry := llm.DefaultRetryConfig()
	a := agent.NewAgent(id, history, nil, pipeline, &planner{}, agent.AgentOptions{
		Model: "plan", Retry: &retry, DefaultTimeout: 5 * time.Second, MaxSteps: 4,
		MaxParallelToolCalls: 2, MaxToolCallsPerStep: 4, MaxToolResultRunes: 1024,
	})
	defer a.Dispose()
	a.RegisterProvider("report", reporter{})
	a.SetCompactor(compaction.New(compaction.Config{MaxTokens: 16000}, nil))
	a.SetPreStep(func(_ context.Context, _ uint64, step uint64, input []agent.UserMessage) (agent.PreStepDecision, error) {
		// The current step's provider is already captured. Switch for the next step.
		if step == 1 {
			a.SelectModel(&agent.ModelSelection{Provider: "report", Model: "report"})
		}
		return agent.EnterPreStep(input...), nil
	})
	h := harness.New(a)
	for _, prompt := range []string{"Check the build and tests.", "How many of those checks passed?"} {
		result, err := h.Run(context.Background(), prompt)
		if err != nil {
			log.Fatal(err)
		}
		for _, ev := range result.Events {
			if request, ok := ev.Data.(session.AgentRequestData); ok {
				fmt.Println("provider", request.Provider)
			}
		}
		fmt.Println(result.Answer)
		fmt.Printf("turn %d %s · steps %d · tool calls %d · retries %d\n", result.Turn, result.Reason, result.Steps, result.ToolCalls, result.Retries)
	}
}
