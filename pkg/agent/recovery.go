package agent

import (
	"context"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

// isolatedAttempts refreshes only mutable adapters' retries. Do not pull new
// events into the admitted step or let edits leak across attempts.
type isolatedAttempts struct {
	llm.LLMAdapter
	agent  *Agent
	search *tools.Tool
	used   bool
}

func (a *isolatedAttempts) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	if a.used {
		schemas, err := a.agent.requestSchemas(ctx, false, a.search)
		if err != nil {
			return llm.Usage{}, err
		}
		req.Tools = schemas
		req.Messages = a.agent.history.snapshot(false)
	}
	a.used = true
	return a.LLMAdapter.Chat(ctx, req, emit)
}

// chat keeps recovery inside one admitted step. Never replay the pre-step
// hook, a tool, or a stream that already delivered any output to the caller.
func (a *Agent) chat(ctx context.Context, adapter llm.LLMAdapter, req llm.ChatRequest, search *tools.Tool, emit func(llm.StreamChunk)) (llm.Usage, error) {
	first := adapter
	attempt := 1
	if cfg := a.options.Retry; cfg != nil {
		if ro, ok := adapter.(llm.ReadOnlyAdapter); !ok || !ro.ReadOnlyRequests() {
			first = &isolatedAttempts{LLMAdapter: adapter, agent: a, search: search}
		}
		first = llm.NewRetryMiddleware(first, *cfg, func(d session.LLMRetryData) {
			attempt++
			_, _ = a.log.Append(d)
		})
	}
	if !a.options.RecoverContextOverflow {
		return first.Chat(ctx, req, emit)
	}

	emitted := false
	usage, err := first.Chat(ctx, req, func(chunk llm.StreamChunk) {
		emitted = true
		emit(chunk)
	})
	if err == nil || emitted || ctx.Err() != nil || llm.ClassifyLlmError(err).Kind != llm.FailContextOverflow {
		return usage, err
	}

	// Use a fresh snapshot even if a legacy adapter modified its arguments.
	compacted := a.compact(ctx, true)
	if ctx.Err() != nil {
		return usage, ctx.Err()
	}
	req.Messages = a.history.read(a.log, false)
	if !compacted && !shrinkToolResults(req.Messages) {
		return usage, err
	}
	schemas, schemaErr := a.requestSchemas(ctx, false, search)
	if schemaErr != nil {
		return usage, schemaErr
	}
	if ctx.Err() != nil {
		return usage, ctx.Err()
	}
	req.Tools = schemas
	_, _ = a.log.Append(session.LLMRetryData{Attempt: attempt, Error: err.Error()})
	// Exactly one corrective attempt, independent of the backoff budget.
	return adapter.Chat(ctx, req, emit)
}

// A long tool loop may contain only one user instruction, making the entire
// exchange ineligible for summary. Shorten results on the retry copy only,
// keeping both ends and every tool ID, argument and error flag intact.
func shrinkToolResults(messages []llm.Message) bool {
	const maxRunes = 1024
	changed := false
	for _, m := range messages {
		for _, b := range m.Content {
			if r := b.ToolResult; r != nil {
				short := preview(r.Content, maxRunes)
				if short != r.Content {
					r.Content = short
					changed = true
				}
			}
		}
	}
	return changed
}
