# Project skills and multi-stage orders

[Guide index](README.md) · [简体中文](../zh-CN/skill-orders.md) · [Coding agent](coding.md)

```sh
go run ./examples/skill_order
```

The [offline demo](../../examples/skill_order/main.go) uses a scripted model and three real agent sessions. Two inspectors call `read_file` in parallel. One finds `/v1/items` at `client.go:3` and the other finds `/v2/items` at `server.go:3`. The host independently reads each file to confirm the value and line number. Once both checks pass, a reviewer with no tools receives both reports and flags the mismatch.

## Write and load a skill

Save this file as `.agents/skills/review/SKILL.md` in a trusted project.

```markdown
---
name: review
description: Compare client and server API routes.
schedule: >
  Once both inspectors have provided file and line references,
  compare the paths and explain whether they match.
---
Use paths and citations from the previous reports. Report a blocker if evidence is missing.
```

[`skills.NewProject(root)`](../../pkg/skills/skills.go) checks `.omnix/skills` before `.agents/skills`. Within a layer, the directory form takes precedence over `review.md`. Use UTF-8 files up to 1 MiB. An optional YAML `name` must match the directory or file stem. Parsing uses `go.yaml.in/yaml/v3`. Handle errors from `ScanChecked()`. Each scan replaces the old snapshot, and a malformed higher-priority entry still shadows definitions below it.

A single agent can load instructions on demand. In a host function returning `error`, use an existing prompt assembler `sys` and tool pipeline `pipeline`. The [coding example](coding.md) also exposes this option through `-skills`.

```go
reg := skills.NewProject(root)
if err := reg.ScanChecked(); err != nil {
    return err
}
sys.Register("skills", sysprompt.SectionOrderSkillCatalog, reg.CatalogText())
pipeline.WithTool(skills.NewSkillTool(reg).Tool())
```

The `skill` tool rechecks the registry on every call and returns instructions only. Set `disable-model-invocation: true` or `model-invocable: false` to block model invocation through the tool and exclude the skill from the model catalog and scheduling. Use `user-invocable: false` to block manual invocation. File tools retain their own permissions. Review the skill content and workspace access before enabling them.

## Plan before dispatch

`schedule` gives the planner natural-language guidance. It never starts a timer. Eligibility requires model invocation, nonempty guidance and a host mapping in `Routes`. This function uses the [demo skills](../../examples/skill_order/.agents/skills), a scanned registry, an adapter, a model name and a read-only tool pipeline supplied by the caller.

```go
func prepare(reg *skills.SkillRegistry, adapter llm.LLMAdapter, model string,
    readOnly *tools.Pipeline) (*workflow.Order, error) {
    inspect := workflow.SkillRoute{
        Adapter: adapter, Options: agent.AgentOptions{Model: model},
        Pipeline: readOnly, AllowedTools: []string{"read_file"},
    }
    s := workflow.Scheduler{Registry: reg, MaxParallel: 2,
        Routes: map[string]workflow.SkillRoute{
            "inspect-client": inspect, "inspect-server": inspect,
            "review": {Adapter: adapter, Options: agent.AgentOptions{Model: model}},
        },
    }
    return s.Prepare("Compare the API routes.",
        workflow.Stage{Skill: "inspect-client", Group: new(0)},
        workflow.Stage{Skill: "inspect-server", Group: new(0)},
        workflow.Stage{Skill: "review"},
    )
}
```

For model planning, replace `s.Prepare(...)` with `s.Propose(ctx, planner, model, goal)`. The planner receives the goal and eligible skill names, descriptions and schedules. It must call `submit_order` once. Each stage accepts only `do` and optional `prompt` and `group` fields. Both paths validate the whole order before any worker starts. Inspect a copy with `order.Stages()`, check required stages and ordering against your application policy, then call `results, err := order.Run(ctx)`.

- Omit `group` for a serial stage. Adjacent stages with the same nonnegative number, including zero, may run together. Numbers must increase between groups. Defaults allow 12 stages, 1 active stage, 16 steps per stage and 8 tool calls per step. Stage prompts and reports each have a 4096-character limit.
- The host chooses models, tools and verifiers. A missing pipeline gives no tools. A nil `AllowedTools` inherits pipeline access, an empty slice disables tools, and the parent context can narrow access further. Orders retain the prepared skill bodies and route settings. Keep pipelines immutable and prepare a new order if tool registrations change.
- Each attempt has a fresh session. Only the preceding group's skill names, summaries and evidence pass to the next group in plan order. The host can inspect each returned `StageResult.Log`. Shared adapters, tools and verifiers must support concurrent use. Isolate writable workspaces or serialize writes. The SDK creates no Git worktrees.

## Verify and resume

Finish with one JSON report such as `{"status":"complete","summary":"/v1/items","evidence":"client.go:3"}`. To independently check model evidence, set `SkillRoute.Verify` and inspect a host-selected file, test result or log. Pass a deadline for the full `Run`. The worker's `AgentOptions.DefaultTimeout` covers only the agent turn.

An invalid report, interrupted turn, failed verification or `blocked` report with a `blocker` stops the next group. Use `errors.Is(err, workflow.ErrStageBlocked)` to detect blockers. Call `Run` again on the same in-memory `Order` to skip completed stages, including successful siblings. Check side effects first. There is no automatic rollback or cross-process recovery.

Ordinary [`workflow.Parallel`](../../pkg/workflow/workflow.go) also returns failures joined in declaration order. `Result.Errors()` retains the live error and omits it from JSON. Use `RunLimit(ctx, n)` to cap concurrency among direct children.

The design draws on Noodle's [skill registry](https://github.com/poteto/noodle/blob/82d2921c52370f23f29086de81ccfb600939c037/internal/taskreg/registry.go) and [scheduling loop](https://github.com/poteto/noodle/blob/82d2921c52370f23f29086de81ccfb600939c037/docs/concepts/scheduling.md). OmniX runs in-process without a Noodle installation. See the [scheduler](../../pkg/workflow/scheduler.go), [executor](../../pkg/workflow/order.go) and [streaming integration test](../../tests/skill_order_test.go).
