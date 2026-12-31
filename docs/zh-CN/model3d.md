# 3D 建模

[文档目录](README.md) · [English](../en/model3d.md) · [建模包](../../pkg/model3d) · [命令行示例](../../examples/model3d)

OmniX 的 `create_3d_model` 工具接收形状、尺寸和颜色，构造三角网格并返回检查报告。[`pkg/model3d`](../../pkg/model3d) 用纯 Go 完成几何运算、渲染和导出。宿主负责展示预览与保存文件。

## 从示例开始

在仓库根目录运行。命令行示例无需 API Key。

```sh
go run ./examples/model3d
go run ./examples/model3d -sample vase
go run ./examples/model3d -sample flange -size 1280 -out /tmp/omnix-flange
go run ./examples/model3d -input /tmp/omnix-flange/model.json -out /tmp/omnix-edited
```

第一条命令在临时目录里生成[复古火箭](../../examples/model3d/samples/rocket.json)，终端会显示预览图和 GLB 路径。第二条生成[青瓷花瓶](../../examples/model3d/samples/vase.json)，第三条生成[打孔法兰](../../examples/model3d/samples/flange.json)，包含带台阶的中心孔和六个螺栓孔。试着编辑输出的 `model.json`，再用第四条命令重新构建。指定的 `-out` 目录必须尚不存在。预览边长 `-size` 默认 1024 像素，范围为 128 到 1600。

| 输出 | 用途 |
|---|---|
| `model.json` | 可再次提交的完整模型参数，单位为毫米，Y 轴向上 |
| `preview.png` | 从右前上方观察的正交预览 |
| `report.json` | 尺寸、面积、体积、顶点、三角面、壳体和闭边检查结果 |
| `model.glb` | 带颜色的 glTF 二进制文件，单位为米，Y 轴向上 |
| `model.obj`、`model.stl` | 无材质的几何文件，坐标按毫米输出，Z 轴向上。导入时选择毫米 |

## 在 Agent Lab 里试用

