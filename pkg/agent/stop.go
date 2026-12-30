package agent

import (
	"context"
	"fmt"
	"strings"
)

// StopAttempt describes a proposed normal finish after a model step with no
// tool calls or waiting steering input. Continuations counts earlier vetoes
// in this turn. Answer is empty when the step produced no assistant text.
type StopAttempt struct {
	Turn, Step    uint64
	Answer        string
	Continuations int
}

// BeforeStopFunc accepts completion with ("", nil), requests another step
// with nonblank feedback, or interrupts the turn with an error. Feedback is
// delivered as a user-role message with source "before_stop". Only return
// trusted host instructions here. Tool output belongs in tool results.
type BeforeStopFunc func(context.Context, StopAttempt) (feedback string, err error)

type stopPolicy struct {
	check BeforeStopFunc
	limit int
}

// SetBeforeStop installs an optional completion check for subsequent turns.
// Each turn captures its own policy. A veto beyond maxContinuations interrupts
// the turn, including the first veto for a nonpositive limit. MaxSteps and
// the original turn deadline also apply. Pass nil to remove the policy.
func (a *Agent) SetBeforeStop(fn BeforeStopFunc, maxContinuations int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stop = stopPolicy{check: fn, limit: max(0, maxContinuations)}
}

func (p stopPolicy) review(ctx context.Context, attempt StopAttempt) (string, error) {
	if p.check == nil || ctx.Err() != nil {
		return "", ctx.Err()
	}
	feedback, err := p.check(ctx, attempt)
	if err != nil {
		return "", fmt.Errorf("agent: before stop: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	feedback = strings.TrimSpace(feedback)
	if feedback != "" && attempt.Continuations >= p.limit {
		return "", fmt.Errorf("agent: completion rejected after %d continuations: %s", p.limit, feedback)
	}
	return feedback, nil
}
