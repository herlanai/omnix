package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

type invocation struct {
	data     session.ToolCallData
	input    map[string]any
	tool     *tools.Tool
	resolved bool
	denied   bool
	result   session.ToolResultData
}

// Validate the entire response before publishing IDs or running side effects.
func (a *Agent) prepareCalls(calls []*llm.ToolCall) ([]invocation, []string, error) {
	ids := make([]string, len(calls))
	seen := make(map[string]bool, len(calls))
	batch := make([]invocation, len(calls))
	for i, c := range calls {
		if c.ID == "" || c.Name == "" || seen[c.ID] || a.log.HasToolCall(c.ID) {
			return nil, nil, fmt.Errorf("agent: invalid or duplicate tool call %q at index %d", c.ID, i)
		}
		seen[c.ID] = true
		ids[i] = c.ID
		raw, err := json.Marshal(c.Input)
		if err != nil {
			return nil, nil, fmt.Errorf("agent: encoding arguments for %q: %w", c.Name, err)
		}
		batch[i] = invocation{data: session.ToolCallData{CallID: brand.NewToolCallID(c.ID), Tool: c.Name, Input: raw}, input: c.Input}
	}
	return batch, ids, nil
}

// Unmarked calls are barriers. Resolve tools and publish events serially;
// only the pipeline bodies in one contiguous safe group may overlap.
func (a *Agent) executeBatch(ctx context.Context, batch []invocation) error {
	limit := max(1, a.options.MaxParallelToolCalls)
	var denied atomic.Bool
	run := func(c *invocation) {
		if denied.Load() {
			c.result = session.ToolResultData{CallID: c.data.CallID, IsError: true, Output: "Skipped after a policy denial in this batch. Do not retry without authorization."}
			return
		}
		a.invoke(ctx, c)
		if a.options.StopBatchOnDenial && c.denied {
			denied.Store(true)
		}
	}
	for start := 0; start < len(batch); {
		end := start
		for end < len(batch) {
			c := &batch[end]
			if !c.resolved && !denied.Load() && ctx.Err() == nil && a.pipeline != nil && tools.ToolAllowed(ctx, c.data.Tool) {
				c.resolved = true
				c.tool = a.findTool(c.data.Tool)
			}
			if limit == 1 || c.tool == nil || !c.tool.ParallelSafe {
				if start == end {
					end++
				}
				break
			}
			end++
		}
		group := batch[start:end]
		for i, c := range group {
			if _, err := a.log.Append(c.data); err != nil {
				for _, open := range group[:i] {
					_, _ = a.log.Append(session.ToolResultData{CallID: open.data.CallID, IsError: true, Output: tools.AbortedBeforeDispatchMessage})
				}
				return err
			}
		}
		if len(group) == 1 {
			run(&group[0])
		} else {
			var next atomic.Int64
			var wg sync.WaitGroup
			for range min(limit, len(group)) {
				wg.Go(func() {
					for {
						i := int(next.Add(1) - 1)
						if i >= len(group) {
							return
						}
						run(&group[i])
					}
				})
			}
			wg.Wait()
		}
		for _, c := range group {
			if _, err := a.log.Append(c.result); err != nil {
				return err
			}
		}
		start = end
	}
	return ctx.Err()
}

func (a *Agent) invoke(ctx context.Context, c *invocation) {
	c.result.CallID = c.data.CallID
	defer func() {
		if recovered := recover(); recovered != nil {
			c.result.IsError = true
			c.result.Output = fmt.Sprintf("tool pipeline %q panicked: %v", c.data.Tool, recovered)
		}
	}()
	if ctx.Err() != nil {
		c.result.IsError = true
		c.result.Output = tools.AbortedBeforeDispatchMessage
		return
	}
	if a.pipeline == nil {
		c.result.IsError = true
		c.result.Output = "tool pipeline missing"
		return
	}
	req := &tools.ToolCallRequest{CallID: c.data.CallID, Tool: c.data.Tool, Input: c.input}
	res := a.pipeline.Run(WithInitiator(ctx, a.ID, "executeTool"), req, c.tool)
	c.denied = res.IsError && res.ErrorCode == tools.DeniedCode
	c.result.IsError = res.IsError
	switch {
	case res.IsError && res.Error != "":
		c.result.Output = res.Error
	case res.Value != nil:
		if s, ok := res.Value.(string); ok {
			c.result.Output = s
			return
		}
		data, err := json.Marshal(res.Value)
		if err != nil {
			c.result.IsError = true
			c.result.Output = err.Error()
			return
		}
		c.result.Output = string(data)
	}
}
