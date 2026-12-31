package model

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/internal/netx"
)

type block struct {
	Kind    string          `json:"type"`
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Text    string          `json:"text"`
	Input   json.RawMessage `json:"input"`
	Partial string          `json:"partial_json"`
	Stop    string          `json:"stop_reason"`
}
type accounting struct {
	Input   int `json:"input_tokens"`
	Output  int `json:"output_tokens"`
	Read    int `json:"cache_read_input_tokens"`
	Created int `json:"cache_creation_input_tokens"`
}

func (c accounting) usage() omnix.Usage {
	return omnix.Usage{Input: c.Input + c.Read + c.Created, Output: c.Output, Cached: c.Read}
}

type messageResponse struct {
	Stop    string     `json:"stop_reason"`
	Content []block    `json:"content"`
	Usage   accounting `json:"usage"`
}

func (p *provider) messagesPayload(r omnix.Request) object {
	type turn struct {
		Role    string   `json:"role"`
		Content []object `json:"content"`
	}
	var turns []turn
	for _, m := range r.Messages {
		role := m.Role
		var parts []object
		if role == "tool" {
			role = "user"
			parts = append(parts, object{"type": "tool_result", "tool_use_id": m.CallID, "content": m.Text, "is_error": m.Failed})
		} else {
			if m.Text != "" {
				parts = append(parts, object{"type": "text", "text": m.Text})
			}
			for _, c := range m.Calls {
				parts = append(parts, object{"type": "tool_use", "id": c.ID, "name": c.Name, "input": c.Input})
			}
		}
		if len(turns) == 0 || turns[len(turns)-1].Role != role {
			turns = append(turns, turn{Role: role})
		}
		last := &turns[len(turns)-1]
		last.Content = append(last.Content, parts...)
	}
	limit := r.MaxTokens
	if limit == 0 {
		limit = 4096
	}
	body := object{"model": r.Model, "max_tokens": limit, "messages": turns, "stream": !p.cfg.JSON}
	if r.System != "" {
		body["system"] = r.System
	}
	if len(r.Tools) > 0 {
		var defs []object
		for _, s := range r.Tools {
			defs = append(defs, object{"name": s.Name, "description": s.Description, "input_schema": s.Parameters})
		}
		body["tools"] = defs
		if r.MustCall {
			body["tool_choice"] = object{"type": "any", "disable_parallel_tool_use": true}
		}
	}
	return body
}

func (p *provider) messages(ctx context.Context, req omnix.Request) (omnix.Reply, error) {
	h := make(http.Header)
	h.Set("x-api-key", p.cfg.APIKey)
	h.Set("anthropic-version", "2023-06-01")
	body, err := p.post(ctx, "/messages", h, p.messagesPayload(req))
	if err != nil {
		return omnix.Reply{}, err
	}
	defer body.Close()
	var m messageResponse
	if p.cfg.JSON {
		err = netx.Decode(body, maxResponse, &m)
	} else {
		var active *block
		var input, text strings.Builder
		var started bool
		bad := errors.New("model: invalid Messages event sequence")
		err = events(ctx, body, func(data string) (bool, error) {
			var e struct {
				Type    string          `json:"type"`
				Index   int             `json:"index"`
				Start   block           `json:"content_block"`
				Delta   block           `json:"delta"`
				Message messageResponse `json:"message"`
				Usage   accounting      `json:"usage"`
			}
			if json.Unmarshal([]byte(data), &e) != nil {
				return false, bad
			}
			if e.Type == "ping" {
				return false, nil
			}
			if !started && e.Type != "message_start" {
				return false, bad
			}
			switch e.Type {
			case "message_start":
				if started || len(e.Message.Content) != 0 {
					return false, bad
				}
				started = true
				m.Usage = e.Message.Usage
			case "content_block_start":
				if active != nil || e.Index != len(m.Content) || m.Stop != "" {
					return false, bad
				}
				active = &e.Start
				input.Reset()
				text.Reset()
				text.WriteString(active.Text)
			case "content_block_delta":
				if active == nil || e.Index != len(m.Content) {
					return false, bad
				}
				switch {
				case active.Kind == "text" && e.Delta.Kind == "text_delta":
					text.WriteString(e.Delta.Text)
					if req.Delta != nil {
						req.Delta(e.Delta.Text)
					}
				case active.Kind == "tool_use" && e.Delta.Kind == "input_json_delta":
					input.WriteString(e.Delta.Partial)
				default:
					return false, bad
				}
			case "content_block_stop":
				if active == nil || e.Index != len(m.Content) {
					return false, bad
				}
				if input.Len() > 0 {
					active.Input = json.RawMessage(input.String())
				}
				active.Text = text.String()
				m.Content = append(m.Content, *active)
				active = nil
			case "message_delta":
				if active != nil || m.Stop != "" {
					return false, bad
				}
				m.Stop = e.Delta.Stop
				m.Usage.Output = e.Usage.Output
			case "message_stop":
				if active != nil || m.Stop == "" {
					return false, bad
				}
				return true, nil
			default:
				return false, bad
			}
			return false, nil
		})
	}
	if err != nil {
		return omnix.Reply{Usage: m.Usage.usage()}, err
	}
	reply := omnix.Reply{Usage: m.Usage.usage()}
	var text strings.Builder
	for _, b := range m.Content {
		switch b.Kind {
		case "text":
			text.WriteString(b.Text)
			if p.cfg.JSON && req.Delta != nil {
				req.Delta(b.Text)
			}
		case "tool_use":
			if !json.Valid(b.Input) {
				return omnix.Reply{Usage: reply.Usage}, errors.New("model: invalid Messages tool input")
			}
			reply.Calls = append(reply.Calls, omnix.Call{ID: b.ID, Name: b.Name, Input: b.Input})
		default:
			return omnix.Reply{Usage: reply.Usage}, errors.New("model: unsupported Messages content block")
		}
	}
	reply.Text = text.String()
	return validate(reply, m.Stop)
}
