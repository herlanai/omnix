# 3D modeling

[Documentation](README.md) · [简体中文](../zh-CN/model3d.md) · [Modeling package](../../pkg/model3d) · [CLI example](../../examples/model3d)

The `create_3d_model` tool turns shapes, dimensions and colors into a triangle mesh and returns an inspection report. [`pkg/model3d`](../../pkg/model3d) handles geometry, rendering and export in pure Go. The host controls preview display and file storage.

## Start with the samples

Run from the repository root. The CLI needs no API key.

```sh
go run ./examples/model3d
go run ./examples/model3d -sample vase
go run ./examples/model3d -sample flange -size 1280 -out /tmp/omnix-flange
go run ./examples/model3d -input /tmp/omnix-flange/model.json -out /tmp/omnix-edited
```

The first command builds the [retro rocket](../../examples/model3d/samples/rocket.json) in a temporary directory and prints the preview and GLB paths. The second builds a [vase](../../examples/model3d/samples/vase.json). The third builds a [flange](../../examples/model3d/samples/flange.json) with a stepped center bore and six bolt holes. Edit its `model.json` and run the fourth command to rebuild. Choose a new directory for each `-out`. The `-size` flag sets the preview width and height from 128 to 1600 pixels, with a default of 1024.

| Output | Contents |
|---|---|
| `model.json` | Editable specification, millimeters, Y up |
| `preview.png` | Orthographic view from the upper front right |
| `report.json` | Dimensions, area, volume, vertex, triangle and shell counts, edge checks |
| `model.glb` | Binary glTF with colors, meters, Y up |
| `model.obj`, `model.stl` | Geometry without materials, millimeter coordinates, Z up. Select millimeters on import |

## Try Agent Lab

Run `go run ./examples/agent_eval -chat` and open the [local 3D modeling page](http://127.0.0.1:7820/?tool=model3d). The initial web build requires Node.js and pnpm. See the [evaluation guide](agent-eval.md).

1. In offline mode choose **复古火箭** (rocket), **青瓷花瓶** (vase) or **打孔法兰** (flange), or paste a complete JSON specification.
2. Open the preview and choose **交互预览** to orbit, zoom or reset the view. Browsers without WebGL 2 retain the high-resolution PNG. Check dimensions and shell count. Select **编辑参数** to change a dimension or color, then submit again. Download GLB, OBJ, STL or JSON.
3. For natural language modeling, configure an online provider and try “Make a teal sleeve with a 44 mm outer diameter, 30 mm bore and 18 mm height.” **Live requests send conversation content to the provider and incur API charges.** Geometry and export run locally.

## Write a specification

The sleeve above uses outer and inner radii of 22 and 15 mm. Expect reported dimensions near `44 × 18 × 44 mm`.

```json
{
  "segments": 64,
  "parts": [
    {"kind": "tube", "radius": 22, "tube": 15, "height": 18, "color": "#138A85"}
  ]
}
```

Submit a complete `parts` array containing 1 to 128 parts. Each part starts centered at its local origin. Apply `rotation` in degrees about X, then Y, then Z, followed by translation to `position`. Both fields use `[x, y, z]` and default to zero. Write colors as `#RRGGBB`. Dimensions range from 0.01 to 100000 mm.

| `kind` | Dimensions |
|---|---|
| `box` | `size` gives the full X, Y and Z lengths |
| `sphere` | `radius` |
| `cylinder`, `cone` | Base `radius` and `height` along Y, cone tip up |
| `tube` | Outer `radius`, inner radius `tube`, and `height` |
| `torus` | Centerline `radius` and cross-section radius `tube` |
| `revolve` | Revolve 2 to 64 `[radius,y]` points from `profile` around local Y. Assembly only. The section defines the origin and height. |

Both ring shapes require `tube < radius`. Only provide dimensions for the chosen shape. The tool rejects unknown fields and invalid parameters.

### Profiles and patterns

The [Sculta build and inspection workflow](https://github.com/wrong-nebula/sculta/blob/main/docs/explanation/architecture.md#inside-the-transactional-kernel) informed this design. OmniX accepts JSON and runs the geometry in Go. It does not execute Sculta scripts. Open sections close to the axis at both ends. For an annular section, repeat the first point and keep all radii positive. Intersections, backtracking and degeneracies are rejected. This vase has an inner wall, a bottom and two gold rings.

```json
{
  "parts": [
    {"kind":"revolve", "profile":[[0,0],[20,0],[26,28],[12,50],[12,66],[9,66],[9,49],[23,28],[17,3],[0,3]], "color":"#60B8AD"},
    {"kind":"torus", "radius":12, "tube":0.7, "position":[0,55,0], "repeat":{"count":2,"step":[0,6,0]}, "color":"#D99938"}
  ]
}
```

`repeat.count` includes the original, from 2 to 128 instances. Choose either a nonzero linear `step` vector or an `around` world axis (`x`, `y`, `z`) to evenly rotate both position and orientation around the origin. The entire expanded model must fit in 128 parts. The flange uses two circular patterns for bolt holes and counterbores. Keep both counts equal when editing. Boolean operations run in expanded order.

### Choose a build mode

**Assembly mode** retains individual parts and colors. Omit `op` on all parts to keep separate shells. They may overlap. The reported area and volume sum the shells, so overlapping material may count more than once. Set `segments` from 8 to 128 for radial tessellation. The default is 48.

**Boolean mode** supports cutting holes and combining solids. Setting `op` on any part enables sampled constructive solid geometry for the entire specification. Operations run in array order and can be `union` (the default), `subtract` or `intersect`. Start with a solid. The `resolution` field sets the sample count along the longest axis from 16 to 112, with a default of 64. Results are approximate. Check `cell_mm` in the report. Coarse sampling can miss thin walls or small holes. Reduce the resolution or part count if the build exceeds the mesh budget.

## Integrate the Go SDK

Create a fresh `model3d.Studio` for each task. Register it with `tools.NewPipeline().WithTool(studio.Tool())` and pass that pipeline to the [Agent](agent.md). Include `model3d.ToolName` in any applicable tool allowlist. Ask the model to submit a complete specification, check the report, and revise and resubmit the full specification on failure.

A host can also dispatch through the pipeline directly. This example accepts a decoded JSON object and exports GLB only if the result has exactly one closed shell. A multi-part assembly such as the rocket requires a different acceptance check.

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

`Latest()` returns a detached snapshot of the last successful build. A failed revision leaves the previous model intact. Check the current invocation's status before publishing. Use `mesh.PNG(ctx, 800)` to get preview bytes. If the host already has a typed specification, it can call `model3d.Build(ctx, spec)` directly. See the [CLI implementation](../../examples/model3d/main.go).

`closed` means each indexed edge has exactly two incident triangles with opposite edge directions. This check does not cover self-intersections, minimum wall thickness or machining tolerances. Verify scale, dimensions and process constraints in the target application before printing or manufacturing.
