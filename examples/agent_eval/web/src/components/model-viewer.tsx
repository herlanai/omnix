import { useEffect, useRef, useState } from "react"
import { Box, Image, LoaderCircle, Minus, Plus, RotateCcw } from "lucide-react"
import { exportModel, type ModelArtifact } from "../lib/chat"
import type { MeshView } from "../lib/mesh-view"
import { Button } from "./ui/button"

export function ModelViewer({ artifact }: { artifact: ModelArtifact }) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const view = useRef<MeshView | null>(null)
  const [mode, setMode] = useState<"idle" | "loading" | "mesh" | "photo">("idle")
  const [error, setError] = useState("")
  const requested = mode !== "idle" && !error
  const loading = requested && mode === "loading"
  const interactive = requested && mode === "mesh"

  useEffect(() => {
    if (!requested || !canvas.current) return
    const element = canvas.current
    const gl = element.getContext("webgl2", { alpha: true, antialias: true })
    if (!gl) {
      setError("当前浏览器无法使用 WebGL 2，已保留高清图片。")
      return
    }
    const controller = new AbortController()
    const { signal } = controller
    const onLoss = () => {
      controller.abort()
      setError("图形连接已中断，已切回高清图片。")
    }
    element.addEventListener("webglcontextlost", onLoss)
    const load = async () => {
      try {
        const [{ openMesh }, file] = await Promise.all([
          import("../lib/mesh-view"),
          exportModel(artifact.spec, "glb", signal),
        ])
        const data = await file.arrayBuffer()
        signal.throwIfAborted()
        const scene = await openMesh(element, gl, data, signal)
        if (signal.aborted) {
          scene.dispose()
          return
        }
        view.current = scene
        setMode("mesh")
      } catch {
        if (!signal.aborted) setError("交互预览加载失败。仍可查看高清图片或下载模型。")
      }
    }
    void load()
    return () => {
      controller.abort()
      element.removeEventListener("webglcontextlost", onLoss)
      view.current?.dispose()
      view.current = null
      if (!gl.isContextLost()) gl.getExtension("WEBGL_lose_context")?.loseContext()
    }
  }, [requested, artifact.spec])

  return (
    <>
      <div className="mesh-stage">
        <img src={"data:image/png;base64," + artifact.preview} alt="3D 模型预览" aria-hidden={interactive} />
        <canvas ref={canvas} aria-label="可旋转和缩放的 3D 模型" aria-hidden={!interactive} />
      </div>
      <div className="mesh-toolbar">
        {!error && <Button variant={interactive ? "outline" : "default"} disabled={loading}
          onClick={() => setMode(!requested ? "loading" : interactive ? "photo" : "mesh")}>
          {loading ? <><LoaderCircle className="animate-spin" />加载网格…</> :
            interactive ? <><Image />高清图片</> : <><Box />交互预览</>}
        </Button>}
        {interactive && <>
          <Button variant="ghost" size="icon" aria-label="缩小模型" onClick={() => view.current?.zoom(1 / 1.25)}><Minus /></Button>
          <Button variant="ghost" size="icon" aria-label="放大模型" onClick={() => view.current?.zoom(1.25)}><Plus /></Button>
          <Button variant="ghost" size="icon" aria-label="重置视角" onClick={() => view.current?.reset()}><RotateCcw /></Button>
        </>}
      </div>
      <p className="secondary" role="status">{error || (interactive ? "拖动旋转，滚轮或双指缩放。" :
        loading ? "正在加载彩色 GLB 模型…" : "进入交互预览，旋转和缩放模型。")}</p>
    </>
  )
}
