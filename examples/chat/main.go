// This example calls the real DeepSeek REST and SSE APIs for a multi-turn conversation. It reads
// DEEPSEEK_API_KEY into an in-memory credential store and DEEPSEEK_MODEL (default: deepseek-chat;
// deepseek-reasoner also emits reasoning chunks), builds system/user/assistant messages with
// temperature and length limits, streams reasoning/text/tool-call chunks, and prints usage
// including cache hits and misses. Run from the repository root with your own key from
// https://platform.deepseek.com. PowerShell: set $env:DEEPSEEK_API_KEY and optionally
// $env:DEEPSEEK_MODEL, then run go run ./examples/chat. Linux/macOS:
// DEEPSEEK_API_KEY="sk-your-key" DEEPSEEK_MODEL="deepseek-reasoner" go run ./examples/chat.
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/credentials"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/llm/provider_deepseek"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/sysprompt"
	"github.com/herlanai/omnix/pkg/tools"
)

func main() {
	// 1. Read the API key from the environment into the in-memory credential store. The provider
	// resolves it for each request so updates take effect immediately.
	apiKey := os.Getenv("DEEPSEEK_API_KEY")
	if apiKey == "" {
		fmt.Println("缺少 DEEPSEEK_API_KEY 环境变量，示例结束。")
		fmt.Println("请先设置：PowerShell 下执行  $env:DEEPSEEK_API_KEY=\"sk-你的密钥\"")
		os.Exit(1)
	}

	store := credentials.NewMemoryStore()
	if err := store.Set(context.Background(), brand.NewCredentialRef("DEEPSEEK_API_KEY"), apiKey); err != nil {
		fmt.Printf("写入凭证失败: %v\n", err)
		os.Exit(1)
	}

	// 2. Create the DeepSeek provider. Defaults include MaxIdleConnsPerHost=100 and
	// IdleConnTimeout=90s; WithBaseURL and WithTransport customize the endpoint and connection pool.
	d := provider_deepseek.NewDeepSeek(store)
	tp := d.Transport()
	fmt.Printf("— DeepSeek 连接池: MaxIdleConnsPerHost=%d, IdleConnTimeout=%v —\n",
		tp.MaxIdleConnsPerHost, tp.IdleConnTimeout)

	// 3. Build a multi-turn conversation using llm.Message{Role, []ContentBlock}. System is passed
	// separately and converted to a system-role message by the provider.
	messages := []llm.Message{
		llm.NewUserMessage("用一句话介绍你自己（你好，我是 omnix 示例）。"),
		// Include a previous assistant reply to form a user/assistant/user conversation.
		llm.NewAssistantText("你好！我是由 DeepSeek 模型驱动的 omnix 示例助手。"),
		llm.NewUserMessage("那你能用中文再给我讲一条 DeepSeek 官方的实用技巧吗？"),
	}

	// Read the model name from the environment, defaulting to deepseek-chat.
	model := os.Getenv("DEEPSEEK_MODEL")
	if model == "" {
		model = "deepseek-chat" // General chat model; use deepseek-reasoner for reasoning.
	}

	req := llm.ChatRequest{
		// Default to deepseek-chat; override it with DEEPSEEK_MODEL.
		Model:       model,
		System:      "你是一个非常友好、简洁的助手。请用中文回答，每次答复不超过 3 句话。",
		Messages:    messages,
		Temperature: 0.7,
		MaxTokens:   512,
	}

	// 4. Start streaming with an overall context timeout; cancellation produces a stable failure
	// classification. Dispatch reasoning chunks (deepseek-reasoner only), text chunks, and tool calls
	// (when tools were supplied). ChunkDone ends the stream, after which Chat returns final usage.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	var reply strings.Builder

	fmt.Printf("\n— 当前模型: %s，正在流式回复 —\n", model)
	usage, err := d.Chat(ctx, req, func(c llm.StreamChunk) {
		switch c.Kind {
		case llm.ChunkReasoning:
			// Use a gray prefix to distinguish reasoning output.
			fmt.Printf("🧠 %s", c.Reasoning)
		case llm.ChunkText:
			reply.WriteString(c.Text)
			fmt.Print(c.Text)
		case llm.ChunkToolCall:
			if c.ToolCall != nil {
				fmt.Printf("\n[工具调用] %s(%v)\n", c.ToolCall.Name, c.ToolCall.Input)
			}
		case llm.ChunkDone:
			fmt.Println("\n[流结束]")
		}
	})
	cancel()
	fmt.Println() // End the response with a newline.

	if err != nil {
		// Stable failure kinds such as overload, rate-limit, quota, and invalid-credential support retries
		// and user-facing errors.
		if f, ok := err.(*llm.LlmFailure); ok {
			fmt.Printf("\n❌ 调用失败 [kind=%s]: %s\n", f.Kind, f.Message)
		} else {
			fmt.Printf("\n❌ 调用失败: %v\n", err)
		}
		os.Exit(1)
	}

	// 5. Print usage statistics.
	fmt.Printf("\n— 用量 —\n")
	fmt.Printf("  prompt tokens      = %d\n", usage.PromptTokens)
	fmt.Printf("  completion tokens  = %d\n", usage.CompletionTokens)
	fmt.Printf("  cache hit tokens   = %d\n", usage.PromptCacheHitTokens)
	fmt.Printf("  cache miss tokens  = %d\n", usage.PromptCacheMissTokens)

	// 6. Keep the introduction and actual reply when switching to the tool-enabled agent.
	req.Messages = append(messages, llm.NewAssistantText(reply.String()))
	fmt.Println("\n— 交互式续聊（可以问“东京现在几点？”，输入 exit 退出）—")
	if err := continueChat(context.Background(), d, req, os.Stdin, os.Stdout); err != nil {
		fmt.Printf("❌ %v\n", err)
	}
}

