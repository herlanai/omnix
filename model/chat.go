package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/internal/netx"
)

type object = map[string]any

type chatAction struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatPiece struct {
	Text      string       `json:"content"`
	Reasoning string       `json:"reasoning_content"`
	Calls     []chatAction `json:"tool_calls"`
}

type completion struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Delta   chatPiece `json:"delta"`
		Message chatPiece `json:"message"`
		Finish  string    `json:"finish_reason"`
		Index   int       `json:"index"`
	} `json:"choices"`
	Usage *struct {
		Input   int `json:"prompt_tokens"`
		Output  int `json:"completion_tokens"`
		Hits    int `json:"prompt_cache_hit_tokens"`
		Details struct {
			Cached int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

func (p *provider) payload(r omnix.Request) object {
	messages := make([]object, 0, len(r.Messages)+1)
	if r.System != "" {
		messages = append(messages, object{"role": "system", "content": r.System})
	}
	for _, m := range r.Messages {
		msg := object{"role": m.Role, "content": m.Text}
		if m.Role == "tool" {
			msg["tool_call_id"] = m.CallID
			if m.Failed {
				msg["content"] = "Tool error: " + m.Text
			}
		}
		if len(m.Calls) > 0 {
			actions := make([]object, 0, len(m.Calls))
			for _, call := range m.Calls {
				actions = append(actions, object{"id": call.ID, "type": "function", "function": object{"name": call.Name, "arguments": string(call.Input)}})
			}
			msg["tool_calls"] = actions
		}
		if p.kind == "deepseek" && m.Reasoning != "" {
			msg["reasoning_content"] = m.Reasoning
		}
		messages = append(messages, msg)
	}
	body := object{"model": r.Model, "messages": messages, "stream": !p.cfg.JSON}
	if r.MaxTokens > 0 {
		if p.kind == "deepseek" {
			body["max_tokens"] = r.MaxTokens
		} else {
			body["max_completion_tokens"] = r.MaxTokens
		}
	}
	if !p.cfg.JSON {
		body["stream_options"] = object{"include_usage": true}
	}
	if len(r.Tools) > 0 {
		defs := make([]object, 0, len(r.Tools))
		for _, spec := range r.Tools {
			defs = append(defs, object{"type": "function", "function": spec})
		}
		body["tools"] = defs
		if r.MustCall {
			body["tool_choice"] = "required"
			if p.kind == "openai" {
				body["parallel_tool_calls"] = false
			}
		}
	}
	return body
}

type fragments struct {
	id         string
	name, args strings.Builder
}

func (p *provider) chat(ctx context.Context, req omnix.Request) (omnix.Reply, error) {
	body, err := p.post(ctx, "/chat/completions", netx.Bearer(p.cfg.APIKey), p.payload(req))
	if err != nil {
		return omnix.Reply{}, err
	}
	defer body.Close()
	var text, reason strings.Builder
	var usage omnix.Usage
	var finish string
	pending := map[int]*fragments{}
	add := func(frame completion) error {
		if len(frame.Error) > 0 && string(frame.Error) != "null" {
			return errors.New("model: provider stream error")
		}
		if u := frame.Usage; u != nil {
			usage = omnix.Usage{Input: u.Input, Output: u.Output, Cached: max(u.Hits, u.Details.Cached)}
			if len(frame.Choices) == 0 {
				return nil
			}
		}
		if len(frame.Choices) != 1 || frame.Choices[0].Index != 0 || finish != "" {
			return errors.New("model: unexpected chat choice")
		}
		choice := frame.Choices[0]
		finish = choice.Finish
		piece := choice.Delta
		if p.cfg.JSON {
			piece = choice.Message
		}
		if piece.Text != "" {
			text.WriteString(piece.Text)
			if req.Delta != nil {
				req.Delta(piece.Text)
			}
		}
		reason.WriteString(piece.Reasoning)
		for pos, c := range piece.Calls {
			i := c.Index
			if p.cfg.JSON {
				i = pos
			}
			if i < 0 || i >= 1024 || (c.Type != "" && c.Type != "function") {
				return errors.New("model: invalid tool fragment")
			}
			f := pending[i]
			if f == nil {
				f = &fragments{}
				pending[i] = f
			}
			if c.ID != "" {
				if f.id != "" && c.ID != f.id {
					return errors.New("model: conflicting call IDs")
				}
				f.id = c.ID
			}
			f.name.WriteString(c.Function.Name)
			f.args.WriteString(c.Function.Arguments)
		}
		return nil
	}
	if p.cfg.JSON {
		var frame completion
		if err = netx.Decode(body, maxResponse, &frame); err == nil {
			err = add(frame)
		}
	} else {
		err = events(ctx, body, func(data string) (bool, error) {
			if data == "[DONE]" {
				return true, nil
			}
			var frame completion
			if err := json.Unmarshal([]byte(data), &frame); err != nil {
				return false, errors.New("model: malformed chat stream")
			}
			return false, add(frame)
		})
	}
	reply := omnix.Reply{Usage: usage}
	if err != nil {
		return reply, err
	}
	for i := 0; i < len(pending); i++ {
		f := pending[i]
		if f == nil || f.id == "" || f.name.Len() == 0 || !json.Valid([]byte(f.args.String())) {
			return omnix.Reply{Usage: usage}, fmt.Errorf("model: incomplete tool at index %d", i)
		}
		reply.Calls = append(reply.Calls, omnix.Call{ID: f.id, Name: f.name.String(), Input: json.RawMessage(f.args.String())})
	}
	reply.Text = text.String()
	reply.Reasoning = reason.String()
	return validate(reply, finish)
}
