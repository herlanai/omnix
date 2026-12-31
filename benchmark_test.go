package omnix_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/herlanai/omnix"
)

// BenchmarkAgent measures in-process scheduling with no HTTP, disk or model
// inference. Reuse a conversation so each iteration pays for retained history.
func BenchmarkAgent(b *testing.B) {
	ctx := b.Context()
	for _, tc := range []struct {
		name string
		n    int
	}{{"text", 0}, {"one_tool", 1}, {"four_parallel", 4}} {
		b.Run(tc.name, func(b *testing.B) {
			type request struct {
				N int `json:"n"`
			}
			add := omnix.Define("inc", "increment", func(_ context.Context, r request) (int, error) { return r.N + 1, nil }).Parallel()
			var batch []omnix.Call
			for i := range tc.n {
				batch = append(batch, omnix.Call{ID: string(rune('a' + i)), Name: "inc", Input: json.RawMessage(`{"n":1}`)})
			}
			m := omnix.ModelFunc(func(_ context.Context, r omnix.Request) (omnix.Reply, error) {
				if tc.n > 0 && r.Messages[len(r.Messages)-1].Role == "user" {
					return omnix.Reply{Calls: batch}, nil
				}
				return omnix.Reply{Text: "done"}, nil
			})
			a, err := omnix.New(omnix.Config{Model: m, Tools: []omnix.Tool{add}})
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				r, err := a.Run(ctx, "go")
				if err != nil || len(r.Calls) != tc.n {
					b.Fatal(r, err)
				}
			}
		})
	}
}

func BenchmarkOneShot(b *testing.B) {
	m := omnix.ModelFunc(func(context.Context, omnix.Request) (omnix.Reply, error) { return omnix.Reply{Text: "done"}, nil })
	b.ReportAllocs()
	for b.Loop() {
		if _, err := omnix.Run(b.Context(), m, "hi"); err != nil {
			b.Fatal(err)
		}
	}
}
