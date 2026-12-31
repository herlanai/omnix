// Package harness gives a configured OmniX agent a synchronous, multi-turn
// interface. The agent owns model routing, retries, tools, history and hooks.
package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
)

// Harness serializes requests to one agent. Always use the same Harness for a
// conversation. Do not submit other inputs directly to the agent while in use.
type Harness struct {
	agent *agent.Agent
	gate  chan struct{}
}

// New wraps an existing agent. The caller remains responsible for Dispose.
func New(a *agent.Agent) *Harness {
	return &Harness{agent: a, gate: make(chan struct{}, 1)}
}

// Result contains one zero-based turn. Answer is populated only for a
// successful final response. Events is a read-only diagnostic trace and can
// include drafts, tool arguments, errors and other sensitive information.
type Result struct {
	Answer                                  string
	Turn                                    uint64
	Reason                                  session.TurnEndReason
	Steps, ToolCalls, ToolFailures, Retries int
	Usage                                   llm.Usage
	Events                                  []session.SessionEvent
}

// TurnError describes a failed turn after submission. Use errors.Is to check
// cancellation or deadline expiry and inspect the Result for its trace.
type TurnError struct {
	Turn   uint64
	Reason session.TurnEndReason
	Err    error
}

func (e *TurnError) Error() string {
	return fmt.Sprintf("harness: turn %d (%s): %v", e.Turn, e.Reason, e.Err)
}

func (e *TurnError) Unwrap() error { return e.Err }

// Run waits for exclusive access, submits one prompt and returns after the
// driver settles. Canceling while queued submits nothing. Once admitted the
// context cancels the actual turn, and Run waits for ongoing tools to return
// before releasing the next caller. Tools and providers must honor context.
func (h *Harness) Run(ctx context.Context, prompt string) (Result, error) {
	if h == nil || h.agent == nil || h.agent.Log() == nil {
		return Result{}, errors.New("harness: an agent with a session log is required")
	}
	if strings.TrimSpace(prompt) == "" {
		return Result{}, errors.New("harness: prompt is empty")
	}
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case h.gate <- struct{}{}:
	}
	defer func() { <-h.gate }()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	log := h.agent.Log()
	if _, open := log.OpenTurn(); open {
		return Result{}, agent.ErrBusy
	}
	seq := log.LastSeq()
	if err := h.agent.RunContext(ctx, prompt); err != nil {
		return Result{}, err
	}
	// The request context is already bound to the driver. Waiting with the
	// same context here would release the gate before cancellation completed.
	if err := h.agent.WhenIdle(context.Background()); err != nil {
		return Result{}, err
	}
	return summarize(log.EventsAfter(seq))
}

func summarize(events []session.SessionEvent) (Result, error) {
	var r Result
	var answer, detail string
	start := -1
	for i, ev := range events {
		switch d := ev.Data.(type) {
		case session.TurnStartData:
			if start >= 0 {
				return Result{}, errors.New("harness: multiple turns, use one exclusive harness per agent")
			}
			start, r.Turn = i, d.Turn
		case session.StepStartData:
			r.Steps++
			// A rejected draft must never survive a later empty step.
			answer = ""
		case session.AssistantMessageData:
			if len(d.ToolCallIDs) == 0 {
				answer = d.Content
			}
		case session.ToolCallData:
			r.ToolCalls++
		case session.ToolResultData:
			if d.IsError {
				r.ToolFailures++
			}
		case session.ToolErrorData:
			r.ToolFailures++
		case session.LLMRetryData:
			r.Retries++
		case session.LLMDoneData:
			r.Usage.PromptTokens += d.PromptTokens
			r.Usage.CompletionTokens += d.CompletionTokens
			r.Usage.PromptCacheHitTokens += d.PromptCacheHitTokens
			r.Usage.PromptCacheMissTokens += d.PromptCacheMissTokens
		case session.AgentErrorData:
			detail = d.Message
		case session.TurnEndData:
			if start >= 0 && d.Turn == r.Turn {
				r.Events = events[start : i+1 : i+1]
				r.Reason = d.Reason
			}
		}
	}
	if r.Reason == "" {
		if detail == "" {
			detail = "missing turn end"
		}
		return r, fmt.Errorf("harness: %s", detail)
	}
	var err error
	switch r.Reason {
	case session.ReasonFinished, session.ReasonCompleted:
		if strings.TrimSpace(answer) != "" {
			r.Answer = answer
			return r, nil
		}
		err = errors.New("no final answer")
	case session.ReasonAborted:
		// The driver records the effective context error, including an
		// AgentOptions.DefaultTimeout that the caller's context cannot see.
		err = context.Canceled
		if detail == context.DeadlineExceeded.Error() {
			err = context.DeadlineExceeded
		}
	case session.ReasonBlocked:
		err = errors.New("step rejected by policy")
	default:
		if detail == "" {
			detail = "turn did not finish"
		}
		err = errors.New(detail)
	}
	return r, &TurnError{Turn: r.Turn, Reason: r.Reason, Err: err}
}
