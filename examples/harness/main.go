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
	for _, m := range r.Messages {
		for _, block := range m.Content {
			if result := block.ToolResult; result != nil {
				if result.IsError {
					return llm.Usage{}, fmt.Errorf("status lookup failed: %s", result.Content)
				}
				facts = append(facts, result.ToolUseID+" "+result.Content)
			}
		}
	}
	cb(llm.StreamChunk{Kind: llm.ChunkText, Text: strings.Join(facts, ", ")})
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
	if err := a.Run("Check the build and tests."); err != nil {
		log.Fatal(err)
	}
	if err := a.WhenIdle(context.Background()); err != nil {
		log.Fatal(err)
	}
	for _, ev := range history.Events() {
		switch d := ev.Data.(type) {
		case session.AgentRequestData:
			fmt.Println("provider", d.Provider)
		case session.LLMRetryData:
			fmt.Println("retry", d.Attempt)
		case session.AssistantMessageData:
			if d.Content != "" {
				fmt.Println(d.Content)
			}
		case session.AgentErrorData:
			log.Fatal(d.Message)
		case session.TurnEndData:
			fmt.Println("turn", d.Reason)
		}
	}
}
