package omnix_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	x "github.com/herlanai/omnix"
)

func call(id, name, raw string) x.Call {
	return x.Call{ID: id, Name: name, Input: json.RawMessage(raw)}
}
func script(steps ...x.Reply) x.Model {
	var i int
	return x.ModelFunc(func(ctx context.Context, r x.Request) (x.Reply, error) {
		if i >= len(steps) {
			return x.Reply{}, errors.New("script exhausted")
		}
		i++
		return steps[i-1], nil
	})
}
func newAgent(t *testing.T, c x.Config) *x.Agent {
	t.Helper()
	a, err := x.New(c)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

type item struct {
	Name string `json:"name"`
	Qty  int    `json:"qty"`
}
type args struct {
	Items  []item `json:"items" doc:"Line items"`
	Region string `json:"region,omitempty" enum:"east,west"`
}

const order = `{"items":[{"name":"book","qty":3}]}`

func TestToolContractAndCompletionChecks(t *testing.T) {
	n := 0
	buy := x.Define("order", "Process an order", func(ctx context.Context, v args) (x.Delivery, error) {
		n++
		if !reflect.DeepEqual(v, args{Items: []item{{Name: "book", Qty: 3}}}) {
			t.Fatalf("wrong arguments: %#v", v)
		}
		return x.Delivery{Value: "accepted", Artifacts: []x.Artifact{{Kind: "receipt", Location: "receipt.json"}}}, nil
	})
	schema := string(buy.Spec().Parameters)
	for _, part := range []string{`"additionalProperties":false`, `"required":["name","qty"]`, `"enum":["east","west"]`, `"description":"Line items"`} {
		if !strings.Contains(schema, part) {
			t.Fatalf("missing %s in %s", part, schema)
		}
	}
	var bad []x.Call
	for i, s := range []string{`{}`, `{"items":null}`, `{"items":[],"items":[]}`, `{"Items":[]}`, `{"items":[{"name":"x","qty":1.5}]}`, `{"items":[{"name":"x","qty":2,"extra":1}]}`, `{"items":[],"region":"moon"}`} {
		bad = append(bad, call(fmt.Sprint(i), "order", s))
	}
	model := script(x.Reply{Text: "done!"}, x.Reply{Calls: bad}, x.Reply{Calls: []x.Call{call("ok", "order", order)}}, x.Reply{Text: "unsourced"}, x.Reply{Text: "see receipt.json"})
	var events []string
	a := newAgent(t, x.Config{Model: model, Tools: []x.Tool{buy}, Check: func(_ context.Context, r x.Result) error {
		if !strings.Contains(r.Answer, "receipt.json") {
			return errors.New("cite the receipt")
		}
		r.Artifacts[0].Kind = "tampered"
		return nil
	}, Observe: func(e x.Event) { events = append(events, e.Kind) }})
	r, err := a.Do(t.Context(), x.Task{Prompt: "order", Deliver: []string{"receipt"}, Require: []string{"order"}})
	if err != nil || n != 1 || r.Answer != "see receipt.json" || r.Repairs != 2 || len(r.Calls) != 8 || len(r.Artifacts) != 1 || r.Artifacts[0].Kind != "receipt" || events[len(events)-1] != "done" {
		t.Fatal(r, n, err, events)
	}
	for _, c := range r.Calls[:7] {
		if c.Error == "" {
			t.Fatal(c)
		}
	}
}

func TestScopesAndIsolation(t *testing.T) {
	executions := 0
	tool := x.Define("buy", "", func(_ context.Context, in args) (int, error) { executions++; return 1, nil })
	other := x.Define("secret", "", func(_ context.Context, _ struct{}) (int, error) { t.Fatal("unauthorized execution"); return 0, nil })
	step := 0
	model := x.ModelFunc(func(_ context.Context, r x.Request) (x.Reply, error) {
		step++
		switch step {
		case 1:
			if len(r.Tools) != 1 || r.Tools[0].Name != "buy" {
				t.Fatal(r.Tools)
			}
			r.Tools[0].Parameters[0] = '!'
			r.Messages[0].Text = "tampered"
			return x.Reply{Calls: []x.Call{call("a", "secret", "{}"), call("b", "buy", order)}}, nil
		case 2:
			if len(r.Tools) != 0 || r.Messages[0].Text != "buy" || !r.Messages[2].Failed || !r.Messages[3].Failed {
				t.Fatal(r.Messages, r.Tools)
			}
			return x.Reply{Calls: []x.Call{call("c", "buy", order)}}, nil
		case 3:
			if len(r.Tools) != 1 || !json.Valid(r.Tools[0].Parameters) || !r.Messages[len(r.Messages)-1].Failed {
				t.Fatal(r)
			}
			return x.Reply{Calls: []x.Call{call("d", "buy", order)}}, nil
		}
		if string(r.Messages[len(r.Messages)-2].Calls[0].Input) != order {
			t.Fatal("authorization mutated history")
		}
		return x.Reply{Text: "ok"}, nil
	})
	a := newAgent(t, x.Config{Model: model, Tools: []x.Tool{tool, other}, AllowStep: func(n int) []string {
		if n == 2 {
			return []string{}
		}
		return nil
	}, Authorize: func(_ context.Context, c x.Call) error {
		c.Input[0] = '!'
		if c.ID == "b" {
			return errors.New("no")
		}
		return nil
	}})
	ctx := x.WithAllowedTools(t.Context(), []string{"buy"})
	r, err := a.Do(ctx, x.Task{Prompt: "buy", Allow: []string{"secret", "buy"}})
	if err != nil || executions != 1 || len(r.Calls) != 4 {
		t.Fatal(r, executions, err)
	}
}

func TestParallelBarriers(t *testing.T) {
	var started, active atomic.Int32
	gate := make(chan struct{})
	read := x.Define("read", "", func(ctx context.Context, _ struct{}) (string, error) {
		active.Add(1)
		defer active.Add(-1)
		if started.Add(1) == 2 {
			close(gate)
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return "ok", nil
	}).Parallel()
	var writer atomic.Int32
	write := x.Define("write", "", func(ctx context.Context, _ struct{}) (int, error) {
		if started.Load() != 2 || active.Load() != 0 {
			return 0, errors.New("barrier violated")
		}
		writer.Add(1)
		return 0, nil
	})
	m := script(x.Reply{Calls: []x.Call{call("1", "read", "{}"), call("2", "read", "{}"), call("3", "write", "{}"), call("4", "read", "{}")}}, x.Reply{Text: "ok"})
	a := newAgent(t, x.Config{Model: m, Tools: []x.Tool{read, write}, Limits: x.Limits{Timeout: 3 * time.Second, Parallel: 2}})
	r, err := a.Run(t.Context(), "go")
	if err != nil || writer.Load() != 1 || len(r.Calls) != 4 {
		t.Fatal(r, err)
	}
	for i, c := range r.Calls {
		if c.ID != fmt.Sprint(i+1) || c.Error != "" {
			t.Fatal(c)
		}
	}
}

func TestNoPartialDispatch(t *testing.T) {
	good := call("1", "a", "{}")
	for _, calls := range [][]x.Call{{good, good}, {good, call("2", "a", "null")}, {good, call("2", "a", "{}")}, {good, call("", "a", "{}")}} {
		a := newAgent(t, x.Config{Model: script(x.Reply{Calls: calls}), Limits: x.Limits{Calls: 1}, Tools: []x.Tool{x.Define("a", "", func(context.Context, struct{}) (int, error) { t.Fatal("partial batch"); return 0, nil })}})
		r, err := a.Run(t.Context(), "go")
		if err == nil || r.Answer != "" || len(r.Calls) != 0 {
			t.Fatal(r, err)
		}
		if _, err = a.Run(t.Context(), "new"); !errors.Is(err, x.ErrPending) {
			t.Fatal(err)
		}
		if err = a.Discard(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

type faultStore struct{ x.FileStore }

func (f faultStore) Save(ctx context.Context, rev uint64, data []byte) error {
	if rev == 3 {
		return errors.New("disk full")
	}
	return f.FileStore.Save(ctx, rev, data)
}

func TestInterruptedCommitCannotReplay(t *testing.T) {
	store := x.FileStore(filepath.Join(t.TempDir(), "chat.json"))
	count := 0
	send := x.Define("send", "", func(_ context.Context, _ struct{}) (string, error) { count++; return "ok", nil })
	cfg := x.Config{Model: script(x.Reply{Calls: []x.Call{call("1", "send", "{}")}}), Tools: []x.Tool{send}, Store: faultStore{store}}
	a := newAgent(t, cfg)
	ctx := t.Context()
	if _, err := a.Run(ctx, "send"); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatal(err)
	}
	cfg.Store = store
	cfg.Model = x.ModelFunc(func(ctx context.Context, r x.Request) (x.Reply, error) {
		if r.Messages[len(r.Messages)-1].Text != "confirmed" {
			t.Fatal(r.Messages)
		}
		return x.Reply{Text: "sent"}, nil
	})
	b := newAgent(t, cfg)
	if _, err := b.Resume(ctx); !errors.Is(err, x.ErrUncertain) {
		t.Fatal(err)
	}
	calls, err := b.InDoubt(ctx)
	if err != nil || len(calls) != 1 || calls[0].ID != "1" {
		t.Fatal(calls, err)
	}
	if err := b.Reconcile(ctx, []x.Resolution{{ID: "wrong"}}); err == nil {
		t.Fatal("accepted wrong ID")
	}
	if err := b.Reconcile(ctx, []x.Resolution{{ID: "1", Value: "confirmed"}}); err != nil {
		t.Fatal(err)
	}
	r, err := b.Resume(ctx)
	if err != nil || count != 1 || r.Answer != "sent" || len(r.Calls) != 1 {
		t.Fatal(r, err)
	}
	info, err := os.Stat(string(store))
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal(info, err)
	}
	if _, err := b.Resume(ctx); !errors.Is(err, x.ErrIdle) {
		t.Fatal(err)
	}
	if err = store.Save(ctx, 0, []byte("{}")); !errors.Is(err, x.ErrConflict) {
		t.Fatal(err)
	}
}

func TestCancelledBatchResumesWithNarrowerScope(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n := 0
	action := x.Define("do", "", func(ctx context.Context, _ struct{}) (int, error) { n++; cancel(); return n, nil })
	cfg := x.Config{Model: script(x.Reply{Calls: []x.Call{call("1", "do", "{}"), call("2", "do", "{}")}}, x.Reply{Text: "partial"}), Tools: []x.Tool{action}, Store: x.FileStore(filepath.Join(t.TempDir(), "checkpoint"))}
	if r, err := newAgent(t, cfg).Run(ctx, "go"); !errors.Is(err, context.Canceled) || len(r.Calls) != 1 {
		t.Fatal(r, err)
	}
	b := newAgent(t, cfg)
	r, err := b.Resume(x.WithAllowedTools(t.Context(), []string{}))
	if err != nil || n != 1 || len(r.Calls) != 2 || r.Calls[1].Error == "" {
		t.Fatal(r, err, n)
	}
}

func TestRetryCompactionAndNoReplay(t *testing.T) {
	n, issued := 0, 0
	var msgs []x.Message
	query := x.Define("query", "", func(context.Context, struct{}) (string, error) { issued++; return strings.Repeat("简", 5000), nil })
	m := x.ModelFunc(func(ctx context.Context, r x.Request) (x.Reply, error) {
		n++
		switch n {
		case 1:
			return x.Reply{}, x.ErrTransient
		case 2:
			return x.Reply{Calls: []x.Call{call("q", "query", "{}")}}, nil
		case 3:
			msgs = r.Messages
			return x.Reply{}, x.ErrContextFull
		case 4:
			if len(msgs[2].Text) != 9000 || len(r.Messages[2].Text) > 4096 || !utf8.ValidString(r.Messages[2].Text) {
				t.Fatalf("invalid projection %d %d", len(msgs[2].Text), len(r.Messages[2].Text))
			}
		}
		return x.Reply{Text: "ok"}, nil
	})
	a := newAgent(t, x.Config{Model: m, Tools: []x.Tool{query}, Retries: 2, RetryDelay: time.Millisecond, Limits: x.Limits{HistoryBytes: 9000}})
	r, err := a.Run(t.Context(), "go")
	if err != nil || issued != 1 || r.Retries != 2 || n != 4 {
		t.Fatal(r, n, issued, err)
	}
}

func TestStreamingFailureNeverRetries(t *testing.T) {
	calls := 0
	var events []string
	model := x.ModelFunc(func(ctx context.Context, r x.Request) (x.Reply, error) {
		calls++
		r.Delta("draft")
		return x.Reply{Text: "partial", Calls: []x.Call{call("1", "echo", "{}")}}, x.ErrTransient
	})
	a := newAgent(t, x.Config{Model: model, Retries: 2, Observe: func(e x.Event) { events = append(events, e.Kind) }})
	r, err := a.Run(t.Context(), "go")
	if !errors.Is(err, x.ErrTransient) || r.Answer != "" || calls != 1 || !slices.Equal(events, []string{"step", "delta", "interrupted"}) {
		t.Fatal(r, err, calls, events)
	}
}

func TestConcurrentTurnsBoundedHistory(t *testing.T) {
	n := 0
	model := x.ModelFunc(func(ctx context.Context, r x.Request) (x.Reply, error) {
		if len(r.Messages) != min(n, 2)*2+1 {
			t.Error("partial history", r.Messages)
		}
		n++
		return x.Reply{Text: r.Messages[len(r.Messages)-1].Text}, nil
	})
	a := newAgent(t, x.Config{Model: model, Limits: x.Limits{HistoryTurns: 2}})
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			prompt := fmt.Sprint(i)
			if r, err := a.Run(t.Context(), prompt); err != nil || r.Answer != prompt {
				t.Error(r, err)
			}
		})
	}
	wg.Wait()
	if n != 50 {
		t.Fatal(n)
	}
}

