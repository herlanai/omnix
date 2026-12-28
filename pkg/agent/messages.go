package agent

import (
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/compaction"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
)

// deriveModelMessages rebuilds model history from durable, effective events.
// Streaming chunks are presentation events; only finalized messages are replayed.
func deriveModelMessages(events []session.SessionEvent) []llm.Message {
	events, _ = currentSeries(events)
	return appendMessages(nil, session.ConversationEvents(events))
}

func appendMessages(messages []llm.Message, effective []session.SessionEvent) []llm.Message {
	calls := map[string]*llm.ToolCall{}
	results := map[string]bool{}
	for _, ev := range effective {
		switch d := ev.Data.(type) {
		case session.ToolCallData:
			var input map[string]any
			if len(d.Input) > 0 {
				if json.Unmarshal(d.Input, &input) != nil {
					continue
				}
			}
			calls[d.CallID.Raw()] = &llm.ToolCall{ID: d.CallID.Raw(), Name: d.Tool, Input: input}
		case session.ToolErrorData:
			results[d.CallID.Raw()] = true
		case session.ToolResultData:
			results[d.CallID.Raw()] = true
		}
	}

	included := map[string]bool{}
	for _, ev := range effective {
		switch d := ev.Data.(type) {
		case session.UserMessageData:
			messages = append(messages, llm.NewUserMessage(d.Content))
		case session.AssistantMessageData:
			m := llm.Message{Role: llm.RoleAssistant}
			if d.Reasoning != "" {
				m.Content = append(m.Content, llm.Reasoning(d.Reasoning))
			}
			if d.Content != "" {
				m.Content = append(m.Content, llm.Text(d.Content))
			}
			for _, id := range d.ToolCallIDs {
				if call := calls[id]; call != nil && results[id] {
					m.Content = append(m.Content, llm.ToolUse(call))
					included[id] = true
				}
			}
			if len(m.Content) > 0 {
				messages = append(messages, m)
			}
		case session.ToolErrorData:
			id := d.CallID.Raw()
			if included[id] {
				messages = append(messages, resultMessage(id, d.Error, true))
			}
		case session.ToolResultData:
			id := d.CallID.Raw()
			if included[id] {
				messages = append(messages, resultMessage(id, d.Output, d.IsError))
			}
		}
	}
	return messages
}

func resultMessage(id, output string, failed bool) llm.Message {
	return llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResult(&llm.ToolResultContent{ToolUseID: id, Content: output, IsError: failed})}}
}

// requestHistory is owned by the serialized driver. A replacement can
// invalidate any prefix. A late result may complete an older declaration.
type requestHistory struct {
	seq            uint64
	series         uint64
	maxResultRunes int
	messages       []llm.Message
	tokens         int
}

func currentSeries(events []session.SessionEvent) ([]session.SessionEvent, uint64) {
	for i := len(events) - 1; i >= 0; i-- {
		if d, ok := events[i].Data.(session.AgentPreStepData); ok && d.StartsRequestSeries {
			return events[i+1:], events[i].Seq
		}
	}
	return events, 0
}

// Limit only the private snapshot. Short outputs stay byte-for-byte identical.
func preview(text string, limit int) string {
	if len(text) <= limit || utf8.RuneCountInString(text) <= limit {
		return text
	}
	marker := utf8.RuneCountInString(compaction.PruneMarker)
	if limit <= marker {
		return string([]rune(text)[:limit-1]) + "…"
	}
	budget := limit - marker
	out, _ := compaction.PruneText(text, limit, (budget+1)/2, budget/2)
	return out
}

func (h *requestHistory) update(log *session.SessionLog) {
	delta := log.EventsAfter(h.seq)
	if len(delta) == 0 {
		return
	}
	last := delta[len(delta)-1].Seq
	delta, series := currentSeries(delta)
	if series != 0 {
		h.series = series
		h.messages = nil
		h.tokens = 0
	}
	var declared map[string]bool
	rebuild := false
	for _, ev := range delta {
		if ev.SurfaceOp != nil && ev.SurfaceOp.Op == session.SurfaceReplace {
			rebuild = true
			break
		}
		switch d := ev.Data.(type) {
		case session.AssistantMessageData:
			if len(d.ToolCallIDs) > 0 && declared == nil {
				declared = make(map[string]bool)
			}
			for _, id := range d.ToolCallIDs {
				declared[id] = true
			}
		case session.ToolResultData:
			rebuild = !declared[d.CallID.Raw()]
		case session.ToolErrorData:
			rebuild = !declared[d.CallID.Raw()]
		}
		if rebuild {
			break
		}
	}
	if rebuild {
		if h.seq != 0 && series == 0 {
			delta = log.EventsAfter(h.series)
			last = delta[len(delta)-1].Seq
		}
		h.messages = nil
		h.tokens = 0
	}
	h.seq = last
	if rebuild {
		delta = session.ConversationEvents(delta)
	}
	h.limitResults(delta)
	h.tokens += compaction.EstimateTokens(delta)
	h.messages = appendMessages(h.messages, delta)
}

// limitResults edits only private event snapshots returned by EventsAfter.
func (h *requestHistory) limitResults(events []session.SessionEvent) {
	if limit := h.maxResultRunes; limit > 0 {
		for i, ev := range events {
			switch d := ev.Data.(type) {
			case session.ToolResultData:
				d.Output = preview(d.Output, limit)
				events[i].Data = d
			case session.ToolErrorData:
				d.Error = preview(d.Error, limit)
				events[i].Data = d
			}
		}
	}
}

func (h *requestHistory) read(log *session.SessionLog, share bool) []llm.Message {
	h.update(log)
	if share {
		return slices.Clip(h.messages)
	}
	// Legacy adapters may retain and mutate nested arguments.
	out := slices.Clone(h.messages)
	for i, m := range out {
		out[i].Content = slices.Clone(m.Content)
		for j, b := range m.Content {
			if b.ToolCall != nil {
				tc := *b.ToolCall
				if tc.Input != nil {
					tc.Input = cloneJSON(tc.Input).(map[string]any)
				}
				out[i].Content[j].ToolCall = &tc
			}
			if b.ToolResult != nil {
				result := *b.ToolResult
				out[i].Content[j].ToolResult = &result
			}
		}
	}
	return out
}

func cloneJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, item := range x {
			m[k] = cloneJSON(item)
		}
		return m
	case []any:
		a := make([]any, len(x))
		for i, item := range x {
			a[i] = cloneJSON(item)
		}
		return a
	default:
		return x
	}
}
