package flow_test

import (
	"context"
	"errors"
	"github.com/herlanai/omnix/flow"
	"testing"
	"time"
)

func TestDependencyOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	release := make(chan struct{})
	nodes := []flow.Node[string]{
		{Name: "merge", Needs: []string{"b", "a"}, Run: func(_ context.Context, args []string) (string, error) { return args[0] + args[1], nil }},
		{Name: "a", Run: func(ctx context.Context, _ []string) (string, error) {
			select {
			case <-release:
				return "A", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}},
		{Name: "source", Run: func(context.Context, []string) (string, error) { return "B", nil }},
		{Name: "b", Needs: []string{"source"}, Run: func(_ context.Context, v []string) (string, error) { close(release); return v[0], nil }},
	}
	r, err := flow.Run(ctx, nodes, flow.Options{Parallel: 2})
	if err != nil || r[0].Value != "BA" {
		t.Fatal(r, err)
	}
}

func TestInvalidAndFailedPlan(t *testing.T) {
	boom := errors.New("failed")
	ran := false
	f := func(context.Context, []int) (int, error) { ran = true; return 0, boom }
	nodes := []flow.Node[int]{{Name: "a", Run: f}, {Name: "b", Needs: []string{"b"}, Run: f}}
	if _, err := flow.Run(t.Context(), nodes, flow.Options{}); err == nil || ran {
		t.Fatal(err, ran)
	}
	nodes[1].Needs = []string{"a"}
	r, err := flow.Run(t.Context(), nodes, flow.Options{})
	if !errors.Is(err, boom) || r[0].State != flow.Failed || r[1].State != flow.Skipped {
		t.Fatal(r, err)
	}
}
