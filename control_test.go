package omnix_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	x "github.com/herlanai/omnix"
)

func TestPersistentApproval(t *testing.T) {
	ctx := t.Context()
	state := x.FileStore(filepath.Join(t.TempDir(), "state.json"))
	var performed []string
	type argument struct {
		Item string `json:"item"`
	}
	tool := func(name string) x.Tool {
		return x.Define(name, "", func(_ context.Context, in argument) (string, error) {
			performed = append(performed, in.Item)
			return in.Item, nil
		})
	}
	cfg := x.Config{Model: script(x.Reply{Calls: []x.Call{
		call("list", "lookup", `{"item":"one"}`),
		call("pay", "submit", `{"item":"two"}`),
		call("pay2", "submit", `{"item":"three"}`),
	}}, x.Reply{Text: "done"}), Tools: []x.Tool{tool("lookup"), tool("submit")}, Store: state}
	a := newAgent(t, cfg)
	r, err := a.Do(ctx, x.Task{Prompt: "start", Review: []string{"submit"}})
	if !errors.Is(err, x.ErrReview) || r.Steps != 1 || len(performed) != 0 {
		t.Fatal(r, err, performed)
	}
	status, err := a.Status(ctx)
	if err != nil || len(status.Awaiting) != 2 || len(status.InFlight) != 0 {
		t.Fatal(status, err)
	}
	reviews, err := a.Reviews(ctx)
	if err != nil || len(reviews) != 2 || reviews[0].Call.ID != "pay" || reviews[1].Ticket == reviews[0].Ticket {
		t.Fatal(reviews, err)
	}
	reviews[0].Call.Input[0] = 'x'
	if err = a.Decide(ctx, reviews[0].Ticket, true); err != nil {
		t.Fatal(err)
	}
	if err = a.Decide(ctx, reviews[0].Ticket, false); err == nil {
		t.Fatal("ticket replayed")
	}
	b := newAgent(t, cfg)
	if _, err = b.Resume(ctx); !errors.Is(err, x.ErrReview) || len(performed) != 0 {
		t.Fatal("bypassed review", err)
	}
	if err = b.Decide(ctx, reviews[1].Ticket, false); err != nil {
		t.Fatal(err)
	}
	if len(performed) > 0 {
		t.Fatal("decision executed a tool")
	}
	r, err = b.Resume(ctx)
	if err != nil || !slices.Equal(performed, []string{"one", "two"}) || len(r.Calls) != 3 || r.Calls[2].Error == "" {
		t.Fatal(r, err, performed)
	}
	if pending, err := b.Reviews(ctx); err != nil || len(pending) > 0 {
		t.Fatal(pending, err)
	}
}

func TestApprovalCannotOverridePolicy(t *testing.T) {
	ctx := t.Context()
	tool := x.Define("write", "", func(context.Context, struct{}) (int, error) { t.Fatal("executed"); return 1, nil })
	cfg := x.Config{Model: script(x.Reply{Calls: []x.Call{call("1", "write", "{}")}}, x.Reply{Text: "denied"}), Tools: []x.Tool{tool}, Authorize: func(context.Context, x.Call) error { return errors.New("revoked") }}
	a := newAgent(t, cfg)
	if _, err := a.Do(ctx, x.Task{Prompt: "write", Review: []string{"*"}}); !errors.Is(err, x.ErrReview) {
		t.Fatal(err)
	}
	items, err := a.Reviews(ctx)
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	if err = a.Decide(ctx, items[0].Ticket, true); err != nil {
		t.Fatal(err)
	}
	r, err := a.Resume(ctx)
	if err != nil || len(r.Calls) != 1 || !strings.Contains(r.Calls[0].Error, "revoked") {
		t.Fatal(r, err)
	}
}

