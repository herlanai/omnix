package agent

import (
	"slices"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
)

// resultWindow is a projection of requestHistory.messages. Results here are
// always single-block messages made by resultMessage. Count new text once and
// share the rest of the transcript, including any already shortened results.
type resultWindow struct {
	slots []resultSlot
	used  int
	view  []llm.Message // nil until the first cut
}

type resultSlot struct {
	index int
	runes int
}

// append returns the reduction in the visible token estimate. Within a series
// a result can only shrink. Replacements and late results reset this window.
func (w *resultWindow) append(messages []llm.Message, start, limit int) int {
	for i := start; i < len(messages); i++ {
		if result := messages[i].Content[0].ToolResult; result != nil && result.Content != "" {
			n := utf8.RuneCountInString(result.Content)
			w.used += n
			w.slots = append(w.slots, resultSlot{index: i, runes: n})
		}
	}
	if w.used <= limit {
		if w.view != nil {
			w.view = append(w.view, messages[start:]...)
		}
		return 0
	}
	// Read-only adapters may retain earlier requests. Fork the slice and
	// replace entire messages rather than editing any shared block in place.
	if w.view == nil {
		w.view = slices.Clone(messages)
	} else {
		w.view = slices.Concat(w.view, messages[start:])
	}
	// Reserve one rune per older result for an ellipsis. When the budget is
	// tiny, spend at most half on those markers and leave the oldest bodies
	// empty, still keeping their IDs and error flags.
	markerStart := max(0, len(w.slots)-1-limit/2)
	remaining, saved := limit, 0
	for i := len(w.slots) - 1; i >= 0 && w.used > limit; i-- {
		slot := &w.slots[i]
		reserved := max(0, i-markerStart)
		keep := min(slot.runes, remaining-reserved)
		remaining -= keep
		if keep == slot.runes {
			continue
		}
		source := messages[slot.index].Content[0].ToolResult
		w.view[slot.index] = resultMessage(source.ToolUseID, shortened(source.Content, keep), source.IsError)
		// compaction.EstimateTokens counts result text as runes/2 + 1.
		saved += slot.runes/2 - keep/2
		w.used -= slot.runes - keep
		slot.runes = keep
	}
	return saved
}

// limitResults gives context-overflow compaction the same previews seen by
// the model. Do not credit it for removing text that was already omitted.
func (h *requestHistory) limitResults(events []session.SessionEvent) {
	if h.window.view == nil {
		h.limitIndividualResults(events)
		return
	}
	visible := make(map[string]string, len(h.window.slots))
	for _, slot := range h.window.slots {
		r := h.window.view[slot.index].Content[0].ToolResult
		visible[r.ToolUseID] = r.Content
	}
	for i, ev := range events {
		switch d := ev.Data.(type) {
		case session.ToolResultData:
			d.Output = visible[d.CallID.Raw()]
			events[i].Data = d
		case session.ToolErrorData:
			d.Error = visible[d.CallID.Raw()]
			events[i].Data = d
		}
	}
}
