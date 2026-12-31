package omnix

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
)

// Model must return a complete reply or an error. Streaming providers can
// publish draft text via Request.Delta, serially, before Complete returns.
// Returning an error discards every proposed call, including partial batches.
type Model interface {
	Complete(context.Context, Request) (Reply, error)
}
type ModelFunc func(context.Context, Request) (Reply, error)

func (f ModelFunc) Complete(ctx context.Context, r Request) (Reply, error) { return f(ctx, r) }

type Request struct {
	Model    string
	System   string
	Messages []Message
	Tools    []Spec
	// Artifacts are trusted tool receipts from the current task, separate
	// from untrusted message text. Providers need not forward these fields.
	Artifacts []Artifact
	// MustCall asks the provider to require tool use for this one request.
	// The loop only sets this with one explicitly required tool in Tools.
	MustCall  bool
	MaxTokens int
	Delta     func(string)
}

type Reply struct {
	Text  string
	Calls []Call
	Usage Usage
	// Reasoning is opaque provider context required by some multi-step APIs.
	// It is never sent to the event observer.
	Reasoning string
	// Replay contains provider-owned JSON for lossless continuation. The
	// core stores it privately and never includes it in events or results.
	Replay json.RawMessage
}

type Usage struct {
	Input  int `json:"input"`
	Output int `json:"output"`
	Cached int `json:"cached,omitempty"`
}

// Message roles are user, assistant and tool. Each tool message corresponds
// to exactly one assistant call ID, even for denied or failed calls.
type Message struct {
	Role      string          `json:"role"`
	Text      string          `json:"text,omitempty"`
	Reasoning string          `json:"reasoning,omitempty"`
	Replay    json.RawMessage `json:"replay,omitempty"`
	Calls     []Call          `json:"calls,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Failed    bool            `json:"failed,omitempty"`
}

type Spec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}
type Call struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

var (
	ErrTransient   = errors.New("omnix: temporary model failure")
	ErrContextFull = errors.New("omnix: context window exceeded")
)

func cloneCalls(src []Call) []Call {
	dst := slices.Clone(src)
	for i := range dst {
		dst[i].Input = slices.Clone(src[i].Input)
	}
	return dst
}

func (r Request) withToolCopies() Request {
	r.Artifacts = slices.Clone(r.Artifacts)
	r.Tools = slices.Clone(r.Tools)
	for i := range r.Tools {
		r.Tools[i].Parameters = slices.Clone(r.Tools[i].Parameters)
	}
	return r
}

type scopeKey struct{}

// WithAllowedTools narrows the caller's permissions, including for nested
// agents. Nil inherits the parent. An explicitly empty slice disables tools.
func WithAllowedTools(ctx context.Context, names []string) context.Context {
	if names == nil {
		return ctx
	}
	m := make(map[string]bool, len(names))
	for _, name := range names {
		if allowed(ctx, name) {
			m[name] = true
		}
	}
	return context.WithValue(ctx, scopeKey{}, m)
}

func allowed(ctx context.Context, name string) bool {
	scope, _ := ctx.Value(scopeKey{}).(map[string]bool)
	return scope == nil || scope[name]
}
