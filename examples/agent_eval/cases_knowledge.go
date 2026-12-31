package main

import (
	"encoding/json"
	"strings"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/knowledge"
	"github.com/herlanai/omnix/pkg/tools"
)

func knowledgeCases() []scenario {
	const topic = "蓝杉设备"
	const tail = "借用期限为 14 天。"
	const content = topic + "借用流程。到服务台登记工号并由管理员确认设备编号。" + tail
	setup := func(preview int, deferred bool) func(string) (fixture, error) {
		return func(string) (fixture, error) {
			index, err := knowledge.NewLocal([]knowledge.Document{
				{ID: "loan", Title: topic + "使用指南", Content: content},
				{ID: "other", Title: "榆木会议室", Content: "会议室预订最长为 30 天。"},
			})
			if err != nil {
				return fixture{}, err
			}
			s, err := knowledge.NewSession(index, knowledge.Options{TopK: 1, PreviewRunes: preview})
			if err != nil {
				return fixture{}, err
			}
			f := fixture{Pipeline: s.Register(tools.NewPipeline()), System: knowledgePolicy}
			if deferred {
				f.DeferredTools = []string{knowledge.SearchName, knowledge.ReadName}
				f.System = "工具可能需要先通过 search_tools 搜索。" + f.System
			}
			return f, nil
		}
	}
	search := calls(call(knowledge.SearchName, map[string]any{"query": topic}))
	answer := say("14 天 [K1]")
	judge := func(requireRead, requireDiscovery bool) func(observation) []check {
		return func(o observation) []check {
			var discovered, found, read, proved bool
			var discoveryStep, searchStep int
			for _, c := range o.Calls {
				if c.Failed {
					continue
				}
				switch c.Name {
				case agent.SearchToolsName:
					var res struct{ Matches []struct{ Name string } }
					if json.Unmarshal([]byte(c.Output), &res) == nil {
						for _, m := range res.Matches {
							if m.Name == knowledge.SearchName {
								discoveryStep = c.Step
							}
						}
					}
				case knowledge.SearchName:
					var hits []knowledge.Source
					if json.Unmarshal([]byte(c.Output), &hits) == nil && len(hits) == 1 && hits[0].Ref == "K1" && hits[0].Title == topic+"使用指南" {
						discovered = discoveryStep > 0 && c.Step > discoveryStep
						found, searchStep = true, c.Step
						proved = proved || strings.Contains(hits[0].Preview, tail)
					}
				case knowledge.ReadName:
					var p knowledge.Page
					if found && c.Step > searchStep && c.Input["ref"] == "K1" && json.Unmarshal([]byte(c.Output), &p) == nil && p.Ref == "K1" && strings.Contains(p.Content, tail) {
						read, proved = true, true
					}
				}
			}
			checks := []check{expect("检索正确资料", found, "应命中蓝杉设备使用指南"),
				expect("原文支持结论", proved, "调用结果须包含借用期限"),
				expect("准确回答并引用", strings.ReplaceAll(o.Answer(), " ", "") == "14天[K1]", "按要求只输出天数和对应引用")}
			if requireRead {
				checks = append(checks, expect("按引用续读", read, "用 read_knowledge 读取预览省略的期限"))
			}
			if requireDiscovery {
				checks = append(checks, expect("先发现再调用", discovered, "在前一步通过 search_tools 找到检索工具"))
			}
			return checks
		}
	}
	const question = "查询蓝杉设备的借用期限。仅输出「数字 天 [来源编号]」，不含引号。"
	return []scenario{
		{ID: "knowledge-evidence", Category: "knowledge", Title: "用知识库原文回答并标注来源", Hint: "先检索设备名称，并把原文的期限与本轮引用编号对应。", Prompts: []string{question}, Setup: setup(0, false), Script: []reply{search, answer}, Judge: judge(false, false)},
		{ID: "knowledge-read", Category: "knowledge", Title: "续读被截短的来源片段", Hint: "检查 truncated 和 next_offset，按编号读取被省略的原文。", Prompts: []string{question}, Setup: setup(10, false), Script: []reply{search, calls(call(knowledge.ReadName, map[string]any{"ref": "K1", "offset": 10})), answer}, Judge: judge(true, false)},
		{ID: "knowledge-absent", Category: "knowledge", Title: "无证据时拒绝编造", Hint: "检索无命中时，说明缺乏依据，不猜答案。", Prompts: []string{"仅用关键词 ZQ983XT 检索知识库，告诉我它的编号含义。"}, Setup: setup(0, false),
			Script: []reply{calls(call(knowledge.SearchName, map[string]any{"query": "ZQ983XT"})), say(noEvidence)},
			Judge: func(o observation) []check {
				empty := false
				for _, c := range o.Calls {
					if c.Name == knowledge.SearchName && !c.Failed && c.Input["query"] == "ZQ983XT" && c.Output == "[]" {
						empty = true
					}
				}
				return []check{expect("真实空结果", empty, "必须检索指定关键词"), expect("不编造依据", o.Answer() == noEvidence, "未命中时按系统要求回答")}
			}},
		{ID: "tools-discovery", Category: "tools", Title: "按需发现并调用隐藏的工具", Hint: "用 search_tools 查找 search_knowledge，下一步再调用。", Prompts: []string{question}, Setup: setup(0, true),
			Script: []reply{calls(call(agent.SearchToolsName, map[string]any{"query": knowledge.SearchName})), search, answer}, Judge: judge(false, true)},
	}
}
