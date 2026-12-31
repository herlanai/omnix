package omnix

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

type outcome struct {
	content, failure string
	artifacts        []Artifact
	uncertain        error
	reused           bool
}

func encodeOutcome(v any, failure string) outcome {
	if failure != "" {
		return outcome{failure: failure}
	}
	var out outcome
	switch x := v.(type) {
	case string:
		out.content = x
		return out
	case Delivery:
		out.artifacts = slices.Clone(x.Artifacts)
	case *Delivery:
		if x != nil {
			out.artifacts = slices.Clone(x.Artifacts)
		}
	}
	for _, f := range out.artifacts {
		if strings.TrimSpace(f.Kind) == "" || strings.TrimSpace(f.Location) == "" || f.Bytes < 0 {
			return outcome{failure: "invalid artifact receipt"}
		}
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return outcome{failure: "tool output is not JSON encodable"}
	}
	out.content = string(raw)
	return out
}

func (a *Agent) prepare(ctx context.Context, c Call) (invocation, error) {
	t, found := a.registry[c.Name]
	if !found || !allowed(ctx, c.Name) {
		return nil, fmt.Errorf("unavailable tool %q", c.Name)
	}
	fn, err := t.prepare(c.Input)
	if err != nil {
		return nil, fmt.Errorf("invalid input to %s: %w", c.Name, err)
	}
	if check := a.cfg.Authorize; check != nil {
		c.Input = slices.Clone(c.Input)
		if err := check(ctx, c); err != nil {
			return nil, fmt.Errorf("tool denied: %w", err)
		}
	}
	return fn, nil
}

func execute(ctx context.Context, t Tool, fn invocation) (value any, err error) {
	defer func() {
		if recover() != nil {
			value = nil
			err = errors.New("tool panicked")
		}
	}()
	if t.timeout > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, t.timeout)
		defer stop()
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	value, err = fn(ctx)
	if err == nil && ctx.Err() != nil && t.timeout > 0 {
		// A receipt is still necessary to reconcile a late side effect.
		if len(encodeOutcome(value, "").artifacts) == 0 {
			return nil, ctx.Err()
		}
	}
	return value, err
}

func invoke(ctx context.Context, t Tool, fn invocation) (out outcome) {
	defer func() {
		if recover() != nil {
			out = outcome{failure: "tool panicked"}
		}
	}()
	value, err := execute(ctx, t, fn)
	if err != nil {
		if errors.Is(err, ErrUncertain) {
			return outcome{uncertain: err}
		}
		if err.Error() == "" {
			return outcome{failure: "tool failed"}
		}
		return outcome{failure: err.Error()}
	}
	return encodeOutcome(value, "")
}

func sameInput(x, y Call) bool {
	if x.Name != y.Name {
		return false
	}
	if bytes.Equal(x.Input, y.Input) {
		return true
	}
	var a, b bytes.Buffer
	return json.Compact(&a, x.Input) == nil && json.Compact(&b, y.Input) == nil && bytes.Equal(a.Bytes(), b.Bytes())
}

// Pair each completed tool message with its original call by position and
// ID, since different provider turns may legitimately reuse the same ID.
// The transcript already lives in the checkpoint. No second cache to expire.
func (w *work) cached(c Call) (string, bool) {
	var calls []Call
	for _, m := range w.Messages {
		if m.Role == "assistant" {
			calls = m.Calls
			continue
		}
		if m.Role != "tool" || len(calls) == 0 {
			continue
		}
		first := calls[0]
		calls = calls[1:]
		if !m.Failed && m.CallID == first.ID && sameInput(c, first) {
			return m.Text, true
		}
	}
	return "", false
}