func TestRetryDoesNotShareProviderBuffers(t *testing.T) {
	tool := x.Define("count", "", func(_ context.Context, a args) (int, error) { return len(a.Items), nil })
	const replay = `[{"type":"state","id":"opaque"}]`
	var attempts int
	model := x.ModelFunc(func(_ context.Context, r x.Request) (x.Reply, error) {
		attempts++
		if attempts == 1 {
			return x.Reply{Replay: json.RawMessage(replay), Calls: []x.Call{call("c", "count", order)}}, nil
		}
		if len(r.Messages) < 3 || len(r.Tools) != 1 || !json.Valid(r.Tools[0].Parameters) || r.Messages[0].Text != "first" || string(r.Messages[1].Replay) != replay || string(r.Messages[1].Calls[0].Input) != order || r.Messages[2].Text != "1" {
			t.Fatalf("attempt %d got %+v", attempts, r)
		}
		r.Tools[0].Parameters[0] = '!'
		r.Messages[0].Text = "changed"
		r.Messages[1].Replay[0] = '!'
		r.Messages[1].Calls[0].Input[0] = '!'
		r.Messages[2].Text = "changed"
		if attempts == 2 || attempts == 4 {
			return x.Reply{}, x.ErrTransient
		}
		return x.Reply{Text: "ok"}, nil
	})
	a := newAgent(t, x.Config{Model: model, Tools: []x.Tool{tool}, Retries: 1, RetryDelay: time.Microsecond})
	for _, prompt := range []string{"first", "second"} {
		if _, err := a.Run(t.Context(), prompt); err != nil {
			t.Fatal(err)
		}
	}
	if attempts != 5 {
		t.Fatal(attempts)
	}
}

