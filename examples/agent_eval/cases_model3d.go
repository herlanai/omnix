package main

import (
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/herlanai/omnix/pkg/model3d"
	"github.com/herlanai/omnix/pkg/tools"
)

// Grade the final attempt of each turn from the actual mesh report. A
// previous success, a model's description or a failed revision cannot pass.
func measuredModel(o observation, turn int) ([]model3d.Part, model3d.Report, bool) {
	for i := len(o.Calls) - 1; i >= 0; i-- {
		c := o.Calls[i]
		if c.Turn != turn || c.Name != model3d.ToolName {
			continue
		}
		var spec model3d.Spec
		var r model3d.Report
		data, err := json.Marshal(c.Input)
		if c.Failed || err != nil || json.Unmarshal(data, &spec) != nil || json.Unmarshal([]byte(c.Output), &r) != nil {
			break
		}
		return spec.Parts, r, r.Closed && r.BadEdges == 0 && r.Shells == 1 && r.VolumeMM3 > 0
	}
	return nil, model3d.Report{}, false
}

func modelCases() []scenario {
	setup := func(string) (fixture, error) {
		if !reserveModel() {
			return fixture{}, errors.New("modeling capacity reached")
		}
		var studio model3d.Studio
		return fixture{Close: releaseModel, Pipeline: tools.NewPipeline().WithTool(studio.Tool()), System: "每一轮必须使用 create_3d_model 提交完整参数。以毫米为单位，Y 向上。核对工具返回的网格后按要求作答。"}, nil
	}
	box := func(h int) reply {
		return calls(call(model3d.ToolName, map[string]any{"parts": []any{map[string]any{
			"kind": "box", "size": []any{40, h, 16}, "color": "#007A76", "position": []any{10, 2, -5},
		}}}))
	}
	return []scenario{
		{ID: "model3d-revise", Category: "model3d", Title: "按多轮指令修改模型并保留其余参数", Setup: setup,
			Prompts: []string{"创建一个 box，X、Y、Z 全长分别为 40、20、16 毫米，中心在 [10,2,-5]，颜色 #007A76。仅回复工具测得的体积数字，不带单位。", "把上一步的高度减半，其他参数全部保留。重建后仍仅回复体积数字。"},
			Hint:    "读取上轮 box 参数，Y 轴是高度。修改一个维度后用网格报告验证体积。",
			Script:  []reply{box(20), say("12800"), box(10), say("6400")},
			Judge: func(o observation) []check {
				valid := func(turn int, height float64) bool {
					p, r, ok := measuredModel(o, turn)
					size := model3d.Vec3{X: 40, Y: height, Z: 16}
					return ok && len(p) == 1 && p[0].Kind == "box" && p[0].Size == size && r.SizeMM == size &&
						p[0].Position == (model3d.Vec3{X: 10, Y: 2, Z: -5}) && strings.EqualFold(p[0].Color, "#007a76") &&
						p[0].Rotation == (model3d.Vec3{}) && p[0].Repeat == nil && r.VolumeMM3 == 640*height
				}
				return []check{expect("首轮尺寸、位置和颜色", valid(1, 20), "生成指定的单一闭合长方体"),
					expect("仅将 Y 尺寸减半", valid(2, 10), "保留 X、Z、位置和颜色"),
					expect("两轮体积", len(o.Answers) == 2 && o.Answers[0] == "12800" && o.Answers[1] == "6400", "每轮只输出对应体积")}
			}},
		{ID: "model3d-bore", Category: "model3d", Title: "布尔切割并检查真正贯通的孔", Setup: setup,
			Prompts: []string{"创建一个位于原点、尺寸为 [40,10,40] 毫米的 box，用一个半径 6 毫米的圆柱沿 Y 轴从中心贯穿切除。报告模型是否闭合，只回复「闭合」或「未闭合」。"},
			Hint:    "让相减的圆柱在上下两侧都超出盒子，检查网格的闭边和体积。",
			Script: []reply{calls(call(model3d.ToolName, map[string]any{"parts": []any{
				map[string]any{"kind": "box", "size": []any{40, 10, 40}},
				map[string]any{"kind": "cylinder", "radius": 6, "height": 20, "op": "subtract"},
			}})), say("闭合")},
			Judge: func(o observation) []check {
				p, r, ok := measuredModel(o, 1)
				centered := len(p) == 2 && p[0].Kind == "box" && p[0].Size == (model3d.Vec3{X: 40, Y: 10, Z: 40}) && p[0].Position == (model3d.Vec3{}) &&
					p[0].Rotation == (model3d.Vec3{}) && p[0].Repeat == nil && p[1].Repeat == nil && p[1].Kind == "cylinder" && p[1].Op == "subtract" && p[1].Radius == 6 && p[1].Position.X == 0 && p[1].Position.Z == 0 &&
					p[1].Rotation == (model3d.Vec3{}) && p[1].Height >= 10+2*math.Abs(p[1].Position.Y)
				// For one closed, connected, triangulated shell, V - F/2
				// is the Euler characteristic, zero for one through hole.
				return []check{expect("按尺寸做中心差集", centered, "核对刀具的方向、半径和位置"),
					expect("一个闭合壳体且有一个通孔", ok && r.CellMM > 0 && r.Vertices-r.Triangles/2 == 0 && math.Abs(r.VolumeMM3-(16000-360*math.Pi)) < 160, "检查拓扑及近似体积"),
					expect("闭合状态", o.Answer() == "闭合", "只输出检查结果")}
			}},
	}
}
