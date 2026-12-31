// Run go run ./examples/agent_eval for an offline check, or add -chat for the local playground.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/credentials"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/llm/provider_deepseek"
)

const suiteVersion = "omnix-agent-v2"
const defaultConfig = "examples/agent_eval/config.local.json"

type options struct {
	knowledgeDir                                                   string
	live, list, retryFailed                                        bool
	config, model, only, suite, baseline, instructions, label, out string
	repeat, maxRequests                                            int
	timeout                                                        time.Duration
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := runCLI(ctx, os.Args[1:], os.Stdout)
	stop()
	os.Exit(code)
}

func runCLI(ctx context.Context, args []string, out io.Writer) int {
	var op options
	var chat bool
	var port int
	f := flag.NewFlagSet("agent_eval", flag.ContinueOnError)
	f.SetOutput(out)
	f.BoolVar(&chat, "chat", false, "启动本机对话页，可选择离线演示或按用量计费的在线模型")
	f.StringVar(&op.knowledgeDir, "knowledge-dir", "", "仅用于 -chat，用指定目录的 UTF-8 Markdown 和文本文件替换内置示例知识库")
	f.IntVar(&port, "port", 7820, "本机对话页端口")
	f.BoolVar(&op.list, "list", false, "列出题目 ID、类别和标题，不会发起模型请求")
	f.BoolVar(&op.live, "live", false, "调用真实 DeepSeek 模型，按用量计费。默认仅离线自检")
	f.StringVar(&op.config, "config", "", "含 app_key 和 model 的本地 JSON 文件，默认尝试 "+defaultConfig)
	f.StringVar(&op.model, "model", "", "覆盖配置中的模型名，默认 deepseek-flash")
	f.StringVar(&op.suite, "suite", "full", "full 全量或 smoke 快速检查")
	f.StringVar(&op.only, "only", "", "按 ID 或类别选择，多项用英文逗号分隔")
	f.IntVar(&op.repeat, "repeat", 1, "每题独立运行次数，范围 1 到 10")
	f.IntVar(&op.maxRequests, "max-requests", 160, "在线模式总模型请求次数上限，包含重试")
	f.DurationVar(&op.timeout, "timeout", 120*time.Second, "单题单次运行超时")
	f.StringVar(&op.out, "out", "agent-eval-results", "报告根目录，每次运行创建独立子目录")
	f.StringVar(&op.label, "label", "", "本次实验名称，例如 prompt-v2")
	f.StringVar(&op.baseline, "baseline", "", "用于对比的上一次 report.json 路径")
	f.BoolVar(&op.retryFailed, "retry-failed", false, "只重测基线中曾失败或出错的题目")
	f.StringVar(&op.instructions, "instructions", "", "将此文本文件的内容追加到模型系统提示词，用于对照实验")
	if err := f.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	if f.NArg() != 0 || op.repeat < 1 || op.repeat > 10 || op.maxRequests < 1 || op.timeout <= 0 || op.out == "" || !chat && op.knowledgeDir != "" {
		fmt.Fprintln(out, "参数无效，请运行 -h 查看用法。密钥请放入环境变量或本地配置文件。")
		return 2
	}
	if chat {
		if port < 1 || port > 65535 || op.live || op.list || op.instructions != "" || op.retryFailed || op.suite != "full" || op.only != "" || op.repeat != 1 || op.baseline != "" || op.label != "" {
			fmt.Fprintln(out, "-chat 支持 -port (1–65535)、-config、-model、-timeout 和 -max-requests。请在页面中选择题目、模式和系统提示词。")
			return 2
		}
		if err := serveChat(ctx, op, port, out); err != nil {
			fmt.Fprintln(out, err)
			return 2
		}
		return 0
	}
	if op.suite != "full" && op.suite != "smoke" || op.retryFailed && op.baseline == "" {
		fmt.Fprintln(out, "-suite 请输入 smoke 或 full，-retry-failed 需要 -baseline")
		return 2
	}
	if !op.live && !op.list && (op.model != "" || op.instructions != "" || op.config != "") {
		fmt.Fprintln(out, "模型、配置和提示词实验需显式指定 -live")
		return 2
	}
	mode, model := "offline", "scripted"
	if op.live {
		mode = "live"
	}
	var baseline *report
	if op.baseline != "" {
		data, err := os.ReadFile(op.baseline)
		if err != nil || json.Unmarshal(data, &baseline) != nil || baseline == nil || baseline.Version != suiteVersion || baseline.Mode != mode || len(baseline.Results) == 0 {
			fmt.Fprintln(out, "基线不可读、题库版本不同或运行模式不同。离线自检不能与真实评测比较。")
			return 2
		}
	}
	cases, err := selected(op, baseline)
	if err != nil {
		fmt.Fprintln(out, err)
		return 2
	}
	if op.list {
		for _, s := range cases {
			fmt.Fprintf(out, "%-19s %-10s %s\n", s.ID, s.Category, s.Title)
		}
		fmt.Fprintf(out, "共 %d 题\n", len(cases))
		return 0
	}

	var adapter llm.LLMAdapter
	var key, digest string
	if op.live {
		cfg, err := readConfig(op)
		if err != nil {
			fmt.Fprintln(out, err)
			return 2
		}
		model, key = cfg.Model, cfg.Key
		var extra string
		if op.instructions != "" {
			data, err := os.ReadFile(op.instructions)
			if err != nil || len(data) > 32768 || strings.TrimSpace(string(data)) == "" || strings.Contains(string(data), key) {
				fmt.Fprintln(out, "请提供可读的提示词文件，1 至 32768 字节，不可包含密钥")
				return 2
			}
			digest = fmt.Sprintf("%x", sha256.Sum256(data))[:12]
			extra = string(data)
		}
		if strings.Contains(op.label, key) || strings.Contains(model, key) {
			fmt.Fprintln(out, "实验名称和模型名不能包含密钥")
			return 2
		}
		store := credentials.NewMemoryStore()
		if err := store.Set(ctx, brand.NewCredentialRef("DEEPSEEK_API_KEY"), key); err != nil {
			fmt.Fprintln(out, "模型凭证初始化失败")
			return 2
		}
		client := provider_deepseek.NewDeepSeek(store)
		defer client.HTTPClient().CloseIdleConnections()
		adapter = &limited{LLMAdapter: client, limit: int64(op.maxRequests), extra: extra}
		fmt.Fprintf(out, "在线评测 · %s · 最多 %d 次模型请求 · 按实际用量计费\n", model, op.maxRequests)
	} else {
		fmt.Fprintln(out, "离线自检 · 脚本模拟模型，只验证工具、评分器和报告流程。真实评测请使用 -live。")
	}
	if err := os.MkdirAll(op.out, 0700); err != nil {
		fmt.Fprintln(out, err)
		return 2
	}
	dir, err := os.MkdirTemp(op.out, time.Now().Format("20060102-150405")+"-"+mode+"-")
	if err != nil {
		fmt.Fprintln(out, err)
		return 2
	}
	r := report{Version: suiteVersion, Started: time.Now(), Mode: mode, Model: model, Label: op.label, Instructions: digest,
		Planned: len(cases) * op.repeat, Timeout: op.timeout.String(), MaxRequests: op.maxRequests}
	if !op.live {
		r.MaxRequests = 0
	}
	if baseline != nil {
		r.Baseline = baseline.Model + " · " + baseline.Started.Format("01-02 15:04")
		if baseline.Label != "" {
			r.Baseline += " · " + baseline.Label
		}
	}
	fmt.Fprintf(out, "报告目录 %s\n", dir)
	r.execute(ctx, op, cases, adapter, baseline, key, out)
	if err := saveReports(dir, r); err != nil {
		fmt.Fprintln(out, "写入报告失败", err)
		return 2
	}
	fmt.Fprintf(out, "\n通过 %d/%d · 未通过 %d · 运行错误 %d · 未运行 %d\n", r.Passed, r.Planned, r.Failed, r.Errors, r.Planned-len(r.Results))
	if op.live {
		fmt.Fprintf(out, "模型请求 %d · 输入 Token %d · 输出 Token %d · 缓存命中 %d\n", r.Requests, r.InputTokens, r.OutputTokens, r.CacheHits)
	} else {
		fmt.Fprintf(out, "模拟请求 %d · 工具调用 %d\n", r.Requests, r.ToolCalls)
	}
	if baseline != nil {
		fmt.Fprintf(out, "匹配基线 %d 项 · 改善 %d 项 · 退步 %d 项\n", r.Matched, r.Improved, r.Regressed)
	}
	fmt.Fprintln(out, filepath.Join(dir, "report.html"))
	fmt.Fprintln(out, filepath.Join(dir, "report.json"))
	if r.Stopped != "" {
		fmt.Fprintln(out, r.Stopped)
		return 2
	}
	if r.Errors > 0 {
		return 2
	}
	if r.Failed > 0 {
		return 1
	}
	return 0
}

