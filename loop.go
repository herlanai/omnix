package omnix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func (a *Agent) drive(parent context.Context) (res Result, err error) {
	w := a.state.Work
	ctx, cancel := context.WithTimeout(WithAllowedTools(parent, w.Task.Allow), a.cfg.Limits.Timeout)
	defer cancel()
	defer func() {
		if err != nil {
			res = w.Result.clone()
			res.Answer = ""
			a.event(Event{Kind: "interrupted", Step: res.Steps, Failed: true})
		}
	}()
	// Re-check the step policy on resume. Within a running step, the
	// original admission is stable across all serial and parallel groups.
	if w.InFlight > 0 {
		return Result{}, ErrUncertain
	}
	dispatchScope := ctx
	if len(w.Queue) > 0 {
		dispatchScope = a.stepScope(ctx, w.Result.Steps)
	}
	for {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if _, err := a.redirect(ctx, w); err != nil {
			return Result{}, err
		}
		if len(w.Queue) > 0 {
			if err := a.dispatch(dispatchScope, w); err != nil {
				return Result{}, err
			}
			continue
		}
		if err := a.budget(w); err != nil {
			return Result{}, err
		}
		scope := a.stepScope(ctx, w.Result.Steps+1)
		dispatchScope = scope
		req := a.request(scope, w)
		w.Result.Steps++
		a.event(Event{Kind: "step", Step: w.Result.Steps})
		msg, calls, err := a.chat(ctx, w, req)
		if err != nil {
			return Result{}, a.saveError(ctx, err)
		}
		if err = ctx.Err(); err != nil {
			return Result{}, a.saveError(ctx, err)
		}
		if a.overTokens(w) {
			return Result{}, a.saveError(ctx, fmt.Errorf("%w: tokens", ErrLimit))
		}
		w.Repairing = false
		if len(calls) > 0 {
			l := a.cfg.Limits
			if len(calls) > l.Batch || len(calls) > l.Calls-len(w.Result.Calls) {
				return Result{}, a.saveError(ctx, fmt.Errorf("%w: tool batch of %d", ErrLimit, len(calls)))
			}
			w.Messages = append(w.Messages, msg)
			w.Queue = calls
			w.Admitted = make([]string, 0, len(req.Tools))
			for _, s := range req.Tools {
				w.Admitted = append(w.Admitted, s.Name)
			}
			w.prepareReviews()
			if err := a.commit(ctx); err != nil {
				return Result{}, err
			}
			continue
		}
		if steered, err := a.redirect(ctx, w); err != nil {
			return Result{}, err
		} else if steered {
			continue
		}
		answer := msg.Text
		draft := w.Result.clone()
		draft.Answer = answer
		if reject := a.verify(ctx, w.Task, draft); reject != nil {
			if ctx.Err() != nil {
				return Result{}, a.saveError(ctx, ctx.Err())
			}
			if w.Result.Repairs >= a.cfg.Limits.Repairs {
				return Result{}, a.saveError(ctx, fmt.Errorf("%w: %v", ErrRejected, reject))
			}
			w.Result.Repairs++
			w.Repairing = true
			a.event(Event{Kind: "repair", Step: w.Result.Steps})
			if strings.TrimSpace(answer) != "" {
				w.Messages = append(w.Messages, msg)
			}
			w.Messages = append(w.Messages, Message{Role: "user", Text: "Completion check failed. Correct it before finishing: " + clip(reject.Error(), 2048)})
			if err := a.commit(ctx); err != nil {
				return Result{}, err
			}
			continue
		}
		if err := ctx.Err(); err != nil {
			return Result{}, a.saveError(ctx, err)
		}
		history := a.state.History
		if limit := a.cfg.Limits.HistoryTurns; len(history) >= limit {
			copy(history, history[len(history)-limit+1:])
			clear(history[limit-1:])
			history = history[:limit-1]
		}
		a.state.History = append(history, append(w.Messages, msg))
		a.state.Work = nil
		if err := a.commit(ctx); err != nil {
			return Result{}, err
		}
		a.event(Event{Kind: "done", Step: w.Result.Steps})
		return draft, nil
	}
}

func (a *Agent) stepScope(ctx context.Context, step int) context.Context {
	if a.cfg.AllowStep != nil {
		ctx = WithAllowedTools(ctx, a.cfg.AllowStep(step))
	}
	return ctx
}

