// Package compaction summarizes long conversations using surface replacement (S01),
// matching compaction/compaction and compaction-engine-basic. When estimated event
// tokens exceed MaxTokens, it summarizes the oldest surface into an assistant
// message with a replacement range. Source events remain immutable and append-only.
// New events can still be appended, and request headers use effective events only.
// Summarizer supports BasicEngine (prefix summaries without an LLM) and an optional
// LLMEngine with an injected llm.LLMAdapter.
package compaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/session"
)

// Constants and configuration.

// defaultMaxTokens is the estimated token threshold for compaction.
const defaultMaxTokens = 20000

// defaultKeepTail is the number of recent messages excluded from compaction.
const defaultKeepTail = 10

// defaultSummaryMaxRunes limits the length of each summary.
const defaultSummaryMaxRunes = 800

// Config configures compaction.
type Config struct {
	MaxTokens       int // Compact when estimated event tokens exceed this threshold.
	KeepTail        int // Number of recent messages preserved without replacement.
	SummaryMaxRunes int // Maximum summary length in runes.
}

// WithDefaults returns a copy with defaults filled in.
func (c Config) WithDefaults() Config {
	if c.MaxTokens <= 0 {
		c.MaxTokens = defaultMaxTokens
	}
	if c.KeepTail <= 0 {
		c.KeepTail = defaultKeepTail
	}
	if c.SummaryMaxRunes <= 0 {
		c.SummaryMaxRunes = defaultSummaryMaxRunes
	}
	return c
}

// Summarization interface.

// Summarizer summarizes old events selected for replacement.
type Summarizer interface {
	// Summarize returns the summary text.
	Summarize(ctx context.Context, events []session.SessionEvent, maxRunes int) (string, error)
}

// Token estimation and trigger helpers.

// tokenEstimate approximates event tokens: Chinese characters/1.5, Latin words.
func tokenEstimate(ev session.SessionEvent) int {
	var text string
	switch d := ev.Data.(type) {
	case session.UserMessageData:
		text = d.Content
	case session.AssistantMessageData:
		return (utf8.RuneCountInString(d.Content)+utf8.RuneCountInString(d.Reasoning))/2 + 1
	case session.ToolCallData:
		return (utf8.RuneCount(d.Input)+utf8.RuneCountInString(d.Tool))/2 + 1
	case session.ToolResultData:
		text = d.Output
	case session.ToolErrorData:
		text = d.Error
	case session.SessionTitleData:
		text = d.Title
	case session.InjectionContextData:
		text = d.Content
	default:
		return 0
	}
	runes := utf8.RuneCountInString(text)
	return runes/2 + 1 // Approximate Chinese token density.
}

// EstimateTokens estimates total event tokens for trigger decisions.
func EstimateTokens(events []session.SessionEvent) int {
	total := 0
	for _, ev := range events {
		total += tokenEstimate(ev)
	}
	return total
}

// ShouldCompact reports whether compaction is needed.
func ShouldCompact(events []session.SessionEvent, maxTokens int) bool {
	if maxTokens <= 0 {
		return false
	}
	return EstimateTokens(session.EffectiveEvents(events)) > maxTokens
}

// ============================================================================
// Result
// ============================================================================

// Result contains the output of one compaction.
type Result struct {
	Start       uint64               // Inclusive start sequence of the replaced range.
	End         uint64               // Inclusive end sequence of the replaced range.
	Summary     string               // Summary text.
	Replacement session.SessionEvent // Generated replacement summary event, including SurfaceOp.
	// Effective contains the original events plus the appended Replacement.
	Effective []session.SessionEvent
}

// ============================================================================
// Compactor
// ============================================================================

// Compactor checks the trigger, selects a range, summarizes, and creates its replacement.
type Compactor struct {
	cfg        Config
	summarizer Summarizer
}

// New creates a compactor, using BasicEngine when summarizer is nil.
func New(cfg Config, summarizer Summarizer) *Compactor {
	cfg = cfg.WithDefaults()
	if summarizer == nil {
		summarizer = &BasicEngine{}
	}
	return &Compactor{cfg: cfg, summarizer: summarizer}
}

// ShouldCompact checks the configured threshold.
func (c *Compactor) ShouldCompact(events []session.SessionEvent) bool {
	return ShouldCompact(events, c.cfg.MaxTokens)
}

