package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/herlanai/omnix/pkg/coding"
	"github.com/herlanai/omnix/pkg/llm"
)

const regression = `package greeting

import "testing"

func TestGreetings(t *testing.T) {
	if got := Greet("Go"); got != "Hello Go" {
		t.Errorf("unexpected greeting %q", got)
	}
	if got := Bye("Go"); got != "Bye Go" {
		t.Errorf("unexpected farewell %q", got)
	}
}
`

func demo(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "omnix-coding-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for path, content := range map[string]string{
		"greet.go":  "package greeting\n\nfunc Greet(name string) string { return \"Hello\" + name }\n",
		"bye.go":    "package greeting\n\nfunc Bye(name string) string { return \"Bye\" + name }\n",
		"AGENTS.md": "Add a regression test for bug fixes.",
	} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0600); err != nil {
			return err
		}
	}
	fmt.Println("Offline demo · scripted adapter · expect a failing test before the repair")
	return execute(ctx, dir, "Fix the missing spaces in both greetings.", &script{}, coding.TaskOptions{
		Model: "offline", InstructionsDir: ".", AllowWrite: true,
		Checks: &coding.CheckOptions{
			Commands: map[string][]string{"test": {"go", "test", "greet.go", "bye.go", "greet_test.go"}},
			Env:      map[string]string{"GOWORK": "off", "GOPROXY": "off"},
			MaxRuns:  2,
		},
	})
}

type script struct{ step int }

func (*script) Name() string { return "offline" }
func (s *script) Chat(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	if !strings.Contains(req.System, "Add a regression test") {
		return llm.Usage{}, fmt.Errorf("missing project guidance")
	}
	var last string
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if r := b.ToolResult; r != nil {
				if r.IsError && r.ToolUseID != "red" {
					return llm.Usage{}, fmt.Errorf("%s failed: %s", r.ToolUseID, r.Content)
				}
				last = r.Content
			} else if b.Kind == llm.BlockText {
				last = b.Text
			}
		}
	}
	call := func(id, name string, args map[string]any) {
		emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: id, Name: name, Input: args}})
	}
	s.step++
	switch s.step {
	case 1:
		call("locate", "symbols", map[string]any{})
		call("references", "search_files", map[string]any{"query": "func (Greet|Bye)", "regex": true})
	case 2:
		if !strings.Contains(last, "greet.go:3:") || !strings.Contains(last, "bye.go:3:") {
			return llm.Usage{}, fmt.Errorf("missing greeting functions")
		}
		call("read-greet", "read_file", map[string]any{"path": "greet.go"})
		call("read-bye", "read_file", map[string]any{"path": "bye.go"})
	case 3:
		call("test", "write_file", map[string]any{"path": "greet_test.go", "content": regression})
	case 4:
		call("red", "run_check", map[string]any{"name": "test"})
	case 5:
		if !strings.Contains(last, "HelloGo") || !strings.Contains(last, "ByeGo") {
			return llm.Usage{}, fmt.Errorf("expected both regression failures, got %s", last)
		}
		call("fix", "apply_patch", map[string]any{"changes": []any{
			map[string]any{"path": "greet.go", "old_string": `"Hello" + name`, "new_string": `"Hello " + name`},
			map[string]any{"path": "bye.go", "old_string": `"Bye" + name`, "new_string": `"Bye " + name`},
		}})
	case 6:
		// Deliberately try to finish before testing the new revision.
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "Fixed."})
	case 7:
		if !strings.Contains(last, "run_check") {
			return llm.Usage{}, fmt.Errorf("missing host verification feedback")
		}
		call("green", "run_check", map[string]any{"name": "test"})
	default:
		if !strings.HasPrefix(last, "test passed") {
			return llm.Usage{}, fmt.Errorf("expected a passing test, got %s", last)
		}
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "Fixed greet.go:3 and bye.go:3. TestGreetings failed on both original functions and passed after the patch."})
	}
	return llm.Usage{}, nil
}