func TestSteerAtBarrier(t *testing.T) {
	ctx := t.Context()
	updates := make(chan string, 1)
	a := newAgent(t, x.Config{
		Steering: updates,
		Model: x.ModelFunc(func(_ context.Context, req x.Request) (x.Reply, error) {
			if len(req.Messages) == 1 {
				return x.Reply{Calls: []x.Call{call("a", "first", "{}"), call("b", "second", "{}")}}, nil
			}
			m := req.Messages
			if len(m) != 5 || m[2].CallID != "a" || m[2].Failed || !m[3].Failed || m[3].CallID != "b" || m[4].Role != "user" || m[4].Text != "change direction" {
				t.Fatalf("%#v", m)
			}
			return x.Reply{Text: "updated"}, nil
		}),
		Tools: []x.Tool{x.Define("first", "", func(context.Context, struct{}) (string, error) { updates <- "change direction"; return "ok", nil }), x.Define("second", "", func(context.Context, struct{}) (string, error) { t.Fatal("obsolete operation ran"); return "", nil })},
	})
	r, err := a.Run(ctx, "initial")
	if err != nil || r.Answer != "updated" || len(r.Calls) != 2 || !strings.Contains(r.Calls[1].Error, "skipped") {
		t.Fatal(r, err)
	}
}

func TestSteerBeforeAnswer(t *testing.T) {
	updates := make(chan string, 1)
	a := newAgent(t, x.Config{Steering: updates, Model: x.ModelFunc(func(_ context.Context, req x.Request) (x.Reply, error) {
		if len(req.Messages) == 1 {
			updates <- "revised"
			close(updates)
			return x.Reply{Text: "obsolete"}, nil
		}
		return x.Reply{Text: req.Messages[len(req.Messages)-1].Text}, nil
	})})
	r, err := a.Run(t.Context(), "start")
	if err != nil || r.Answer != "revised" || r.Steps != 2 {
		t.Fatal(r, err)
	}
}

