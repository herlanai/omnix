package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/credentials"
	"github.com/herlanai/omnix/pkg/harness"
	"github.com/herlanai/omnix/pkg/knowledge"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/llm/provider_deepseek"
	"github.com/herlanai/omnix/pkg/model3d"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/sysprompt"
	"github.com/herlanai/omnix/pkg/tools"
)

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Mode         string           `json:"mode"`
	Model        string           `json:"model"`
	Instructions string           `json:"instructions"`
	Messages     []chatMessage    `json:"messages"`
	CaseID       string           `json:"caseId"`
	Prompts      []string         `json:"prompts"`
	Computer     *computerRequest `json:"computer,omitempty"`
	Knowledge    string           `json:"knowledge,omitempty"`
	Model3D      bool             `json:"model3d,omitempty"`
	Previous     string           `json:"previous,omitempty"`
	memory       *continuationCache
	library      *knowledge.Session
}

type chatService struct {
	op            options
	memory        *continuationCache
	provider      []provider_deepseek.Option
	browser       func(context.Context, []computerTask) (computerBrowser, error)
	local, remote knowledge.Retriever
}

// Read the local config on each request. Only send fields used by the UI,
// never the config itself, the offline scripts or the grading functions.
func (s chatService) config() (config, error) {
	cfg, err := readConfig(s.op)
	if err != nil {
		return config{Model: "deepseek-flash"}, err
	}
	if strings.Contains(cfg.Model, cfg.Key) {
		return config{Model: "deepseek-flash"}, errors.New("模型名不能包含密钥")
	}
	return cfg, nil
}

