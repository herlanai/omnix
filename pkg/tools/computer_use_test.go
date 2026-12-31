package tools

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestComputerUseActions(t *testing.T) {
	tool := NewComputerUseTool(800, 600, func(_ context.Context, a ComputerAction) (any, error) {
		return a, nil
	})
	if tool.Name != "computer_use" || tool.ParallelSafe {
		t.Fatalf("unexpected computer tool definition: %+v", tool)
	}
	p := NewPipeline().WithTool(tool)
	for _, tc := range []struct {
		json string
		want ComputerAction
	}{
		{`{"action":"screenshot"}`, ComputerAction{Action: "screenshot"}},
		{`{"action":"click","x":0,"y":599}`, ComputerAction{Action: "click", Y: 599}},
		{`{"action":"double_click","x":799,"y":0}`, ComputerAction{Action: "double_click", X: 799}},
		{`{"action":"move","x":0,"y":0}`, ComputerAction{Action: "move"}},
		{`{"action":"drag","x":2,"y":3,"to_x":799,"to_y":599}`, ComputerAction{Action: "drag", X: 2, Y: 3, ToX: 799, ToY: 599}},
		{`{"action":"type","text":"准备 🧪"}`, ComputerAction{Action: "type", Text: "准备 🧪"}},
		{`{"action":"key","key":"Shift+Tab"}`, ComputerAction{Action: "key", Key: "Shift+Tab"}},
		{`{"action":"scroll","delta_y":-4096}`, ComputerAction{Action: "scroll", DeltaY: -4096}},
		{`{"action":"scroll","delta_y":0,"delta_x":4096}`, ComputerAction{Action: "scroll", DeltaX: 4096}},
	} {
		input := ParseArguments(tc.json).(map[string]any)
		result := p.Run(t.Context(), &ToolCallRequest{Tool: ComputerUseName, Input: input}, nil)
		if result.IsError || result.Value != tc.want {
			t.Fatalf("%s: got %+v, want %+v", tc.json, result, tc.want)
		}
	}
	got, err := tool.Execute(t.Context(), map[string]any{"action": "click", "x": 7, "y": 0})
	if err != nil || got != (ComputerAction{Action: "click", X: 7}) {
		t.Fatalf("native integer coordinates: %+v, %v", got, err)
	}
	data, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(data), `"y":0`) {
		t.Fatalf("zero coordinate missing from %s: %v", data, err)
	}
}

func TestComputerUseRejectsInvalidInput(t *testing.T) {
	tool := NewComputerUseTool(800, 600, func(context.Context, ComputerAction) (any, error) {
		t.Fatal("driver called on rejected input")
		return nil, nil
	})
	for _, input := range []map[string]any{
		nil, {}, {"action": "launch"}, {"action": nil},
		{"action": "screenshot", "x": 0}, {"action": "screenshot", "unknown": ""},
		{"action": "click", "x": 0}, {"action": "click", "x": 0, "to_y": 0},
		{"action": "click", "x": -1, "y": 0}, {"action": "click", "x": 800, "y": 0},
		{"action": "double_click", "x": 1, "y": 600}, {"action": "move", "x": 1.25, "y": 5},
		{"action": "move", "x": "0", "y": 5}, {"action": "move", "x": math.Inf(1), "y": 1},
		{"action": "move", "x": 0, "y": math.NaN()},
		{"action": "drag", "x": 1, "y": 1, "to_x": 2},
		{"action": "drag", "x": 1, "y": 1, "to_x": 2, "to_y": 600},
		{"action": "type", "text": ""}, {"action": "type", "text": strings.Repeat("字", 4097)},
		{"action": "type", "text": 2}, {"action": "key", "key": "Meta+Q"},
		{"action": "key", "key": "Enter", "text": "hi"},
		{"action": "scroll", "delta_x": 1}, {"action": "scroll", "delta_y": 0},
		{"action": "scroll", "delta_y": 1, "delta_x": -4097},
	} {
		if value, err := tool.Execute(t.Context(), input); err == nil || value != nil {
			t.Errorf("accepted %+v", input)
		}
	}
	denied := WithAllowedTools(t.Context(), []string{})
	req := &ToolCallRequest{Tool: ComputerUseName, Input: map[string]any{"action": "screenshot"}}
	if result := NewPipeline().WithTool(tool).Run(denied, req, nil); !result.IsError {
		t.Fatal("tool ran outside scope")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := tool.Execute(ctx, req.Input); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled call: %v", err)
	}
}

func TestComputerUseDriver(t *testing.T) {
	input := map[string]any{"action": "screenshot"}
	failure := errors.New("target closed")
	driver := func(ctx context.Context, a ComputerAction) (any, error) {
		if ctx != t.Context() || a.Action != "screenshot" {
			t.Fatal("expected the caller's context and screenshot request")
		}
		return nil, failure
	}
	for _, tool := range []*Tool{NewComputerUseTool(0, 10, driver), NewComputerUseTool(10, -1, driver), NewComputerUseTool(10, 10, nil)} {
		if _, err := tool.Execute(t.Context(), input); err == nil || errors.Is(err, failure) {
			t.Fatal("invalid driver configuration reached execution")
		}
	}
	if _, err := NewComputerUseTool(10, 10, driver).Execute(t.Context(), input); !errors.Is(err, failure) {
		t.Fatalf("driver error lost: %v", err)
	}
}
