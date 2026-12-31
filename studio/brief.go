package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/data"
)

// BriefOptions selects an offline aggregation and the files to produce from
// its exact values. An analysis JSON is always saved. Formats defaults to
// xlsx and pptx. The visual formats share a maximum of ten displayed groups.
type BriefOptions struct {
	Table    string
	Query    data.Query
	Title    string
	Language string
	Formats  []string
	Seconds  int
	Observe  func(omnix.Event)
}

type briefExport struct {
	tool, kind string
}

var briefFormats = map[string]briefExport{
	"xlsx": {"export_workbook", "xlsx"}, "pptx": {"make_deck", "pptx"},
	"png": {"chart_image", "image"}, "mp4": {"chart_video", "video"},
}

// Brief runs a fixed, local plan through the same agent, tools, context
// permissions and artifact checks as an interactive task. Even a studio with
// remote providers attached will not expose them to this plan.
func (s *Studio) Brief(ctx context.Context, o BriefOptions) (omnix.Result, error) {
	var empty omnix.Result
	if o.Language != "" && o.Language != "en" && o.Language != "zh" {
		return empty, errors.New("brief: language must be en or zh")
	}
	if o.Seconds < 0 || o.Seconds > 10 {
		return empty, errors.New("brief: video duration must be 1..10 seconds or zero for default")
	}
	if o.Query.Op == "" {
		o.Query.Op = "count"
	}
	if o.Formats == nil {
		o.Formats = []string{"xlsx", "pptx"}
	}
	tools, kinds := []string{"analyze_data"}, []string{"analysis"}
	visual := false
	seen := map[string]bool{}
	for _, f := range o.Formats {
		if seen[f] {
			return empty, fmt.Errorf("brief: repeated format %q", f)
		}
		seen[f] = true
		if f == "json" {
			continue
		}
		e, ok := briefFormats[f]
		if !ok {
			return empty, fmt.Errorf("brief: unknown format %q", f)
		}
		visual = visual || f != "xlsx"
		tools = append(tools, e.tool)
		kinds = append(kinds, e.kind)
	}
	if o.Query.Limit == 0 {
		o.Query.Limit = 1000
		if visual {
			o.Query.Limit = 10
		}
	}
	if visual && o.Query.Limit > 10 {
		return empty, errors.New("brief: visual formats require a limit of at most 10 groups")
	}
	// Only fixed tool inputs are encoded here. The planner never interprets
	// a cell, label or file path as a command, tool name or instruction.
	plan := omnix.ModelFunc(func(ctx context.Context, r omnix.Request) (omnix.Reply, error) {
		var out omnix.Reply
		add := func(name string, input any) error {
			raw, err := json.Marshal(input)
			if err != nil {
				return err
			}
			out.Calls = append(out.Calls, omnix.Call{ID: name, Name: name, Input: raw})
			return nil
		}
		var ref string
		completed := 0
		for _, m := range r.Messages {
			if m.Role != "tool" {
				continue
			}
			if m.Failed {
				return out, fmt.Errorf("brief: %s: %s", m.CallID, m.Text)
			}
			completed++
			if m.CallID == "analyze_data" {
				var v struct {
					Artifacts []omnix.Artifact `json:"artifacts"`
				}
				if json.Unmarshal([]byte(m.Text), &v) != nil || len(v.Artifacts) != 1 || v.Artifacts[0].Kind != "analysis" {
					return out, errors.New("brief: missing analysis receipt")
				}
				ref = v.Artifacts[0].Location
			}
		}
		if completed == 0 {
			err := add("analyze_data", analyzeInput{Table: o.Table, Query: o.Query})
			return out, err
		}
		report, err := readJSON[data.Report](ctx, s, "analysis", ref)
		if err != nil {
			return out, err
		}
		title, metric, summary := briefText(o, report)
		if completed == len(tools) {
			out.Text = title + "\n" + summary
			for _, g := range report.Groups[:min(10, len(report.Groups))] {
				if utf8.RuneCountInString(g.Label) <= 96 {
					out.Text += fmt.Sprintf("\n%q  %s", g.Label, strconv.FormatFloat(g.Value, 'g', -1, 64))
				}
			}
			return out, nil
		}
		for _, name := range tools[1:] {
			var input any
			switch name {
			case "export_workbook":
				input = exportInput{Analysis: ref}
			case "make_deck":
				input = deckInput{Title: title, Subtitle: summary, Slides: []slideInput{{Title: metric, Body: briefRange(o.Language, report), Analysis: ref}}}
			case "chart_image":
				input = chartInput{Analysis: ref, Title: title, Note: summary}
			case "chart_video":
				input = animateInput{Analysis: ref, Title: title, Note: summary, Seconds: o.Seconds}
			}
			if err := add(name, input); err != nil {
				return out, err
			}
		}
		return out, nil
	})
	a, err := s.Agent(omnix.Config{Model: plan, Observe: o.Observe})
	if err != nil {
		return empty, err
	}
	return a.Do(ctx, omnix.Task{Prompt: "Summarize the supplied table locally.", Allow: tools, Require: tools, Deliver: kinds})
}

func briefText(o BriefOptions, r data.Report) (title, metric, summary string) {
	q := r.Query
	metric = q.Op
	if q.Column != "" {
		metric += "(" + q.Column + ")"
	}
	if q.Group != "" {
		metric += " by " + q.Group
	}
	summary = fmt.Sprintf("%d of %d rows matched, %d missing values, %d of %d groups shown", r.Matched, r.Rows, r.Missing, len(r.Groups), r.GroupCount)
	if o.Language == "zh" {
		metric = map[string]string{"count": "记录数", "distinct": "去重计数", "sum": "合计", "mean": "平均值", "min": "最小值", "max": "最大值", "median": "中位数", "p90": "第 90 百分位数", "stddev": "总体标准差"}[q.Op]
		if q.Column != "" {
			metric = q.Column + " " + metric
		}
		if q.Group != "" {
			metric = "按 " + q.Group + " 分组的" + metric
		}
		summary = fmt.Sprintf("共 %d 行数据", r.Rows)
		if r.Matched != r.Rows {
			summary += fmt.Sprintf("，匹配 %d 行", r.Matched)
		}
		if r.Missing > 0 {
			summary += fmt.Sprintf("，缺失 %d 个值", r.Missing)
		}
		if len(r.Groups) != r.GroupCount {
			summary += fmt.Sprintf("，展示 %d 组中的 %d 组", r.GroupCount, len(r.Groups))
		} else if q.Group != "" {
			summary += fmt.Sprintf("，覆盖 %d 个分组", r.GroupCount)
		}
	}
	title = strings.TrimSpace(o.Title)
	if title == "" {
		title = metric
	}
	return
}

func briefRange(language string, r data.Report) string {
	lo, hi := r.Groups[0].Value, r.Groups[0].Value
	for _, g := range r.Groups[1:] {
		lo = min(lo, g.Value)
		hi = max(hi, g.Value)
	}
	if lo == hi {
		if language == "zh" {
			return fmt.Sprintf("图中各组的数值均为 %g。", lo)
		}
		return fmt.Sprintf("Every displayed value is %g.", lo)
	}
	if language == "zh" {
		return fmt.Sprintf("图中各组的数值从 %g 到 %g。", lo, hi)
	}
	return fmt.Sprintf("Displayed values range from %g to %g.", lo, hi)
}
