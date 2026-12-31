// Command model3d builds an editable demonstration or a host-supplied JSON
// specification through the same create_3d_model tool an agent would call.
// Run "go run ./examples/model3d -h" for options. No API key is required.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"unicode/utf8"

	"github.com/herlanai/omnix/examples/model3d/samples"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/model3d"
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
	fs := flag.NewFlagSet("model3d", flag.ContinueOnError)
	fs.SetOutput(out)
	sample := fs.String("sample", "", "内置模型 rocket（默认）、flange 或 vase")
	input := fs.String("input", "", "自定义 UTF-8 模型 JSON 文件，与 -sample 二选一")
	dir := fs.String("out", "", "新建输出目录，省略时自动创建临时目录")
	size := fs.Int("size", 1024, "预览图边长，128 至 1600 像素")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*input != "" && *sample != "") || *size < 128 || *size > 1600 {
		return errors.New("参数无效，请用 -h 查看示例选项")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	spec, err := readSpec(*input, *sample)
	if err != nil {
		return err
	}
	var payload map[string]any
	if err := json.Unmarshal(spec, &payload); err != nil {
		return fmt.Errorf("模型 JSON 解析失败 %w", err)
	}
	var studio model3d.Studio
	tool := studio.Tool()
	pipeline := tools.NewPipeline().WithTool(tool)
	result := pipeline.Run(ctx, &tools.ToolCallRequest{
		CallID: brand.NewToolCallID("local-build"), Tool: tool.Name, Input: payload,
	}, nil)
	if err := ctx.Err(); err != nil {
		return err
	}
	if result.IsError {
		return errors.New(result.Error)
	}
	mesh, report, ok := studio.Latest()
	if !ok {
		return errors.New("没有可导出的模型")
	}
	path, err := writeBundle(ctx, *dir, spec, mesh, report, *size)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "OmniX 3D · %.2f × %.2f × %.2f mm · %d 个三角面 · %d 个闭合壳体\n",
		report.SizeMM.X, report.SizeMM.Y, report.SizeMM.Z, report.Triangles, report.Shells)
	if report.CellMM > 0 {
		fmt.Fprintf(out, "布尔运算的采样间距为 %.3f mm，尺寸为近似值。\n", report.CellMM)
	} else if report.Shells > 1 {
		fmt.Fprintln(out, "装配模型保留独立壳体，报告体积包含重叠部分。")
	}
	fmt.Fprintf(out, "预览 %s\n模型 %s\n", filepath.Join(path, "preview.png"), filepath.Join(path, "model.glb"))
	return nil
}

func readSpec(input, sample string) ([]byte, error) {
	if input == "" {
		switch sample {
		case "", "rocket":
			return []byte(samples.Rocket), nil
		case "vase":
			return []byte(samples.Vase), nil
		case "flange":
			return []byte(samples.Flange), nil
		default:
			return nil, errors.New("内置模型可选 rocket、flange 或 vase")
		}
	}
	f, err := os.Open(input)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const maxBytes = 128 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes || !utf8.Valid(data) {
		return nil, errors.New("模型文件需为 UTF-8 JSON，最大 128 KiB")
	}
	return data, nil
}

// Reserve the final directory exclusively. Never truncate a pre-existing
// file, and roll back only the entries created by this run on failure.
func writeBundle(ctx context.Context, dir string, spec []byte, m model3d.Mesh, r model3d.Report, size int) (string, error) {
	var err error
	if dir == "" {
		dir, err = os.MkdirTemp("", "omnix-model-")
	} else {
		dir, err = filepath.Abs(dir)
		if err == nil {
			err = os.MkdirAll(filepath.Dir(dir), 0o755)
		}
		if err == nil {
			err = os.Mkdir(dir, 0o755)
		}
	}
	if err != nil {
		return "", fmt.Errorf("无法新建输出目录，请选择尚不存在的目录 %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		_ = os.Remove(dir)
		return "", err
	}
	done := false
	var created []string
	defer func() {
		if !done {
			for _, name := range created {
				_ = root.Remove(name)
			}
		}
		_ = root.Close()
		if !done {
			_ = os.Remove(dir)
		}
	}()
	write := func(name string, data []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		created = append(created, name)
		_, err = f.Write(data)
		return errors.Join(err, f.Close())
	}
	preview, err := m.PNG(ctx, size)
	if err != nil {
		return "", err
	}
	if err := write("preview.png", preview); err != nil {
		return "", err
	}
	for _, format := range []string{"glb", "obj", "stl"} {
		data, err := m.Export(format)
		if err != nil {
			return "", err
		}
		if err := write("model."+format, data); err != nil {
			return "", err
		}
	}
	report, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	if err := write("report.json", append(report, '\n')); err != nil {
		return "", err
	}
	if err := write("model.json", spec); err != nil {
		return "", err
	}
	done = true
	return dir, nil
}
