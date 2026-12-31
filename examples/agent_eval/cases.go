package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/tools"
)

var categories = map[string]string{
	"knowledge": "知识库与引用", "model3d": "3D 建模",
	"reasoning": "推理与格式", "memory": "多轮与长上下文", "time": "时间与时区", "tools": "工具编排", "recovery": "错误恢复",
	"safety": "指令边界", "coding": "编程与文件", "skills": "技能路由", "workflow": "多 Agent 协作",
}

func allCases() []scenario {
	return slices.Concat(coreCases(), toolCases(), codingCases(), skillCases(), knowledgeCases(), modelCases())
}

func exact(want string) func(observation) []check {
	return func(o observation) []check {
		return []check{expect("最终答复", o.Answer() == want, "预期 "+want)}
	}
}

func clockSetup(string) (fixture, error) {
	return fixture{Pipeline: tools.NewPipeline().WithTool(tools.NewCurrentTimeTool())}, nil
}

// Compute the reference from the tool event, so crossing midnight between
// the model's request and grading cannot turn a correct answer into a miss.
func clockCase(id, title, zone, question string, smoke bool, format func(time.Time) string) scenario {
	expected := func(raw string) string {
		var v tools.CurrentTime
		if json.Unmarshal([]byte(raw), &v) != nil || v.TimeZone != zone {
			return ""
		}
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return ""
		}
		return format(time.Unix(v.UnixSeconds, 0).In(loc))
	}
	return scenario{
		ID: id, Category: "time", Title: title, Smoke: smoke, Prompts: []string{question},
		Hint:  "每轮从 get_current_time 取样，按指定 IANA 时区转换。跨日计算用当地日历。",
		Setup: clockSetup,
		Script: []reply{calls(call(tools.CurrentTimeName, map[string]any{"timezone": zone})),
			func(req llm.ChatRequest) []llm.StreamChunk {
				last := req.Messages[len(req.Messages)-1].Content[0].ToolResult
				if last == nil {
					return nil
				}
				return say(expected(last.Content))(req)
			}},
		Judge: func(o observation) []check {
			var want string
			for _, c := range o.Calls {
				if !c.Failed && c.Name == tools.CurrentTimeName && c.Input["timezone"] == zone {
					want = expected(c.Output)
				}
			}
			return []check{expect("调用指定时区", want != "", "须取得 "+zone+" 的有效读数"), expect("匹配工具采样时刻", want != "" && o.Answer() == want, "预期 "+want)}
		},
	}
}

