package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/skills"
	"github.com/herlanai/omnix/pkg/tools"
)

type orderAdapter func(context.Context, llm.ChatRequest, func(llm.StreamChunk)) error

func (orderAdapter) Name() string { return "offline" }
func (a orderAdapter) Chat(ctx context.Context, r llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	return llm.Usage{}, a(ctx, r, emit)
}

func testScheduler(t *testing.T, worker orderAdapter) Scheduler {
	t.Helper()
	root := t.TempDir()
	reg := skills.NewProject(root)
	s := Scheduler{Registry: reg, Routes: make(map[string]SkillRoute)}
	for _, name := range []string{"left", "right", "review", "manual", "hidden", "unrouted"} {
		dir := filepath.Join(root, ".agents", "skills", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		header := "schedule: When needed"
		if name == "manual" {
			header = "description: Manual skill"
		} else if name == "hidden" {
			header += "\ndisable-model-invocation: true"
		}
		body := "---\n" + header + "\n---\nprivate-" + name
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if name != "unrouted" {
			s.Routes[name] = SkillRoute{Adapter: worker, Options: agent.AgentOptions{Model: name}}
		}
	}
	if err := reg.ScanChecked(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRejectInvalidOrdersBeforeDispatch(t *testing.T) {
	s := testScheduler(t, func(context.Context, llm.ChatRequest, func(llm.StreamChunk)) error {
		t.Error("unexpected worker")
		return nil
	})
	s.MaxStages = 3
	a, b := Stage{Skill: "left"}, Stage{Skill: "right", Group: new(0)}
	for _, stages := range [][]Stage{
		{}, {a, b, a, b}, {a, {Skill: "manual"}}, {a, {Skill: "hidden"}}, {a, {Skill: "unrouted"}},
		{a, {Skill: "unknown"}}, {{Skill: "left", Prompt: strings.Repeat("界", 4097)}},
		{{Skill: "left", Group: new(-1)}}, {{Skill: "left", Group: new(1)}, b}, {b, a, b},
	} {
		if o, err := s.Prepare("goal", stages...); err == nil || o != nil {
			t.Fatalf("accepted invalid stages %+v", stages)
		}
	}
	for _, input := range []string{
		`{"stages":[]}`, `{"stages":[{}]}`, `{"stages":[{"do":"hidden"}]}`,
		`{"stages":[{"do":"left"},{"do":"right","group":0.5}]}`,
		`{"stages":[{"do":"left","tools":["write"]}]}`, `{"stages":[{"do":"left","model":"override"}]}`,
		`{"stages":[{"do":"left","status":"complete"}]}`, `{"stages":[{"do":"left"}],"with":"shell"}`,
	} {
		var payload map[string]any
		if err := json.Unmarshal([]byte(input), &payload); err != nil {
			t.Fatal(err)
		}
		planner := orderAdapter(func(_ context.Context, _ llm.ChatRequest, emit func(llm.StreamChunk)) error {
			emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{Name: "submit_order", Input: payload}})
			return nil
		})
		if o, err := s.Propose(t.Context(), planner, "planner", "goal"); err == nil || o != nil {
			t.Errorf("accepted %s", input)
		}
	}
	for _, count := range []int{0, 1, 2} {
		planner := orderAdapter(func(_ context.Context, _ llm.ChatRequest, emit func(llm.StreamChunk)) error {
			for range count {
				emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{Name: "submit_order",
					Input: map[string]any{"stages": []any{map[string]any{"do": "left"}}}}})
			}
			if count == 1 {
				return errors.New("stream interrupted")
			}
			return nil
		})
		if o, err := s.Propose(t.Context(), planner, "planner", "goal"); err == nil || o != nil {
			t.Errorf("accepted interrupted or ambiguous plan with %d calls", count)
		}
	}
}

const completeReport = `{"status":"complete","summary":"ok","evidence":"passed"}`