func (s chatService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	out := json.NewEncoder(w)
	fail := func(status int, message string) {
		w.WriteHeader(status)
		_ = out.Encode(map[string]string{"type": "error", "text": message})
	}
	isEval := r.URL.Path == "/api/eval"
	switch {
	case r.URL.Path == "/api/model/export" || r.URL.Path == "/api/model/preview":
		modelFile(w, r)
		return
	case r.Method == http.MethodGet && r.URL.Path == "/api/config":
		cfg, err := s.config()
		var cases []map[string]any
		for _, c := range allCases() {
			cases = append(cases, map[string]any{
				"id": c.ID, "category": c.Category, "categoryName": categories[c.Category],
				"title": c.Title, "prompts": c.Prompts, "smoke": c.Smoke,
			})
		}
		_ = out.Encode(map[string]any{"configured": err == nil, "model": cfg.Model, "cases": cases,
			"ragflow": s.remote != nil, "localDocs": s.op.knowledgeDir != ""})
		return
	case !isEval && r.URL.Path != "/api/chat" && r.URL.Path != "/api/config":
		fail(http.StatusNotFound, "接口不存在")
		return
	case r.Method != http.MethodPost || r.URL.Path == "/api/config":
		fail(http.StatusMethodNotAllowed, "请求方法不支持")
		return
	}

	var req chatRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF {
		fail(http.StatusBadRequest, "请检查请求格式，内容不能超过 512 KiB")
		return
	}
	if req.Mode != "offline" && req.Mode != "live" || len(req.Instructions) > 32768 {
		fail(http.StatusBadRequest, "请选择在线或离线模式，系统提示不能超过 32768 字节")
		return
	}
	if !isEval && req.Mode == "live" && req.Knowledge == "" && req.Computer == nil {
		req.memory = s.memory
	}
	if req.Previous != "" && (req.memory == nil || len(req.Previous) > 64) {
		fail(http.StatusBadRequest, "此模式不支持历史工具记录")
		return
	}
	if req.Model3D {
		if isEval || req.Computer != nil || req.Knowledge != "" {
			fail(http.StatusBadRequest, "3D 建模仅可用于独立对话")
			return
		}
		if !reserveModel() {
			fail(http.StatusTooManyRequests, "建模任务繁忙，请稍后再试")
			return
		}
		defer releaseModel()
	}
	if req.Computer != nil && (isEval || !req.Computer.valid()) {
		fail(http.StatusBadRequest, "Computer Use 仅支持独立测试清单，最多 20 项，每项 1 至 80 字")
		return
	}
	if req.Knowledge != "" {
		if isEval || req.Computer != nil || req.attachKnowledge(s) != nil {
			fail(http.StatusBadRequest, "请选择已配置的知识库，并在独立对话中使用")
			return
		}
	}
	var c scenario
	var modified bool
	if isEval {
		var err error
		c, modified, err = req.scenario()
		if err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
	} else if !req.validMessages() {
		fail(http.StatusBadRequest, "对话最多 101 条非空消息，仅支持用户和助手，最后一条须来自用户")
		return
	}

	timeout, limit := s.op.timeout, s.op.maxRequests
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	if limit <= 0 {
		limit = 30
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	var adapter llm.LLMAdapter
	var key string
	if req.Mode == "live" {
		cfg, err := s.config()
		if err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		key = cfg.Key
		req.Model = first(req.Model, cfg.Model)
		if req.Model != cfg.Model && req.Model != "deepseek-flash" && req.Model != "deepseek-v4-pro" {
			fail(http.StatusBadRequest, "请选择可用模型或在本地配置模型名")
			return
		}
		if req.containsKey(key) {
			fail(http.StatusBadRequest, "请勿在模型名、提示词或对话中填写密钥")
			return
		}
		store := credentials.NewMemoryStore()
		if err := store.Set(ctx, brand.NewCredentialRef("DEEPSEEK_API_KEY"), key); err != nil {
			fail(http.StatusInternalServerError, "模型凭证初始化失败")
			return
		}
		client := provider_deepseek.NewDeepSeek(store, s.provider...)
		defer client.HTTPClient().CloseIdleConnections()
		adapter = client
	} else {
		req.Model = "scripted"
	}

	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	controller := http.NewResponseController(w)
	send := func(event map[string]any) {
		if out.Encode(event) != nil || controller.Flush() != nil {
			cancel()
		}
	}
	if adapter != nil {
		if isEval {
			adapter = &evalProgress{LLMAdapter: adapter, send: send}
		}
		adapter = &limited{LLMAdapter: adapter, limit: int64(limit), extra: req.Instructions}
	}
	if isEval {
		v := evaluate(ctx, c, adapter, req.Model)
		if key != "" {
			v.redact(key)
		}
		send(map[string]any{"type": "done", "requests": v.Requests, "inputTokens": v.InputTokens,
			"outputTokens": v.OutputTokens, "result": v, "modified": modified})
	} else if req.Computer != nil {
		s.computerChat(ctx, req, adapter, key, send)
	} else if req.Model3D && adapter == nil {
		offlineModel(ctx, req.Messages[len(req.Messages)-1].Content, send)
	} else if req.library != nil && adapter == nil {
		req.retrieve(ctx, send)
	} else if adapter == nil {
		offlineChat(ctx, req.Messages[len(req.Messages)-1].Content, send)
	} else {
		req.chat(ctx, adapter, key, send, nil)
	}
}

func (r chatRequest) validMessages() bool {
	if len(r.Messages) == 0 || len(r.Messages) > 101 || r.Messages[len(r.Messages)-1].Role != "user" {
		return false
	}
	for _, m := range r.Messages {
		if m.Role != "user" && m.Role != "assistant" || strings.TrimSpace(m.Content) == "" {
			return false
		}
	}
	return true
}

func (r chatRequest) containsKey(key string) bool {
	if r.Computer != nil && slices.ContainsFunc(r.Computer.Tasks, func(t computerTask) bool { return strings.Contains(t.Title, key) }) {
		return true
	}
	if strings.Contains(r.Model, key) || strings.Contains(r.Instructions, key) {
		return true
	}
	for _, m := range r.Messages {
		if strings.Contains(m.Content, key) {
			return true
		}
	}
	return slices.ContainsFunc(r.Prompts, func(p string) bool { return strings.Contains(p, key) })
}

func (r chatRequest) scenario() (scenario, bool, error) {
	for _, c := range allCases() {
		if c.ID != r.CaseID {
			continue
		}
		if r.Prompts == nil || slices.Equal(c.Prompts, r.Prompts) {
			return c, false, nil
		}
		if r.Mode == "offline" {
			return scenario{}, false, errors.New("离线自检使用预设脚本，仅支持原题。修改题目后请切换到在线模式")
		}
		if len(c.Prompts) != len(r.Prompts) || slices.ContainsFunc(r.Prompts, func(p string) bool { return strings.TrimSpace(p) == "" }) {
			return scenario{}, false, errors.New("请保持原题的对话轮数，每轮提示不能为空")
		}
		c.Prompts = r.Prompts // Keep the original setup and rubric.
		return c, true, nil
	}
	return scenario{}, false, errors.New("找不到该测试用例")
}

type chatSend func(map[string]any)

type evalProgress struct {
	llm.LLMAdapter
	mu    sync.Mutex
	count int
	send  chatSend
}

func (p *evalProgress) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	p.mu.Lock()
	p.count++
	p.send(map[string]any{"type": "progress", "requests": p.count})
	p.mu.Unlock()
	return p.LLMAdapter.Chat(ctx, req, emit)
}

