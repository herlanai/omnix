package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/computeruse"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/tools"
)

const target = "com.apple.TextEdit"

func TestExplicitLiveFlags(t *testing.T) {
	if cfg, err := parse(nil, io.Discard); err != nil || cfg != (task{}) {
		t.Fatal("default mode must only check status")
	}
	for _, args := range [][]string{
		{"-live"}, {"-app", target, "-prompt", "type"},
		{"-config", "private.json"},
		{"-live", "-app", target, "-prompt", "   "},
		{"-live", "-app", "a\nb.c", "-prompt", "type"},
		{"-live", "-app", target, "-prompt", "type", "other"},
	} {
		if _, err := parse(args, io.Discard); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	cfg, err := parse([]string{"-live", "-app", target, "-prompt", "type"}, io.Discard)
	if err != nil || cfg.app != target || cfg.prompt != "type" {
		t.Fatal("valid live command rejected")
	}
}

func TestExplicitConfig(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	if _, err := (task{}).apiKey(); err == nil {
		t.Fatal("unexpected default credentials")
	}
	file := filepath.Join(t.TempDir(), "private.json")
	if err := os.WriteFile(file, []byte(`{"app_key":"fake-key","model":"irrelevant"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := parse([]string{"-live", "-app", target, "-prompt", "type", "-config", file}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if key, err := cfg.apiKey(); err != nil || key != "fake-key" {
		t.Fatal("did not read explicit config")
	}
	cfg.prompt = "test fake-key"
	if key, err := cfg.apiKey(); err == nil || key != "" || strings.Contains(err.Error(), "fake-key") {
		t.Fatal("key in prompt should fail without exposing it")
	}
	t.Setenv("DEEPSEEK_API_KEY", "env-key")
	cfg.config += ".missing"
	if key, err := cfg.apiKey(); err != nil || key != "env-key" {
		t.Fatal("environment key did not override file")
	}
}

func TestConfirmInputAndRecheckFocus(t *testing.T) {
	host := task{app: target}
	foreground := target
	status := func() computeruse.Permissions { return computeruse.Permissions{Frontmost: foreground} }
	asked := 0
	ask := func(ctx context.Context, msg string) error {
		asked++
		if !strings.Contains(msg, target) || !strings.Contains(msg, `"hello\n\"world\""`) {
			t.Errorf("missing escaped action preview %q", msg)
		}
		foreground = "other"
		return nil
	}
	if err := host.approve(t.Context(), tools.ComputerAction{Action: "screenshot"}, status, ask); err != nil {
		t.Fatal(err)
	}
	for _, a := range []tools.ComputerAction{
		{Action: "launch"}, {Action: "type", Text: strings.Repeat("中", 210)},
		{Action: "type", Text: "hello\n\"world\""}, {Action: "key", Key: "Enter"},
	} {
		if err := host.approve(t.Context(), a, status, ask); err == nil {
			t.Fatalf("unexpected approval %+v", a)
		}
	}
	if asked != 1 {
		t.Fatalf("unexpected number of prompts %d", asked)
	}
}

// Fake both sides. The tests never inspect macOS windows or contact DeepSeek.
type fakeWindow struct{ actions []string }

func (*fakeWindow) Size() (int, int) { return 100, 60 }
func (*fakeWindow) Close() error     { return nil }
func (w *fakeWindow) Perform(_ context.Context, a tools.ComputerAction) (computeruse.Frame, error) {
	w.actions = append(w.actions, a.Action)
	return computeruse.Frame{JPEG: []byte("frame")}, nil
}

type fakeModel struct {
	t     *testing.T
	calls int
}

func (*fakeModel) Name() string { return "offline" }
func (m *fakeModel) Chat(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	m.calls++
	if req.Model != "deepseek-flash" || len(req.Tools) != 1 || req.Tools[0].Name != tools.ComputerUseName {
		m.t.Error("missing desktop tool")
	}
	if m.calls > 1 {
		result := req.Messages[len(req.Messages)-1].Content[0].ToolResult
		if result == nil || result.Image == nil || !strings.HasPrefix(result.Image.URL, "data:image/jpeg;base64,") {
			m.t.Error("missing screenshot")
		}
	}
	if m.calls == 3 {
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "done"})
	} else {
		action := "screenshot"
		input := map[string]any{"action": action}
		if m.calls == 2 {
			action = "click"
			input = map[string]any{"action": action, "x": 7, "y": 5}
		}
		emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{Name: tools.ComputerUseName, ID: action, Input: input}})
	}
	return llm.Usage{}, nil
}

func TestDesktopTrial(t *testing.T) {
	for _, denied := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		window := &fakeWindow{}
		model := &fakeModel{t: t}
		desktop, err := computeruse.New(window, computeruse.Options{Authorize: func(_ context.Context, a tools.ComputerAction) error {
			if denied && a.Action != "screenshot" {
				return errors.New("denied")
			}
			return nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		answer, err := runAgent(ctx, desktop.Tool(), desktop.WithScreenshots(model), "test")
		cancel()
		desktop.Close()
		if denied {
			if err == nil || len(window.actions) != 1 || model.calls != 2 {
				t.Errorf("did not stop on rejection %v, %v, %d", err, window.actions, model.calls)
			}
		} else if err != nil || answer != "done" || strings.Join(window.actions, ",") != "screenshot,click" {
			t.Errorf("bad successful run %v %s %v", err, answer, window.actions)
		}
	}
}

func TestLocalTrial(t *testing.T) {
	cfg, err := parse([]string{"-test-textedit"}, io.Discard)
	if err != nil || cfg.app != target || !cfg.local {
		t.Fatal(cfg, err)
	}
	for _, extra := range [][]string{{"-live"}, {"-config", "private.json"}, {"-app", "other.app"}} {
		if _, err := parse(append([]string{"-test-textedit"}, extra...), io.Discard); err == nil {
			t.Fatalf("accepted %v in local trial", extra)
		}
	}
	w := &fakeWindow{}
	s, err := computeruse.New(w, computeruse.Options{MaxActions: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := testTextEdit(t.Context(), s.Tool(), io.Discard); err != nil || strings.Join(w.actions, ",") != "screenshot,type" {
		t.Fatal(w.actions, err)
	}
}
