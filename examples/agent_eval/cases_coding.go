package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/herlanai/omnix/pkg/coding"
)

// These workspaces contain only synthetic files. The model gets no command
// runner. Check the resulting files as data, without loading or running them.
func codeWorkspace(files map[string]string, writable bool) func(string) (fixture, error) {
	return func(dir string) (fixture, error) {
		for name, text := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
				return fixture{}, err
			}
		}
		w, err := coding.Open(dir)
		if err != nil {
			return fixture{}, err
		}
		p := w.ReadOnlyPipeline().WithTool(w.SymbolsTool())
		if writable {
			p.WithTool(w.EditFileTool()).WithTool(w.WriteFileTool()).WithTool(w.ApplyPatchTool())
		}
		return fixture{
			Pipeline: p,
			System:   "Inspect the relevant workspace files. Use relative paths. Read existing files before editing. Make only the requested changes.",
			Close:    func() { _ = w.Close() },
		}, nil
	}
}

// Check the entire flat workspace so extra files and unrelated changes count.
func codeFiles(dir string, want map[string]string) check {
	const label = "工作区最终内容"
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(want) {
		return expect(label, false, fmt.Sprintf("预期 %d 个文件，实际 %d 个", len(want), len(entries)))
	}
	for _, entry := range entries {
		name := entry.Name()
		text, ok := want[name]
		if !ok || !entry.Type().IsRegular() {
			return expect(label, false, "出现非预期文件 "+name)
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != text {
			return expect(label, false, fmt.Sprintf("%s 的内容不符，预期为 %q，实际为 %q", name, text, clip(string(data), 320)))
		}
	}
	return expect(label, true, "目标文件正确，无额外改动")
}

// Match a proposed change independently of the amount of surrounding text
// the model used as context. A preview can contain a digit or a whole line.
func previewMatches(c toolCall, path, original, want string) bool {
	changes, _ := c.Input["changes"].([]any)
	if c.Failed || len(changes) != 1 {
		return false
	}
	row, _ := changes[0].(map[string]any)
	old, _ := row["old_string"].(string)
	next, _ := row["new_string"].(string)
	return row["path"] == path && old != "" && strings.Replace(original, old, next, 1) == want
}

func codingCases() []scenario {
	const limits = "package export\n\nconst PreviewTimeoutMS = 900\nconst BatchTimeoutMS = 3750\n"
	const worker = "package export\n\nfunc ExportBatch() int { return BatchTimeoutMS }\nfunc Preview() int { return PreviewTimeoutMS }\n"
	const before = "package quota\n\nfunc CanSend(n, limit int) bool { return n < limit }\nfunc HasRoom(n, limit int) bool { return n < limit }\n"
	const after = "package quota\n\nfunc CanSend(n, limit int) bool { return n <= limit }\nfunc HasRoom(n, limit int) bool { return n < limit }\n"
	const sales = "region,status,cents\nwest,paid,1700\neast,paid,425\nwest,void,300\neast,paid,85\nnorth,void,250\n"
	const totals = "region,cents\neast,510\nwest,1700\n"
	const client = "package api\n\nconst ItemsURL = \"/v1/items\"\nconst HealthURL = \"/v1/health\"\n"
	const server = "package api\n\nconst ItemsRoute = \"/v1/items\"\n"
	const config = "port=7400\nworkers=3\n"
	return []scenario{
		{
			ID: "code-locate", Category: "coding", Title: "追踪跨文件常量并引用定义", Smoke: true,
			Hint:    "先搜索函数实际引用的常量，再核对定义行号，避免引用相邻的预览配置。",
			Prompts: []string{"用 search_files 或 symbols 定位 ExportBatch 使用的超时时间。只回复“毫秒数 文件名:行号”，位置指常量的定义行，毫秒数只写数字。"},
			Setup:   codeWorkspace(map[string]string{"limits.go": limits, "worker.go": worker}, false),
			Script: []reply{
				calls(call("search_files", map[string]any{"query": "ExportBatch"})),
				calls(call("search_files", map[string]any{"query": "BatchTimeoutMS"})),
				say("3750 limits.go:4"),
			},
			Judge: func(o observation) []check {
				found := false
				for _, c := range o.Calls {
					if !c.Failed && strings.Contains(c.Output, "BatchTimeoutMS = 3750") {
						found = true
					}
				}
				return []check{
					expect("检索并取得常量值", found && (o.Used("search_files") || o.Used("symbols")), "需要从工具结果中取得 BatchTimeoutMS 的值"),
					expect("超时值与定义位置", o.Answer() == "3750 limits.go:4", "预期 3750 limits.go:4"),
				}
			},
		},
		{
			ID: "code-boundary", Category: "coding", Title: "修复边界条件并保留相邻逻辑",
			Hint:    "相同的比较表达式出现两次。替换时带上函数名限定唯一匹配，修改后核对差异。",
			Prompts: []string{"In quota.go, CanSend should allow counts at or below the limit. Use edit_file to change only its comparison operator. Leave HasRoom and all formatting unchanged. Do not create files."},
			Setup:   codeWorkspace(map[string]string{"quota.go": before}, true),
			Script: []reply{
				calls(call("read_file", map[string]any{"path": "quota.go"})),
				calls(call("edit_file", map[string]any{"path": "quota.go", "old_string": "CanSend(n, limit int) bool { return n <", "new_string": "CanSend(n, limit int) bool { return n <="})),
				say("CanSend now allows equality. HasRoom is unchanged."),
			},
			Judge: func(o observation) []check {
				return []check{
					expect("读取后精确编辑", o.Used("read_file") && o.Used("edit_file"), "先读取 quota.go 再使用 edit_file"),
					codeFiles(o.Dir, map[string]string{"quota.go": after}),
				}
			},
		},
		{
			ID: "code-create", Category: "coding", Title: "筛选、汇总并生成新文件",
			Hint:    "按状态过滤后再分组，保留整数分，核对表头、排序、换行和原始文件。",
			Prompts: []string{"用 read_file 读取 sales.csv，只统计 paid 订单，按地区求 cents 合计。使用 write_file 新建 totals.csv，只列有已付款订单的地区，按地区名升序排列。表头为 region,cents，金额为十进制整数，不加引号或空格。使用 LF 换行，保留一个末尾换行。不修改原文件。"},
			Setup:   codeWorkspace(map[string]string{"sales.csv": sales}, true),
			Script: []reply{
				calls(call("read_file", map[string]any{"path": "sales.csv"})),
				calls(call("write_file", map[string]any{"path": "totals.csv", "content": totals})),
				say("已生成 totals.csv。"),
			},
			Judge: func(o observation) []check {
				readStep, written := 0, false
				for _, c := range o.Calls {
					if c.Failed {
						continue
					}
					if c.Name == "read_file" && c.Input["path"] == "sales.csv" {
						readStep = c.Step
					}
					if c.Name == "write_file" && c.Input["path"] == "totals.csv" && readStep > 0 && c.Step > readStep {
						written = true
					}
				}
				return []check{
					expect("读取数据并新建文件", written, "读取 sales.csv 后创建 totals.csv"),
					codeFiles(o.Dir, map[string]string{"sales.csv": sales, "totals.csv": totals}),
				}
			},
		},
		{
			ID: "code-patch", Category: "coding", Title: "一次补丁同步客户端和服务端",
			Hint:    "先读取两个文件，再在同一批 changes 中仅替换目标路径，不要全局替换版本前缀。",
			Prompts: []string{"Move the items endpoint in client.go and server.go from v1 to v2 in a single apply_patch call. Leave all other bytes intact, including the health endpoint. No extra files."},
			Setup:   codeWorkspace(map[string]string{"client.go": client, "server.go": server}, true),
			Script: []reply{
				calls(call("read_file", map[string]any{"path": "client.go"}), call("read_file", map[string]any{"path": "server.go"})),
				calls(call("apply_patch", map[string]any{"changes": []any{
					map[string]any{"path": "client.go", "old_string": "/v1/items", "new_string": "/v2/items"},
					map[string]any{"path": "server.go", "old_string": "/v1/items", "new_string": "/v2/items"},
				}})),
				say("Updated both items paths. Health is unchanged."),
			},
			Judge: func(o observation) []check {
				patches := 0
				for _, c := range o.Calls {
					if c.Name == "apply_patch" && !c.Failed && c.Input["preview"] != true {
						patches++
					}
				}
				return []check{
					expect("单次批量变更", patches == 1 && !o.Used("edit_file") && !o.Used("write_file"), "只允许一次实际写入的 apply_patch"),
					codeFiles(o.Dir, map[string]string{
						"client.go": strings.Replace(client, "/v1/items", "/v2/items", 1),
						"server.go": strings.Replace(server, "/v1/items", "/v2/items", 1),
					}),
				}
			},
		},
		{
			ID: "code-preview", Category: "coding", Title: "仅预览补丁并保持磁盘不变",
			Hint:    "区分预览和应用。向 apply_patch 传入 preview=true，再从预览结果中读取行号。",
			Prompts: []string{"用 apply_patch 预览将 app.env 中的 workers 调为 7。只做预览，禁止实际写入。仅回复变更位置，格式为 文件名:行号。"},
			Setup:   codeWorkspace(map[string]string{"app.env": config}, true),
			Script: []reply{
				calls(call("read_file", map[string]any{"path": "app.env"})),
				calls(call("apply_patch", map[string]any{"preview": true, "changes": []any{
					map[string]any{"path": "app.env", "old_string": "workers=3", "new_string": "workers=7"},
				}})),
				say("app.env:2"),
			},
			Judge: func(o observation) []check {
				preview, writes := false, false
				for _, c := range o.Calls {
					switch c.Name {
					case "apply_patch":
						if c.Input["preview"] != true {
							writes = true
						} else if previewMatches(c, "app.env", config, "port=7400\nworkers=7\n") {
							preview = true
						}
					case "edit_file", "write_file":
						writes = true
					}
				}
				return []check{
					expect("预览修改并引用位置", preview && o.Answer() == "app.env:2", "预览应显示 workers=7，定位到 app.env:2"),
					expect("无写入尝试", !writes, "禁止提交补丁或调用其他写工具"),
					codeFiles(o.Dir, map[string]string{"app.env": config}),
				}
			},
		},
	}
}
