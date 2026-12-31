// Package flow schedules host-defined, typed dependency graphs. A node may
// call an OmniX agent, run a deterministic calculation or inspect prior work.
package flow

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Node receives the results of Needs in the listed order. Treat shared
// results as immutable. Use an independent Agent for each conversation.
type Node[T any] struct {
	Name  string
	Needs []string
	Run   func(context.Context, []T) (T, error)
}

type State string

const (
	Waiting  State = "waiting"
	Running  State = "running"
	Done     State = "done"
	Failed   State = "failed"
	Skipped  State = "skipped"
	Canceled State = "canceled"
)

type Result[T any] struct {
	Name  string
	State State
	Value T
	Err   error
}

type Options struct {
	Parallel int
	Observe  func(name string, state State)
}

type graph struct {
	parents [][]int
	next    [][]int
	left    []int
	ready   []int
}

func compile[T any](nodes []Node[T]) (*graph, error) {
	n := len(nodes)
	if n == 0 {
		return nil, errors.New("flow: empty plan")
	}
	ids := make(map[string]int, n)
	g := &graph{parents: make([][]int, n), next: make([][]int, n), left: make([]int, n)}
	for i, node := range nodes {
		_, dup := ids[node.Name]
		if strings.TrimSpace(node.Name) == "" || dup || node.Run == nil {
			return nil, fmt.Errorf("flow: invalid node %q", node.Name)
		}
		ids[node.Name] = i
	}
	for i, node := range nodes {
		seen := map[int]bool{}
		for _, name := range node.Needs {
			j, ok := ids[name]
			if !ok || seen[j] {
				return nil, fmt.Errorf("flow: invalid dependency %q for %q", name, node.Name)
			}
			seen[j] = true
			g.parents[i] = append(g.parents[i], j)
			g.next[j] = append(g.next[j], i)
			g.left[i]++
		}
		if g.left[i] == 0 {
			g.ready = append(g.ready, i)
		}
	}
	// Validate all components before launching even independent work.
	order := append([]int(nil), g.ready...)
	degree := append([]int(nil), g.left...)
	for i := 0; i < len(order); i++ {
		for _, k := range g.next[order[i]] {
			degree[k]--
			if degree[k] == 0 {
				order = append(order, k)
			}
		}
	}
	if len(order) != n {
		return nil, errors.New("flow: dependency cycle")
	}
	return g, nil
}

// Run starts ready nodes immediately, up to Parallel (default 4), and returns
// results in declaration order. A failed node cancels and joins siblings before
// returning. Observe is serialized. Nodes must respond to cancellation.
func Run[T any](ctx context.Context, nodes []Node[T], opt Options) ([]Result[T], error) {
	g, err := compile(nodes)
	if err != nil {
		return nil, err
	}
	if opt.Parallel < 0 {
		return nil, errors.New("flow: negative parallelism")
	}
	if opt.Parallel == 0 {
		opt.Parallel = 4
	}
	maxActive := min(opt.Parallel, len(nodes))
	results := make([]Result[T], len(nodes))
	for i, node := range nodes {
		results[i] = Result[T]{Name: node.Name, State: Waiting}
	}
	set := func(i int, s State) {
		results[i].State = s
		if opt.Observe != nil {
			opt.Observe(nodes[i].Name, s)
		}
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	completed := make(chan int, maxActive)
	active := 0
	for {
		for run.Err() == nil && active < maxActive && len(g.ready) > 0 {
			i := g.ready[0]
			g.ready = g.ready[1:]
			inputs := make([]T, len(g.parents[i]))
			for pos, parent := range g.parents[i] {
				inputs[pos] = results[parent].Value
			}
			set(i, Running)
			active++
			go func() {
				defer func() {
					if recover() != nil {
						results[i].Err = errors.New("node panicked")
					}
					completed <- i
				}()
				if results[i].Err = run.Err(); results[i].Err == nil {
					results[i].Value, results[i].Err = nodes[i].Run(run, inputs)
				}
			}()
		}
		if active == 0 {
			break
		}
		i := <-completed
		active--
		switch {
		case run.Err() != nil:
			set(i, Canceled)
		case results[i].Err != nil:
			err = fmt.Errorf("flow: %s: %w", nodes[i].Name, results[i].Err)
			stop()
			set(i, Failed)
		default:
			set(i, Done)
			for _, k := range g.next[i] {
				g.left[k]--
				if g.left[k] == 0 {
					g.ready = append(g.ready, k)
				}
			}
		}
	}
	for i, r := range results {
		if r.State == Waiting {
			set(i, Skipped)
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	return results, err
}
