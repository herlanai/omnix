package coding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

type taskAdapter func(context.Context, llm.ChatRequest, func(llm.StreamChunk)) (llm.Usage, error)

func (taskAdapter) Name() string { return "fixture" }
func (f taskAdapter) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	return f(ctx, req, emit)
}

func TestTaskDefaultsStayReadOnly(t *testing.T) {
	root := t.TempDir()
	step := 0
	model := taskAdapter(func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		var names []string
		for _, tool := range req.Tools {
			names = append(names, tool.Name)
		}
		if !slices.Equal(names, []string{"list_files", "read_file", "search_files", "symbols"}) {
			t.Errorf("tools %q", names)
		}
		step++
		switch step {
		case 1:
			emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: "look", Name: "list_files", Input: map[string]any{}}})
		case 2:
			emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: "write", Name: "apply_patch", Input: map[string]any{
				"changes": []any{map[string]any{"path": "unexpected", "content": "data"}},
			}}})
		default:
			emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "read only"})
		}
		return llm.Usage{}, nil
	})
	result, err := RunTask(t.Context(), root, "look", model, TaskOptions{})
	if err != nil || result.Answer != "read only" || result.ToolErrors != 1 || result.Steps != 3 || len(result.Files) != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if _, err := os.Stat(filepath.Join(root, "unexpected")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("write reached disk: %v", err)
	}
}

func TestTaskRejectsImpossibleChecksBeforeModel(t *testing.T) {
	model := taskAdapter(func(context.Context, llm.ChatRequest, func(llm.StreamChunk)) (llm.Usage, error) {
		t.Error("unexpected model request")
		return llm.Usage{}, nil
	})
	checks := fixtureOptions(t)
	opts := TaskOptions{Checks: &checks}
	ctx := tools.WithAllowedTools(t.Context(), []string{"read_file"})
	if _, err := RunTask(ctx, t.TempDir(), "fix", model, opts); err == nil || !strings.Contains(err.Error(), "parent scope") {
		t.Fatal(err)
	}
	opts.MaxSteps = 2
	if _, err := RunTask(t.Context(), t.TempDir(), "fix", model, opts); err == nil || !strings.Contains(err.Error(), "at least 3 model steps") {
		t.Fatal(err)
	}
	opts.MaxSteps = 3
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		checks.Commands[name] = checks.Commands["test"]
	}
	checks.MaxRuns = 9
	if _, err := RunTask(t.Context(), t.TempDir(), "fix", model, opts); err == nil || !strings.Contains(err.Error(), "at least 4 model steps") {
		t.Fatal(err)
	}
	opts.MaxSteps = 0
	checks.Commands["second"] = checks.Commands["test"]
	checks.MaxRuns = 1
	if _, err := RunTask(t.Context(), t.TempDir(), "fix", model, opts); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatal(err)
	}
}

func TestTaskFailureKeepsEvidenceAndHidesProvisionalAnswer(t *testing.T) {
	for _, run := range []bool{false, true} {
		root := t.TempDir()
		step := 0
		model := taskAdapter(func(_ context.Context, _ llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
			step++
			var call *llm.ToolCall
			switch {
			case step == 1:
				call = &llm.ToolCall{ID: "inspect", Name: "list_files", Input: map[string]any{}}
			case step == 2:
				call = &llm.ToolCall{ID: "write", Name: "write_file", Input: map[string]any{"path": "source", "content": "bad"}}
			case step == 3 && run:
				call = &llm.ToolCall{ID: "check", Name: "run_check", Input: map[string]any{"name": "test"}}
			default:
				emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "passed"})
				return llm.Usage{}, nil
			}
			emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: call})
			return llm.Usage{}, nil
		})
		checks := fixtureOptions(t)
		checks.MaxRuns = 1
		result, err := RunTask(t.Context(), root, "fix", model, TaskOptions{AllowWrite: true, Checks: &checks})
		if err == nil || result.Answer != "" || result.Reason != session.ReasonInterrupted ||
			!slices.Equal(result.Files, []string{"source"}) || !slices.Equal(result.PendingChecks, []string{"test"}) || len(result.PassedChecks) != 0 {
			t.Fatalf("run=%t result=%+v err=%v", run, result, err)
		}
		if run && (result.CheckRuns != 1 || result.ToolErrors != 1 || step != 4 || !strings.Contains(err.Error(), "budget")) {
			t.Fatalf("exhausted checks: %+v %v", result, err)
		}
		if !run && (result.CheckRuns != 0 || step != 5 || !strings.Contains(err.Error(), "completion rejected")) {
			t.Fatalf("missing checks: %+v %v", result, err)
		}
		if errs := result.Log.Check(); len(errs) > 0 {
			t.Fatal(errs)
		}
	}
}

func TestTaskJoinsAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	model := taskAdapter(func(ctx context.Context, _ llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "partial"})
		cancel()
		return llm.Usage{}, ctx.Err()
	})
	result, err := RunTask(ctx, t.TempDir(), "inspect", model, TaskOptions{})
	if !errors.Is(err, context.Canceled) || result.Reason != session.ReasonAborted || result.Answer != "" {
		t.Fatalf("%+v %v", result, err)
	}
	if _, open := result.Log.OpenTurn(); open {
		t.Fatal("returned before cleanup")
	}
}