func (r chatRequest) chat(ctx context.Context, adapter llm.LLMAdapter, key string, send chatSend, computer *computerSession) {
	id := brand.NewSessionID("chat")
	log := session.NewSessionLog(id)
	last := len(r.Messages) - 1
	for _, msg := range r.Messages[:last] {
		var event session.EventData = session.UserMessageData{Content: msg.Content}
		if msg.Role == "assistant" {
			event = session.AssistantMessageData{Content: msg.Content}
		}
		if _, err := log.Append(event); err != nil {
			send(map[string]any{"type": "error", "text": "无法加载对话历史，请开启新对话"})
			return
		}
	}
	sys := sysprompt.New()
	sys.Register("chat", sysprompt.SectionOrderPersona, "你是 OmniX 助手。根据用户的要求回答，必要时使用工具，并以实际结果为准。")
	if !r.Model3D {
		sys.Register("clock", sysprompt.SectionOrderPolicy, "回答依赖当前时间或日期的问题时，重新调用 get_current_time。按用户指定的地区选择时区，注明实际使用的时区。")
	}
	pipeline := tools.NewPipeline().WithTool(tools.NewCurrentTimeTool())
	opts := agent.AgentOptions{Model: r.Model, MaxSteps: 5, MaxToolCallsPerTurn: 16, MaxToolCallsPerStep: 8, MaxTokens: 4096, MaxConsecutiveToolFailures: 3, StopBatchOnDenial: true}
	var studio model3d.Studio
	if r.Model3D {
		sys.Register("model3d", sysprompt.SectionOrderPolicy, modelPolicy)
		pipeline = tools.NewPipeline().WithTool(studio.Tool())
		opts.MaxToolCallsPerStep, opts.MaxTokens = 1, 8192
	}
	if r.library != nil {
		sys.Register("knowledge", sysprompt.SectionOrderPolicy, knowledgePolicy)
		r.library.Register(pipeline)
		opts.MaxSteps, opts.MaxToolCallsPerStep = 8, 3
	}
	if computer != nil {
		sys.Register("computer", sysprompt.SectionOrderPolicy, computerPolicy)
		pipeline.WithTool(computer.session.Tool())
		opts.MaxSteps, opts.MaxToolCallsPerStep = 18, 1
	}
	m := &meter{LLMAdapter: adapter}
	prev := r.memory.resume(r, key)
	stream := &chatStream{LLMAdapter: m, previous: prev, history: last, log: log, key: key, send: send, holdText: r.library != nil || r.Model3D}
	a := agent.NewAgent(id, log, sys, pipeline, stream, opts)
	if r.library != nil {
		a.SetBeforeStop(r.reviewKnowledge(log), 1)
	}
	if r.Model3D {
		a.SetBeforeStop(reviewModel(log), 1)
	}
	turn, err := harness.New(a).Run(ctx, r.Messages[last].Content)
	a.Dispose()
	stream.tools()
	if err != nil || turn.Reason != session.ReasonFinished {
		message := "对话未完成，请重试或开启新对话"
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			message = "对话超时，请重试"
		case ctx.Err() != nil:
			message = "对话已取消"
		case computer != nil && computer.failure != "":
			message = computer.failure
		case m.failure == "budget":
			message = "本轮已达到模型请求上限，可用 -max-requests 调整"
		case m.failure == "invalid-credential":
			message = strings.TrimSpace("模型鉴权失败，请检查 app_key " + m.detail)
		case m.failure == "quota":
			message = strings.TrimSpace("模型额度不足，请检查账户余额 " + m.detail)
		case m.failure != "":
			message = strings.TrimSpace("模型请求失败 (" + m.failure + ") " + m.detail)
		case r.library != nil:
			message = "未取得可核对的知识库答复，请检查检索结果与引用后重试"
		case r.Model3D:
			message = "未生成有效的 3D 模型，请检查建模参数或简化部件后重试"
		}
		send(map[string]any{"type": "error", "text": message})
		return
	}
	if stream.pending != "" {
		stream.text(stream.pending)
	}
	done := map[string]any{"type": "done", "requests": m.requests, "inputTokens": m.input, "outputTokens": m.output}
	if r.Model3D {
		artifact, err := modelPreview(ctx, &studio, lastBuild(log))
		if err != nil {
			send(map[string]any{"type": "error", "text": err.Error()})
			return
		}
		done["artifact"] = artifact
	}
	if stream.holdText {
		stream.text(strings.ReplaceAll(turn.Answer, key, "[redacted]"))
	}
	if r.memory != nil && ctx.Err() == nil {
		var obs observation
		obs.addEvents(turn.Events)
		if token := r.memory.remember(r, key, stream.visible.String(), prev, obs.Calls); token != "" {
			done["continuation"] = token
		}
	}
	if r.library != nil {
		done["sources"] = r.library.Sources()
	}
	if computer != nil {
		if computer.failure != "" {
			send(map[string]any{"type": "error", "text": computer.failure})
			return
		}
		if score := computer.score(); score != nil {
			done["result"] = score
		}
	}
	send(done)
}