func TestMemoizeRetainsAllReceipts(t *testing.T) {
	for _, parallel := range []int{1, 4} {
		var runs atomic.Int32
		tool := x.Define("summarize", "", func(_ context.Context, v args) (string, error) { runs.Add(1); return "done", nil }).Parallel().Memoize()
		steps := script(
			x.Reply{Calls: []x.Call{
				call("first", "summarize", order),
				call("second", "summarize", `{ "items" : [ { "name" : "book", "qty":3 } ] }`),
				call("other", "summarize", `{"items":[{"name":"pen","qty":2}]}`),
			}},
			x.Reply{Calls: []x.Call{call("new", "summarize", order)}},
			x.Reply{Text: "done"},
		)
		a := newAgent(t, x.Config{Store: x.FileStore(filepath.Join(t.TempDir(), "state")), Model: steps, Tools: []x.Tool{tool}, Limits: x.Limits{Parallel: parallel}})
		_, err := a.Do(t.Context(), x.Task{Prompt: "go", Review: []string{"*"}})
		for errors.Is(err, x.ErrReview) {
			items, e := a.Reviews(t.Context())
			if e != nil || len(items) == 0 {
				t.Fatal(items, e)
			}
			for _, p := range items {
				if e := a.Decide(t.Context(), p.Ticket, true); e != nil {
					t.Fatal(e)
				}
			}
			var r x.Result
			r, err = a.Resume(t.Context())
			if err == nil && (len(r.Calls) != 4 || !r.Calls[1].Reused || !r.Calls[3].Reused || r.Calls[3].Error != "" || r.Calls[2].Reused) {
				t.Fatal(r)
			}
		}
		if err != nil || runs.Load() != 2 {
			t.Fatal(err, runs.Load())
		}
	}
}

