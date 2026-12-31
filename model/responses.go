package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/internal/netx"
)

// Responses replays the full output array. Discarding the original item IDs,
// phase or opaque reasoning would break some multi-step conversations.
func responsesInput(r omnix.Request, stream bool) (object, error) {
	var input []any
	for _, m := range r.Messages {
		switch m.Role {
		case "assistant":
			if len(m.Replay) > 0 {
				var items []json.RawMessage
				if json.Unmarshal(m.Replay, &items) != nil || len(items) == 0 {
					return nil, errors.New("responses: invalid replay context")
				}
				for _, item := range items {
					input = append(input, item)
				}
				continue
			}
			if m.Text != "" {
				input = append(input, object{"role": "assistant", "content": m.Text})
			}
			for _, c := range m.Calls {
				input = append(input, object{"type": "function_call", "call_id": c.ID, "name": c.Name, "arguments": string(c.Input)})
			}
		case "tool":
			value := m.Text
			if m.Failed {
				value = "Tool error: " + value
			}
			input = append(input, object{"type": "function_call_output", "call_id": m.CallID, "output": value})
		case "user":
			input = append(input, object{"role": "user", "content": m.Text})
		default:
			return nil, errors.New("responses: unsupported message role")
		}
	}
	out := object{"model": r.Model, "input": input, "store": false, "stream": stream}
	if r.System != "" {
		out["instructions"] = r.System
	}
	if r.MaxTokens > 0 {
		out["max_output_tokens"] = r.MaxTokens
	}
	if len(r.Tools) > 0 {
		defs := make([]object, 0, len(r.Tools))
		for _, s := range r.Tools {
			defs = append(defs, object{"type": "function", "name": s.Name, "description": s.Description, "parameters": s.Parameters, "strict": false})
		}
		out["tools"] = defs
		if r.MustCall {
			out["tool_choice"] = "required"
			out["parallel_tool_calls"] = false
		}
	}
	return out, nil
}

type response struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Output json.RawMessage `json:"output"`
	Error  json.RawMessage `json:"error"`
	Usage  struct {
		Input   int `json:"input_tokens"`
		Output  int `json:"output_tokens"`
		Details struct {
			Cached int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

func (r response) reply() (omnix.Reply, error) {
	var usage = omnix.Usage{Input: r.Usage.Input, Output: r.Usage.Output, Cached: r.Usage.Details.Cached}
	partial := omnix.Reply{Usage: usage}
	if r.Status != "completed" || len(r.Error) > 0 && string(r.Error) != "null" {
		return partial, errors.New("responses: response incomplete or unsuccessful")
	}
	var items []struct {
		Type      string `json:"type"`
		Role      string `json:"role"`
		Status    string `json:"status"`
		Name      string `json:"name"`
		ID        string `json:"call_id"`
		Arguments string `json:"arguments"`
		Content   []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(r.Output, &items) != nil {
		return partial, errors.New("responses: invalid output")
	}
	var answer strings.Builder
	var calls []omnix.Call
	for _, item := range items {
		if item.Status != "" && item.Status != "completed" {
			return partial, errors.New("responses: unfinished item")
		}
		switch item.Type {
		case "reasoning":
			continue
		case "message":
			if item.Role != "assistant" {
				return partial, errors.New("responses: unexpected output role")
			}
			for _, part := range item.Content {
				if part.Type != "output_text" {
					return partial, errors.New("responses: refused or unsupported text content")
				}
				answer.WriteString(part.Text)
			}
		case "function_call":
			calls = append(calls, omnix.Call{ID: item.ID, Name: item.Name, Input: json.RawMessage(item.Arguments)})
		default:
			return partial, errors.New("responses: unsupported output item")
		}
	}
	v := omnix.Reply{Text: answer.String(), Calls: calls, Usage: usage, Replay: r.Output}
	if len(calls) > 0 {
		return validate(v, "tool_calls")
	}
	return validate(v, "stop")
}

func (p *provider) respond(ctx context.Context, r omnix.Request) (omnix.Reply, error) {
	req, err := responsesInput(r, !p.cfg.JSON)
	if err != nil {
		return omnix.Reply{}, err
	}
	body, err := p.post(ctx, "/responses", netx.Bearer(p.cfg.APIKey), req)
	if err != nil {
		return omnix.Reply{}, err
	}
	defer body.Close()
	var final response
	if p.cfg.JSON {
		if err = netx.Decode(body, maxResponse, &final); err != nil {
			return omnix.Reply{}, err
		}
		v, err := final.reply()
		if err == nil && v.Text != "" && r.Delta != nil {
			r.Delta(v.Text)
		}
		return v, err
	}
	var id string
	err = events(ctx, body, func(raw string) (bool, error) {
		var event struct {
			Type     string          `json:"type"`
			Delta    json.RawMessage `json:"delta"`
			Response response        `json:"response"`
		}
		if json.Unmarshal([]byte(raw), &event) != nil || event.Type == "" {
			return false, errors.New("responses: invalid event")
		}
		if ref := event.Response.ID; ref != "" {
			if id != "" && id != ref {
				return false, errors.New("responses: mismatched response ID")
			}
			id = ref
		}
		switch event.Type {
		case "response.output_text.delta":
			var text string
			if json.Unmarshal(event.Delta, &text) != nil {
				return false, errors.New("responses: invalid text delta")
			}
			if r.Delta != nil {
				r.Delta(text)
			}
		case "response.completed":
			final = event.Response
			return true, nil
		case "response.incomplete", "response.failed", "response.cancelled", "error":
			final = event.Response
			return false, errors.New("responses: stream failed before completion")
		}
		// Function argument deltas are provisional. Only a completed response
		// can supply executable calls.
		return false, nil
	})
	if err != nil {
		v, _ := final.reply()
		return omnix.Reply{Usage: v.Usage}, err
	}
	return final.reply()
}