func (a *Agent) overTokens(w *work) bool {
	u, n := w.Result.Usage, a.cfg.Limits.Tokens
	return n > 0 && (u.Input > n || u.Output > n-u.Input)
}

func (a *Agent) budget(w *work) error {
	if w.Result.Steps >= a.cfg.Limits.Steps {
		return fmt.Errorf("%w: steps", ErrLimit)
	}
	u, n := w.Result.Usage, a.cfg.Limits.Tokens
	if n > 0 && (u.Input >= n || u.Output >= n-u.Input) {
		return fmt.Errorf("%w: tokens", ErrLimit)
	}
	return nil
}

func (r Result) succeeded(name string) bool {
	return slices.ContainsFunc(r.Calls, func(c Receipt) bool { return c.Tool == name && c.Error == "" })
}
func (r Result) delivered(kind string) bool {
	return slices.ContainsFunc(r.Artifacts, func(f Artifact) bool { return f.Kind == kind })
}

func (a *Agent) verify(ctx context.Context, task Task, result Result) error {
	if strings.TrimSpace(result.Answer) == "" {
		return errors.New("an answer is required")
	}
	for _, name := range task.Require {
		if !result.succeeded(name) {
			return fmt.Errorf("a successful %s call is required", name)
		}
	}
	for _, kind := range task.Deliver {
		if !result.delivered(kind) {
			return fmt.Errorf("missing %s artifact; create it using the appropriate tool", kind)
		}
	}
	if a.cfg.Check != nil {
		return a.cfg.Check(ctx, result.clone())
	}
	return nil
}

func (a *Agent) request(ctx context.Context, w *work) Request {
	req := Request{System: a.cfg.System, Model: a.cfg.ModelName, MaxTokens: a.cfg.Limits.OutputTokens}
	req.Artifacts = w.Result.Artifacts
	var todo, missing []string
	for _, name := range w.Task.Require {
		if !w.Result.succeeded(name) {
			todo = append(todo, name)
		}
	}
	for _, kind := range w.Task.Deliver {
		if !w.Result.delivered(kind) {
			missing = append(missing, kind)
		}
	}
	if len(todo) > 0 {
		req.System += "\nCall these tools before answering: " + strings.Join(todo, ", ") + ". Use actual tool calls."
	}
	if len(missing) > 0 {
		req.System += "\nFiles still required: " + strings.Join(missing, ", ") + "."
	}
	if len(todo)+len(missing) == 0 && len(w.Task.Require)+len(w.Task.Deliver) > 0 {
		req.System += "\nRequired calls and files are complete. Do not repeat successful actions."
	}
	if len(w.Result.Calls) < a.cfg.Limits.Calls {
		// Put unmet requirements first without making a tool mandatory on
		// this particular step. Intermediate and repeat actions remain valid.
		for _, name := range todo {
			if t, ok := a.registry[name]; ok && allowed(ctx, name) && !slices.ContainsFunc(req.Tools, func(s Spec) bool { return s.Name == name }) {
				req.Tools = append(req.Tools, t.spec)
			}
		}
		if w.Repairing && w.Task.ForceOnRepair && len(todo) == 1 && len(req.Tools) == 1 &&
			!slices.ContainsFunc(w.Result.Calls, func(c Receipt) bool { return c.Tool == todo[0] }) {
			req.MustCall = true
			return req
		}
		for _, s := range a.schemas {
			if allowed(ctx, s.Name) && !slices.Contains(todo, s.Name) {
				req.Tools = append(req.Tools, s)
			}
		}
	}
	return req
}

// Build an owned message slice per attempt. A model may mutate its request,
// so retries always rebuild from immutable history and the current turn.
func (a *Agent) messages(w *work, reduced bool) ([]Message, bool) {
	hist := a.state.History
	limit := a.cfg.Limits.HistoryBytes
	if reduced {
		hist = nil
		limit = min(limit/2, 4096)
	} else if len(hist) > a.cfg.Limits.HistoryTurns {
		hist = hist[len(hist)-a.cfg.Limits.HistoryTurns:]
	}
	n := len(w.Messages)
	for _, turn := range hist {
		n += len(turn)
	}
	messages := make([]Message, 0, n)
	for _, turn := range hist {
		messages = append(messages, turn...)
	}
	messages = append(messages, w.Messages...)
	for i := range messages {
		messages[i].Calls = cloneCalls(messages[i].Calls)
		messages[i].Replay = slices.Clone(messages[i].Replay)
	}
	trimmed := trimResults(messages, limit)
	return messages, trimmed
}

