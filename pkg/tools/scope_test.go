package tools

import (
	"context"
	"testing"

	"github.com/herlanai/omnix/pkg/coderuntime"
	"github.com/herlanai/omnix/pkg/waterfall"
)

type bindingRuntime struct{ t *testing.T }

func (r bindingRuntime) Language() string  { return "test" }
func (r bindingRuntime) Isolation() string { return "test" }
func (r bindingRuntime) Run(req *coderuntime.RunRequest) (*coderuntime.RunResult, error) {
	dispatch := req.Bindings[0].Functions["__dispatch__"]
	for _, ctx := range []context.Context{req.Ctx, context.Background()} {
		if _, err := dispatch(ctx, map[string]any{"name": "write"}); err == nil {
			r.t.Error("nested call bypassed scope")
		}
		if v, err := dispatch(ctx, map[string]any{"name": "read"}); err != nil || v != "ok" {
			r.t.Errorf("allowed binding: %v %v", v, err)
		}
	}
	return &coderuntime.RunResult{}, nil
}

func TestToolScopeEnforcedAcrossBindingsAndMiddleware(t *testing.T) {
	for _, pooled := range []bool{false, true} {
		p := NewPipeline().SetPooled(pooled)
		ctx := WithAllowedTools(t.Context(), []string{"read", RunCodeName})
		ctx = WithAllowedTools(ctx, []string{"read", "write", RunCodeName})
		lookup := func(name string) (*Tool, bool) {
			if name != "read" {
				t.Errorf("resolved %q", name)
			}
			return &Tool{Name: name, Execute: func(context.Context, map[string]any) (any, error) { return "ok", nil }}, true
		}
		p.WithTool(NewRunCodeTool(bindingRuntime{t}, lookup, p))
		p.UsePre(func(ec *ExecContext, next waterfall.NextFunc) error {
			ec.Ctx = context.Background()
			return next()
		})
		res := p.Run(ctx, &ToolCallRequest{Tool: RunCodeName, Input: map[string]any{"code": "read()", "description": "read"}}, nil)
		if res.IsError || p.Lookup("read") != nil {
			t.Fatalf("result=%+v registry=%v", res, p.Tools())
		}
		write := &Tool{Name: "write", Execute: func(context.Context, map[string]any) (any, error) {
			t.Error("write executed")
			return nil, nil
		}}
		p.WithTool(write)
		if !p.Run(ctx, &ToolCallRequest{Tool: "read"}, write).IsError {
			t.Error("accepted forbidden implementation")
		}
		p.UsePre(func(ec *ExecContext, next waterfall.NextFunc) error {
			ec.Request.Tool = "write"
			return next()
		})
		if !p.Run(ctx, &ToolCallRequest{Tool: "read"}, nil).IsError {
			t.Error("accepted rewritten request")
		}
	}
}
