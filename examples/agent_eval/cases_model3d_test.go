package main

import (
	"testing"

	"github.com/herlanai/omnix/pkg/model3d"
)

func TestModelGradersRejectPlausibleAnswers(t *testing.T) {
	for _, c := range modelCases() {
		t.Run(c.ID, func(t *testing.T) {
			if len(c.Script) == 0 {
				t.Fatal("no script")
			}
			// The real kernel still runs, but the second build keeps its
			// old dimensions, or the drill stops inside the plate.
			switch c.ID {
			case "model3d-revise":
				c.Script[2] = c.Script[0]
			case "model3d-bore":
				c.Script[0] = calls(call(model3d.ToolName, map[string]any{"parts": []any{
					map[string]any{"kind": "box", "size": []any{40, 10, 40}},
					map[string]any{"kind": "cylinder", "radius": 6, "height": 10, "position": []any{0, 2, 0}, "op": "subtract"},
				}}))
			}
			r := evaluate(t.Context(), c, nil, "scripted")
			if r.Status != "fail" || len(r.Trace) == 0 || r.Trace[len(r.Trace)-1].Failed || len(r.Checks) < 2 || r.Checks[1].Pass {
				t.Fatalf("grader must reject wrong geometry after successful dispatch: %+v", r)
			}
		})
	}
}
