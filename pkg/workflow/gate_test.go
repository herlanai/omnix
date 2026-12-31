package workflow

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

func TestGateHandoff(t *testing.T) {
	var g Gate[string]
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	release, err := g.Acquire(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	other, err := g.Acquire(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	other()
	type event struct {
		id  int
		err error
	}
	events := make(chan event, 4)
	queued := func(want int) {
		t.Helper()
		for {
			g.mu.Lock()
			n := len(g.lanes["one"])
			g.mu.Unlock()
			if n == want {
				return
			}
			if ctx.Err() != nil {
				t.Fatalf("queued %d, want %d", n, want)
			}
			runtime.Gosched()
		}
	}
	middle, cancel := context.WithCancel(ctx)
	defer cancel()
	for i, task := range []context.Context{ctx, middle, ctx} {
		go func() {
			unlock, err := g.Acquire(task, "one")
			events <- event{i, err}
			if err == nil {
				unlock()
				unlock()
			}
		}()
		queued(i + 2)
	}
	cancel()
	if ev := <-events; ev.id != 1 || !errors.Is(ev.err, context.Canceled) {
		t.Fatal(ev)
	}
	queued(3)
	release()
	release()
	for _, i := range []int{0, 2} {
		if ev := <-events; ev.id != i || ev.err != nil {
			t.Fatal(ev)
		}
	}
	queued(0)
	if _, err := g.Acquire(middle, "one"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.lanes) != 0 {
		t.Fatal("resource leak")
	}
}
