package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/herlanai/omnix/examples/model3d/samples"
	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/model3d"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/tools"
)

const modelPolicy = "你是三维建模助手。每轮都要调用 create_3d_model 生成完整的模型。以毫米为单位，Y 向上，正面朝 +Z，预览相机在右前上方。用多个有颜色的部件表现细节；打孔请用 subtract，等间距复制或圆周排列请用 repeat。花瓶等旋转体可用 revolve 的 [半径,Y] 截面，不与布尔运算混用。修改时优先沿用历史工具参数，只改变用户指定部分。只传形状需要的参数。根据返回的尺寸、网格和错误修正输入，每次修改时重交完整模型。成功后用简短中文说明尺寸和结构，说明近似或重叠情况。不要声称已保存、达到加工精度或可直接打印。"

var modelSlots = make(chan struct{}, 2)

func reserveModel() bool {
	select {
	case modelSlots <- struct{}{}:
		return true
	default:
		return false
	}
}
func releaseModel() { <-modelSlots }

// The downloadable description must be the same input that produced the
// visible mesh. Never substitute a stale revision when the last build failed.
func lastBuild(log *session.SessionLog) map[string]any {
	var obs observation
	obs.AddLog(log)
	for i := len(obs.Calls) - 1; i >= 0; i-- {
		if c := obs.Calls[i]; c.Name == model3d.ToolName {
			if c.Failed {
				return nil
			}
			return c.Input
		}
	}
	return nil
}

func reviewModel(log *session.SessionLog) agent.BeforeStopFunc {
	return func(_ context.Context, _ agent.StopAttempt) (string, error) {
		if lastBuild(log) == nil {
			return "请调用 create_3d_model，修正参数，提交完整且能通过检查的模型。", nil
		}
		return "", nil
	}
}

type artifact3D struct {
	Spec    map[string]any `json:"spec"`
	Preview string         `json:"preview"`
	Report  model3d.Report `json:"report"`
}

func modelPreview(ctx context.Context, studio *model3d.Studio, spec map[string]any) (artifact3D, error) {
	m, r, ok := studio.Latest()
	if !ok || spec == nil {
		return artifact3D{}, errors.New("没有可显示的模型")
	}
	picture, err := m.PNG(ctx, 800)
	if err != nil {
		return artifact3D{}, err
	}
	return artifact3D{spec, base64.StdEncoding.EncodeToString(picture), r}, nil
}

func buildModel(ctx context.Context, spec map[string]any) (*model3d.Studio, error) {
	var studio model3d.Studio
	p := tools.NewPipeline().WithTool(studio.Tool())
	res := p.Run(ctx, &tools.ToolCallRequest{Tool: model3d.ToolName, Input: spec}, nil)
	if res.IsError {
		return nil, errors.New(clip(res.Error, 500))
	}
	return &studio, nil
}

func offlineModel(ctx context.Context, input string, send chatSend) {
	src := strings.TrimSpace(input)
	switch src {
	case "复古火箭":
		src = samples.Rocket
	case "青瓷花瓶":
		src = samples.Vase
	case "打孔法兰":
		src = samples.Flange
	}
	var spec map[string]any
	if len(src) > 128<<10 || json.Unmarshal([]byte(src), &spec) != nil || spec == nil {
		send(map[string]any{"type": "error", "text": "离线模式支持「复古火箭」「打孔法兰」「青瓷花瓶」或完整的建模 JSON（最多 128 KiB）。自然语言建模请切换到在线模型。"})
		return
	}
	studio, err := buildModel(ctx, spec)
	if err != nil {
		send(map[string]any{"type": "error", "text": err.Error()})
		return
	}
	model, err := modelPreview(ctx, studio, spec)
	if err != nil {
		send(map[string]any{"type": "error", "text": err.Error()})
		return
	}
	out, _ := json.Marshal(model.Report)
	send(map[string]any{"type": "tool", "tool": traceEntry{1, 1, model3d.ToolName, clip(src, 600), string(out), false}})
	note := "闭边检查通过。组合模型的体积按各部件相加，可能包含重叠部分。"
	if model.Report.CellMM > 0 {
		note = fmt.Sprintf("闭边检查通过。布尔运算的采样间距约 %.3g mm，尺寸、边缘和孔位为近似值。", model.Report.CellMM)
	}
	send(map[string]any{"type": "text", "text": note})
	send(map[string]any{"type": "done", "artifact": model, "requests": 0, "inputTokens": 0, "outputTokens": 0})
}

func thumbnail(src string) func() ([]byte, error) {
	return sync.OnceValues(func() ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var spec model3d.Spec
		if err := json.Unmarshal([]byte(src), &spec); err != nil {
			return nil, err
		}
		m, _, err := model3d.Build(ctx, spec)
		if err != nil {
			return nil, err
		}
		return m.PNG(ctx, 480)
	})
}

var modelSamples = map[string]func() ([]byte, error){"rocket": thumbnail(samples.Rocket), "flange": thumbnail(samples.Flange), "vase": thumbnail(samples.Vase)}

// Files are regenerated from validated parameters and returned in memory.
// No filename, output path or executable input is accepted from the browser.
func modelFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, msg string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"type": "error", "text": msg})
	}
	if r.URL.Path == "/api/model/preview" {
		if r.Method != http.MethodGet {
			fail(405, "仅支持 GET")
			return
		}
		load, ok := modelSamples[r.URL.Query().Get("example")]
		if !ok {
			fail(404, "找不到示例")
			return
		}
		data, err := load()
		if err != nil {
			fail(500, "示例渲染失败")
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
		return
	}
	if r.Method != http.MethodPost {
		fail(405, "仅支持 POST")
		return
	}
	var req struct {
		Format string         `json:"format"`
		Spec   map[string]any `json:"spec"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 160<<10))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
		fail(400, "请检查模型格式")
		return
	}
	mime := map[string]string{"glb": "model/gltf-binary", "obj": "model/obj", "stl": "model/stl"}[req.Format]
	if mime == "" {
		fail(400, "支持 GLB、OBJ 和 STL")
		return
	}
	if !reserveModel() {
		fail(429, "建模任务繁忙，请稍后再试")
		return
	}
	defer releaseModel()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	studio, err := buildModel(ctx, req.Spec)
	if err != nil {
		fail(400, err.Error())
		return
	}
	m, _, _ := studio.Latest()
	data, err := m.Export(req.Format)
	if err != nil {
		fail(400, err.Error())
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", `attachment; filename="model.`+req.Format+`"`)
	_, _ = w.Write(data)
}