运行 `go run ./examples/agent_eval -chat`，打开[本地 3D 建模页](http://127.0.0.1:7820/?tool=model3d)。首次构建网页需要 Node.js 和 pnpm，详情见[评测指南](agent-eval.md)。

1. 离线模式下选择**复古火箭**、**青瓷花瓶**或**打孔法兰**，也可以粘贴完整 JSON。
2. 放大预览，选择**交互预览**即可拖动旋转、缩放和重置视角。浏览器无法使用 WebGL 2 时仍可查看高清 PNG。核对尺寸和壳体数。用**编辑参数**改动尺寸或颜色，重新提交。可下载 GLB、OBJ、STL 和 JSON。
3. 若要让模型从自然语言生成参数，先配置在线模型，再试试「做一个青绿色套筒，外径 44 毫米、内径 30 毫米、高 18 毫米」。**在线请求会发送对话内容并按用量计费。** 几何运算和导出仍在本机完成。

## 编写模型参数

上面的套筒可以直接用下面的参数构建。内外径换算为半径后分别是 15 和 22 毫米。尺寸报告应接近 `44 × 18 × 44 mm`。

```json
{
  "segments": 64,
  "parts": [
    {"kind": "tube", "radius": 22, "tube": 15, "height": 18, "color": "#138A85"}
  ]
}
```

每次都提交完整的 `parts` 数组，包含 1 到 128 个部件。每个部件以自身中心为原点，`rotation` 按 X、Y、Z 的顺序旋转，单位为度，然后平移到 `position`。两个字段均使用 `[x, y, z]`，默认值为零。颜色写成 `#RRGGBB`。尺寸范围为 0.01 到 100000 毫米。

| `kind` | 尺寸参数 |
|---|---|
| `box` | `size` 为 X、Y、Z 三个方向的全长 |
| `sphere` | `radius` 为半径 |
| `cylinder`、`cone` | `radius` 为底面半径，`height` 为沿 Y 轴的高度，锥尖朝上 |
| `tube` | `radius` 为外半径，`tube` 为内半径，`height` 为高度 |
| `torus` | `radius` 为中心线半径，`tube` 为圆截面半径 |
| `revolve` | `profile` 给出 2 到 64 个 `[半径,Y]` 点，沿部件的局部 Y 轴旋转。仅支持装配模式，原点和高度由截面坐标决定 |

两种环形部件都要求 `tube < radius`。使用与形状相符的字段，工具会拒绝额外字段和无效参数。

### 截面与阵列

[Sculta 的构建和检查流程](https://github.com/wrong-nebula/sculta/blob/main/docs/explanation/architecture.md#inside-the-transactional-kernel)是这里的设计参考。OmniX 使用 JSON 参数和本机 Go 内核，不执行 Sculta 脚本。截面按顺序连接，开放轮廓两端自动封到轴线。闭合的环形截面要重复第一个点，且不能触轴。自交、折返和退化的截面会被拒绝。下面的瓶身包含内壁和底部，最后一项是两道金色装饰圈。

```json
{
  "parts": [
    {"kind":"revolve", "profile":[[0,0],[20,0],[26,28],[12,50],[12,66],[9,66],[9,49],[23,28],[17,3],[0,3]], "color":"#60B8AD"},
    {"kind":"torus", "radius":12, "tube":0.7, "position":[0,55,0], "repeat":{"count":2,"step":[0,6,0]}, "color":"#D99938"}
  ]
}
```

`repeat.count` 包含原件，取值 2 到 128。指定非零向量 `step` 做线性阵列，或用 `around` 指定世界坐标轴 `x`、`y`、`z`，绕原点等角度旋转位置与朝向。两者只能选一个。展开后合计最多 128 个部件。法兰中的通孔与沉孔各用一组圆周阵列，修改时保持两组数量一致。数组按展开顺序参与布尔运算。

### 选择构建模式

**装配模式**适合保留每个部件的颜色与形状。省略所有部件的 `op` 时，各部件保留独立壳体，允许相交。报告中的面积和体积按壳体累加，重叠部分可能重复计算。用 `segments` 指定圆周分段数，默认 48，范围为 8 到 128。

**布尔模式**适合打孔或合并实体。任一部件指定 `op` 后，整个模型按数组顺序做采样布尔运算。可选 `union`（并集，默认）、`subtract`（差集）、`intersect`（交集）。第一项必须提供初始实体。`resolution` 表示最长边的采样分辨率，默认 64，范围为 16 到 112。结果是近似网格。检查报告中的 `cell_mm`，薄壁和小孔可能因采样过疏而消失。若超出网格预算，请降低分辨率或减少部件。

## 接入 Go SDK

为每个任务创建独立的 `model3d.Studio`，通过 `tools.NewPipeline().WithTool(studio.Tool())` 注册，再将流水线传给 [Agent](agent.md)。启用工具白名单时加入 `model3d.ToolName`。模型只需提交完整参数，按报告核对结果，失败后修订并重新提交。

宿主也可以直接通过流水线派发工具。下面的示例接收从 JSON 解码出的参数，仅当结果恰好有一个闭合壳体时才导出 GLB。复古火箭属于多壳体装配，需要使用不同的验收条件。

```go
package example

import (
    "context"
    "errors"

    "github.com/herlanai/omnix/pkg/model3d"
    "github.com/herlanai/omnix/pkg/tools"
)

func SingleShellGLB(ctx context.Context, input map[string]any) ([]byte, error) {
    var studio model3d.Studio
    pipeline := tools.NewPipeline().WithTool(studio.Tool())
    res := pipeline.Run(ctx, &tools.ToolCallRequest{
        Tool: model3d.ToolName, Input: input,
    }, nil)
    if res.IsError {
        return nil, errors.New(res.Error)
    }
    mesh, report, ok := studio.Latest()
    if !ok || !report.Closed || report.Shells != 1 {
        return nil, errors.New("expected one closed shell")
    }
    return mesh.Export("glb")
}
```

`Latest()` 返回最近一次成功构建的独立副本。后续构建失败会保留上一次的结果，发布前务必检查本次调用状态。通过 `mesh.PNG(ctx, 800)` 获取预览字节。已有强类型参数时也可以调用 `model3d.Build(ctx, spec)`。详见[示例实现](../../examples/model3d/main.go)。

`closed` 表示每条索引边恰好由两个三角面反向共享。该检查不覆盖自相交、最小壁厚或加工公差。打印或加工前还需在目标工具中复核单位、尺寸与工艺要求。
