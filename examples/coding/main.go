// Run without arguments for an offline repair. In a real project, file
// writes and running project code require separate explicit flags.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/coding"
	"github.com/herlanai/omnix/pkg/credentials"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/llm/provider_deepseek"
	"github.com/herlanai/omnix/pkg/session"
)

func main() {
	root := flag.String("root", "", "workspace directory to share with DeepSeek")
	var opts coding.TaskOptions
	flag.BoolVar(&opts.AllowWrite, "write", false, "enable file creation and edits in that directory")
	flag.StringVar(&opts.InstructionsDir, "instructions", "", "load trusted project guidance down to a relative directory, e.g. . or pkg/web")
	flag.BoolVar(&opts.LoadSkills, "skills", false, "offer trusted project skills on demand")
	test := flag.Bool("go-test", false, "authorize and require go test -count=1 ./... as your user (trusted or isolated projects only)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var err error
	if flag.NFlag() == 0 && flag.NArg() == 0 {
		err = demo(ctx)
	} else {
		if *test {
			opts.Checks = &coding.CheckOptions{Commands: map[string][]string{"test": {"go", "test", "-count=1", "./..."}}}
		}
		err = run(ctx, *root, strings.Join(flag.Args(), " "), opts)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, root, prompt string, opts coding.TaskOptions) error {
	if root == "" || strings.TrimSpace(prompt) == "" {
		return fmt.Errorf("usage: go run ./examples/coding -root DIR [-write] [-go-test] [-instructions .] [-skills] 'task'")
	}
	key := os.Getenv("DEEPSEEK_API_KEY")
	if key == "" {
		return fmt.Errorf("set DEEPSEEK_API_KEY or run without arguments for the offline demo")
	}
	store := credentials.NewMemoryStore()
	if err := store.Set(ctx, brand.NewCredentialRef("DEEPSEEK_API_KEY"), key); err != nil {
		return err
	}
	opts.Model = os.Getenv("DEEPSEEK_MODEL")
	return execute(ctx, root, prompt, provider_deepseek.NewDeepSeek(store), opts)
}

func execute(ctx context.Context, root, prompt string, adapter llm.LLMAdapter, opts coding.TaskOptions) error {
	result, err := coding.RunTask(ctx, root, prompt, adapter, opts)
	if result.Log == nil {
		return err
	}
	// The transcript includes provisional responses. Print only the final
	// accepted answer and a small trace of what the driver actually did.
	for _, event := range result.Log.Events() {
		switch d := event.Data.(type) {
		case session.ToolCallData:
			fmt.Printf("  %s\n", d.Tool)
		case session.ToolResultData:
			if d.IsError {
				fmt.Fprintf(os.Stderr, "  tool error: %s\n", d.Output)
			}
		case session.UserMessageData:
			if d.Source == "before_stop" {
				fmt.Println("  verification requested by host")
			}
		}
	}
	fmt.Printf("Turn %s · %d steps · %d tool calls · tool errors %d\n",
		result.Reason, result.Steps, result.ToolCalls, result.ToolErrors)
	if len(result.Files) > 0 {
		fmt.Printf("Files written %q\n", result.Files)
	}
	if opts.Checks != nil {
		fmt.Printf("Checks · %d runs · passed %q · pending %q\n", result.CheckRuns, result.PassedChecks, result.PendingChecks)
	}
	if err == nil {
		fmt.Println(result.Answer)
	}
	return err
}
