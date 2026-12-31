package model

import (
	"encoding/json"
	"testing"

	"github.com/herlanai/omnix"
)

func TestProviderChoices(t *testing.T) {
	for _, forced := range []bool{false, true} {
		req := omnix.Request{Model: "local", MustCall: forced, Tools: []omnix.Spec{{Name: "save", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)}}}
		p := &provider{kind: "openai"}
		chat := p.payload(req)
		p.kind = "deepseek"
		deepseek := p.payload(req)
		responses, err := responsesInput(req, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, body := range []object{chat, responses} {
			if v, ok := body["parallel_tool_calls"]; ok != forced || forced && v != false {
				t.Error(body)
			}
		}
		for _, body := range []object{chat, deepseek, responses} {
			choice, exists := body["tool_choice"]
			if exists != forced || forced && choice != "required" {
				t.Fatal(body)
			}
		}
		claude := p.messagesPayload(req)
		choice, exists := claude["tool_choice"].(object)
		if exists != forced || forced && (choice["type"] != "any" || choice["disable_parallel_tool_use"] != true) {
			t.Fatal(claude)
		}
	}
}