// A serial call is a barrier on both sides. Persist intent before any
// effect and the ordered outcomes before starting the next group.
func (a *Agent) dispatch(ctx context.Context, w *work) error {
	if w.InFlight != 0 {
		return ErrUncertain
	}
	if len(w.Result.Calls)+len(w.Queue) > a.cfg.Limits.Calls || len(w.Queue) > a.cfg.Limits.Batch || a.overTokens(w) {
		return fmt.Errorf("%w: pending batch", ErrLimit)
	}
	if len(w.pendingReviews()) > 0 {
		a.event(Event{Kind: "review", Step: w.Result.Steps})
		return ErrReview
	}
	scope := WithAllowedTools(ctx, w.Admitted)
	n := 0
	for _, call := range w.Queue {
		if n == a.cfg.Limits.Parallel || !a.registry[call.Name].parallel {
			break
		}
		// Schedule a repeated input after its first attempt has settled.
		if a.registry[call.Name].memoize && slices.ContainsFunc(w.Queue[:n], func(prev Call) bool { return sameInput(prev, call) }) {
			break
		}
		n++
	}
	n = max(1, n)
	results := make([]outcome, n)
	funcs := make([]invocation, n)
	for i, call := range w.Queue[:n] {
		if approval, ok := w.Reviews[call.ID]; ok && approval.Decision != "allow" {
			results[i].failure = "tool denied by reviewer"
			continue
		}
		if maxCalls := a.registry[call.Name].maxCalls; maxCalls > 0 {
			used := 0
			for _, previous := range w.Result.Calls {
				if previous.Tool == call.Name {
					used++
				}
			}
			for _, previous := range w.Queue[:i] {
				if previous.Name == call.Name {
					used++
				}
			}
			if used >= maxCalls {
				results[i].failure = "per-tool limit reached"
				continue
			}
		}
		fn, err := a.prepare(scope, call)
		if err != nil {
			results[i].failure = err.Error()
			continue
		}
		if a.registry[call.Name].memoize {
			if content, ok := w.cached(call); ok {
				results[i] = outcome{content: content, reused: true}
				continue
			}
		}
		funcs[i] = fn
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A rejected or cached call never needs reconciliation. Save its result
	// before siblings can perform effects, even if the process exits mid-group.
	for i, fn := range funcs {
		if fn == nil {
			a.settle(w, w.Queue[i].ID, results[i])
		}
	}
	if len(w.Settled) == n {
		return a.record(ctx, w, results)
	}
	w.InFlight = n
	if err := a.commit(ctx); err != nil {
		return err
	}
	var group sync.WaitGroup
	for i, call := range w.Queue[:n] {
		if funcs[i] == nil {
			continue
		}
		a.event(Event{Kind: "tool_start", Step: w.Result.Steps, Tool: call.Name, ID: call.ID})
		run := func() { results[i] = invoke(scope, a.registry[call.Name], funcs[i]) }
		if n == 1 {
			run()
		} else {
			group.Go(run)
		}
	}
	group.Wait()
	var uncertain error
	for _, r := range results {
		if r.uncertain != nil {
			uncertain = errors.Join(uncertain, r.uncertain)
		}
	}
	if uncertain != nil {
		for i, r := range results {
			if r.uncertain == nil {
				a.settle(w, w.Queue[i].ID, r)
			}
		}
		return a.saveError(ctx, uncertain)
	}
	return a.record(ctx, w, results)
}

func (a *Agent) settle(w *work, id string, r outcome) {
	if w.Settled == nil {
		w.Settled = make(map[string]completedCall)
	}
	w.Settled[id] = completedCall{Reused: r.reused, Text: clip(r.content, a.cfg.Limits.ResultBytes), Error: clip(r.failure, max(2048, a.cfg.Limits.ResultBytes)), Files: r.artifacts}
}

func (a *Agent) keepResults(w *work, results []outcome) {
	for i, r := range results {
		c := w.Queue[i]
		delete(w.Reviews, c.ID)
		failed := r.failure != ""
		if failed {
			r.content = r.failure
		}
		w.Messages = append(w.Messages, Message{Role: "tool", Text: clip(r.content, a.cfg.Limits.ResultBytes), CallID: c.ID, Failed: failed})
		w.Result.Calls = append(w.Result.Calls, Receipt{ID: c.ID, Tool: c.Name, Reused: r.reused, Error: clip(r.failure, 2048)})
		w.Result.Artifacts = append(w.Result.Artifacts, r.artifacts...)
	}
	w.Queue = w.Queue[len(results):]
	w.InFlight = 0
	w.Settled = nil
}

func (a *Agent) record(ctx context.Context, w *work, results []outcome) error {
	a.keepResults(w, results)
	if err := a.commit(ctx); err != nil {
		return err
	}
	for _, c := range w.Result.Calls[len(w.Result.Calls)-len(results):] {
		kind := "tool_end"
		if c.Reused {
			kind = "tool_reuse"
		}
		a.event(Event{Kind: kind, Step: w.Result.Steps, Tool: c.Tool, ID: c.ID, Failed: c.Error != ""})
	}
	return nil
}
