# 项目技能与分阶段任务

[文档目录](README.md) · [English](../en/skill-orders.md) · [编程 Agent](coding.md)

```sh
go run ./examples/skill_order
```

[离线示例](../../examples/skill_order/main.go)用脚本模拟模型，实际运行三个 Agent 会话。两个检查员并行调用 `read_file`，分别得到 `client.go:3` 的 `/v1/items` 和 `server.go:3` 的 `/v2/items`。宿主独立读取指定文件核对结论和行号。两个结果都通过后，没有工具权限的审阅者才会收到报告，并指出路径不一致。

## 编写和加载技能

把以下内容保存到可信项目的 `.agents/skills/review/SKILL.md`。

```markdown
---
name: review
description: 比对客户端和服务端的接口路径。
schedule: >
  客户端和服务端检查都提供了文件和行号时，
  汇总两边的路径，指出是否一致。
---
使用上一组报告中的路径和引用。证据不足时说明阻碍。
```

[`skills.NewProject(root)`](../../pkg/skills/skills.go) 依次查找 `.omnix/skills` 和 `.agents/skills`，同层优先使用目录内的 `SKILL.md`，也兼容 `review.md`。文件限 1 MiB、UTF-8 编码。YAML 中的 `name` 可省略，填写时必须与目录或文件名匹配。解析器使用 `go.yaml.in/yaml/v3`。请处理 `ScanChecked()` 的错误，扫描会替换旧快照，格式错误的高优先级技能仍会遮蔽同名的低优先级定义。

单个 Agent 可按需读取技能。把下面的片段放到返回 `error` 的宿主函数中，使用现有提示词组装器 `sys` 和工具流水线 `pipeline`。也可直接使用[编程示例的 `-skills` 参数](coding.md)。

```go
reg := skills.NewProject(root)
if err := reg.ScanChecked(); err != nil {
    return err
}
sys.Register("skills", sysprompt.SectionOrderSkillCatalog, reg.CatalogText())
pipeline.WithTool(skills.NewSkillTool(reg).Tool())
```

`skill` 工具仅返回指令，调用时重新检查注册表。设置 `disable-model-invocation: true` 或 `model-invocable: false` 可禁止模型通过该工具加载技能，同时将它从模型目录和调度候选中移除。`user-invocable: false` 控制手动调用。独立的文件工具仍遵循自己的权限。启用技能前应审查内容和工作区访问范围。

## 先规划，再执行

`schedule` 是供规划模型阅读的自然语言条件，不会启动定时器。只有允许模型调用、存在非空 `schedule` 且由宿主在 `Routes` 中绑定的技能才能进入任务。下面的函数使用[示例技能目录](../../examples/skill_order/.agents/skills)，由调用方提供已扫描的注册表、适配器、模型名和只读工具流水线。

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

也可把 `s.Prepare(...)` 换成 `s.Propose(ctx, planner, model, goal)`。规划模型只收到目标及候选技能的名称、描述和调度条件。它必须调用一次 `submit_order`，每个阶段只能提交 `do`、可选的 `prompt` 和 `group`。两种路径都会在启动任何执行者前校验整个计划。通过 `order.Stages()` 检查计划副本，按业务规则确认必要阶段和顺序，然后调用 `results, err := order.Run(ctx)`。

- 省略 `group` 表示独立串行阶段。相邻阶段使用相同非负编号即可并行，包括编号 0。组号递增且不可跨组复用。默认上限为 12 个阶段、同时执行 1 个阶段、每阶段 16 步、每步 8 次工具调用。阶段提示和报告各限 4096 个字符。
- 宿主指定模型、工具和验收函数。未提供流水线就没有工具。`AllowedTools` 为 `nil` 时继承流水线权限，空切片禁用全部工具，父级上下文还可收紧权限。计划固定技能正文和路由配置。请保持流水线不变，重新注册工具后需要重新规划。
- 每次尝试使用独立会话。下一组只会按计划顺序收到紧邻上一组的技能名、摘要和证据。宿主可查看各次返回的 `StageResult.Log`。并发使用的适配器、工具及验收函数须支持并发。写操作请使用独立工作区或串行执行，SDK 不创建 Git 工作树。

## 验收与恢复

执行者最后一条消息须为一份 JSON 报告，例如 `{"status":"complete","summary":"/v1/items","evidence":"client.go:3"}`。模型提供的证据需要独立核查时，设置 `SkillRoute.Verify`，用宿主选定的文件、测试结果或日志核实。为整个 `Run` 设置上下文期限，`AgentOptions.DefaultTimeout` 只限制 Agent 回合。

报告无效、会话中断、验收失败或返回 `blocked` 和 `blocker` 都会阻止下一组启动。使用 `errors.Is(err, workflow.ErrStageBlocked)` 识别阻碍。对同一个内存中的 `Order` 再调用 `Run` 会跳过所有成功阶段，保留同组成功结果。重试前检查已产生的副作用。没有自动回滚或跨进程恢复。

普通 [`workflow.Parallel`](../../pkg/workflow/workflow.go) 也会将失败按声明顺序合并并返回。`Result.Errors()` 保留本次运行的错误，不写入 JSON。`RunLimit(ctx, n)` 可限制直接子步骤的并发数。

设计参考了 Noodle 的[技能注册](https://github.com/poteto/noodle/blob/82d2921c52370f23f29086de81ccfb600939c037/internal/taskreg/registry.go)和[调度流程](https://github.com/poteto/noodle/blob/82d2921c52370f23f29086de81ccfb600939c037/docs/concepts/scheduling.md)。OmniX 在 Go 进程内运行，无需安装 Noodle。实现见[规划器](../../pkg/workflow/scheduler.go)、[执行器](../../pkg/workflow/order.go)和[流式集成测试](../../tests/skill_order_test.go)。
