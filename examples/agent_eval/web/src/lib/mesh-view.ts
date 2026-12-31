import {
  Box3, DirectionalLight, HemisphereLight, LoadingManager, Mesh, OrthographicCamera,
  Scene, Vector3, WebGLRenderer,
} from "three"
import { OrbitControls } from "three/addons/controls/OrbitControls.js"
import { GLTFLoader } from "three/addons/loaders/GLTFLoader.js"

export interface MeshView {
  zoom(factor: number): void
  reset(): void
  dispose(): void
}

// OmniX exports self-contained GLBs. No external textures, buffers or decoders.
export async function openMesh(canvas: HTMLCanvasElement, context: WebGL2RenderingContext,
  data: ArrayBuffer, signal: AbortSignal): Promise<MeshView> {
  const manager = new LoadingManager()
  manager.setURLModifier(() => { throw new Error("External mesh resource") })
  const { scene: model } = await new GLTFLoader(manager).parseAsync(data, "")
  signal.throwIfAborted()

  // A sphere around the actual vertices fits every orbit, including thin parts.
  const center = new Box3().setFromObject(model).getCenter(new Vector3())
  const point = new Vector3()
  let radiusSq = 0
  model.traverse(node => {
    if (!(node instanceof Mesh)) return
    const position = node.geometry.getAttribute("position")
    for (let i = 0; i < position.count; i++) {
      point.fromBufferAttribute(position, i).applyMatrix4(node.matrixWorld)
      radiusSq = Math.max(radiusSq, point.distanceToSquared(center))
    }
  })
  if (!Number.isFinite(radiusSq) || radiusSq <= 0) throw new Error("Invalid mesh bounds")
  const radius = Math.sqrt(radiusSq)
  model.position.sub(center)
  const scene = new Scene()
  const key = new DirectionalLight(0xfff8ee, 2.1)
  key.position.set(-3, 5, 4)
  const rim = new DirectionalLight(0xc7e3ff, 1.6)
  rim.position.set(2, 3, -4)
  scene.add(model, new HemisphereLight(0xffffff, 0xc4d1ed, 1.65), key, rim)

  const edge = radius * 1.1
  const camera = new OrthographicCamera(-edge, edge, edge, -edge, radius * 0.01, radius * 8)
  camera.position.set(0.65, 0.55, 1).setLength(radius * 3)
  const renderer = new WebGLRenderer({ canvas, context, alpha: true, antialias: true })
  const controls = new OrbitControls(camera, canvas)
  controls.enablePan = false
  controls.minZoom = 0.5
  controls.maxZoom = 6
  controls.saveState()

  // No animation loop. Redraw only on interaction or a change in dimensions.
  const render = () => renderer.render(scene, camera)
  const resize = () => {
    renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2))
    renderer.setSize(canvas.clientWidth, canvas.clientHeight, false)
    render()
  }
  const observer = new ResizeObserver(resize)
  function dispose() {
    observer.disconnect()
    controls.removeEventListener("change", render)
    controls.dispose()
    model.traverse(node => {
      if (!(node instanceof Mesh)) return
      node.geometry.dispose()
      for (const material of [node.material].flat()) material.dispose()
    })
    renderer.dispose()
  }
  try {
    resize()
    controls.addEventListener("change", render)
    observer.observe(canvas)
    return {
      zoom(factor) {
        camera.zoom = Math.min(controls.maxZoom, Math.max(controls.minZoom, camera.zoom * factor))
        camera.updateProjectionMatrix()
        render()
      },
      reset: () => controls.reset(),
      dispose,
    }
  } catch (error) {
    dispose()
    throw error
  }
}
