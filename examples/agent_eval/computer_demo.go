package main

import (
	"regexp"
	"slices"
	"strings"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/tools"
)

type computerGoal struct{ action, title string }

var computerPrompt = regexp.MustCompile(`^(添加并完成|添加|完成|删除)「([^「」\r\n]{1,80})」[。!]?$`)

func parseComputerGoal(prompt string) computerGoal {
	prompt = strings.TrimSpace(prompt)
	if prompt == "查看清单" {
		return computerGoal{action: prompt}
	}
	if m := computerPrompt.FindStringSubmatch(prompt); m != nil && strings.TrimSpace(m[2]) != "" {
		return computerGoal{m[1], strings.TrimSpace(m[2])}
	}
	return computerGoal{}
}

// Drive the real Agent and tool pipeline with deterministic model replies.
// Click targets are discovered from the latest observation, never fixed pixels.
func (c *computerSession) demo() *scripted {
	g := c.goal
	script := &scripted{}
	action := func(name string, args map[string]any) reply {
		args["action"] = name
		return calls(call(tools.ComputerUseName, args))
	}
	click := func(name string) reply {
		var target reply
		target = func(req llm.ChatRequest) []llm.StreamChunk {
			for _, el := range c.frame.Elements {
				if el.Name == name {
					return action("click", map[string]any{"x": el.X, "y": el.Y})(req)
				}
			}
			// Retry the same lookup after scrolling; never click stale coordinates.
			if strings.HasSuffix(c.frame.Text, "下方还有内容") && c.steps < 14 {
				script.replies = append([]reply{target}, script.replies...)
				return action("scroll", map[string]any{"delta_y": 380})(req)
			}
			return say("当前画面中没有找到控件「" + name + "」，请核对清单。")(req)
		}
		return target
	}
	plan := []reply{action("screenshot", map[string]any{})}
	if strings.HasPrefix(g.action, "添加") {
		plan = append(plan, click("新任务"), action("type", map[string]any{"text": g.title}), action("key", map[string]any{"key": "Enter"}))
	}
	if strings.HasSuffix(g.action, "完成") {
		plan = append(plan, click("完成 "+g.title))
	}
	if g.action == "删除" {
		plan = append(plan, click("删除 "+g.title))
	}
	plan = append(plan, func(req llm.ChatRequest) []llm.StreamChunk {
		text := "未能验证预期的清单变化，请查看操作记录。"
		if g.action == "查看清单" {
			text = c.frame.Text
		} else if r := c.score(); r != nil && r.Status == "pass" {
			text = "已" + g.action + "「" + g.title + "」。"
		}
		return say("离线演示 · " + text)(req)
	})
	script.replies = plan
	return script
}

// The same checks apply to the offline script and live models. Inspect the
// actual page state, independent of any claim in the model's final message.
func (c *computerSession) score() *result {
	g := c.goal
	if g.action == "" {
		return nil
	}
	checks := []check{expect("观察测试窗口", c.steps > 0, "先调用 screenshot 获取当前控件和坐标")}
	if g.action != "查看清单" {
		sameTitle := func(t computerTask) bool { return t.Title == g.title }
		prev := slices.IndexFunc(c.before, sameTitle)
		next := slices.IndexFunc(c.tasks, sameTitle)
		ok := false
		switch g.action {
		case "添加", "添加并完成":
			ok = prev == -1 && next >= 0 && c.tasks[next].Done == (g.action == "添加并完成")
		case "完成":
			ok = prev >= 0 && !c.before[prev].Done && next >= 0 && c.tasks[next].Done
		case "删除":
			ok = prev >= 0 && next == -1
		}
		rest := func(tasks []computerTask) []computerTask {
			return slices.DeleteFunc(slices.Clone(tasks), sameTitle)
		}
		checks = append(checks, expect("核对任务状态", ok, g.action+"「"+g.title+"」"),
			expect("保留其他任务", slices.Equal(rest(c.before), rest(c.tasks)), "其他任务的内容、状态和顺序不变"))
	}
	r := &result{Status: "pass", Checks: checks}
	if slices.ContainsFunc(checks, func(v check) bool { return !v.Pass }) {
		r.Status, r.Hint = "fail", "检查任务是否已存在或已完成。通过操作回放核对点击位置和提交后的任务状态。"
	}
	return r
}
