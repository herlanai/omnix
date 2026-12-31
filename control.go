package omnix

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
)

// Review exposes exact arguments to the host only. Tickets identify one
// proposed action across restarts and are never sent to the model.
type Review struct {
	Ticket string `json:"ticket"`
	Call   Call   `json:"call"`
}
type reviewState struct {
	Ticket   string `json:"ticket"`
	Decision string `json:"decision,omitempty"`
}

func (w *work) requiresReview(name string) bool {
	return slices.Contains(w.Admitted, name) && (slices.Contains(w.Task.Review, "*") || slices.Contains(w.Task.Review, name))
}

func (w *work) prepareReviews() {
	w.Reviews = nil
	for _, c := range w.Queue {
		if w.requiresReview(c.Name) {
			if w.Reviews == nil {
				w.Reviews = map[string]reviewState{}
			}
			w.Reviews[c.ID] = reviewState{Ticket: rand.Text()}
		}
	}
}

func (w *work) validReviews() bool {
	tickets := map[string]bool{}
	for i, c := range w.Queue {
		v, ok := w.Reviews[c.ID]
		if w.requiresReview(c.Name) != ok {
			return false
		}
		if ok {
			if v.Ticket == "" || tickets[v.Ticket] || !slices.Contains([]string{"", "allow", "deny"}, v.Decision) || i < w.InFlight && v.Decision == "" {
				return false
			}
			tickets[v.Ticket] = true
		}
	}
	return len(tickets) == len(w.Reviews)
}

func (w *work) pendingReviews() []Review {
	var out []Review
	if len(w.Reviews) == 0 {
		return out
	}
	for _, c := range w.Queue {
		if r, ok := w.Reviews[c.ID]; ok && r.Decision == "" {
			c.Input = slices.Clone(c.Input)
			out = append(out, Review{Ticket: r.Ticket, Call: c})
		}
	}
	return out
}

// Reviews lists actions awaiting a decision. An entire proposed batch waits
// before the first invocation, including its unreviewed siblings.
func (a *Agent) Reviews(ctx context.Context) ([]Review, error) {
	if err := a.enter(ctx); err != nil {
		return nil, err
	}
	defer a.leave()
	if a.state.Work == nil {
		return nil, nil
	}
	return a.state.Work.pendingReviews(), nil
}

// Decide records a single-use decision without executing anything. Approval
// cannot expand the original task scope or bypass current host authorization.
// Resume after all decisions. A denial becomes a failed tool result.
func (a *Agent) Decide(ctx context.Context, ticket string, allow bool) error {
	if err := a.enter(ctx); err != nil {
		return err
	}
	defer a.leave()
	w := a.state.Work
	if w == nil {
		return ErrIdle
	}
	for id, r := range w.Reviews {
		if r.Ticket != ticket || r.Decision != "" {
			continue
		}
		r.Decision = "deny"
		if allow {
			r.Decision = "allow"
		}
		w.Reviews[id] = r
		return a.commit(ctx)
	}
	return errors.New("omnix: unknown or already used review ticket")
}

// Consume at most one directive per boundary. Preserve every completed
// receipt. Pair unissued proposals with failures before adding a user message,
// so the next request remains valid for providers enforcing tool-call order.
func (a *Agent) redirect(ctx context.Context, w *work) (bool, error) {
	if a.cfg.Steering == nil {
		return false, nil
	}
	select {
	case line, ok := <-a.cfg.Steering:
		if !ok || strings.TrimSpace(line) == "" {
			return false, nil
		}
		if len(w.Queue) > 0 {
			skipped := make([]outcome, len(w.Queue))
			for i := range skipped {
				skipped[i].failure = "skipped after new user instructions"
			}
			a.keepResults(w, skipped)
		}
		w.Repairing = false
		w.Messages = append(w.Messages, Message{Role: "user", Text: line})
		if err := a.commit(ctx); err != nil {
			return false, err
		}
		a.event(Event{Kind: "steer", Step: w.Result.Steps})
		return true, nil
	default:
		return false, nil
	}
}