type config struct {
	Key   string `json:"app_key"`
	Model string `json:"model"`
}

func readConfig(op options) (config, error) {
	var cfg config
	path := op.config
	if path == "" {
		path = defaultConfig
	}
	data, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(data, &cfg) != nil {
			return cfg, errors.New("配置格式无效，请参考 config.example.json")
		}
	} else if op.config != "" || !os.IsNotExist(err) {
		return cfg, errors.New("无法读取本地配置文件")
	}
	cfg.Key = first(os.Getenv("DEEPSEEK_API_KEY"), os.Getenv("APP_KEY"), os.Getenv("app_key"), cfg.Key)
	cfg.Model = first(op.model, os.Getenv("DEEPSEEK_MODEL"), cfg.Model, "deepseek-flash")
	if cfg.Key == "" {
		return cfg, errors.New("请先设置 DEEPSEEK_API_KEY、APP_KEY 或配置 config.local.json 的 app_key")
	}
	return cfg, nil
}

func first(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func selected(op options, base *report) ([]scenario, error) {
	include := map[string]bool{}
	if op.only != "" {
		for _, value := range strings.Split(op.only, ",") {
			include[strings.TrimSpace(value)] = false
		}
	}
	failed := map[string]bool{}
	if op.retryFailed {
		for _, r := range base.Results {
			if r.Status == "fail" || r.Status == "error" {
				failed[r.ID] = true
			}
		}
	}
	var selected []scenario
	for _, s := range allCases() {
		_, byID := include[s.ID]
		_, byGroup := include[s.Category]
		if byID {
			include[s.ID] = true
		}
		if byGroup {
			include[s.Category] = true
		}
		if len(include) > 0 && !(byID || byGroup) || op.suite == "smoke" && !s.Smoke || op.retryFailed && !failed[s.ID] {
			continue
		}
		selected = append(selected, s)
	}
	for k, ok := range include {
		if !ok {
			return nil, fmt.Errorf("未知题目或类别 %q，请使用 -list 查看", k)
		}
	}
	if len(selected) == 0 {
		return nil, errors.New("没有匹配的题目，请检查筛选条件或基线结果")
	}
	return selected, nil
}

type limited struct {
	llm.LLMAdapter
	extra string
	count atomic.Int64
	limit int64
}

func (a *limited) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	if a.count.Add(1) > a.limit {
		return llm.Usage{}, errBudget
	}
	if a.extra != "" {
		req.System += "\n\n" + a.extra
	}
	return a.LLMAdapter.Chat(ctx, req, emit)
}
