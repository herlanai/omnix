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
	seq             uint64
	series          uint64
	maxResultRunes  int
	maxHistoryRunes int
	maxTurns        int
	turnEnds        []uint64
	messages        []llm.Message
	window          resultWindow
	tokens          int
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
	return shortened(text, limit)
}

// shortened is for text known to exceed the limit. Decode only the retained
// edges; a large result may be reduced to a single marker in later requests.
func shortened(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	marker := compaction.PruneMarker
	head, tail := limit-1, 0
	if n := utf8.RuneCountInString(marker); limit <= n {
		marker = "…"
	} else {
		head, tail = (limit-n+1)/2, (limit-n)/2
	}
	start, end := 0, len(text)
	for range head {
		_, size := utf8.DecodeRuneInString(text[start:])
		start += size
	}
	for range tail {
		_, size := utf8.DecodeLastRuneInString(text[:end])
		end -= size
	}
	return text[:start] + marker + text[end:]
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
		h.turnEnds = nil
		h.messages = nil
		h.window = resultWindow{}
		h.tokens = 0
	}
	var declared map[string]bool
	rebuild := false
	// Advance the private view at a complete turn boundary. Never split a
	// tool batch, a steering exchange or a before-stop continuation. The
	// compactor and overflow retry use the same starting sequence.
	if h.maxTurns > 0 {
		for _, ev := range delta {
			if ev.Type == session.EventTurnEnd {
				h.turnEnds = append(h.turnEnds, ev.Seq)
			}
		}
		if excess := len(h.turnEnds) - h.maxTurns; excess > 0 {
			h.series = h.turnEnds[excess-1]
			h.turnEnds = slices.Clone(h.turnEnds[excess:])
			rebuild = true
		}
	}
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
		if len(delta) == 0 || delta[0].Seq != h.series+1 {
			delta = log.EventsAfter(h.series)
			if len(delta) > 0 {
				last = delta[len(delta)-1].Seq
			}
		}
		h.messages = nil
		h.window = resultWindow{}
		h.tokens = 0
	}
	h.seq = last
	if rebuild {
		delta = session.ConversationEvents(delta)
	}
	h.limitIndividualResults(delta)
	h.tokens += compaction.EstimateTokens(delta)
	start := len(h.messages)
	h.messages = appendMessages(h.messages, delta)
	if h.maxHistoryRunes > 0 {
		h.tokens -= h.window.append(h.messages, start, h.maxHistoryRunes)
	}
}

// limitIndividualResults edits only private snapshots returned by EventsAfter.
func (h *requestHistory) limitIndividualResults(events []session.SessionEvent) {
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
	return h.snapshot(share)
}

func (h *requestHistory) snapshot(share bool) []llm.Message {
	messages := h.messages
	if h.window.view != nil {
		messages = h.window.view
	}
	if share {
		return slices.Clip(messages)
	}
	// Legacy adapters may retain and mutate nested arguments.
	out := slices.Clone(messages)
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
