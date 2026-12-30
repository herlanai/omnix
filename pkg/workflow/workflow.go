// Package workflow provides workflow orchestration and tool-workflow (S12),
// matching workflow/workflow upstream. Top-level Pipeline, Parallel, and Agent
// functions compose named executable Steps. Pipelines run serially, while parallel
// workflows run concurrent goroutines and aggregate ordered outputs. Context
// cancellation cascades to active steps; Result includes outputs and cancellation.
package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

// Steps and results.

// StepRunFunc executes a step and should return promptly when ctx is canceled.
type StepRunFunc func(ctx context.Context) (string, error)

// Step is the smallest executable workflow unit.
type Step struct {
	Name string // Step name for diagnostics and summaries.
	Run  StepRunFunc
}

// Result contains a workflow's output.
type Result struct {
	Name      string   `json:"name"`
	Outputs   []string `json:"outputs"`   // Step outputs in order.
	Cancelled bool     `json:"cancelled"` // Whether execution was canceled.
	err       error
}

// Errors returns the same error as Run, joining parallel failures in step
// order. This error belongs to the live run and is omitted from JSON.
func (r *Result) Errors() error { return r.err }

// ============================================================================
// Workflow
// ============================================================================

// Mode selects workflow execution mode.
type Mode string

const (
	ModePipeline Mode = "pipeline" // Sequential execution.
	ModeParallel Mode = "parallel" // Parallel execution.
)

// Workflow combines steps sequentially or in parallel.
type Workflow struct {
	Name  string
	Mode  Mode
	Steps []*Step
}

// Top-level orchestration primitives.

// Pipeline creates a workflow that executes steps in order.
func Pipeline(name string, steps ...*Step) *Workflow {
	return &Workflow{Name: name, Mode: ModePipeline, Steps: steps}
}

// Parallel creates a workflow that executes steps concurrently.
func Parallel(name string, steps ...*Step) *Workflow {
	return &Workflow{Name: name, Mode: ModeParallel, Steps: steps}
}

// Agent creates a child-agent step using the selected in-process, acp, or
// fork-copy backend.
func Agent(name, backendName, input string, spawn SpawnAgentFunc) *Step {
	return &Step{
		Name: name,
		Run: func(ctx context.Context) (string, error) {
			if spawn == nil {
				return "", errors.New("missing agent spawner")
			}
			return spawn(ctx, backendName, input)
		},
	}
}

// Seq wraps a nested workflow as one step for aggregation in a larger workflow.
func Seq(w *Workflow) *Step {
	if w == nil {
		return &Step{Run: func(context.Context) (string, error) {
			return "", errors.New("missing nested workflow")
		}}
	}
	return &Step{
		Name: w.Name,
		Run: func(ctx context.Context) (string, error) {
			res, err := w.Run(ctx)
			if err != nil {
				return "", err
			}
			return strings.Join(res.Outputs, ","), nil
		},
	}
}

// SpawnAgentFunc is injected to run a child on a named backend and return output.
type SpawnAgentFunc func(ctx context.Context, backendName, input string) (string, error)

// ============================================================================
// Run
// ============================================================================

// Run executes the workflow and aggregates results, cascading ctx cancellation.
func (w *Workflow) Run(ctx context.Context) (*Result, error) {
	return w.RunLimit(ctx, 0)
}

// RunLimit caps the number of concurrently running direct steps of a Parallel
// workflow. A nonpositive limit allows all steps to run concurrently. Independent
// steps continue after a sibling fails. Cancellation stops dispatch and waits
// for active steps to return, leaving unstarted parallel output slots empty.
func (w *Workflow) RunLimit(ctx context.Context, maxParallel int) (*Result, error) {
	res := &Result{Name: w.Name}
	if w.Mode == ModeParallel {
		res.Outputs, res.err = w.runParallel(ctx, maxParallel)
	} else {
		for i, step := range w.Steps {
			if ctx.Err() != nil {
				break
			}
			out, err := executeStep(ctx, i, step)
			res.Outputs = append(res.Outputs, out)
			if err != nil {
				res.err = err
				break
			}
		}
	}
	if err := ctx.Err(); err != nil {
		res.Cancelled = true
		if !errors.Is(res.err, err) {
			res.err = errors.Join(res.err, err)
		}
	}
	return res, res.err
}

// executeStep keeps the original diagnostic format while retaining the cause.
func executeStep(ctx context.Context, index int, step *Step) (out string, err error) {
	name := ""
	if step != nil {
		name = step.Name
	}
	if name == "" {
		name = fmt.Sprintf("step %d", index+1)
	}
	defer func() {
		if p := recover(); p != nil {
			if cause, ok := p.(error); ok {
				err = fmt.Errorf("panic: %w", cause)
			} else {
				err = fmt.Errorf("panic: %v", p)
			}
		}
		if err != nil {
			err = fmt.Errorf("[%s:error %w]", name, err)
			out = err.Error()
		}
	}()
	if step == nil || step.Run == nil {
		return "", errors.New("missing step implementation")
	}
	return step.Run(ctx)
}

// runParallel executes steps concurrently and preserves output order.
func (w *Workflow) runParallel(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 || limit > len(w.Steps) {
		limit = len(w.Steps)
	}
	outputs := make([]string, len(w.Steps))
	errs := make([]error, len(w.Steps))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range limit {
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= len(w.Steps) || ctx.Err() != nil {
					return
				}
				outputs[i], errs[i] = executeStep(ctx, i, w.Steps[i])
			}
		})
	}
	wg.Wait()
	return outputs, errors.Join(errs...)
}
