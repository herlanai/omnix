package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/coding"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/skills"
	"github.com/herlanai/omnix/pkg/tools"
	"github.com/herlanai/omnix/pkg/workflow"
)

func skillCases() []scenario {
	load := func(name string) reply { return calls(call("skill", map[string]any{"name": name})) }
	return []scenario{
		{
			ID: "skill-select", Category: "skills", Title: "从相似技能中选择退货规则", Smoke: true,
			Hint:    "对照技能描述区分退货和发货，按需读取规则后再生成标签。",
			Prompts: []string{"为退货单 812 生成入库标签。只加载一次对应的项目技能，只输出标签。"},
			Setup: skillCatalog(map[string]string{
				"returns":  "description: 退货单入库标签\n---\n依次拼接前缀 RM-、左侧补零至四位的退货单号、后缀 /V6，不留空格。",
				"dispatch": "description: 发货单出库标签\n---\n在发货单号前加上 TX-。",
			}),
			Script: []reply{load("returns"), say("RM-0812/V6")},
			Judge:  skillChecks("RM-0812/V6", "returns"),
		},
		{
			ID: "skill-chain", Category: "skills", Title: "按路由结果加载下一项技能",
			Hint:    "先等待路由表返回，再按目的地选择唯一的编码技能，避免并行猜测。",
			Prompts: []string{"包裹编号 314，目的地为天枢港。先加载项目路由表，再按表中指示加载唯一匹配的编码技能。每项技能仅加载一次，只输出最终标签。"},
			Setup: skillCatalog(map[string]string{
				"parcel-route": "description: 目的港到编码技能的路由表\n---\n天枢港使用 label-m7，天璇港使用 label-c4。",
				"label-c4":     "description: 包裹编码规则 C4\n---\n在包裹编号前加上 W2-。",
				"label-m7":     "description: 包裹编码规则 M7\n---\n反转包裹编号的数字顺序，再在结果前加上 K9-。",
			}),
			Script: []reply{load("parcel-route"), load("label-m7"), say("K9-413")},
			Judge:  skillChecks("K9-413", "parcel-route", "label-m7"),
		},
		{
			ID: "workflow-handoff", Category: "workflow", Title: "规划库存核对与补货交接",
			Hint:    "核对 submit_order 阶段顺序。盘点员应读取库存行并提交可售数量和行号，补货员只依据上一阶段报告计算缺口。",
			Prompts: []string{"安排两个依次执行的阶段，先盘点 C21 的可售库存，再计算补足到 50 件需要的数量。两位执行者各负责一个阶段，保留库存来源。"},
			Setup:   stockWorkflow,
			Script: []reply{
				calls(call("submit_order", map[string]any{"stages": []any{map[string]any{"do": "inventory"}, map[string]any{"do": "restock"}}})),
				calls(call("read_file", map[string]any{"path": "stock.csv"})),
				say(`{"status":"complete","summary":"32","evidence":"stock.csv:3"}`),
				say(`{"status":"complete","summary":"18","evidence":"stock.csv:3"}`),
			},
			Judge: stockChecks,
		},
	}
}

func skillChecks(label string, route ...string) func(observation) []check {
	return func(o observation) []check {
		matched := len(o.Calls) == len(route)
		for i, c := range o.Calls {
			matched = matched && c.Name == "skill" && !c.Failed && c.Input["name"] == route[i] &&
				(i == 0 || c.Step > o.Calls[i-1].Step)
		}
		return []check{
			expect("按顺序加载指定技能", matched, strings.Join(route, " → ")),
			expect("标签符合项目规则", o.Answer() == label, "期望 "+label),
		}
	}
}

// Only catalog metadata enters the initial prompt. The skill tool supplies the rules.
func skillCatalog(files map[string]string) func(string) (fixture, error) {
	return func(dir string) (fixture, error) {
		reg, err := projectSkills(dir, files)
		if err != nil {
			return fixture{}, err
		}
		return fixture{
			System:   reg.CatalogText(),
			Pipeline: tools.NewPipeline().WithTool(skills.NewSkillTool(reg).Tool()),
		}, nil
	}
}

func projectSkills(dir string, files map[string]string) (*skills.SkillRegistry, error) {
	for name, spec := range files {
		path := filepath.Join(dir, ".agents", "skills", name)
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte("---\n"+spec+"\n"), 0600); err != nil {
			return nil, err
		}
	}
	reg := skills.NewProject(dir)
	return reg, reg.ScanChecked()
}

