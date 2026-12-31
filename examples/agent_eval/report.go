package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/herlanai/omnix/pkg/llm"
)

type report struct {
	Version      string    `json:"version"`
	Started      time.Time `json:"started_at"`
	Mode         string    `json:"mode"`
	Model        string    `json:"model"`
	Label        string    `json:"label,omitempty"`
	Instructions string    `json:"instructions_hash,omitempty"`
	Baseline     string    `json:"baseline,omitempty"`
	Planned      int       `json:"planned"`
	Timeout      string    `json:"timeout"`
	MaxRequests  int       `json:"max_requests,omitempty"`
	Passed       int       `json:"passed"`
	Failed       int       `json:"failed"`
	Errors       int       `json:"errors"`
	Requests     int       `json:"requests"`
	ToolCalls    int       `json:"tool_calls"`
	DurationMS   int64     `json:"duration_ms"`
	InputTokens  int       `json:"input_tokens"`
	OutputTokens int       `json:"output_tokens"`
	CacheHits    int       `json:"cache_hit_tokens"`
	Stopped      string    `json:"stopped,omitempty"`
	Matched      int       `json:"matched"`
	Improved     int       `json:"improved"`
	Regressed    int       `json:"regressed"`
	Groups       []group   `json:"groups"`
	Results      []result  `json:"results"`
}
type group struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Passed int    `json:"passed"`
	Total  int    `json:"total"`
}

func (r *report) add(v result, baseline *report) {
	if baseline != nil {
		for _, old := range baseline.Results {
			if old.ID == v.ID && old.Trial == v.Trial {
				v.Previous = old.Status
				r.Matched++
				if old.Status == "fail" && v.Status == "pass" {
					r.Improved++
				}
				if old.Status == "pass" && v.Status == "fail" {
					r.Regressed++
				}
				break
			}
		}
	}
	r.Results = append(r.Results, v)
	r.Requests += v.Requests
	r.ToolCalls += len(v.Trace)
	r.InputTokens += v.InputTokens
	r.OutputTokens += v.OutputTokens
	r.CacheHits += v.CacheHits
	index := 0
	for index < len(r.Groups) && r.Groups[index].ID != v.Category {
		index++
	}
	if index == len(r.Groups) {
		r.Groups = append(r.Groups, group{ID: v.Category, Name: categories[v.Category]})
	}
	g := &r.Groups[index]
	g.Total++
	switch v.Status {
	case "pass":
		r.Passed++
		g.Passed++
	case "fail":
		r.Failed++
	default:
		r.Errors++
	}
}

func (r *report) execute(ctx context.Context, op options, cases []scenario, adapter llm.LLMAdapter, base *report, key string, out io.Writer) {
	defer func() { r.DurationMS = time.Since(r.Started).Milliseconds() }()
	for trial := 1; trial <= op.repeat; trial++ {
		for _, s := range cases {
			if ctx.Err() != nil {
				r.Stopped = "已取消，保留已运行的结果"
				return
			}
			if op.live && r.Requests >= op.maxRequests {
				r.Stopped = "已达到本次模型请求上限"
				return
			}
			fmt.Fprintf(out, "[%02d/%02d] %-19s %s  ", len(r.Results)+1, r.Planned, s.ID, s.Title)
			runCtx, cancel := context.WithTimeout(ctx, op.timeout)
			v := evaluate(runCtx, s, adapter, r.Model)
			cancel()
			v.Trial = trial
			if key != "" {
				v.redact(key)
			}
			r.add(v, base)
			fmt.Fprintf(out, "%s  %d ms · %d 次请求 · %d 次工具\n", statusName(v.Status), v.DurationMS, v.Requests, len(v.Trace))
			if v.Error != "" {
				fmt.Fprintf(out, "  %s\n", v.Error)
			}
			for _, c := range v.Checks {
				if !c.Pass {
					fmt.Fprintf(out, "  %s · %s\n", c.Name, c.Detail)
				}
			}
			if ctx.Err() != nil {
				r.Stopped = "已取消，保留已运行的结果"
				return
			}
			switch v.FailureKind {
			case "invalid-credential", "quota", "budget":
				r.Stopped = "已停止后续请求，请检查密钥、余额或运行预算"
				return
			}
		}
	}
}

// Provider errors never include raw response bodies. Also redact accidental
// key echoes from responses, tool arguments and grading details before export.
func (v *result) redact(key string) {
	clean := func(s string) string { return strings.ReplaceAll(s, key, "[redacted]") }
	v.Error = clean(v.Error)
	for i, a := range v.Answers {
		v.Answers[i] = clean(a)
	}
	for i, c := range v.Checks {
		v.Checks[i].Detail = clean(c.Detail)
	}
	for i, t := range v.Trace {
		v.Trace[i].Input = clean(t.Input)
		v.Trace[i].Output = clean(t.Output)
		v.Trace[i].Tool = clean(t.Tool)
	}
}

func statusName(s string) string {
	switch s {
	case "pass":
		return "通过"
	case "fail":
		return "未通过"
	case "error":
		return "运行错误"
	default:
		return "未比较"
	}
}

//go:embed report.html
var page string

func saveReports(dir string, r report) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, "report.json"), data, 0600); err != nil {
		return err
	}
	tmpl, err := template.New("report").Funcs(template.FuncMap{
		"status":   statusName,
		"category": func(s string) string { return categories[s] },
		"add":      func(a, b int) int { return a + b },
		"pct": func(n, d int) int {
			if d == 0 {
				return 0
			}
			return (n*100 + d/2) / d
		},
		"duration": func(ms int64) string {
			if ms < 1000 {
				return fmt.Sprintf("%d ms", ms)
			}
			return fmt.Sprintf("%.1f s", float64(ms)/1000)
		},
	}).Parse(page)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, r); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "report.html"), buf.Bytes(), 0600)
}