func TestOrderResumesAtFailedStages(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	rightStarted := make(chan struct{})
	blocked := true
	s := testScheduler(t, func(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) error {
		var input struct {
			Skill    string
			Previous []handoff
		}
		raw := req.Messages[0].Content[0].Text
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			return err
		}
		if input.Skill != req.Model || !strings.Contains(req.System, "private-"+input.Skill) ||
			strings.Contains(raw, "private-") || strings.Contains(raw, "reasoning") {
			return fmt.Errorf("worker context leaked or incorrectly routed: %s", raw)
		}
		if req.Model != "review" && (len(input.Previous) != 0 || input.Previous == nil) {
			return fmt.Errorf("unexpected handoff: %s", raw)
		}
		switch req.Model {
		case "left":
			select {
			case <-rightStarted:
			case <-ctx.Done():
				return ctx.Err()
			}
		case "right":
			if blocked {
				blocked = false
				close(rightStarted)
				emit(llm.StreamChunk{Kind: llm.ChunkText, Text: `{"status":"blocked","summary":"paused","blocker":"missing file"}`})
				return nil
			}
		case "review":
			want := []handoff{{"left", "ok", "passed"}, {"right", "ok", "passed"}}
			if !slices.Equal(input.Previous, want) {
				return fmt.Errorf("handoff: %s", raw)
			}
		}
		emit(llm.StreamChunk{Kind: llm.ChunkReasoning, Reasoning: "private reasoning"})
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: completeReport})
		return nil
	})
	s.MaxParallel = 2
	rejected := errors.New("host check failed")
	review := s.Routes["review"]
	review.Verify = func(_ context.Context, r StageResult) error {
		if r.Attempts == 1 {
			return rejected
		}
		return nil
	}
	s.Routes["review"] = review
	o, err := s.Prepare("goal", Stage{Skill: "left", Group: new(0)}, Stage{Skill: "right", Group: new(0)}, Stage{Skill: "review"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := o.Run(ctx)
	if !errors.Is(err, ErrStageBlocked) || !first[0].Complete() || first[1].Report.Blocker != "missing file" || first[2].Attempts != 0 {
		t.Fatalf("first run: %+v, %v", first, err)
	}
	first[0].Report.Summary = "mutated"
	second, err := o.Run(ctx)
	if !errors.Is(err, rejected) || second[2].Complete() || first[0].Log != second[0].Log ||
		first[1].Log.SessionID() == second[1].Log.SessionID() || second[1].Log.SessionID() == second[0].Log.SessionID() {
		t.Fatalf("second run: %+v, %v", second, err)
	}
	for range 2 {
		last, err := o.Run(ctx)
		if err != nil || last[0].Attempts != 1 || last[1].Attempts != 2 || last[2].Attempts != 2 || !last[2].Complete() {
			t.Fatalf("resumed: %+v, %v", last, err)
		}
	}
}

func TestOrderCancellationAndOverlap(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	s := testScheduler(t, func(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) error {
		if req.Model != "left" {
			t.Error("queued stage started")
			return nil
		}
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	o, err := s.Prepare("goal", Stage{Skill: "left", Group: new(0)}, Stage{Skill: "right", Group: new(0)})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		got, err := o.Run(ctx)
		if !errors.Is(err, context.Canceled) || got[0].Complete() || got[1].Attempts != 0 {
			t.Errorf("canceled: %+v, %v", got, err)
		}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := o.Run(ctx); !errors.Is(err, ErrOrderRunning) {
		t.Fatalf("overlapping run: %v", err)
	}
	cancel()
	<-done
}

func TestVerifyCancellationIsUnfinished(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := testScheduler(t, func(_ context.Context, _ llm.ChatRequest, emit func(llm.StreamChunk)) error {
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: completeReport})
		return nil
	})
	left := s.Routes["left"]
	left.Verify = func(context.Context, StageResult) error { cancel(); return nil }
	s.Routes["left"] = left
	o, err := s.Prepare("goal", Stage{Skill: "left"}, Stage{Skill: "right"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := o.Run(ctx)
	if !errors.Is(err, context.Canceled) || got[0].Complete() || got[1].Attempts != 0 {
		t.Fatalf("canceled verification: %+v, %v", got, err)
	}
}

func TestOrderPinsPlanAndScopes(t *testing.T) {
	p := tools.NewPipeline()
	for _, name := range []string{"read", "write", "other"} {
		p.WithTool(&tools.Tool{Name: name, Execute: func(context.Context, map[string]any) (any, error) {
			t.Error("unauthorized execution")
			return nil, nil
		}})
	}
	s := testScheduler(t, func(_ context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) error {
		if !strings.Contains(req.System, "private-left") || len(req.Tools) != 1 || req.Tools[0].Name != "read" {
			return errors.New("skill or permissions changed")
		}
		if len(req.Messages) == 1 {
			for _, name := range []string{"write", "other"} {
				emit(llm.StreamChunk{Kind: llm.ChunkToolCall, ToolCall: &llm.ToolCall{ID: name, Name: name}})
			}
			return nil
		}
		if len(req.Messages) != 4 || !req.Messages[2].Content[0].ToolResult.IsError || !req.Messages[3].Content[0].ToolResult.IsError {
			return errors.New("missing denial")
		}
		emit(llm.StreamChunk{Kind: llm.ChunkText, Text: completeReport})
		return nil
	})
	left := s.Routes["left"]
	left.Pipeline, left.AllowedTools = p, []string{"read", "other"}
	s.Routes["left"] = left
	stage := Stage{Skill: "left", Group: new(0)}
	o, err := s.Prepare("goal", stage)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := s.Prepare("goal", stage)
	if err != nil {
		t.Fatal(err)
	}
	*stage.Group = 1
	*o.Stages()[0].Group = 2
	left.AllowedTools[0] = "write"
	skill, _ := s.Registry.Get("left")
	if err := os.WriteFile(skill.Path, []byte("new body"), 0600); err != nil {
		t.Fatal(err)
	}
	s.Registry.Scan()
	if *o.Stages()[0].Group != 0 {
		t.Fatal("mutable group")
	}
	if _, err := o.Run(tools.WithAllowedTools(t.Context(), []string{"read", "write"})); err != nil {
		t.Fatal(err)
	}
	p.WithTool(&tools.Tool{Name: "new"})
	if got, err := stale.Run(t.Context()); err == nil || got[0].Attempts != 0 {
		t.Fatal("changed pipeline used")
	}
}

func TestRejectInvalidAndInterruptedReports(t *testing.T) {
	message := func(text string) session.SessionEvent {
		return session.SessionEvent{Data: session.AssistantMessageData{Content: text}}
	}
	finish := session.SessionEvent{Data: session.TurnEndData{Reason: session.ReasonFinished}}
	for _, text := range []string{
		"", completeReport + "{}", completeReport + strings.Repeat(" ", 4096),
		`{"status":"complete","summary":"ok","evidence":" "}`,
		`{"status":"continue","summary":"work","nextSteps":["publish"]}`,
		`{"status":"blocked","summary":"wait"}`,
		`{"status":"blocked","status":"complete","summary":"ok","evidence":"pass"}`,
		`{"status":"complete","summary":"ok","evidence":"pass","extra":1}`,
	} {
		if _, err := finalReport([]session.SessionEvent{message(text), finish}); err == nil {
			t.Errorf("accepted %.100q", text)
		}
	}
	for _, events := range [][]session.SessionEvent{
		{message(completeReport), {Data: session.StepStartData{}}, finish},
		{message(completeReport), {Data: session.TurnEndData{Reason: session.ReasonInterrupted}}},
	} {
		if _, err := finalReport(events); err == nil {
			t.Fatal("accepted incomplete worker output")
		}
	}
}