// Stream text to the terminal while forwarding all chunks to the agent for tool dispatch.
type streamingAdapter struct {
	llm.LLMAdapter
	out         io.Writer
	temperature float64
}

func (a streamingAdapter) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	req.Temperature = a.temperature
	return a.LLMAdapter.Chat(ctx, req, func(c llm.StreamChunk) {
		if c.Kind == llm.ChunkText {
			fmt.Fprint(a.out, c.Text)
		}
		emit(c)
	})
}

func continueChat(ctx context.Context, provider llm.LLMAdapter, initial llm.ChatRequest, in io.Reader, out io.Writer) error {
	id := brand.NewSessionID("chat")
	log := session.NewSessionLog(id)
	// The introductory conversation above contains only single-block text messages.
	for _, m := range initial.Messages {
		text := m.Content[0].Text
		var event session.EventData = session.UserMessageData{Content: text}
		if m.Role == llm.RoleAssistant {
			event = session.AssistantMessageData{Content: text}
		}
		if _, err := log.Append(event); err != nil {
			return err
		}
	}
	sys := sysprompt.New()
	sys.Register("chat", sysprompt.SectionOrderPersona, initial.System)
	sys.Register("clock", sysprompt.SectionOrderPolicy,
		"回答依赖当前时间或日期的问题时，重新调用 get_current_time。按用户指定的地区选择时区，避免把宿主机时区当作用户所在地。")
	pipeline := tools.NewPipeline().WithTool(tools.NewCurrentTimeTool())
	a := agent.NewAgent(id, log, sys, pipeline, streamingAdapter{provider, out, initial.Temperature}, agent.AgentOptions{
		Model: initial.Model, MaxTokens: initial.MaxTokens, MaxSteps: 5, MaxToolCallsPerStep: 8,
	})
	defer a.Dispose()
	a.SetRunContext(ctx, 30*time.Second)

	reader := bufio.NewReader(in)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		fmt.Fprint(out, "\n你> ")
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.EqualFold(line, "exit") {
			return nil
		}
		start := log.LastSeq()
		if err := a.Run(line); err != nil {
			return err
		}
		if err := a.WhenIdle(ctx); err != nil {
			return err
		}
		fmt.Fprintln(out)
		for _, event := range log.EventsAfter(start) {
			switch d := event.Data.(type) {
			case session.AgentErrorData:
				return fmt.Errorf("chat: %s", d.Message)
			case session.TurnEndData:
				if d.Reason != session.ReasonFinished {
					return fmt.Errorf("chat ended: %s", d.Reason)
				}
			}
		}
	}
}
