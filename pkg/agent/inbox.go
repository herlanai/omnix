// Inbox follows upstream packages/core/agent/src/inbox.ts.
// It incrementally projects two ordered pending-input lists owned by Agent:
// next-turn holds prompts awaiting a turn, and next-step holds input awaiting
// the next step boundary.
package agent

import (
	"sync"

	"github.com/herlanai/omnix/pkg/session"
)

// InboxNotifications publishes live inbox changes.
type InboxNotifications struct {
	// Inserted publishes an inserted message.
	Inserted func(message UserMessage)
	// Discarded publishes a discarded message.
	Discarded func(message UserMessage)
	// Claimed publishes a claimed message within its owning turn.
	Claimed func(message UserMessage, turn uint64)
}

// Inbox incrementally projects persisted agent inbox events into
// next-turn and next-step lists, updated by splice operations.
type Inbox struct {
	mu            sync.Mutex
	nextTurn      []UserMessage
	nextStep      []UserMessage
	notifications InboxNotifications
}

// NewInbox creates an inbox and replays all agent/inbox/spliced events in the log.
func NewInbox(log *session.SessionLog, notifications InboxNotifications) *Inbox {
	inbox := &Inbox{
		notifications: notifications,
	}
	if log != nil {
		// Replay persisted events.
		for _, ev := range log.Events() {
			if ev.Type == session.EventAgentInboxSpliced {
				if data, ok := ev.Data.(session.InboxSplicedData); ok {
					inbox.apply(data)
				}
			}
		}
	}
	return inbox
}

// NextTurn returns pending turn input for read-only use.
func (inbox *Inbox) NextTurn() []UserMessage {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	result := make([]UserMessage, len(inbox.nextTurn))
	copy(result, inbox.nextTurn)
	return result
}

// NextStep returns input awaiting the next step boundary for read-only use.
func (inbox *Inbox) NextStep() []UserMessage {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	result := make([]UserMessage, len(inbox.nextStep))
	copy(result, inbox.nextStep)
	return result
}

// HasPending reports whether either pending-input list contains work.
func (inbox *Inbox) HasPending() bool {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	return len(inbox.nextTurn) > 0 || len(inbox.nextStep) > 0
}

// Clear persists cancellation of all pending input, clearing next-step before next-turn.
func (inbox *Inbox) Clear(log *session.SessionLog) {
	inbox.mu.Lock()
	removed := inbox.remove(log, session.InboxNextStep, len(inbox.nextStep), "canceled")
	removed = append(removed, inbox.remove(log, session.InboxNextTurn, len(inbox.nextTurn), "canceled")...)
	inbox.mu.Unlock()
	if notify := inbox.notifications.Discarded; notify != nil {
		for _, m := range removed {
			notify(m)
		}
	}
}

// remove runs under mu so live and replay ordering always agree.
func (inbox *Inbox) remove(log *session.SessionLog, target session.InboxTarget, n int, outcome string) []UserMessage {
	if n == 0 {
		return nil
	}
	removed := inbox.mutate(target, 0, n, nil)
	if log != nil && len(removed) > 0 {
		_, _ = log.Append(session.InboxSplicedData{Target: target, RemovedCount: len(removed), Outcome: outcome})
	}
	return removed
}

// Claim consumes steering first and at most one queued turn. Each queue
// needs its own removal event so a replay cannot resurrect a consumed turn.
func (inbox *Inbox) Claim(log *session.SessionLog, target session.InboxTarget, turn uint64) []UserMessage {
	inbox.mu.Lock()
	claimed := inbox.remove(log, session.InboxNextStep, len(inbox.nextStep), "")
	if target == session.InboxNextTurn {
		claimed = append(claimed, inbox.remove(log, session.InboxNextTurn, 1, "")...)
	}
	inbox.mu.Unlock()
	if notify := inbox.notifications.Claimed; notify != nil {
		for _, m := range claimed {
			notify(m, turn)
		}
	}
	return claimed
}

// Push appends a message and persists it before publishing notifications.
func (inbox *Inbox) Push(log *session.SessionLog, target session.InboxTarget, message UserMessage) {
	inbox.mu.Lock()
	var start int
	switch target {
	case session.InboxNextStep:
		start = len(inbox.nextStep)
		inbox.nextStep = append(inbox.nextStep, message)
	case session.InboxNextTurn:
		start = len(inbox.nextTurn)
		inbox.nextTurn = append(inbox.nextTurn, message)
	default:
		inbox.mu.Unlock()
		return
	}
	if log != nil {
		_, _ = log.Append(session.InboxSplicedData{Target: target, Start: start, Inserted: []string{message.Content}, Sources: []string{message.Source}})
	}
	inbox.mu.Unlock()
	if notify := inbox.notifications.Inserted; notify != nil {
		notify(message)
	}
}

func (inbox *Inbox) counts() (turns, steps int) {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	return len(inbox.nextTurn), len(inbox.nextStep)
}

// mutate updates the list and returns removed messages. The caller must hold the lock.
func (inbox *Inbox) mutate(target session.InboxTarget, start, removedCount int, inserted []UserMessage) []UserMessage {
	var list *[]UserMessage
	switch target {
	case session.InboxNextTurn:
		list = &inbox.nextTurn
	case session.InboxNextStep:
		list = &inbox.nextStep
	default:
		return nil
	}

	if start == -1 {
		start = len(*list)
	}

	// Check bounds.
	if start < 0 {
		start = 0
	}
	if start > len(*list) {
		start = len(*list)
	}
	if removedCount < 0 {
		removedCount = 0
	}
	if start+removedCount > len(*list) {
		removedCount = len(*list) - start
	}

	// Save the removed messages.
	removed := make([]UserMessage, removedCount)
	copy(removed, (*list)[start:start+removedCount])

	// Build the replacement list.
	newList := make([]UserMessage, 0, len(*list)-removedCount+len(inserted))
	newList = append(newList, (*list)[:start]...)
	newList = append(newList, inserted...)
	newList = append(newList, (*list)[start+removedCount:]...)
	*list = newList

	return removed
}

// apply replays a persisted splice event into internal state.
func (inbox *Inbox) apply(data session.InboxSplicedData) {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()

	// Convert content strings into UserMessage values.
	inserted := make([]UserMessage, len(data.Inserted))
	for i, content := range data.Inserted {
		inserted[i] = UserMessage{Content: content}
		if i < len(data.Sources) {
			inserted[i].Source = data.Sources[i]
		}
	}

	inbox.mutate(data.Target, data.Start, data.RemovedCount, inserted)
}
