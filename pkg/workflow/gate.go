package workflow

import (
	"context"
	"slices"
	"sync"
)

// Gate serializes access to a named resource across independent runs. Calls
// for the same key wait in arrival order. Other keys never wait for that work.
// The zero value is ready to use. Do not copy a Gate after first use.
type Gate[K comparable] struct {
	mu    sync.Mutex
	lanes map[K][]chan struct{}
}

// Acquire returns an idempotent release function which the caller must defer.
// Cancelled waiters are removed, even if cancellation races with handoff.
func (g *Gate[K]) Acquire(ctx context.Context, key K) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ready := make(chan struct{})
	g.mu.Lock()
	if g.lanes == nil {
		g.lanes = make(map[K][]chan struct{})
	}
	q := g.lanes[key]
	g.lanes[key] = append(q, ready)
	if len(q) == 0 {
		close(ready)
	}
	g.mu.Unlock()

	release := sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		q := g.lanes[key]
		idx := slices.Index(q, ready)
		q = slices.Delete(q, idx, idx+1)
		if len(q) == 0 {
			delete(g.lanes, key)
			return
		}
		g.lanes[key] = q
		if idx == 0 {
			close(q[0])
		}
	})
	select {
	case <-ready:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}