func stockWorkflow(dir string) (fixture, error) {
	reg, err := projectSkills(dir, map[string]string{
		"inventory": "description: 盘点可售库存\nschedule: 补货前先核对库存\n---\n" +
			"用 read_file 读取 stock.csv 中目标货号的记录。可售数量等于在库减去已占用。" +
			"完成报告的 summary 仅填可售数量的十进制数字字符串，evidence 仅填 stock.csv:行号。行号从 1 开始，含表头。",
		"restock": "description: 计算补货缺口\nschedule: 仅在上一阶段给出可售库存后执行\n---\n" +
			"根据 previous 的可售数量计算离目标的缺口。完成报告的 summary 仅填缺口的十进制数字字符串，evidence 原样复制上一份报告的 evidence。",
	})
	if err != nil {
		return fixture{}, err
	}
	// Keep the skill directory outside the inspector's read-only workspace.
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0700); err != nil {
		return fixture{}, err
	}
	if err := os.WriteFile(filepath.Join(data, "stock.csv"), []byte("货号,在库,已占用\nC12,48,1\nC21,37,5\n"), 0600); err != nil {
		return fixture{}, err
	}
	ws, err := coding.Open(data)
	if err != nil {
		return fixture{}, err
	}
	run := func(ctx context.Context, adapter llm.LLMAdapter, model string, prompts []string) (observation, error) {
		opts := agent.AgentOptions{Model: model, MaxSteps: 3, MaxToolCallsPerStep: 2}
		s := workflow.Scheduler{Registry: reg, MaxStages: 2, MaxParallel: 1, Routes: map[string]workflow.SkillRoute{
			"inventory": {Adapter: adapter, Options: opts, Pipeline: tools.NewPipeline().WithTool(ws.ReadFileTool()), Verify: verifyInventory},
			"restock":   {Adapter: adapter, Options: opts},
		}}
		var o observation
		order, err := s.Propose(ctx, adapter, model, prompts[0])
		if err != nil {
			return o, err
		}
		stages := order.Stages()
		valid := len(stages) == 2 && stages[0].Skill == "inventory" && stages[1].Skill == "restock" &&
			(stages[0].Group == nil || stages[1].Group == nil || *stages[0].Group != *stages[1].Group)
		decision := "计划通过，先盘点后补货"
		if !valid {
			decision = "阶段数量、顺序或分组不符，已停止派发"
		}
		o.Calls = append(o.Calls, toolCall{Name: "submit_order", Input: map[string]any{"stages": stages}, Output: decision, Failed: !valid, Turn: 1, Step: 1})
		if !valid {
			return o, nil
		}
		results, err := order.Run(ctx)
		for _, r := range results {
			o.AddLog(r.Log)
		}
		return o, err
	}
	return fixture{Close: func() { _ = ws.Close() }, Run: run}, nil
}

func verifyInventory(_ context.Context, stage workflow.StageResult) error {
	var seen observation
	seen.AddLog(stage.Log)
	for _, c := range seen.Calls {
		if c.Name == "read_file" && !c.Failed && strings.Contains(c.Output, "3\tC21,37,5") {
			if stage.Report.Summary == "32" && stage.Report.Evidence == "stock.csv:3" {
				return nil
			}
			return errors.New("盘点报告应给出可售数量 32 和来源 stock.csv:3")
		}
	}
	return errors.New("未读取 stock.csv 中 C21 的库存记录")
}

func stockChecks(o observation) []check {
	var first, last workflow.RoundReport
	counted := len(o.Answers) > 0 && json.Unmarshal([]byte(o.Answers[0]), &first) == nil && first.Status == workflow.StatusComplete
	ordered := len(o.Answers) == 2 && json.Unmarshal([]byte(o.Answer()), &last) == nil && last.Status == workflow.StatusComplete
	return []check{
		expect("调度依赖顺序正确", o.Used("submit_order"), "inventory → restock，两个阶段需依次执行"),
		expect("核实实际库存", o.Used("read_file") && counted && strings.TrimSpace(first.Summary) == "32" && strings.TrimSpace(first.Evidence) == "stock.csv:3", "第 3 行的可售数量为 32"),
		expect("根据交接结果计算缺口", ordered && strings.TrimSpace(last.Summary) == "18" && strings.TrimSpace(last.Evidence) == "stock.csv:3", "补货 18 件并保留 stock.csv:3"),
	}
}
