package agent

import (
	"context"
	"fmt"
	"testing"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
)

// This adapter measures the local driver, excluding provider encoding and I/O.
type benchmarkAdapter struct{}

func (benchmarkAdapter) Name() string           { return "offline" }
func (benchmarkAdapter) ReadOnlyRequests() bool { return true }
func (benchmarkAdapter) Chat(_ context.Context, req llm.ChatRequest, cb func(llm.StreamChunk)) (llm.Usage, error) {
	if req.Messages[len(req.Messages)-1].Content[0].Text != "next" {
		panic("missing prompt")
	}
	cb(llm.StreamChunk{Kind: llm.ChunkText, Text: "answer"})
	return llm.Usage{}, nil
}

// BenchmarkAgentLongSession measures complete warm turns after a streamed
// conversation. Use -benchtime=1000x to compare the same growing histories.
func BenchmarkAgentLongSession(b *testing.B) {
	for _, turns := range []int{10, 100, 1000} {
		b.Run(fmt.Sprintf("%d_events", turns*100), func(b *testing.B) { benchmarkTurns(b, turns) })
	}
}

func benchmarkTurns(b *testing.B, turns int) {
	id := brand.NewSessionID("bench")
	log := session.NewSessionLog(id)
	for range turns {
		_, _ = log.Append(session.UserMessageData{Content: "prompt"})
		for range 98 {
			_, _ = log.Append(session.AssistantChunkData{Text: "word "})
		}
		_, _ = log.Append(session.AssistantMessageData{Content: "answer"})
	}
	a := NewAgent(id, log, nil, nil, benchmarkAdapter{})
	defer a.Dispose()
	run := func() {
		if err := a.Run("next"); err != nil {
			b.Fatal(err)
		}
		if err := a.WhenIdle(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
	run()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		run()
	}
	b.StopTimer()
	if n := len(session.DeriveMessages(log.Events())); n != 2*(turns+1+b.N) {
		b.Fatalf("got %d messages", n)
	}
}