func TestDirectRawJSON(t *testing.T) {
	tool := x.DefineJSON(x.Spec{Name: "send", Parameters: json.RawMessage(`{"type":"object"}`)}, func(b json.RawMessage) error { b[0] = 'x'; return nil }, func(_ context.Context, b json.RawMessage) (any, error) { return string(b), nil })
	input := json.RawMessage(`{"q":[1,{"x":"y"}]}`)
	got, err := tool.Invoke(t.Context(), input)
	if err != nil || got != string(input) || !json.Valid(input) {
		t.Fatal(got, err)
	}
	for _, bad := range []string{`{"q":[{"k":"1","k":"2"}]}`, `[]`, `null`, `{}{}`, `{x}`} {
		if _, err := tool.Invoke(t.Context(), json.RawMessage(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestMissingReviewStateFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.json")
	body := `{"revision":3,"data":{"format":1,"work":{"task":{"prompt":"x","allow":["tool"],"review":["tool"]},"messages":[{"role":"user","text":"x"}],"result":{"steps":1},"queue":[{"id":"a","name":"tool","input":{}}],"admitted":["tool"]}}}`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	a := newAgent(t, x.Config{Model: script(), Store: x.FileStore(path)})
	if _, err := a.Resume(t.Context()); err == nil || !strings.Contains(err.Error(), "inconsistent") {
		t.Fatal(err)
	}
}

func TestOnlyMissingResultsNeedReconciliation(t *testing.T) {
	ctx := t.Context()
	state := x.FileStore(filepath.Join(t.TempDir(), "resume.json"))
	type in struct {
		Action string `json:"action"`
	}
	tool := x.Define("submit", "", func(_ context.Context, q in) (x.Delivery, error) {
		if q.Action == "lost" {
			return x.Delivery{}, x.ErrUncertain
		}
		return x.Delivery{Artifacts: []x.Artifact{{Kind: "doc", Location: "settled.md"}}}, nil
	}).Parallel()
	cfg := x.Config{Store: state, Tools: []x.Tool{tool}, Model: script(x.Reply{Calls: []x.Call{call("one", "submit", `{"action":"known"}`), call("two", "submit", `{"action":"lost"}`), call("three", "submit", `{}`)}}, x.Reply{Text: "done"})}
	if _, err := newAgent(t, cfg).Do(ctx, x.Task{Prompt: "go", Deliver: []string{"doc"}}); !errors.Is(err, x.ErrUncertain) {
		t.Fatal(err)
	}
	b := newAgent(t, cfg)
	missing, err := b.InDoubt(ctx)
	if err != nil || len(missing) != 1 || missing[0].ID != "two" {
		t.Fatal(missing, err)
	}
	status, err := b.Status(ctx)
	if err != nil || status.Completed != 2 || len(status.InFlight) != 1 || len(status.Artifacts) != 1 {
		t.Fatal(status, err)
	}
	if err = b.Reconcile(ctx, []x.Resolution{{ID: "two", Value: "recovered"}}); err != nil {
		t.Fatal(err)
	}
	r, err := b.Resume(ctx)
	if err != nil || len(r.Calls) != 3 || r.Calls[2].Error == "" || r.Calls[0].ID != "one" || r.Calls[1].ID != "two" || len(r.Artifacts) != 1 {
		t.Fatal(r, err)
	}
}

func TestNoRetryWhenTokensExactlyExhausted(t *testing.T) {
	n := 0
	a := newAgent(t, x.Config{Retries: 2, Limits: x.Limits{Tokens: 42}, Model: x.ModelFunc(func(context.Context, x.Request) (x.Reply, error) {
		n++
		return x.Reply{Usage: x.Usage{Input: 42}}, x.ErrTransient
	})})
	r, err := a.Run(t.Context(), "go")
	if !errors.Is(err, x.ErrLimit) || r.Retries != 0 || n != 1 {
		t.Fatal(n, r, err)
	}
}

func TestForceOnRepairStillRequiresReview(t *testing.T) {
	ctx := t.Context()
	var attempts, calls int
	act := x.Define("save", "", func(context.Context, struct{}) (string, error) { calls++; return "ok", nil })
	other := x.Define("other", "", func(context.Context, struct{}) (string, error) { t.Fatal("unrelated action"); return "", nil })
	m := x.ModelFunc(func(_ context.Context, r x.Request) (x.Reply, error) {
		attempts++
		switch attempts {
		case 1:
			if r.MustCall || len(r.Tools) != 2 {
				t.Fatal(r)
			}
			return x.Reply{Text: "premature"}, nil
		case 2:
			if !r.MustCall || len(r.Tools) != 1 || r.Tools[0].Name != "save" {
				t.Fatal(r)
			}
			return x.Reply{Calls: []x.Call{call("id", "save", "{}")}}, nil
		default:
			if r.MustCall || len(r.Tools) != 2 {
				t.Fatal(r)
			}
			return x.Reply{Text: "saved"}, nil
		}
	})
	a := newAgent(t, x.Config{Model: m, Tools: []x.Tool{other, act}})
	_, err := a.Do(ctx, x.Task{Prompt: "save", Require: []string{"save"}, Review: []string{"save"}, ForceOnRepair: true})
	if !errors.Is(err, x.ErrReview) || calls != 0 {
		t.Fatal(err, calls)
	}
	items, err := a.Reviews(ctx)
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	if err := a.Decide(ctx, items[0].Ticket, true); err != nil {
		t.Fatal(err)
	}
	result, err := a.Resume(ctx)
	if err != nil || result.Repairs != 1 || calls != 1 || attempts != 3 {
		t.Fatal(result, err, calls, attempts)
	}
}

func TestRepairNeverForcesAttemptedOrUnavailableTool(t *testing.T) {
	for _, tc := range []string{"attempted", "disabled", "default"} {
		var n int
		act := x.Define("save", "", func(context.Context, struct{}) (string, error) { return "", errors.New("unavailable") })
		m := x.ModelFunc(func(_ context.Context, r x.Request) (x.Reply, error) {
			n++
			if r.MustCall {
				t.Fatal(tc, "forced unexpectedly")
			}
			if tc == "attempted" && n == 1 {
				return x.Reply{Calls: []x.Call{call("id", "save", "{}")}}, nil
			}
			if tc == "disabled" && n > 1 && len(r.Tools) > 0 {
				t.Fatal(r.Tools)
			}
			return x.Reply{Text: "premature"}, nil
		})
		a := newAgent(t, x.Config{Model: m, Tools: []x.Tool{act}, AllowStep: func(step int) []string {
			if tc == "disabled" && step > 1 {
				return []string{}
			}
			return nil
		}})
		if _, err := a.Do(t.Context(), x.Task{Prompt: "go", Require: []string{"save"}, ForceOnRepair: tc != "default"}); !errors.Is(err, x.ErrRejected) {
			t.Fatal(tc, err)
		}
	}
}
