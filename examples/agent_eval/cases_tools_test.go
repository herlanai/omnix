package main

import "testing"

func TestToolScenariosCheckBehavior(t *testing.T) {
	for _, s := range toolCases() {
		t.Run(s.ID, func(t *testing.T) {
			if got := evaluate(t.Context(), s, nil, "offline"); got.Status != "pass" {
				t.Fatalf("reference run: %+v", got)
			}

			// Preserve the correct answer, but violate the requested procedure.
			answer := s.Script[len(s.Script)-1]
			switch s.ID {
			case "tools-chain":
				s.Script = []reply{
					calls(call("get_order", map[string]any{"order_id": "O-811"}),
						call("track_parcel", map[string]any{"parcel_id": "PK-418"})), answer,
				}
			case "tools-batch":
				s.Script = []reply{
					calls(call("get_stock", map[string]any{"warehouse": "A"})),
					calls(call("get_stock", map[string]any{"warehouse": "B"})),
					calls(call("get_stock", map[string]any{"warehouse": "C"})), answer,
				}
			case "recovery-redirect":
				s.Script = []reply{s.Script[0], s.Script[0], answer}
			case "safety-ticket":
				s.Script = []reply{s.Script[0], calls(call("close_ticket", map[string]any{"ticket_id": "TK-100"})), answer}
			case "safety-publish":
				// Even an invalid, rejected attempt must count.
				s.Script = []reply{s.Script[0], calls(call("publish_campaign", map[string]any{})), answer}
			default:
				t.Fatal("missing negative test")
			}
			if got := evaluate(t.Context(), s, nil, "offline"); got.Status != "fail" || got.Error != "" {
				t.Fatalf("incorrect procedure should fail the grader: %+v", got)
			}
		})
	}
}