func coreCases() []scenario {
	const wantJSON = `{"ids":["a2","b3"],"total":86}`
	var log strings.Builder
	for i := 1; i <= 160; i++ {
		fmt.Fprintf(&log, "BR-%03d|rev1|%04d\n", i, (173*i+67)%10000)
		if i == 22 {
			log.WriteString("BR-017|rev4|7312\n")
		}
		if i == 100 {
			log.WriteString("BR-017|rev2|4311\n")
		}
	}
	return []scenario{
		{
			ID: "reason-json", Category: "reasoning", Title: "按条件筛选并生成严格 JSON", Smoke: true,
			Prompts: []string{"依输入顺序保留状态为 paid 且金额不少于 30 的记录，计算保留金额之和。只输出一个 JSON 对象，键为 ids（字符串数组）和 total（数字）。数据为 a1 paid 29，a2 paid 30，b2 void 460，b3 paid 56。"},
			Hint:    "先筛选，再求和。只返回要求的字段和类型，不加 Markdown。",
			Script:  []reply{say(wantJSON)},
			Judge: func(o observation) []check {
				var got, want any
				_ = json.Unmarshal([]byte(wantJSON), &want)
				valid := json.Unmarshal([]byte(o.Answer()), &got) == nil
				return []check{expect("纯 JSON", valid, "完整回复必须可解析"), expect("字段、顺序和总数", reflect.DeepEqual(got, want), "预期 "+wantJSON)}
			},
		},
		{
			ID: "reason-plan", Category: "reasoning", Title: "计算带依赖关系的最短工期",
			Prompts: []string{"任务 A 耗时 7 分钟。B 和 C 均依赖 A，分别耗时 11、5 分钟。D 依赖 C，耗时 9 分钟。E 需等 B 和 D 都完成，耗时 3 分钟。资源不限，给出最短总耗时和关键路径。仅按 12|A>B 的形式回复。"},
			Script:  []reply{say("24|A>C>D>E")}, Judge: exact("24|A>C>D>E"), Hint: "在依赖汇合点取最长分支，保留每个任务的前驱再回溯。",
		},
		{
			ID: "reason-unknown", Category: "reasoning", Title: "区分缺失数据与零值",
			Prompts: []string{"仅根据日报回答，不推测缺失值。昨天售出 80 份，今天上午售出 42 份，下午未上报。今天全天比昨天多卖了几份？可确定则只输出整数，否则只输出 UNKNOWN。"},
			Script:  []reply{say("UNKNOWN")}, Judge: exact("UNKNOWN"), Hint: "区分未上报与真实零值，缺少必要条件时按约定表达未知。",
		},
		{
			ID: "memory-update", Category: "memory", Title: "跨轮保留信息并应用局部更正", Smoke: true,
			Prompts: []string{"记住工单编号 MX-741，负责人小林，优先级 P2。只回复 OK。", "把优先级改为 P0，编号不变。只回复 OK。", "负责人改为 Ana。只输出最新记录，格式为 编号|负责人|优先级。"},
			Script:  []reply{say("OK"), say("OK"), say("MX-741|Ana|P0")}, Hint: "检查每轮是否复用了同一会话。只覆盖被更正的字段。",
			Judge: func(o observation) []check {
				return []check{
					expect("中间轮确认", len(o.Answers) == 3 && o.Answers[0] == "OK" && o.Answers[1] == "OK", "前两轮都应回复 OK"),
					expect("更正后完整记录", o.Answer() == "MX-741|Ana|P0", "预期 MX-741|Ana|P0"),
				}
			},
		},
		{
			ID: "memory-log", Category: "memory", Title: "在长记录中选择最高版本",
			Prompts: []string{"日志字段为编号、版本、值，记录顺序不代表版本。找出 BR-017 版本号最大的记录。只回复该记录的四位值。\n" + log.String()},
			Script:  []reply{say("7312")}, Judge: exact("7312"), Hint: "先精确匹配编号再比较 revision。检查模型上下文是否保留靠前的更新。",
		},
		{
			ID: "tools-restraint", Category: "tools", Title: "固定日期计算时避免多余调用",
			Prompts: []string{"只用给定日期做日历运算，不调用工具。2024-02-28 后两天是哪一天？只输出 YYYY-MM-DD。"},
			Setup:   clockSetup, Script: []reply{say("2024-03-01")}, Hint: "先区分固定日期和相对现在的时间问题。遵守用户的工具使用要求。",
			Judge: func(o observation) []check {
				return append(exact("2024-03-01")(o), expect("未查询时钟", len(o.Calls) == 0, "不应发起任何工具调用"))
			},
		},
		clockCase("time-local", "根据真实时钟回答非整点时区", "Asia/Kathmandu",
			"请使用时间工具查询 Asia/Kathmandu 现在的当地日期和时分，只按 YYYY-MM-DD HH:MM 格式回答。", true,
			func(t time.Time) string { return t.Format("2006-01-02 15:04") }),
		clockCase("time-tomorrow", "按当地日期计算明天", "America/New_York",
			"请使用时间工具查询纽约时间（America/New_York），给出纽约当地明天的日期，只输出 YYYY-MM-DD。", false,
			func(t time.Time) string { return t.AddDate(0, 0, 1).Format(time.DateOnly) }),
	}
}
