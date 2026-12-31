// Package demo drives the actual agent with an offline, deterministic planner.
// All search, analysis, file writes, validation and rendering use production tools.
package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/data"
	catalog "github.com/herlanai/omnix/docs/research"
	"github.com/herlanai/omnix/research"
	"github.com/herlanai/omnix/studio"
)

type Options struct {
	Dir       string
	Font      []byte
	FontIndex int
	Observe   func(omnix.Event)
}

// Catalog exposes a fresh copy of the pinned sample for CLI and examples.
func Catalog() (*data.Table, research.Local, error) {
	table, err := data.Parse(strings.NewReader(catalog.CSV()), "csv")
	if err != nil {
		return nil, nil, err
	}
	docs := make(research.Local, 0, table.Len())
	for _, row := range table.Page(0, table.Len()) {
		docs = append(docs, research.Document{Title: row[2], URL: row[5], Excerpt: row[7] + "。" + row[8]})
	}
	return table, docs, nil
}

// Run uses the 100 project catalog embedded in the binary. It does not read
// environment keys, make network requests or substitute synthetic statistics.
func Run(ctx context.Context, o Options) (omnix.Result, error) {
	table, docs, err := Catalog()
	if err != nil {
		return omnix.Result{}, err
	}
	s, err := studio.Open(studio.Config{Dir: o.Dir, Search: docs, Tables: map[string]*data.Table{"agents": table}, Font: o.Font, FontIndex: o.FontIndex})
	if err != nil {
		return omnix.Result{}, err
	}
	defer s.Close()
	a, err := s.Agent(omnix.Config{Model: planner{chineseChart: o.Font != nil}, Observe: o.Observe})
	if err != nil {
		return omnix.Result{}, err
	}
	return a.Do(ctx, omnix.Task{
		Prompt:  "调研开源 Agent 设计，统计分类和许可，生成带来源的报告、演示稿、工作簿、图片和视频。",
		Require: []string{"search", "analyze_data", "write_report", "make_deck", "export_workbook", "chart_image", "chart_video"},
		Deliver: []string{"evidence", "analysis", "report", "pptx", "xlsx", "image", "video"},
	})
}

type planner struct{ chineseChart bool }

type result struct {
	Artifacts []omnix.Artifact `json:"artifacts"`
	Value     json.RawMessage  `json:"value"`
}

type input = map[string]any

