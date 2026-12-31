package main

import (
	"context"
	"fmt"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

// Each trial owns its fixture, working directory and session. Expected answers
// and offline replies never go in live model requests.
type scenario struct {
	ID, Category, Title, Hint string
	Smoke                     bool
	Prompts                   []string
	Setup                     func(dir string) (fixture, error)
	Script                    []reply
	Judge                     func(observation) []check
}

type fixture struct {
	DeferredTools []string
	Pipeline      *tools.Pipeline
	System        string
	Close         func()
	// Run overrides the normal one-agent loop for scheduler tasks.
	Run func(ctx context.Context, adapter llm.LLMAdapter, model string, prompts []string) (observation, error)
}

type observation struct {
	Dir     string
	Answers []string
	Calls   []toolCall
}

type toolCall struct {
	Name       string
	Input      map[string]any
	Output     string
	Failed     bool
	Turn, Step int
}

type check struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail,omitempty"`
}

func expect(name string, ok bool, detail string) check { return check{name, ok, detail} }
func (o observation) Answer() string {
	if len(o.Answers) == 0 {
		return ""
	}
	return o.Answers[len(o.Answers)-1]
}
func (o observation) Used(name string) bool {
	for _, c := range o.Calls {
		if c.Name == name && !c.Failed {
			return true
		}
	}
	return false
}

// Scripts drive the actual tool pipeline during offline self-tests.
type reply func(llm.ChatRequest) []llm.StreamChunk

func say(text string) reply {
	return func(llm.ChatRequest) []llm.StreamChunk { return []llm.StreamChunk{{Kind: llm.ChunkText, Text: text}} }
}
func call(name string, args map[string]any) llm.ToolCall {
	return llm.ToolCall{Name: name, Input: args}
}
func calls(batch ...llm.ToolCall) reply {
	return func(req llm.ChatRequest) []llm.StreamChunk {
		var chunks []llm.StreamChunk
		for i, c := range batch {
			c.ID = fmt.Sprintf("demo-%d-%d", len(req.Messages), i)
			chunks = append(chunks, llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &c})
		}
		return chunks
	}
}

// Follow the durable events rather than trusting a model's description of calls.
func (o *observation) AddLog(log *session.SessionLog) {
	if log == nil {
		return
	}
	o.addEvents(log.Events())
}
