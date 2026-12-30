package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParallelFailuresPropagateThroughSeq(t *testing.T) {
	first, second := errors.New("first"), errors.New("second")
	finished := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	group := Parallel("checks",
		&Step{Name: "build", Run: func(ctx context.Context) (string, error) {
			select {
			case <-finished:
				return "", first
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}},
		&Step{Name: "lint", Run: func(context.Context) (string, error) {
			close(finished)
			return "", second
		}},
		&Step{Name: "unit", Run: func(context.Context) (string, error) { return "passed", nil }},
	)
	result, err := group.Run(ctx)
	if !errors.Is(err, first) || !errors.Is(err, second) || result.Errors() != err || result.Cancelled {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	want := []string{"[build:error first]", "[lint:error second]", "passed"}
	if !slices.Equal(result.Outputs, want) || err.Error() != strings.Join(want[:2], "\n") {
		t.Fatalf("unexpected order: %q %v", result.Outputs, err)
	}
	finished = make(chan struct{})
	p := Pipeline("release", Seq(group), &Step{Name: "publish", Run: func(context.Context) (string, error) {
		t.Fatal("pipeline advanced after failed checks")
		return "", nil
	}})
	result, err = p.Run(ctx)
	if len(result.Outputs) != 1 || !errors.Is(err, first) || !errors.Is(result.Errors(), second) {
		t.Fatalf("nested failure lost: %+v, %v", result, err)
	}
}

func TestParallelLimitAndOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var active atomic.Int32
	bothStarted := make(chan struct{})
	var steps []*Step
	var want []string
	for i := range 12 {
		name := fmt.Sprint(i)
		want = append(want, name)
		steps = append(steps, &Step{Name: name, Run: func(ctx context.Context) (string, error) {
			n := active.Add(1)
			defer active.Add(-1)
			if n > 2 {
				t.Errorf("concurrency exceeded: %d", n)
			}
			if i < 2 {
				if n == 2 {
					close(bothStarted)
				}
				select {
				case <-bothStarted:
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			return name, nil
		}})
	}
	result, err := Parallel("inspect", steps...).RunLimit(ctx, 2)
	if err != nil || result.Errors() != nil || !slices.Equal(result.Outputs, want) {
		t.Fatalf("outputs=%v error=%v", result.Outputs, err)
	}
}

func TestCancellationStopsQueuedSteps(t *testing.T) {
	for _, mode := range []Mode{ModeParallel, ModePipeline} {
		t.Run(string(mode), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls atomic.Int32
			stop := &Step{Name: "stop", Run: func(context.Context) (string, error) {
				calls.Add(1)
				cancel()
				return "finished", nil
			}}
			w := &Workflow{Mode: mode, Steps: []*Step{stop, stop, stop}}
			for range 2 {
				result, err := w.RunLimit(ctx, 1)
				if !result.Cancelled || !errors.Is(err, context.Canceled) || !errors.Is(result.Errors(), context.Canceled) || calls.Load() != 1 {
					t.Fatalf("cancelled=%v error=%v calls=%d", result.Cancelled, err, calls.Load())
				}
			}
		})
	}
}

func TestPanicAndMissingSteps(t *testing.T) {
	broken := errors.New("broken")
	panics := &Step{Name: "bad", Run: func(context.Context) (string, error) { panic(broken) }}
	ok := &Step{Name: "ok", Run: func(context.Context) (string, error) { return "[ok:error text]", nil }}
	p := Parallel("invalid", panics, nil, &Step{Name: "missing"}, Seq(nil), Agent("spawn", "", "", nil), ok)
	r, err := p.RunLimit(t.Context(), 1)
	if !errors.Is(err, broken) || !strings.Contains(err.Error(), "panic: broken") || len(r.Outputs) != 6 {
		t.Fatalf("unexpected result %+v err=%v", r, err)
	}
	for _, out := range r.Outputs[:5] {
		if !strings.Contains(err.Error(), out) || out == "" {
			t.Errorf("missing diagnostic %q in %v", out, err)
		}
	}
	if strings.Contains(err.Error(), "ok:error text") || r.Outputs[5] != "[ok:error text]" {
		t.Fatal("ordinary text treated as an error")
	}
	r, err = Pipeline("invalid", panics, ok).Run(t.Context())
	if err == nil || len(r.Outputs) != 1 || r.Errors() != err {
		t.Fatalf("sequential panic lost: %+v %v", r, err)
	}
}