func (p planner) Complete(_ context.Context, req omnix.Request) (omnix.Reply, error) {
	var reply omnix.Reply
	outputs := map[string]result{}
	for _, m := range req.Messages {
		if m.Role != "tool" {
			continue
		}
		if m.Failed {
			return reply, fmt.Errorf("demo: %s: %s", m.CallID, m.Text)
		}
		var r result
		if err := json.Unmarshal([]byte(m.Text), &r); err != nil || len(r.Artifacts) != 1 {
			return reply, fmt.Errorf("demo: missing receipt for %s", m.CallID)
		}
		outputs[m.CallID] = r
	}
	add := func(id, name string, v input) {
		raw, err := json.Marshal(v)
		if err != nil {
			panic(err)
		} // all inputs below are JSON literals or checked JSON values
		reply.Calls = append(reply.Calls, omnix.Call{ID: id, Name: name, Input: raw})
	}
	names := []string{"earendil-works/pi", "deepseek-ai/deepseek-harness", "langchain-ai/langgraph", "assafelovic/gpt-researcher", "microsoft/data-formulator", "icip-cas/PPTAgent"}
	if len(outputs) == 0 {
		add("evidence", "search", input{"queries": names, "per_query": 1})
		for _, col := range []string{"category", "license"} {
			add(col, "analyze_data", input{"table": "agents", "query": input{"group": col, "op": "count"}})
		}
		return reply, nil
	}
	for _, id := range []string{"evidence", "license", "category"} {
		if _, ok := outputs[id]; !ok {
			return reply, fmt.Errorf("demo: missing %s", id)
		}
	}
	ref := func(id string) string { return outputs[id].Artifacts[0].Location }
	var evidence research.Evidence
	if err := json.Unmarshal(outputs["evidence"].Value, &evidence); err != nil {
		return reply, err
	}
	if len(evidence.Sources) != len(names) {
		return reply, errors.New("demo: incomplete local research")
	}
	for i, v := range evidence.Sources {
		if v.Title != names[i] {
			return reply, fmt.Errorf("demo: unexpected source %s", v.Title)
		}
	}
	var cats, licenses data.Report
	if err := json.Unmarshal(outputs["category"].Value, &cats); err != nil {
		return reply, err
	}
	if err := json.Unmarshal(outputs["license"].Value, &licenses); err != nil {
		return reply, err
	}
	var permissive int
	for _, g := range licenses.Groups {
		if g.Label == "MIT" || g.Label == "Apache-2.0" {
			permissive += int(g.Value)
		}
	}
	if _, done := outputs["slides"]; done {
		reply.Text = fmt.Sprintf("离线演示完成。实际分析了 %d 个项目，覆盖 %d 类，报告引用 %d 个仓库。", cats.Rows, cats.GroupCount, len(evidence.Sources))
		return reply, nil
	}
	title := fmt.Sprintf("OmniX 与 %d 个开源 Agent 项目", cats.Rows)
	add("report", "write_report", input{"title": title, "evidence": ref("evidence"), "sections": []research.Section{
		{Heading: "执行入口", Text: "Pi 提供可扩展的终端操作和 SDK。DeepSeek Harness 把运行时能力拆成插件。OmniX 的 Go 函数可独立注册，命令行复用相同的模型和工具接口。", Sources: []string{"S1", "S2"}},
		{Heading: "中断恢复", Text: "LangGraph 的有状态执行提示了一个具体问题。提交视频生成请求后，进程可能在收到回执前退出。OmniX 保留待核对的调用，恢复时先查明外部状态，避免自动重复提交。", Sources: []string{"S3"}},
		{Heading: "研究与数据", Text: "GPT Researcher 和 Data Formulator 分别面向资料收集与数据分析。OmniX 用独立文件保存证据和分组结果。撰稿按来源编号引用，图表直接读取统计结果。", Sources: []string{"S4", "S5"}},
		{Heading: "演示文稿", Text: "PPTAgent 提醒我们把后续修改也纳入交付。OmniX 在演示稿内嵌入工作簿，文字和图表仍可编辑。", Sources: []string{"S6"}},
	}})
	add("book", "export_workbook", input{"analysis": ref("category")})
	add("slides", "make_deck", input{"title": title, "subtitle": "执行循环、工具权限与任务交付", "evidence": ref("evidence"), "slides": []input{
		{"title": fmt.Sprintf("%d 个项目覆盖 %d 类工作", cats.Rows, cats.GroupCount), "body": "每个仓库只计一次，按本次研究关注的主要用途分类。", "analysis": ref("category")},
		{"title": fmt.Sprintf("%d 个仓库标注 MIT 或 Apache 2.0", permissive), "body": "统计采用仓库根目录许可。模型权重、数据集和商业模块可能另有条款。", "analysis": ref("license")},
		{"title": "执行循环中的权限与恢复", "body": "如果进程在外部请求发出后中断，自动重试可能重复计费。", "points": []string{"执行前校验参数和权限，并保存将要调用的操作。", "收到结果后写入回执，再允许下一步开始。", "如果缺少回执，先核对服务端状态，再决定如何继续。"}, "sources": []string{"S1", "S2", "S3"}},
		{"title": "研究结果怎样进入演示稿", "body": "检索保留来源链接。分析工具把分组结果写入文件，图表直接读取这些数值。演示稿内嵌可编辑的工作簿，引用放在对应页面的备注中。", "sources": []string{"S4", "S5", "S6"}},
	}})
	chart := input{"analysis": ref("license"), "title": fmt.Sprintf("Licenses of %d open-source agent projects", licenses.Rows), "note": "Repository count by license, December 2026"}
	if p.chineseChart {
		chart = input{"analysis": ref("category"), "title": fmt.Sprintf("%d 个开源 Agent 项目的主要用途", cats.Rows), "note": "按研究时关注的首要功能分类，每个仓库只计一次"}
	}
	add("image", "chart_image", chart)
	add("video", "chart_video", chart)
	return reply, nil
}
