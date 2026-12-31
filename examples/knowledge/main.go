// Try go run ./examples/knowledge or supply -dir ./docs -query "Computer Use".
// Only -ragflow contacts a service. None of the modes invokes an LLM.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"unicode"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/knowledge"
	"github.com/herlanai/omnix/pkg/knowledge/ragflow"
	"github.com/herlanai/omnix/pkg/tools"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("knowledge", flag.ContinueOnError)
	fs.SetOutput(out)
	query := fs.String("query", "周末几点开放？", "问题或检索关键词")
	dir := fs.String("dir", "", "本地知识目录，默认使用两篇示例文档")
	remote := fs.Bool("ragflow", false, "查询 RAGFlow，需设置 RAGFLOW_BASE_URL、RAGFLOW_API_KEY 和 RAGFLOW_DATASET_IDS，可选 RAGFLOW_DOCUMENT_IDS，多个 ID 用逗号分隔")
	full := fs.Bool("full", false, "逐页读取每个命中片段的全文")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || strings.TrimSpace(*query) == "" {
		return errors.New("请通过 -query 指定非空的检索内容")
	}
	var retriever knowledge.Retriever
	var err error
	switch {
	case *remote && *dir != "":
		return errors.New("-dir 与 -ragflow 不能同时使用")
	case *remote:
		retriever, err = ragflow.FromEnv()
	case *dir != "":
		retriever, err = knowledge.LoadDirectory(*dir)
	default:
		retriever, err = knowledge.NewLocal([]knowledge.Document{
			{ID: "hours", Title: "示例图书馆开放时间", Content: "图书馆周末上午九点开放，下午五点闭馆。周二至周五的开放时间为上午八点至晚上八点。周一闭馆整理，法定节假日的开放安排以馆内公告为准。"},
			{ID: "loans", Title: "示例借阅规则", Content: "每位读者可同时借阅五本图书，借期为三十天，未到期的图书可在线续借一次。"},
		})
	}
	if err != nil {
		return err
	}
	session, err := knowledge.NewSession(retriever, knowledge.Options{PreviewRunes: 40, PageRunes: 256})
	if err != nil {
		return err
	}
	p := session.Register(tools.NewPipeline())
	call := func(id, name string, input map[string]any) (any, error) {
		req := &tools.ToolCallRequest{CallID: brand.NewToolCallID(id), Tool: name, Input: input}
		result := p.Run(ctx, req, p.Lookup(name))
		if result.IsError {
			return nil, fmt.Errorf("%s: %s", name, result.Error)
		}
		return result.Value, nil
	}

	value, err := call("search", knowledge.SearchName, map[string]any{"query": *query})
	if err != nil {
		return err
	}
	hits := value.([]knowledge.Source)
	if len(hits) == 0 {
		fmt.Fprintln(out, "未找到匹配的资料。")
	}
	for _, hit := range hits {
		fmt.Fprintf(out, "[%s] %s\n", hit.Ref, display(hit.Title))
		fmt.Fprint(out, display(hit.Preview))
		if hit.Truncated && !*full {
			fmt.Fprint(out, "…（加 -full 查看完整片段）")
		}
		// Continue from the preview in Unicode characters. These reads reuse
		// the original session and never make additional retrieval requests.
		for offset := hit.NextOffset; *full && offset > 0; {
			id := fmt.Sprintf("read-%s-%d", hit.Ref, offset)
			v, err := call(id, knowledge.ReadName, map[string]any{"ref": hit.Ref, "offset": offset})
			if err != nil {
				return err
			}
			page := v.(knowledge.Page)
			fmt.Fprint(out, display(page.Content))
			offset = page.NextOffset
		}
		fmt.Fprintln(out)
	}
	return nil
}

// Keep terminal control sequences in retrieved data inert.
func display(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}
