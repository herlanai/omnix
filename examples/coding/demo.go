package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/herlanai/omnix/pkg/llm"
)

const broken = `package greeting

func Greet(name string) string { return "Hello" + name }
`

const regression = `package greeting

import "testing"

func TestGreet(t *testing.T) {
	if got := Greet("Go"); got != "Hello Go" {
		t.Fatalf("unexpected greeting %q", got)
	}
}
`

func demo(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "omnix-coding-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for path, content := range map[string]string{"greet.go": broken, "AGENTS.md": "Add a regression test for bug fixes."} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0600); err != nil {
			return err
		}
	}
	fmt.Println("Offline demo · scripted adapter · temporary Go project")
	if err := execute(ctx, dir, ".", true, false, "Fix the missing space in Greet.", &script{}, "offline"); err != nil {
		return err
	}
	// The host runs this fixed command only on the local, scripted fixture.
	// No shell or process tool is available to the model.
	fmt.Println("Host verification · go test greet.go greet_test.go")
	cmd := exec.CommandContext(ctx, "go", "test", "greet.go", "greet_test.go")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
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
				if r.IsError {
					return llm.Usage{}, fmt.Errorf("%s failed: %s", r.ToolUseID, r.Content)
				}
				last = r.Content
			}
		}
	}
	call := func(id, name string, args map[string]any) {
		emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: id, Name: name, Input: args}})
	}
	s.step++
	switch s.step {
	case 1:
		call("list", "list_files", map[string]any{"glob": "*.go"})
		call("search", "search_files", map[string]any{"query": "func Greet"})
	case 2:
		if !strings.Contains(last, "greet.go:3:") {
			return llm.Usage{}, fmt.Errorf("Greet not found")
		}
		call("read", "read_file", map[string]any{"path": "greet.go"})
	case 3:
		call("edit", "edit_file", map[string]any{"path": "greet.go", "old_string": `"Hello" + name`, "new_string": `"Hello " + name`})
		call("test", "write_file", map[string]any{"path": "greet_test.go", "content": regression})
	case 4:
		call("verify", "read_file", map[string]any{"path": "greet.go"})
	default:
		if !strings.Contains(last, `"Hello " + name`) {
			return llm.Usage{}, fmt.Errorf("edit verification failed")
		}
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "Fixed the missing space in greet.go:3 and added TestGreet in greet_test.go."})
	}
	return llm.Usage{}, nil
}
