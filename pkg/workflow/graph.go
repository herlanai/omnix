package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// Node consumes the results of Needs in declared order. Only independent
// nodes may overlap. The host, never the model, declares dependencies.
type Node struct {
	Name  string
	Needs []int
	Run   func(context.Context, []string) (string, error)
}

type NodeState string

const (
	Running   NodeState = "running"
	Done      NodeState = "done"
	Failed    NodeState = "failed"
	Skipped   NodeState = "skipped"
	Cancelled NodeState = "cancelled"
)

var ErrInvalidGraph = errors.New("workflow: invalid dependency graph")

// RunGraph validates the entire graph before executing any node. It releases
// dependents as soon as their inputs are ready, without a batch-wide barrier.
// Reports are serial; outputs always use declaration order. On the first
// failure stop dispatch, cancel and join active workers, and mark pending
// nodes skipped. A limit below 1 requests serial execution.
func RunGraph(ctx context.Context, nodes []Node, limit int, report func(int, NodeState)) ([]string, error) {
	n := len(nodes)
	if n == 0 {
		return nil, ErrInvalidGraph
	}
	need := make([]int, n)
	dependents := make([][]int, n)
	ready := make([]int, 0, n)
	for i, v := range nodes {
		if v.Run == nil {
			return nil, fmt.Errorf("%w: missing implementation for %d", ErrInvalidGraph, i)
		}
		need[i] = len(v.Needs)
		if need[i] == 0 {
			ready = append(ready, i)
		}
		for _, d := range v.Needs {
			if d < 0 || d >= n || d == i {
				return nil, fmt.Errorf("%w: %d depends on %d", ErrInvalidGraph, i, d)
			}
			dependents[d] = append(dependents[d], i)
		}
	}
	release := func(i int, counts []int, queue []int) []int {
		for _, k := range dependents[i] {
			counts[k]--
			if counts[k] == 0 {
				queue = append(queue, k)
			}
		}
		return queue
	}
	counts, order := slices.Clone(need), slices.Clone(ready)
	for i := 0; i < len(order); i++ {
		order = release(order[i], counts, order)
	}
	if len(order) != n {
		return nil, fmt.Errorf("%w: cycle", ErrInvalidGraph)
	}
	if report == nil {
		report = func(int, NodeState) {}
	}
	sub, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		index int
		value string
		err   error
	}
	limit = min(n, max(1, limit))
	completed := make(chan result, limit)
	outputs := make([]string, n)
	started := make([]bool, n)
	var failure error
	for active := 0; active > 0 || len(ready) > 0; {
		for active < limit && len(ready) > 0 && sub.Err() == nil {
			i := ready[0]
			ready = ready[1:]
			started[i] = true
			active++
			node := nodes[i]
			input := make([]string, len(node.Needs))
			for k, dep := range node.Needs {
				input[k] = outputs[dep]
			}
			report(i, Running)
			go func() {
				res := result{index: i}
				defer func() {
					if v := recover(); v != nil {
						res.err = fmt.Errorf("workflow: node %q panicked: %v", node.Name, v)
					}
					completed <- res
				}()
				if res.err = sub.Err(); res.err == nil {
					res.value, res.err = node.Run(sub, input)
				}
			}()
		}
		if active == 0 {
			break
		}
		res := <-completed
		active--
		switch {
		case sub.Err() != nil:
			report(res.index, Cancelled)
		case res.err != nil:
			failure = res.err
			cancel()
			report(res.index, Failed)
		default:
			outputs[res.index] = res.value
			report(res.index, Done)
			ready = release(res.index, need, ready)
		}
	}
	for i, started := range started {
		if !started {
			report(i, Skipped)
		}
	}
	if failure == nil {
		failure = ctx.Err()
	}
	return outputs, failure
}
