package computeruse_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/computeruse"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/tools"
)

type driver struct {
	perform func(context.Context, tools.ComputerAction) (computeruse.Frame, error)
	closed  int
}

func (d *driver) Size() (int, int) { return 320, 200 }
func (d *driver) Perform(ctx context.Context, a tools.ComputerAction) (computeruse.Frame, error) {
	return d.perform(ctx, a)
}
func (d *driver) Close() error { d.closed++; return nil }

func newSession(t *testing.T, d *driver, opts computeruse.Options) *computeruse.Session {
	t.Helper()
	s, err := computeruse.New(d, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil || d.closed != 1 {
			t.Errorf("close count %d, error %v", d.closed, err)
		}
	})
	return s
}

func TestSessionApprovalsAndBudget(t *testing.T) {
	denied := errors.New("user denied")
	missed := errors.New("capture after input failed")
	var observed []string
	d := &driver{perform: func(_ context.Context, a tools.ComputerAction) (computeruse.Frame, error) {
		observed = append(observed, a.Action)
		if a.Action == "click" {
			return computeruse.Frame{}, missed
		}
		return computeruse.Frame{Text: "observed"}, nil
	}}
	s := newSession(t, d, computeruse.Options{MaxActions: 3, Authorize: func(_ context.Context, a tools.ComputerAction) error {
		if a.Action == "type" {
			return denied
		}
		return nil
	}})
	call := func(args map[string]any, want error) {
		t.Helper()
		if _, err := s.Tool().Execute(t.Context(), args); !errors.Is(err, want) {
			t.Fatalf("action %v: got %v want %v", args, err, want)
		}
	}
	click := map[string]any{"action": "click", "x": 10, "y": 11}
	observe := map[string]any{"action": "screenshot"}
	call(click, computeruse.ErrObserve)
	call(observe, nil)
	call(map[string]any{"action": "type", "text": "ABC"}, denied)
	call(click, computeruse.ErrObserve)
	call(observe, nil)
	call(click, missed)
	call(observe, computeruse.ErrLimit)
	if !slices.Equal(observed, []string{"screenshot", "screenshot", "click"}) {
		t.Fatal(observed)
	}
	_ = s.Close()
	call(observe, computeruse.ErrClosed)

	if _, err := computeruse.OpenDesktop("com.example.app", computeruse.Options{}); !errors.Is(err, computeruse.ErrAuthorization) {
		t.Fatal("desktop without authorization", err)
	}
}

func TestSessionFailedActionRequiresFreshImage(t *testing.T) {
	s := newSession(t, &driver{perform: func(_ context.Context, a tools.ComputerAction) (computeruse.Frame, error) {
		if a.Action == "click" {
			return computeruse.Frame{}, errors.New("moved")
		}
		return computeruse.Frame{Text: "observed"}, nil
	}}, computeruse.Options{})
	_, err := s.Tool().Execute(t.Context(), map[string]any{"action": "screenshot"})
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"action": "click", "x": 0, "y": 0}
	if _, err = s.Tool().Execute(t.Context(), input); err == nil {
		t.Fatal("missing driver error")
	}
	if _, err = s.Tool().Execute(t.Context(), input); !errors.Is(err, computeruse.ErrObserve) {
		t.Fatal(err)
	}
}

func TestSessionCloseCancelsInFlightAndQueued(t *testing.T) {
	started := make(chan struct{})
	s := newSession(t, &driver{perform: func(ctx context.Context, a tools.ComputerAction) (computeruse.Frame, error) {
		close(started)
		<-ctx.Done()
		return computeruse.Frame{}, ctx.Err()
	}}, computeruse.Options{})
	var group sync.WaitGroup
	call := func() {
		_, err := s.Tool().Execute(t.Context(), map[string]any{"action": "screenshot"})
		if !errors.Is(err, context.Canceled) && !errors.Is(err, computeruse.ErrClosed) {
			t.Errorf("unexpected error %v", err)
		}
	}
	group.Go(call)
	<-started
	group.Go(call)
	group.Go(func() { _ = s.Close() })
	done := make(chan struct{})
	go func() { group.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not release the driver")
	}
}

type recorder struct{ req llm.ChatRequest }

func (*recorder) Name() string { return "capture" }
func (r *recorder) Chat(_ context.Context, req llm.ChatRequest, _ func(llm.StreamChunk)) (llm.Usage, error) {
	r.req = req
	return llm.Usage{}, nil
}

func TestScreenshotsOnlyOnMatchingToolResult(t *testing.T) {
	f := computeruse.Frame{Text: "test", JPEG: []byte("hello"), Elements: []computeruse.Element{{Name: "button"}}}
	s := newSession(t, &driver{perform: func(context.Context, tools.ComputerAction) (computeruse.Frame, error) { return f, nil }},
		computeruse.Options{OnFrame: func(_ tools.ComputerAction, local computeruse.Frame) {
			local.JPEG[0] = '!'
			local.Elements[0].Name = "mutated"
		}})
	p := tools.NewPipeline().WithTool(s.Tool())
	call := &tools.ToolCallRequest{CallID: brand.NewToolCallID("test"), Tool: tools.ComputerUseName, Input: map[string]any{"action": "screenshot"}}
	if result := p.Run(tools.WithAllowedTools(t.Context(), []string{}), call, nil); !result.IsError {
		t.Fatal("scope bypass")
	}
	result := p.Run(t.Context(), call, nil)
	data, err := json.Marshal(result.Value)
	if err != nil || result.IsError || strings.Contains(string(data), "aGVsbG8=") || !strings.Contains(string(data), "button") {
		t.Fatal(err, string(data), result.Error)
	}
	f.JPEG[0] = '!'
	r := &recorder{}
	vision := s.WithScreenshots(r)
	for _, tc := range []struct {
		name, id     string
		failed, show bool
	}{
		{tools.ComputerUseName, "test", false, true},
		{tools.ComputerUseName, "old", false, false},
		{tools.CurrentTimeName, "test", false, false},
		{tools.ComputerUseName, "test", true, false},
	} {
		tr := &llm.ToolResultContent{ToolUseID: tc.id, Content: "text", IsError: tc.failed}
		req := llm.ChatRequest{Messages: []llm.Message{
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.ToolUse(&llm.ToolCall{ID: tc.id, Name: tc.name})}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResult(tr)}},
		}}
		if _, err := vision.Chat(t.Context(), req, nil); err != nil {
			t.Fatal(err)
		}
		img := r.req.Messages[1].Content[0].ToolResult.Image
		if (img != nil) != tc.show || (img != nil && img.URL != "data:image/jpeg;base64,aGVsbG8=") || tr.Image != nil || req.Messages[1].Content[0].ToolResult.Image != nil {
			t.Fatalf("unexpected attachment for %+v", tc)
		}
	}
	_ = s.Close()
	if _, err := vision.Chat(t.Context(), llm.ChatRequest{}, nil); !errors.Is(err, computeruse.ErrClosed) {
		t.Fatal(err)
	}
}
