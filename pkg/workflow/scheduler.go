package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/skills"
	"github.com/herlanai/omnix/pkg/tools"
)

const (
	defaultMaxStages = 12
	maxPromptRunes   = 4096
)

// SkillRoute binds a trusted skill to host-owned resources. A nil pipeline
// provides no tools. AllowedTools can narrow a shared pipeline further.
// Verify runs after a complete report and before releasing the next group.
type SkillRoute struct {
	Adapter      llm.LLMAdapter
	Options      agent.AgentOptions
	Pipeline     *tools.Pipeline
	AllowedTools []string
	Verify       func(context.Context, StageResult) error
}

// Scheduler builds one order at a time. Only skills both schedulable in the
// registry and explicitly mapped in Routes are eligible. The host owns the
// lifetime and concurrency safety of the adapters, pipelines and verifiers.
// Finish configuring pipelines before planning and keep them immutable.
type Scheduler struct {
	Registry    *skills.SkillRegistry
	Routes      map[string]SkillRoute
	MaxStages   int // Default 12.
	MaxParallel int // Default 1, even for explicitly parallel groups.
}

// Stage describes a proposed task. Omit Group for a serial stage. Equal
// consecutive group numbers, including zero, form a parallel group.
type Stage struct {
	Skill  string `json:"do"`
	Prompt string `json:"prompt,omitempty"`
	Group  *int   `json:"group,omitempty"`
}

func (s Stage) clone() Stage {
	if s.Group != nil {
		s.Group = new(*s.Group)
	}
	return s
}

type binding struct {
	skill       skills.Skill
	route       SkillRoute
	toolVersion uint64
}

// Freeze the same definitions for the planner, validation and execution.
// Registry hot reloads only affect newly prepared orders.
func (s Scheduler) snapshot(goal string) ([]binding, error) {
	if s.Registry == nil || strings.TrimSpace(goal) == "" {
		return nil, errors.New("workflow: a skill registry and goal are required")
	}
	var available []binding
	for _, skill := range s.Registry.Schedulable() {
		route, ok := s.Routes[skill.Name]
		if !ok {
			continue
		}
		if !skills.IsName(skill.Name) || strings.TrimSpace(skill.Content) == "" || route.Adapter == nil {
			return nil, fmt.Errorf("workflow: invalid skill or missing adapter for %q", skill.Name)
		}
		if provider := route.Options.Provider; provider != "" && provider != route.Adapter.Name() {
			return nil, fmt.Errorf("workflow: provider %q does not match adapter for %q", provider, skill.Name)
		}
		for _, name := range route.AllowedTools {
			if route.Pipeline == nil || route.Pipeline.Lookup(name) == nil {
				return nil, fmt.Errorf("workflow: unregistered tool %q for %q", name, skill.Name)
			}
		}
		route.AllowedTools = slices.Clone(route.AllowedTools)
		if route.Options.Retry != nil {
			route.Options.Retry = new(*route.Options.Retry)
		}
		if route.Options.MaxSteps <= 0 {
			route.Options.MaxSteps = 16
		}
		if route.Options.MaxToolCallsPerStep <= 0 {
			route.Options.MaxToolCallsPerStep = 8
		}
		b := binding{skill: *skill, route: route}
		if route.Pipeline != nil {
			b.toolVersion = route.Pipeline.ToolVersion()
		}
		available = append(available, b)
	}
	if len(available) == 0 {
		return nil, errors.New("workflow: no schedulable skills with host routes")
	}
	return available, nil
}

func (s Scheduler) stageLimit() int {
	if s.MaxStages > 0 {
		return s.MaxStages
	}
	return defaultMaxStages
}

// Prepare validates the entire host-authored plan before any worker starts.
func (s Scheduler) Prepare(goal string, stages ...Stage) (*Order, error) {
	available, err := s.snapshot(goal)
	if err != nil {
		return nil, err
	}
	return s.prepare(goal, stages, available)
}

