package agent

import "crypto/sha256"

const failureSummaryPrompt = "The tool failure limit was reached. Stop calling tools. Summarize verified progress, failures and any remaining work. Do not claim an unverified outcome."

const failureRepairPrompt = "A tool call failed again with the same arguments. Check its error, input schema and prerequisites before changing the arguments or choosing another permitted approach. Check for partial effects before retrying. If blocked, explain why."

// failureGuard belongs to one turn. Observe completed batches in model
// order, independent of the completion order of parallel tools.
type failureGuard struct {
	consecutive int
	atLimit     bool
	repeated    bool
	previous    map[failedCall]bool
}

type failedCall struct {
	name string
	args [sha256.Size]byte
}

func (g *failureGuard) observe(batch []invocation, limit int) {
	if limit <= 0 {
		*g = failureGuard{}
		return
	}
	if len(batch) == 0 {
		return
	}
	for i := range batch {
		if !batch[i].result.IsError {
			*g = failureGuard{}
			return
		}
	}
	g.consecutive++
	g.atLimit = g.consecutive >= limit
	g.repeated = false
	if g.atLimit {
		g.previous = nil
		return
	}

	// prepareCalls took a stable JSON snapshot before middleware ran.
	// Keep only fingerprints for one batch, never raw arguments or errors.
	current := make(map[failedCall]bool, len(batch))
	for i := range batch {
		call := &batch[i].data
		key := failedCall{call.Tool, sha256.Sum256(call.Input)}
		g.repeated = g.repeated || g.previous[key]
		current[key] = true
	}
	g.previous = current
}

func (g *failureGuard) exhausted() bool { return g.atLimit }

// Only trusted, constant instructions may enter the system prompt.
func (g *failureGuard) feedback() string {
	if g.exhausted() {
		return failureSummaryPrompt
	}
	if g.repeated {
		return failureRepairPrompt
	}
	return ""
}