// The agent still receives every provider chunk. The browser only receives
// assistant text and actual completed tool calls from the session log.
type chatStream struct {
	llm.LLMAdapter
	holdText     bool
	previous     continuation
	history      int
	visible      strings.Builder
	log          *session.SessionLog
	send         chatSend
	key, pending string
	reported     int
}

func (s *chatStream) text(text string) {
	s.visible.WriteString(text)
	s.send(map[string]any{"type": "text", "text": text})
}

func (s *chatStream) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	s.tools()
	req.Messages = s.previous.restore(req.Messages, s.history)
	return s.LLMAdapter.Chat(ctx, req, func(c llm.StreamChunk) {
		emit(c)
		if c.Kind != llm.ChunkText || s.holdText {
			return
		}
		if s.key == "" {
			s.text(c.Text)
			return
		}
		// A provider echo may split the key across multiple SSE chunks.
		text := strings.ReplaceAll(s.pending+c.Text, s.key, "[redacted]")
		n := min(len(text), len(s.key)-1)
		for n > 0 && !strings.HasSuffix(text, s.key[:n]) {
			n--
		}
		s.pending = text[len(text)-n:]
		if n < len(text) {
			s.text(text[:len(text)-n])
		}
	})
}

func (s *chatStream) tools() {
	var o observation
	o.AddLog(s.log)
	for _, c := range o.Calls[s.reported:] {
		data, _ := json.Marshal(c.Input)
		clean := func(text string) string {
			if s.key == "" {
				return text
			}
			return strings.ReplaceAll(text, s.key, "[redacted]")
		}
		t := traceEntry{c.Turn, c.Step, clean(c.Name), clip(clean(string(data)), 600), clip(clean(c.Output), 800), c.Failed}
		s.send(map[string]any{"type": "tool", "tool": t})
	}
	s.reported = len(o.Calls)
}

var clockQuestion = regexp.MustCompile(`(?i)几点|时间|日期|几号|星期|周几|几月几日|\b(time|date|get_current_time)\b`)

// No model is involved in the demo. Only query the real clock for simple
// time questions. Other prompts get help instead of a scripted answer.
func offlineChat(ctx context.Context, prompt string, send chatSend) {
	text := "离线演示仅支持查询当前时间。试着问「东京现在几点？」或选择原题自检。自由对话请配置 app_key 后切换到在线模式。"
	if clockQuestion.MatchString(prompt) {
		lower := strings.ToLower(prompt)
		args := map[string]any{}
		label := "本机时间"
		for _, zone := range [][]string{
			{"Asia/Shanghai", "北京", "上海", "中国", "beijing", "shanghai"}, {"Asia/Tokyo", "东京", "日本", "tokyo"},
			{"America/New_York", "纽约", "new york"}, {"Europe/London", "伦敦", "london"},
			{"Asia/Kathmandu", "加德满都", "kathmandu"}, {"UTC", "UTC"},
		} {
			if slices.ContainsFunc(zone, func(name string) bool { return strings.Contains(lower, strings.ToLower(name)) }) {
				args["timezone"] = zone[0]
				label = zone[1] + "时间"
				break
			}
		}
		value, err := tools.NewCurrentTimeTool().Execute(ctx, args)
		if err != nil {
			send(map[string]any{"type": "error", "text": "读取时钟失败"})
			return
		}
		clock := value.(tools.CurrentTime)
		input, _ := json.Marshal(args)
		output, _ := json.Marshal(clock)
		send(map[string]any{"type": "tool", "tool": traceEntry{1, 1, tools.CurrentTimeName, string(input), string(output), false}})
		t, err := time.Parse(time.RFC3339, clock.DateTime)
		if err != nil {
			send(map[string]any{"type": "error", "text": "时钟读数格式有误"})
			return
		}
		text = fmt.Sprintf("离线演示 · %s为 %s，星期%c（%s，UTC%s）。", label, t.Format(time.DateTime),
			[]rune("日一二三四五六")[t.Weekday()], clock.TimeZone, clock.UTCOffset)
	}
	send(map[string]any{"type": "text", "text": text})
	send(map[string]any{"type": "done", "requests": 0, "inputTokens": 0, "outputTokens": 0})
}