// OverBudget checks an incremental estimate of the visible history.
func (c *Compactor) OverBudget(tokens int) bool { return tokens > c.cfg.MaxTokens }

// ErrNoPrefix indicates that all meaningful history is still in the protected tail.
var ErrNoPrefix = errors.New("compaction: no safe prefix")

// Compact summarizes visible history only. KeepTail counts actual messages,
// ignoring stream chunks, status events and other bookkeeping.
func (c *Compactor) Compact(ctx context.Context, events []session.SessionEvent) (Result, error) {
	return c.compact(ctx, events, false)
}

// CompactOverflow responds to a provider's context rejection even below the
// estimated threshold. Keep the same protected tail and require a size saving.
func (c *Compactor) CompactOverflow(ctx context.Context, events []session.SessionEvent) (Result, error) {
	return c.compact(ctx, events, true)
}

func (c *Compactor) compact(ctx context.Context, events []session.SessionEvent, overflow bool) (Result, error) {
	visible := session.EffectiveEvents(events)
	if !overflow && !c.OverBudget(EstimateTokens(visible)) {
		return Result{}, fmt.Errorf("compaction: below token threshold, no need to compact")
	}
	cut := len(visible)
	remaining := c.cfg.KeepTail
	// Preserve the latest user instruction even in long tool loops.
	foundUser := false
	for cut > 0 && (remaining > 0 || !foundUser) {
		cut--
		ev := visible[cut]
		if ev.SurfaceOp != nil && ev.SurfaceOp.Op == session.SurfaceReplace {
			continue
		}
		switch ev.Type {
		case session.EventUserMessage:
			// Completion feedback continues the current assignment. It must
			// not displace the actual user instruction from the protected tail.
			if msg, ok := ev.Data.(session.UserMessageData); !ok || msg.Source != "before_stop" {
				foundUser = true
			}
			remaining--
		case session.EventAssistantMessage:
			remaining--
		}
	}
	cuts, err := BalancedCuts(visible)
	if err != nil {
		return Result{}, err
	}
	for cut > 0 && !cuts[cut] {
		cut--
	}
	// Don't replace a metadata-only prefix or summarize a summary on its own.
	meaningful := false
	for _, ev := range visible[:cut] {
		if ev.SurfaceOp != nil && ev.SurfaceOp.Op == session.SurfaceReplace {
			continue
		}
		if ev.Type == session.EventUserMessage || ev.Type == session.EventAssistantMessage {
			meaningful = true
			break
		}
	}
	if !meaningful {
		return Result{}, ErrNoPrefix
	}
	start, end := visible[0].Seq, visible[cut-1].Seq
	oldForSummary := visible[:cut]
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	summary, err := c.summarizer.Summarize(ctx, oldForSummary, c.cfg.SummaryMaxRunes)
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(summary) == "" {
		return Result{}, fmt.Errorf("compaction: empty summary")
	}
	// Truncate summaries to maxRunes as a final length safeguard.
	runes := []rune(summary)
	if len(runes) > c.cfg.SummaryMaxRunes {
		summary = string(runes[:c.cfg.SummaryMaxRunes])
	}

	// Create an assistant/message replacing the inclusive range [start,end].
	lastSeq := events[len(events)-1].Seq
	replacement := session.SessionEvent{
		Seq:       lastSeq + 1,
		Time:      time.Now(),
		Type:      session.EventAssistantMessage,
		Data:      session.AssistantMessageData{Content: summary},
		SurfaceOp: session.NewReplaceOp(start, end, nil),
	}
	if overflow {
		// Titles and context bookkeeping don't enter the model conversation.
		previous := 0
		for _, ev := range oldForSummary {
			switch ev.Data.(type) {
			case session.UserMessageData, session.AssistantMessageData, session.ToolCallData, session.ToolResultData, session.ToolErrorData:
				previous += tokenEstimate(ev)
			}
		}
		if tokenEstimate(replacement) >= previous {
			return Result{}, ErrNoPrefix
		}
	}
	// Source events stay immutable; appending the replacement completes compaction.
	effective := append(append([]session.SessionEvent(nil), events...), replacement)

	return Result{
		Start:       start,
		End:         end,
		Summary:     summary,
		Replacement: replacement,
		Effective:   effective,
	}, nil
}
