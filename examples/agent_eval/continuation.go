package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/model3d"
	"github.com/herlanai/omnix/pkg/tools"
)

// The browser may submit text but cannot provide historical tool results.
// Retain just the most recent successful clock or geometry operation, never
// model drafts, reasoning, credentials, rendered artifacts or chat transcripts.
type continuationCache struct {
	mu      sync.Mutex
	entries map[string]continuation
}

type continuation struct {
	fingerprint         [32]byte
	name, input, output string
	expires             time.Time
	age                 int // complete text-only exchanges since this tool was used
}

func (r chatRequest) fingerprint(key string, messages []chatMessage) [32]byte {
	// Match the browser's sliding window of at most 50 exchanges.
	raw, _ := json.Marshal([]any{key, r.Model, r.Instructions, r.Model3D, messages[max(0, len(messages)-100):]})
	return sha256.Sum256(raw)
}

func (c *continuationCache) resume(r chatRequest, key string) continuation {
	if c == nil || r.Previous == "" || len(r.Messages) < 3 {
		return continuation{}
	}
	c.mu.Lock()
	prev, ok := c.entries[r.Previous]
	c.mu.Unlock()
	if !ok || !time.Now().Before(prev.expires) || prev.fingerprint != r.fingerprint(key, r.Messages[:len(r.Messages)-1]) {
		return continuation{}
	}
	return prev
}

func (c *continuationCache) remember(r chatRequest, key, answer string, prev continuation, calls []toolCall) string {
	if c == nil || strings.TrimSpace(answer) == "" {
		return ""
	}
	now := time.Now()
	prev.age++
	allowed := tools.CurrentTimeName
	if r.Model3D {
		allowed = model3d.ToolName
	}
	for i := len(calls) - 1; i >= 0; i-- {
		call := calls[i]
		if call.Failed || call.Name != allowed {
			continue
		}
		input, err := json.Marshal(call.Input)
		if err != nil || len(input)+len(call.Output) > 132<<10 || (key != "" && (strings.Contains(string(input), key) || strings.Contains(call.Output, key))) {
			return ""
		}
		prev = continuation{name: call.Name, input: string(input), output: call.Output, expires: now.Add(30 * time.Minute)}
		break
	}
	if prev.name == "" || prev.age >= 50 || !now.Before(prev.expires) {
		return ""
	}
	prev.fingerprint = r.fingerprint(key, append(slices.Clip(r.Messages), chatMessage{"assistant", answer}))
	token := rand.Text()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]continuation)
	}
	var first string
	for k, v := range c.entries {
		if !now.Before(v.expires) {
			delete(c.entries, k)
		} else if first == "" || v.expires.Before(c.entries[first].expires) {
			first = k
		}
	}
	if len(c.entries) >= 64 {
		delete(c.entries, first)
	}
	c.entries[token] = prev
	return token
}

// Restore a paired call and result immediately before its public answer,
// only in the provider request. Do not execute it, report it in this turn's
// trace or let it satisfy the requirement to build a new revision.
func (p continuation) restore(messages []llm.Message, history int) []llm.Message {
	index := history - 1 - 2*p.age
	if p.name == "" || index < 1 || index >= len(messages) || messages[index].Role != llm.RoleAssistant || messages[index-1].Role != llm.RoleUser {
		return messages
	}
	var input map[string]any
	if json.Unmarshal([]byte(p.input), &input) != nil {
		return messages
	}
	const id = "omnix_history_0"
	call := llm.ToolUse(&llm.ToolCall{ID: id, Name: p.name, Input: input})
	result := llm.ToolResult(&llm.ToolResultContent{ToolUseID: id, Content: p.output})
	return slices.Concat(messages[:index], []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{call}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{result}},
	}, messages[index:])
}
