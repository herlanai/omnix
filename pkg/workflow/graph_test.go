package workflow

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGraphReleasesReadyChildren(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	unblock := make(chan struct{})
	nodes := []Node{
		{"a", nil, func(context.Context, []string) (string, error) { return "a", nil }},
		{"slow", nil, func(ctx context.Context, _ []string) (string, error) {
			select {
			case <-unblock:
				return "b", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}},
		{"only needs a", []int{0}, func(_ context.Context, in []string) (string, error) { close(unblock); return in[0] + "c", nil }},
		{"join", []int{2, 1}, func(_ context.Context, in []string) (string, error) { return strings.Join(in, ","), nil }},
	}
	var events [4][]NodeState
	out, err := RunGraph(ctx, nodes, 2, func(i int, state NodeState) { events[i] = append(events[i], state) })
	if err != nil || !slices.Equal(out, []string{"a", "b", "ac", "ac,b"}) {
		t.Fatal(out, err)
	}
	for _, st := range events {
		if !slices.Equal(st, []NodeState{Running, Done}) {
			t.Error(st)
		}
	}
}

func TestGraphPreflightAndCancellation(t *testing.T) {
	calls := 0
	f := func(context.Context, []string) (string, error) { calls++; return "", nil }
	for _, bad := range [][]Node{nil, {{"side effect", nil, f}, {"bad", []int{2}, f}}, {{"side effect", nil, f}, {"cycle", []int{2}, f}, {"cycle", []int{1}, f}}, {{"empty", nil, nil}}} {
		if _, err := RunGraph(t.Context(), bad, 2, nil); !errors.Is(err, ErrInvalidGraph) || calls != 0 {
			t.Fatal(err, calls)
		}
	}
	fail := errors.New("blocked")
	started := make(chan struct{})
	joined := false
	nodes := []Node{
		{"cancel", nil, func(ctx context.Context, _ []string) (string, error) {
			close(started)
			<-ctx.Done()
			joined = true
			return "", ctx.Err()
		}},
		{"failure", nil, func(context.Context, []string) (string, error) { <-started; return "", fail }},
		{"skip", []int{1}, f},
	}
	last := make([]NodeState, 3)
	_, err := RunGraph(t.Context(), nodes, 2, func(i int, state NodeState) { last[i] = state })
	if !joined || !errors.Is(err, fail) || calls > 0 || !slices.Equal(last, []NodeState{Cancelled, Failed, Skipped}) {
		t.Fatal(err, calls, joined, last)
	}
	nodes = []Node{{"fail", nil, func(context.Context, []string) (string, error) { panic("unavailable") }}, {"never", nil, f}}
	if _, err := RunGraph(t.Context(), nodes, 1, nil); err == nil || calls != 0 {
		t.Fatal(err, calls)
	}
}
