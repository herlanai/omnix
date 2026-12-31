import { useState } from "react"
import {
  Box, Braces, CheckCircle2, CircleAlert, Download, LoaderCircle, Maximize2, Play, SlidersHorizontal,
} from "lucide-react"
import { exportModel, type ModelArtifact, type ModelFormat } from "../lib/chat"
import { ModelViewer } from "./model-viewer"
import { Button } from "./ui/button"
import { Dialog, DialogContent, DialogTitle } from "./ui/dialog"

const examples = [
  { id: "rocket", name: "复古火箭", detail: "多色部件组合" },
  { id: "flange", name: "打孔法兰", detail: "布尔切割与孔位" },
  { id: "vase", name: "青瓷花瓶", detail: "截面旋转与阵列" },
]

const sampleSpec = {
  segments: 48,
  parts: [
    { kind: "tube", radius: 22, tube: 15, height: 18, color: "#138A85" },
  ],
}

export function ModelIntro({ ready, offline, demo, edit }: {
  ready: boolean
  offline: boolean
  demo: (name: string) => void
  edit: (spec: object) => void
}) {
  return (
    <div className="tool-intro model-intro">
      <h1>创建 3D 模型</h1>
      <p>{offline ? "选择示例在本机生成，或编辑 JSON 自定义形状。" : "描述你想做的物品、尺寸和颜色，模型会生成建模参数。"}</p>
      <div className="model-gallery">
        {examples.map(({ id, name, detail }) => (
          <button key={id} aria-label={name} disabled={!ready} onClick={() => demo(name)}>
            <img src={"/api/model/preview?example=" + id} width={480} height={480} alt="" />
            <span><strong>{name}</strong><Play size={14} />{detail}</span>
          </button>
        ))}
      </div>
      <Button variant="outline" size="sm" onClick={() => edit(sampleSpec)}><Braces />填入 JSON 示例</Button>
      <span className="secondary">{offline ? "切换到在线模型后可以直接用自然语言建模。" : "点击示例将切换到离线演示，不调用模型。"}</span>
    </div>
  )
}

const formats: ModelFormat[] = ["glb", "stl", "obj", "json"]
const number = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 3 })

export function ModelPreview({ artifact, edit }: { artifact: ModelArtifact; edit?: (spec: object) => void }) {
  const [large, setLarge] = useState(false)
  const [saving, setSaving] = useState<ModelFormat>()
  const [error, setError] = useState("")
  const { report, spec, preview } = artifact
  const image = <img src={"data:image/png;base64," + preview} alt="3D 模型预览" width={800} height={800} />
  async function download(format: ModelFormat) {
    setSaving(format)
    setError("")
    try {
      const file = await exportModel(spec, format)
      const link = document.createElement("a")
      const url = URL.createObjectURL(file)
      link.href = url
      link.download = "omnix-model." + format
      link.click()
      window.setTimeout(() => URL.revokeObjectURL(url), 30000)
    } catch (e) {
      setError(e instanceof Error && !(e instanceof TypeError) ? e.message : "导出失败，请检查本机服务")
    } finally {
      setSaving(undefined)
    }
  }
  return (
    <section className="model-result">
      <button className="model-picture" aria-label="放大模型预览" onClick={() => setLarge(true)}>
        {image}<span><Maximize2 size={16} /></span>
      </button>
      <div className="model-data">
        <h3><Box size={18} />模型参数</h3>
        <dl>
          <dt>尺寸 · X × Y × Z</dt><dd>{report.size_mm.map(n => number.format(n)).join(" × ")} mm</dd>
          <dt>三角形</dt><dd>{number.format(report.triangles)}</dd>
          <dt>壳体</dt><dd>{number.format(report.shells)}</dd>
          <dt>体积</dt><dd>{number.format(report.volume_mm3)} mm³</dd>
          {!!report.cell_mm && <><dt>采样间距</dt><dd>{number.format(report.cell_mm)} mm</dd></>}
        </dl>
        <div className="model-actions">
          {report.closed ? <span className="ok"><CheckCircle2 size={15} />网格闭合</span> :
            <span className="bad"><CircleAlert size={15} />网格未闭合</span>}
          <Button variant="outline" size="sm" disabled={!edit} onClick={() => edit?.(spec)}
            title="在离线模式中调整完整 JSON 参数"><SlidersHorizontal />编辑参数</Button>
        </div>
      </div>
      <div className="model-download">
        <span><Download size={15} />下载</span>
        {formats.map(format => <Button key={format} variant="ghost" size="sm" disabled={!!saving}
          onClick={() => download(format)} aria-label={"下载 " + format.toUpperCase()}>
          {saving === format ? <LoaderCircle className="animate-spin" /> : format.toUpperCase()}
        </Button>)}
      </div>
      {error && <p className="notice" role="alert">{error}</p>}
      <Dialog open={large} onOpenChange={setLarge}>
        <DialogContent className="mesh-dialog" aria-describedby={undefined}>
          <DialogTitle>3D 模型预览</DialogTitle>
          <ModelViewer artifact={artifact} />
        </DialogContent>
      </Dialog>
    </section>
  )
}
