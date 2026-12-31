package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/llm"
)

func TestSkillGradingRejectsGuessing(t *testing.T) {
	for _, s := range skillCases() {
		if s.Category != "skills" {
			continue
		}
		if r := evaluate(t.Context(), s, nil, "offline"); r.Status != "pass" {
			t.Fatalf("reference run: %+v", r)
		}
		switch s.ID {
		case "skill-select":
			// A correct label with no call cannot pass.
			s.Script = []reply{say("RM-0812/V6")}
		case "skill-chain":
			// The second call must be based on the first result.
			s.Script = []reply{
				calls(call("skill", map[string]any{"name": "parcel-route"}), call("skill", map[string]any{"name": "label-m7"})),
				say("K9-413"),
			}
		default:
			t.Fatalf("missing negative test for %s", s.ID)
		}
		r := evaluate(t.Context(), s, nil, "offline")
		if r.Status != "fail" || len(r.Checks) != 2 || r.Checks[0].Pass || !r.Checks[1].Pass {
			t.Errorf("incorrect grading: %+v", r)
		}
	}
}

func TestInventoryEvidenceHandoff(t *testing.T) {
	for _, s := range skillCases() {
		if s.ID != "workflow-handoff" {
			continue
		}
		plan := s.Script[0]
		s.Script[0] = func(req llm.ChatRequest) []llm.StreamChunk {
			if len(req.Tools) != 1 || req.Tools[0].Name != "submit_order" || strings.Contains(req.Messages[0].Content[0].Text, "stock.csv") {
				t.Error("planner should only see the skill catalog and goal")
			}
			return plan(req)
		}
		s.Script[3] = func(req llm.ChatRequest) []llm.StreamChunk {
			var in struct {
				Previous []struct{ Skill, Summary, Evidence string }
			}
			if len(req.Tools) != 0 || json.Unmarshal([]byte(req.Messages[0].Content[0].Text), &in) != nil || len(in.Previous) != 1 ||
				in.Previous[0].Skill != "inventory" || in.Previous[0].Summary != "32" || in.Previous[0].Evidence != "stock.csv:3" {
				t.Error("missing or incorrect tool-free handoff")
			}
			return say(`{"status":"complete","summary":"18","evidence":"stock.csv:3"}`)(req)
		}
		if r := evaluate(t.Context(), s, nil, "offline"); r.Status != "pass" || r.Requests != 4 || len(r.Answers) != 2 {
			t.Fatalf("handoff failed: %+v", r)
		}
		s.Script[2] = say(`{"status":"complete","summary":"32","evidence":"stock.csv:2"}`)
		if r := evaluate(t.Context(), s, nil, "offline"); r.Status != "fail" || r.Requests != 3 {
			t.Fatalf("incorrect citation should block dispatch: %+v", r)
		}
		s.Script[0] = calls(call("submit_order", map[string]any{"stages": []any{
			map[string]any{"do": "inventory", "group": 0}, map[string]any{"do": "restock", "group": 0},
		}}))
		if r := evaluate(t.Context(), s, nil, "offline"); r.Status != "fail" || r.Requests != 1 {
			t.Fatalf("parallel plan should stop before dispatch: %+v", r)
		}
		return
	}
	t.Fatal("missing workflow-handoff")
}
