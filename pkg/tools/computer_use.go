package tools

import (
	"context"
	"fmt"
)

// ComputerUseName is the model-visible name of the optional computer control tool.
const ComputerUseName = "computer_use"

// ComputerAction is one validated operation in the host's viewport. Coordinates
// are absolute pixels from the top left. Scroll deltas are relative pixels.
type ComputerAction struct {
	Action string `json:"action"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	ToX    int    `json:"to_x"`
	ToY    int    `json:"to_y"`
	DeltaX int    `json:"delta_x"`
	DeltaY int    `json:"delta_y"`
	Text   string `json:"text,omitempty"`
	Key    string `json:"key,omitempty"`
}

// NewComputerUseTool binds a fixed viewport to an application-provided driver.
// The driver controls access to the target, honors cancellation, manages screenshots,
// and returns a fresh description of the visible layout after each operation.
func NewComputerUseTool(width, height int, execute func(context.Context, ComputerAction) (any, error)) *Tool {
	pixel := func(size int) *JsonSchemaNode {
		return &JsonSchemaNode{Type: TypeInteger, Minimum: new(0.0), Maximum: new(float64(max(size, 1) - 1))}
	}
	schema := &JsonSchemaNode{
		Type: TypeObject, Required: []string{"action"}, AdditionalProperties: new(false),
		Properties: map[string]*JsonSchemaNode{
			"action": {Type: TypeString, Enum: []any{"screenshot", "click", "double_click", "move", "drag", "type", "key", "scroll"}},
			"x":      pixel(width),
			"y":      pixel(height),
			"to_x":   pixel(width),
			"to_y":   pixel(height),
			"text":   {Type: TypeString, MinLength: new(1), MaxLength: new(4096)},
			"key": {Type: TypeString, Enum: []any{
				"Enter", "Tab", "Shift+Tab", "Backspace", "Escape", "Space", "Delete", "Home", "End",
				"ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Control+a",
			}},
			"delta_x": {Type: TypeInteger, Minimum: new(-4096.0), Maximum: new(4096.0)},
			"delta_y": {Type: TypeInteger, Minimum: new(-4096.0), Maximum: new(4096.0)},
		},
	}
	return &Tool{
		Name: ComputerUseName,
		Description: fmt.Sprintf("Control the %d×%d viewport one action at a time. Start with screenshot (no other fields). "+
			"Each action returns the visible layout. Use the latest layout to choose pixel coordinates from the top left. "+
			"click, double_click and move take x,y. drag also takes to_x,to_y. type inserts text at the current focus. "+
			"key presses one key. scroll takes delta_y and optional delta_x (positive down/right). Supply only the fields for that action.", width, height),
		Schema: schema,
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if execute == nil || width <= 0 || height <= 0 {
				return nil, fmt.Errorf("computer_use requires a driver and a positive viewport size")
			}
			// Direct callers can bypass Pipeline's schema validation.
			if err := schema.Validate(input); err != nil {
				return nil, err
			}
			a, err := computerAction(input)
			if err != nil {
				return nil, err
			}
			return execute(ctx, a)
		},
	}
}

// Field presence matters even for zero coordinates. The schema has already
// checked the type and range of each supplied field.
func computerAction(input map[string]any) (ComputerAction, error) {
	a := ComputerAction{Action: input["action"].(string)}
	var fields []string
	switch a.Action {
	case "screenshot":
	case "click", "double_click", "move":
		fields = []string{"x", "y"}
	case "drag":
		fields = []string{"x", "y", "to_x", "to_y"}
	case "type":
		fields = []string{"text"}
	case "key":
		fields = []string{"key"}
	case "scroll":
		fields = []string{"delta_y"}
		if _, ok := input["delta_x"]; ok {
			fields = append(fields, "delta_x")
		}
	}
	for _, field := range fields {
		if _, ok := input[field]; !ok {
			return a, fmt.Errorf("computer_use: %s requires %s", a.Action, field)
		}
	}
	if len(input) != len(fields)+1 {
		return a, fmt.Errorf("computer_use: unexpected fields for %s", a.Action)
	}
	number := func(name string) int {
		value, _ := toFloat(input[name])
		return int(value)
	}
	a.X, a.Y = number("x"), number("y")
	a.ToX, a.ToY = number("to_x"), number("to_y")
	a.DeltaX, a.DeltaY = number("delta_x"), number("delta_y")
	a.Text, _ = input["text"].(string)
	a.Key, _ = input["key"].(string)
	if a.Action == "scroll" && a.DeltaX == 0 && a.DeltaY == 0 {
		return a, fmt.Errorf("computer_use: scroll requires a nonzero delta")
	}
	return a, nil
}