func TestMemoizeChecksPermissionsAndNeverCachesFailure(t *testing.T) {
	var invoked, checked, reused int
	tool := x.Define("measure", "", func(_ context.Context, _ struct{}) (string, error) {
		invoked++
		if invoked == 1 {
			return "", errors.New("first attempt failed")
		}
		return "ok", nil
	}).Memoize()
	batch := x.Reply{Calls: []x.Call{call("same-id", "measure", "{}")}}
	m := script(batch, batch, batch, batch, x.Reply{Text: "ok"}, batch, x.Reply{Text: "next"})
	a := newAgent(t, x.Config{Model: m, Tools: []x.Tool{tool}, Authorize: func(_ context.Context, c x.Call) error {
		checked++
		if checked == 3 {
			return errors.New("denied after a success")
		}
		return nil
	}, Observe: func(e x.Event) {
		if e.Kind == "tool_reuse" {
			reused++
		}
	}})
	r, err := a.Run(t.Context(), "first")
	if err != nil || len(r.Calls) != 4 || r.Calls[0].Error == "" || r.Calls[1].Reused || r.Calls[2].Error == "" || r.Calls[2].Reused || !r.Calls[3].Reused || invoked != 2 || checked != 4 || reused != 1 {
		t.Fatal(r, err, invoked, checked, reused)
	}
	r, err = a.Run(t.Context(), "again")
	if err != nil || invoked != 3 || checked != 5 || r.Calls[0].Reused {
		t.Fatal(r, err, invoked, checked)
	}
}
