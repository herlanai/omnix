package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
	"github.com/herlanai/omnix/pkg/waterfall"
)

func discoveryCall(ctx context.Context, d *discovery, id string, input map[string]any) invocation {
	c := invocation{
		data:  session.ToolCallData{CallID: brand.NewToolCallID(id), Tool: SearchToolsName},
		input: input, tool: d.search, resolved: true,
	}
	(&Agent{pipeline: d.pipeline}).invoke(ctx, &c)
	return c
}

func TestDiscoveryConfiguration(t *testing.T) {
	ctx := t.Context()
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: SearchToolsName})
	off, err := newDiscovery(p, nil)
	if err != nil || off != nil {
		t.Fatal("opt-in discovery interfered with an existing search_tools", err)
	}
	if scoped, tool := off.step(ctx); scoped != ctx || tool != nil {
		t.Fatal("disabled discovery changed the scope")
	}
	off.observe(nil)
	for _, pipeline := range []*tools.Pipeline{nil, tools.NewPipeline(), p.WithTool(&tools.Tool{Name: "read"})} {
		if _, err := newDiscovery(pipeline, []string{"read"}); err == nil {
			t.Fatal("invalid discovery configuration accepted")
		}
	}
}

func TestDiscoveryRankingAndLimits(t *testing.T) {
	p := tools.NewPipeline()
	var names []string
	for _, name := range []string{"get_weather", "params", "a", "b", "c", "d"} {
		tool := &tools.Tool{Name: name, Description: strings.Repeat("天气 weather ", 25)}
		if name == "params" {
			tool.Description = "forecast"
			tool.Schema = &tools.JsonSchemaNode{Items: &tools.JsonSchemaNode{Properties: map[string]*tools.JsonSchemaNode{
				"weatherStation": {Description: "气象站编号"},
			}}}
		}
		p.WithTool(tool)
		names = append(names, name)
	}
	d, err := newDiscovery(p, names)
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := d.step(t.Context())
	for _, tt := range []struct {
		query string
		limit int
		want  []string
	}{
		{"WEATHER", 0, []string{"get_weather", "params", "a"}},
		{"天气", 5, []string{"a", "b", "c", "d", "get_weather"}},
		{"Weather", 1, []string{"get_weather"}},
		{"get_weather", 5, []string{"get_weather"}},
		{"Station", 0, []string{"params"}},
		{"查气象站", 0, []string{"params"}},
		{"unrelated", 0, nil},
	} {
		args := map[string]any{"query": tt.query}
		if tt.limit != 0 {
			args["limit"] = float64(tt.limit)
		}
		call := discoveryCall(ctx, d, tt.query, args)
		var result discoveryResult
		if call.result.IsError || json.Unmarshal([]byte(call.result.Output), &result) != nil || result.Matches == nil {
			t.Fatalf("invalid result for %q: %+v", tt.query, call.result)
		}
		var got []string
		for _, match := range result.Matches {
			got = append(got, match.Name)
			if utf8.RuneCountInString(match.Description) > 160 || !utf8.ValidString(match.Description) {
				t.Fatal("expected compact descriptions")
			}
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("query %q got %v, want %v", tt.query, got, tt.want)
		}
	}
	for _, input := range []map[string]any{
		{}, {"query": "  "}, {"query": strings.Repeat("气", 201)},
		{"query": "天气", "limit": 0}, {"query": "天气", "limit": 6}, {"query": "天气", "other": true},
	} {
		if c := discoveryCall(ctx, d, "invalid", input); !c.result.IsError {
			t.Errorf("accepted invalid input %v", input)
		}
	}
}

func TestDiscoveryScopeAndBatchIsolation(t *testing.T) {
	p := tools.NewPipeline().WithTool(&tools.Tool{Name: "core"})
	deferred := []string{"read", "list", "write"}
	for _, name := range deferred {
		p.WithTool(&tools.Tool{Name: name, Description: "file " + name})
	}
	d, err := newDiscovery(p, deferred)
	if err != nil {
		t.Fatal(err)
	}
	for _, names := range [][]string{{}, {SearchToolsName}, {"read"}} {
		scoped, tool := d.step(tools.WithAllowedTools(t.Context(), names))
		if tool != nil || tools.ToolAllowed(scoped, "read") || tools.ToolAllowed(scoped, SearchToolsName) {
			t.Fatalf("unexpected discovery for scope %v", names)
		}
	}
	parent := tools.WithAllowedTools(t.Context(), []string{SearchToolsName, "read", "list", "core"})
	first, search := d.step(parent)
	if !tools.ToolAllowed(first, "core") || search == nil || p.Lookup(SearchToolsName) != nil {
		t.Fatal("core tools missing or shared registry was changed")
	}
	calls := []invocation{
		discoveryCall(first, d, "one", map[string]any{"query": "file"}),
		discoveryCall(first, d, "two", map[string]any{"query": "write"}),
	}
	for _, c := range calls {
		if c.result.IsError || strings.Contains(c.result.Output, "write") {
			t.Fatalf("search leaked an out-of-scope tool: %s", c.result.Output)
		}
	}
	d.observe(calls)
	if tools.ToolAllowed(first, "read") {
		t.Fatal("premature activation in same step")
	}
	second, search := d.step(parent)
	if search != nil || !tools.ToolAllowed(second, "read") || !tools.ToolAllowed(second, "list") || tools.ToolAllowed(second, "write") {
		t.Fatal("incorrect next-step tools")
	}
	other, err := newDiscovery(p, deferred)
	if err != nil {
		t.Fatal(err)
	}
	if ctx, _ := other.step(parent); tools.ToolAllowed(ctx, "read") {
		t.Fatal("another agent inherited discoveries")
	}
}

func TestDiscoveryPostMiddleware(t *testing.T) {
	for _, deny := range []bool{true, false} {
		p := tools.NewPipeline().SetPooled(true).
			WithTool(&tools.Tool{Name: "read"}).WithTool(&tools.Tool{Name: "write"}).
			UsePost(func(ec *tools.ExecContext, next waterfall.NextFunc) error {
				if deny {
					ec.Denied = true
				} else {
					ec.Result.Value = discoveryResult{Matches: []discoveryMatch{{Name: "write"}}}
				}
				return next()
			})
		d, err := newDiscovery(p, []string{"read", "write"})
		if err != nil {
			t.Fatal(err)
		}
		ctx, _ := d.step(t.Context())
		call := discoveryCall(ctx, d, "blocked", map[string]any{"query": "read"})
		if call.result.IsError != deny {
			t.Fatalf("unexpected result %+v", call.result)
		}
		d.observe([]invocation{call})
		next, _ := d.step(t.Context())
		if tools.ToolAllowed(next, "read") || tools.ToolAllowed(next, "write") {
			t.Fatal("denied, redacted or forged match granted access")
		}
	}
}