func (s Scheduler) prepare(goal string, stages []Stage, available []binding) (*Order, error) {
	if len(stages) == 0 || len(stages) > s.stageLimit() {
		return nil, fmt.Errorf("workflow: expected 1 to %d stages", s.stageLimit())
	}
	o := &Order{goal: goal, parallel: max(1, s.MaxParallel), results: make([]StageResult, len(stages))}
	lastGroup := -1
	for i, stage := range stages {
		idx := slices.IndexFunc(available, func(b binding) bool { return b.skill.Name == stage.Skill })
		if idx < 0 {
			return nil, fmt.Errorf("workflow: stage %d skill %q is unavailable", i+1, stage.Skill)
		}
		if utf8.RuneCountInString(stage.Prompt) > maxPromptRunes {
			return nil, fmt.Errorf("workflow: stage %d prompt exceeds %d characters", i+1, maxPromptRunes)
		}
		if group := stage.Group; group != nil {
			if *group < 0 || *group < lastGroup || (i > 0 && *group == lastGroup && stages[i-1].Group == nil) {
				return nil, fmt.Errorf("workflow: stage %d groups must be nonnegative, ordered and contiguous", i+1)
			}
			lastGroup = *group
		}
		o.stages = append(o.stages, task{stage.clone(), available[idx]})
		o.results[i].Skill = stage.Skill
	}
	return o, nil
}

const planPrompt = `Plan one order for the goal by calling submit_order exactly once. Use the supplied skill descriptions and scheduling guidance. The schedule text describes when a skill is useful. Only select skills needed for this goal. Omit group for serial stages. Assign the same nonnegative group number to consecutive independent stages only when they can safely run together. Group numbers must increase between groups. The next group receives only the preceding group's summaries and evidence. Do not perform the work.`

// Propose sends only the goal and eligible skill metadata to the planner.
// submit_order is a proposal schema, never an executable pipeline tool.
func (s Scheduler) Propose(ctx context.Context, planner llm.LLMAdapter, model, goal string) (*Order, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if planner == nil || strings.TrimSpace(model) == "" {
		return nil, errors.New("workflow: planner adapter and model are required")
	}
	available, err := s.snapshot(goal)
	if err != nil {
		return nil, err
	}
	var names []any
	var catalog []map[string]string
	for _, b := range available {
		names = append(names, b.skill.Name)
		catalog = append(catalog, map[string]string{
			"name": b.skill.Name, "description": b.skill.Description, "schedule": b.skill.Schedule,
		})
	}
	input, _ := json.Marshal(map[string]any{"goal": goal, "skills": catalog})
	schema := proposalSchema(names, s.stageLimit())
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	req := llm.ChatRequest{
		Model: model, System: planPrompt, Messages: []llm.Message{llm.NewUserMessage(string(input))},
		Tools: []llm.ToolSchema{{Name: "submit_order", Description: "Propose the ordered skill stages for host review.", Parameters: params}},
	}
	var call *llm.ToolCall
	count := 0
	_, err = planner.Chat(ctx, req, func(chunk llm.StreamChunk) {
		if chunk.Kind == llm.ChunkToolCall {
			count++
			call = chunk.ToolCall
		}
	})
	if err != nil {
		return nil, fmt.Errorf("workflow: planner: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if count != 1 || call == nil || call.Name != "submit_order" {
		return nil, errors.New("workflow: expected exactly one submit_order call")
	}
	if err := schema.Validate(call.Input); err != nil {
		return nil, fmt.Errorf("workflow: invalid proposal: %w", err)
	}
	raw, err = json.Marshal(call.Input)
	if err != nil {
		return nil, err
	}
	var proposal struct {
		Stages []Stage `json:"stages"`
	}
	if err := json.Unmarshal(raw, &proposal); err != nil {
		return nil, err
	}
	return s.prepare(goal, proposal.Stages, available)
}

func proposalSchema(names []any, limit int) *tools.JsonSchemaNode {
	stage := &tools.JsonSchemaNode{
		Type: tools.TypeObject, AdditionalProperties: new(false), Required: []string{"do"},
		Properties: map[string]*tools.JsonSchemaNode{
			"do":     {Type: tools.TypeString, Enum: names},
			"prompt": {Type: tools.TypeString, MaxLength: new(maxPromptRunes)},
			"group":  {Type: tools.TypeInteger, Minimum: new(0.0)},
		},
	}
	return &tools.JsonSchemaNode{
		Type: tools.TypeObject, AdditionalProperties: new(false), Required: []string{"stages"},
		Properties: map[string]*tools.JsonSchemaNode{
			"stages": {Type: tools.TypeArray, Items: stage, MinItems: new(1), MaxItems: &limit},
		},
	}
}
