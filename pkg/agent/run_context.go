package agent

import (
	"context"
	"errors"
	"time"

	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

// ErrBusy means that a scoped turn cannot be admitted in isolation.
var ErrBusy = errors.New("agent: running or pending work")

// RunContext starts one asynchronous turn only when the driver and inbox
// are empty. Unlike SetRunContext, it never changes later turns. The host
// deadline, tool policy and cancellation still apply. Use WhenIdle to join.
func (a *Agent) RunContext(ctx context.Context, input string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.disposed {
		return ErrDisposed
	}
	if a.status != StatusIdle || a.inbox.HasPending() {
		return ErrBusy
	}
	if _, open := a.log.OpenTurn(); open {
		return ErrBusy
	}
	if err := a.runContext().Err(); err != nil {
		return err
	}
	a.onceCtx = ctx
	a.inbox.Push(a.log, session.InboxNextTurn, UserMessage{Content: input, Source: "run"})
	a.wakeLocked(false)
	return nil
}

// Use request-scoped values where provided and preserve host metadata.
// Scope intersection is applied separately, before dispatch.
type turnValues struct {
	context.Context
	host context.Context
}

func (v turnValues) Value(key any) any {
	if x := v.Context.Value(key); x != nil {
		return x
	}
	return v.host.Value(key)
}

func turnContext(host, request context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if request == nil {
		if timeout > 0 {
			return context.WithTimeout(host, timeout)
		}
		return context.WithCancel(host)
	}
	parent := turnValues{request, context.WithoutCancel(host)}
	ctx := tools.WithParentScope(parent, host)
	deadline, timed := host.Deadline()
	if timeout > 0 {
		if t := time.Now().Add(timeout); !timed || t.Before(deadline) {
			deadline, timed = t, true
		}
	}
	var cancel context.CancelFunc
	if timed {
		ctx, cancel = context.WithDeadline(ctx, deadline)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	// A host deadline is already installed above. Let its timer report
	// DeadlineExceeded instead of racing it with a generic cancellation.
	stop := context.AfterFunc(host, func() {
		if host.Err() != context.DeadlineExceeded {
			cancel()
		}
	})
	if host.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}