// Keep call IDs and error status even when older tool text no longer fits.
func trimResults(msgs []Message, left int) bool {
	changed := false
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "tool" {
			continue
		}
		s := msgs[i].Text
		if len(s) > left {
			msgs[i].Text = clip(s, left)
			changed = true
		}
		left = max(0, left-len(s))
	}
	return changed
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	const marker = "…"
	if n < len(marker) {
		return ""
	}
	end := n - len(marker)
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + marker
}

func (a *Agent) chat(ctx context.Context, w *work, req Request) (Message, []Call, error) {
	emitted := false
	req.Delta = func(text string) {
		if text != "" {
			emitted = true
			a.event(Event{Kind: "delta", Step: w.Result.Steps, Text: text})
		}
	}
	reduced := false
	retries := 0
	delay := min(a.cfg.RetryDelay, 10*time.Second)
	for {
		if ctx.Err() != nil {
			return Message{}, nil, ctx.Err()
		}
		attempt := req.withToolCopies()
		attempt.Messages, _ = a.messages(w, reduced)
		reply, err := a.cfg.Model.Complete(ctx, attempt)
		if reply.Usage.Input < 0 || reply.Usage.Output < 0 || reply.Usage.Cached < 0 {
			return Message{}, nil, errors.New("omnix: invalid model usage")
		}
		u := &w.Result.Usage
		if reply.Usage.Input > math.MaxInt-u.Input || reply.Usage.Output > math.MaxInt-u.Output || reply.Usage.Cached > math.MaxInt-u.Cached {
			return Message{}, nil, fmt.Errorf("%w: usage exceeds counter range", ErrLimit)
		}
		u.Input += reply.Usage.Input
		u.Output += reply.Usage.Output
		u.Cached += reply.Usage.Cached
		if err == nil {
			if len(reply.Replay) > 0 && !json.Valid(reply.Replay) {
				return Message{}, nil, errors.New("omnix: invalid provider replay context")
			}
			if len(reply.Calls) > a.cfg.Limits.Batch {
				return Message{}, nil, fmt.Errorf("%w: oversized batch", ErrLimit)
			}
			seen := make(map[string]bool, len(reply.Calls))
			for _, call := range reply.Calls {
				raw := strings.TrimSpace(string(call.Input))
				if strings.TrimSpace(call.ID) == "" || seen[call.ID] || !validName.MatchString(call.Name) ||
					!strings.HasPrefix(raw, "{") || !json.Valid(call.Input) || !utf8.Valid(call.Input) {
					return Message{}, nil, errors.New("omnix: invalid or duplicate tool call")
				}
				seen[call.ID] = true
			}
			msg := Message{Role: "assistant", Text: reply.Text, Calls: cloneCalls(reply.Calls), Reasoning: reply.Reasoning, Replay: slices.Clone(reply.Replay)}
			return msg, msg.Calls, nil
		}
		if ctx.Err() != nil {
			return Message{}, nil, ctx.Err()
		}
		if n := a.cfg.Limits.Tokens; n > 0 && (u.Input >= n || u.Output >= n-u.Input) {
			return Message{}, nil, errors.Join(err, fmt.Errorf("%w: tokens", ErrLimit))
		}
		if emitted {
			return Message{}, nil, err
		}
		switch {
		case errors.Is(err, ErrContextFull) && !reduced:
			if len(a.state.History) == 0 {
				_, trimmed := a.messages(w, true)
				if !trimmed {
					return Message{}, nil, err
				}
			}
			reduced = true
		case errors.Is(err, ErrTransient) && retries < a.cfg.Retries:
			select {
			case <-ctx.Done():
				return Message{}, nil, ctx.Err()
			case <-time.After(delay):
			}
			retries++
			delay = min(2*delay, 10*time.Second)
		default:
			return Message{}, nil, err
		}
		w.Result.Retries++
		a.event(Event{Kind: "retry", Step: w.Result.Steps})
	}
}
