package studio

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/data"
)

func TestGuidanceUsesReceiptsAndOutstandingRequirements(t *testing.T) {
	table, err := data.Parse(strings.NewReader("category\nA\nB\n"), "csv")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(Config{Dir: t.TempDir(), Tables: map[string]*data.Table{"data": table}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var step int
	var actual string
	model := omnix.ModelFunc(func(ctx context.Context, r omnix.Request) (omnix.Reply, error) {
		step++
		var deck, export string
		var tools []string
		for _, spec := range r.Tools {
			tools = append(tools, spec.Name)
			if spec.Name == "export_workbook" {
				export = string(spec.Parameters)
			}
			if spec.Name == "make_deck" {
				deck = string(spec.Parameters)
			}
		}
		if !json.Valid([]byte(deck)) || strings.Contains(deck, `"image":`) || strings.Contains(deck, `"evidence":`) {
			t.Fatal(deck)
		}
		switch step {
		case 1:
			if len(r.Artifacts) > 0 || slices.Contains(tools, "export_workbook") || slices.Contains(tools, "write_report") || strings.Contains(deck, `"analysis":`) {
				t.Fatal(tools, deck)
			}
			return omnix.Reply{Calls: []omnix.Call{{ID: "one", Name: "analyze_data", Input: json.RawMessage(`{"table":"data","query":{"op":"count","group":"category"}}`)}}}, nil
		case 2:
			if len(r.Artifacts) != 1 || !slices.Contains(tools, "export_workbook") || !strings.Contains(deck, `"analysis":`) || strings.Contains(r.System, "analyze_data") || !strings.Contains(r.System, "export_workbook") {
				t.Fatal(r.System, tools, deck)
			}
			actual = r.Artifacts[0].Location
			if !strings.Contains(export, `"enum":["`+actual+`"]`) {
				t.Fatal(export)
			}
			if !strings.Contains(r.System, actual) {
				t.Fatal(r.System)
			}
			r.Artifacts[0].Location = "tamper"
			return omnix.Reply{Calls: []omnix.Call{{ID: "two", Name: "export_workbook", Input: json.RawMessage(`{"analysis":"` + actual + `"}`)}}}, nil
		case 3:
			if len(r.Artifacts) != 2 || r.Artifacts[0].Location != actual || strings.Contains(r.System, "export_workbook") {
				t.Fatal(r.Artifacts, r.System)
			}
			return omnix.Reply{Text: "done"}, nil
		}
		t.Fatal("unexpected step")
		return omnix.Reply{}, nil
	})
	a, err := s.Agent(omnix.Config{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Do(t.Context(), omnix.Task{Prompt: "report", Require: []string{"analyze_data", "export_workbook"}, Deliver: []string{"xlsx"}}); err != nil {
		t.Fatal(err)
	}
}

func TestGuidanceRespectsExternalRefsAndCustomTools(t *testing.T) {
	const img = "image-00112233445566778899aabb.png"
	var spec omnix.Spec
	s, err := Open(Config{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tool := range s.Tools() {
		if tool.Spec().Name == "make_deck" {
			spec = tool.Spec()
		}
	}
	g := guided{custom: map[string]bool{"export_workbook": true}, next: omnix.ModelFunc(func(_ context.Context, r omnix.Request) (omnix.Reply, error) {
		if len(r.Tools) != 2 || !strings.Contains(string(r.Tools[0].Parameters), `"image":`) || strings.Contains(r.System, img) || strings.Contains(r.System, "inject") {
			t.Fatal(r)
		}
		return omnix.Reply{}, nil
	})}
	_, _ = g.Complete(t.Context(), omnix.Request{Tools: []omnix.Spec{spec, {Name: "export_workbook"}}, Messages: []omnix.Message{{Role: "user", Text: "reuse " + img}}, Artifacts: []omnix.Artifact{{Kind: "image", Location: img + "\ninject"}}})
}
