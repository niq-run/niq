// WorkerGraphView draws the project's workers as an Obsidian-style graph:
// nodes are workers, links are ACL publish/subscribe matches (see
// workerGraph.ts). A small deterministic force relaxation lays them out once,
// then the canvas supports drag-node, drag-pan, wheel zoom and a fit control.

import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { fontSizes, type Palette } from '../theme'
import { useI18n } from '../i18n'
import type { WorkerInfo } from '../types'
import { getWorkerTypeColor } from '../components/talk/talk-utils'
import type { WorkerGraphLink, WorkerGraphModel } from './workerGraph'

interface Props {
  model: WorkerGraphModel
  selectedId: string | null
  onSelect: (id: string) => void
  archived: Set<string>
  colors: Palette
}

interface SimNode {
  id: string
  worker: WorkerInfo
  label: string
  radius: number
  degree: number
  x: number
  y: number
  vx: number
  vy: number
}

interface SimLink {
  a: string
  b: string
  weight: number
  aToB: string[]
  bToA: string[]
}

interface Camera {
  x: number
  y: number
  zoom: number
}

const REPULSION = 8000
const SPRING = 0.002
const SPRING_LENGTH = 150
const GRAVITY = 0.1
const FORCE_SCALE = 0.02
const COLLISION_GAP = 30
const MAX_STEP = 5

// Spring-damper used to ease nodes toward a relaxed layout: a little
// overshoot, then a slow settle (about 0.8s), instead of jumping straight to
// the destination.
const ANIM_SPRING = 0.022
const ANIM_DAMP = 0.84
const ANIM_EPSILON = 0.12

function hashString(s: string): number {
  let h = 2166136261
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i)
    h = Math.imul(h, 16777619)
  }
  return h >>> 0
}

function initialPosition(id: string, index: number, seed = 0): { x: number; y: number } {
  // Golden-angle spiral, with a hash-derived small phase so a re-created graph
  // keeps the same shape without depending on the API order. A new seed on
  // Relayout starts the flow from a different angle so nodes visibly re-settle.
  const angle = index * 2.399963229728653 + ((hashString(id) % 1000) / 1000) * 0.18 + seed * 2.17
  const radius = 80 + Math.sqrt(index + 1) * 92
  return { x: Math.cos(angle) * radius, y: Math.sin(angle) * radius }
}

function relax(nodes: SimNode[], links: SimLink[], iterations: number, pinnedId: string | null = null, recenter = true) {
  const n = nodes.length
  if (n === 0) return
  const index = new Map<string, number>()
  nodes.forEach((node, i) => index.set(node.id, i))
  const linkPairs: [number, number][] = []
  for (const link of links) {
    const a = index.get(link.a)
    const b = index.get(link.b)
    if (a !== undefined && b !== undefined) linkPairs.push([a, b])
  }
  for (let step = 0; step < iterations; step++) {
    const alpha = Math.max(0.04, 1 - step / iterations)
    const dxs = new Float64Array(n)
    const dys = new Float64Array(n)
    // Repulsion + short-range collision separation.
    for (let i = 0; i < n; i++) {
      const a = nodes[i]
      for (let j = i + 1; j < n; j++) {
        const b = nodes[j]
        let dx = b.x - a.x
        let dy = b.y - a.y
        let dist2 = dx * dx + dy * dy
        if (dist2 < 1) {
          dx = 1 + (i % 3)
          dy = 1 + (j % 3)
          dist2 = dx * dx + dy * dy
        }
        const dist = Math.sqrt(dist2)
        const minDist = a.radius + b.radius + COLLISION_GAP
        if (dist < minDist) {
          const push = (minDist - dist) * 0.5 * Math.min(1, alpha + 0.25)
          const nx = dx / dist
          const ny = dy / dist
          dxs[i] -= nx * push
          dys[i] -= ny * push
          dxs[j] += nx * push
          dys[j] += ny * push
        }
        const inv = (REPULSION * alpha * FORCE_SCALE) / Math.max(dist2, 2500)
        dxs[i] -= dx * inv
        dys[i] -= dy * inv
        dxs[j] += dx * inv
        dys[j] += dy * inv
      }
    }
    // Spring attraction along ACL links (capped so wildcard cliques stay open).
    for (const [ia, ib] of linkPairs) {
      const a = nodes[ia]
      const b = nodes[ib]
      const dx = b.x - a.x
      const dy = b.y - a.y
      const dist = Math.sqrt(dx * dx + dy * dy) || 1
      const pull = (dist - SPRING_LENGTH) * SPRING * alpha * 0.65
      const nx = dx / dist
      const ny = dy / dist
      dxs[ia] += nx * pull
      dys[ia] += ny * pull
      dxs[ib] -= nx * pull
      dys[ib] -= ny * pull
    }
    // Mild gravity keeps disconnected components on screen.
    for (let i = 0; i < n; i++) {
      const a = nodes[i]
      dxs[i] -= a.x * GRAVITY * alpha
      dys[i] -= a.y * GRAVITY * alpha
      if (a.id === pinnedId) {
        dxs[i] = 0
        dys[i] = 0
        continue
      }
      let mx = dxs[i] * 0.55
      let my = dys[i] * 0.55
      const len = Math.hypot(mx, my)
      if (len > MAX_STEP) {
        mx = (mx / len) * MAX_STEP
        my = (my / len) * MAX_STEP
      }
      a.x += mx
      a.y += my
    }
  }
  // Keep the layout centered around the origin (not when a pinned node is
  // dragging the layout around the pointer).
  if (recenter && n > 0) {
    let cx = 0, cy = 0
    for (const node of nodes) { cx += node.x; cy += node.y }
    cx /= n; cy /= n
    for (const node of nodes) { node.x -= cx; node.y -= cy }
  }
}

function roundRect(ctx: CanvasRenderingContext2D, x: number, y: number, w: number, h: number, r: number) {
  const rr = Math.min(r, w / 2, h / 2)
  ctx.beginPath()
  ctx.moveTo(x + rr, y)
  ctx.arcTo(x + w, y, x + w, y + h, rr)
  ctx.arcTo(x + w, y + h, x, y + h, rr)
  ctx.arcTo(x, y + h, x, y, rr)
  ctx.arcTo(x, y, x + w, y, rr)
  ctx.closePath()
}

export default function WorkerGraphView({ model, selectedId, onSelect, archived, colors }: Props) {
  const { t } = useI18n()
  const wrapRef = useRef<HTMLDivElement>(null)
  const canvasRef = useRef<HTMLCanvasElement>(null)
  const simRef = useRef<{
    nodes: Map<string, SimNode>
    links: SimLink[]
    topologyKey: string
    targets: Map<string, { x: number; y: number }>
    pinId: string | null
    raf: number
  }>({
    nodes: new Map(), links: [], topologyKey: '', targets: new Map(), pinId: null, raf: 0,
  })
  const camRef = useRef<Camera>({ x: 0, y: 0, zoom: 1 })
  const layoutSeedRef = useRef(0)
  const sizeRef = useRef({ w: 0, h: 0, dpr: 1 })
  const colorsRef = useRef(colors)
  colorsRef.current = colors
  const selectedRef = useRef(selectedId)
  selectedRef.current = selectedId
  const archivedRef = useRef(archived)
  archivedRef.current = archived
  const hoverRef = useRef<string | null>(null)
  const [hover, setHover] = useState<{ id: string; x: number; y: number } | null>(null)
  const dragRef = useRef<
    | { kind: 'pan'; pointerId: number; startX: number; startY: number; camX: number; camY: number }
    | { kind: 'node'; pointerId: number; id: string; startX: number; startY: number; nodeX: number; nodeY: number; moved: boolean }
    | null
  >(null)
  const [dragging, setDragging] = useState(false)

  const getContext = useCallback(() => {
    const canvas = canvasRef.current
    if (!canvas) return null
    const ctx = canvas.getContext('2d')
    if (!ctx) return null
    return ctx
  }, [])

  const draw = useCallback(() => {
    const ctx = getContext()
    if (!ctx) return
    const { w, h, dpr } = sizeRef.current
    if (w <= 0 || h <= 0) return
    const cs = colorsRef.current
    const camera = camRef.current
    const selected = selectedRef.current
    const archivedSet = archivedRef.current
    const hoverId = hoverRef.current
    const sim = simRef.current
    const nodes = [...sim.nodes.values()]
    const nodeById = new Map(sim.nodes)
    const fontFamily = getComputedStyle(document.body).fontFamily || 'system-ui, sans-serif'

    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    ctx.clearRect(0, 0, w, h)
    ctx.fillStyle = cs.bg
    ctx.fillRect(0, 0, w, h)

    const sx = (x: number) => x * camera.zoom + camera.x + w / 2
    const sy = (y: number) => y * camera.zoom + camera.y + h / 2
    const zoom = camera.zoom

    const neighborIds = new Set<string>()
    if (hoverId) {
      const ns = model.neighbors.get(hoverId)
      if (ns) for (const id of ns) neighborIds.add(id)
    }

    // Links first, under the nodes.
    for (const link of sim.links) {
      const a = nodeById.get(link.a)
      const b = nodeById.get(link.b)
      if (!a || !b) continue
      const ax = sx(a.x), ay = sy(a.y), bx = sx(b.x), by = sy(b.y)
      const incident = !!hoverId && (link.a === hoverId || link.b === hoverId)
      const dim = !!hoverId && !incident
      const baseAlpha = 0.09 + Math.min(0.17, Math.log2(1 + link.weight) * 0.035)
      ctx.globalAlpha = dim ? baseAlpha * 0.28 : incident ? 0.7 : baseAlpha
      ctx.strokeStyle = incident ? cs.accent : cs.textDimmed
      ctx.lineWidth = incident ? 1.4 : 1
      ctx.beginPath()
      ctx.moveTo(ax, ay)
      ctx.lineTo(bx, by)
      ctx.stroke()
      if (incident) {
        // Small arrowheads on the highlighted links show ACL direction(s):
        // a → b means a publishes an event b subscribes to.
        const arrow = (fromX: number, fromY: number, toX: number, toY: number, toNode: SimNode) => {
          const dx = toX - fromX, dy = toY - fromY
          const len = Math.hypot(dx, dy) || 1
          const ux = dx / len, uy = dy / len
          const tx = toX - ux * (toNode.radius * zoom + 5)
          const ty = toY - uy * (toNode.radius * zoom + 5)
          const size = 7
          ctx.beginPath()
          ctx.moveTo(tx, ty)
          ctx.lineTo(tx - ux * size - uy * size * 0.55, ty - uy * size + ux * size * 0.55)
          ctx.lineTo(tx - ux * size + uy * size * 0.55, ty - uy * size - ux * size * 0.55)
          ctx.closePath()
          ctx.fillStyle = cs.accent
          ctx.fill()
        }
        if (link.aToB.length > 0) arrow(ax, ay, bx, by, b)
        if (link.bToA.length > 0) arrow(bx, by, ax, ay, a)
      }
    }
    ctx.globalAlpha = 1

    // Draw unrelated nodes first, hover/selected last so their labels sit on top.
    nodes.sort((a, b) => {
      const rank = (id: string) => (id === hoverId ? 2 : id === selected ? 1 : 0)
      return rank(a.id) - rank(b.id)
    })
    const showAllLabels = nodes.length <= 110
    for (const node of nodes) {
      const x = sx(node.x), y = sy(node.y)
      const r = Math.max(6, node.radius * zoom)
      const isHover = node.id === hoverId
      const isSelected = node.id === selected
      const isNeighbor = neighborIds.has(node.id)
      const isArchived = archivedSet.has(node.id)
      const isOffline = node.worker.online === false
      const dimmed = !!hoverId && !isHover && !isNeighbor
      const alpha = dimmed ? 0.26 : isArchived ? 0.38 : isOffline ? 0.52 : 1
      const typeColor = getWorkerTypeColor(node.worker.type, cs)
      ctx.globalAlpha = alpha
      ctx.beginPath()
      ctx.arc(x, y, r, 0, Math.PI * 2)
      ctx.fillStyle = typeColor
      ctx.fill()
      ctx.lineWidth = 2
      ctx.strokeStyle = cs.bg
      ctx.stroke()
      if (isSelected || isHover) {
        ctx.beginPath()
        ctx.arc(x, y, r + 3.5, 0, Math.PI * 2)
        ctx.lineWidth = isSelected ? 2.2 : 1.6
        ctx.strokeStyle = isSelected ? cs.accent : cs.text
        ctx.stroke()
      }

      if (showAllLabels || isHover || isSelected || isNeighbor) {
        const label = node.label
        ctx.font = `${isHover || isSelected ? 600 : 500} 12px ${fontFamily}`
        const textW = ctx.measureText(label).width
        const textY = y + r + 9
        const padX = 4
        ctx.globalAlpha = alpha * (dimmed ? 0.55 : 0.94)
        ctx.fillStyle = cs.bg
        roundRect(ctx, x - textW / 2 - padX, textY - 1, textW + padX * 2, 16, 3)
        ctx.fill()
        ctx.fillStyle = isSelected ? cs.accent : isHover ? cs.text : isOffline || isArchived ? cs.textDimmed : cs.text
        ctx.textAlign = 'center'
        ctx.textBaseline = 'middle'
        ctx.fillText(label, x, textY + 7.5)
      }
    }
    ctx.globalAlpha = 1
    ctx.textAlign = 'start'
    ctx.textBaseline = 'alphabetic'
  }, [getContext, model.neighbors])

  const fitView = useCallback((sourceNodes?: SimNode[]) => {
    const nodes = sourceNodes ?? [...simRef.current.nodes.values()]
    const { w, h } = sizeRef.current
    if (nodes.length === 0 || w <= 0 || h <= 0) {
      camRef.current = { x: 0, y: 0, zoom: 1 }
      draw()
      return
    }
    let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity
    for (const node of nodes) {
      minX = Math.min(minX, node.x - node.radius)
      maxX = Math.max(maxX, node.x + node.radius)
      minY = Math.min(minY, node.y - node.radius)
      maxY = Math.max(maxY, node.y + node.radius + 20)
    }
    const bw = Math.max(1, maxX - minX)
    const bh = Math.max(1, maxY - minY)
    const pad = Math.min(70, Math.max(24, Math.min(w, h) * 0.09))
    const zoom = Math.max(0.2, Math.min(1.35, Math.min((w - pad * 2) / bw, (h - pad * 2) / bh)))
    camRef.current = {
      x: -((minX + maxX) / 2) * zoom,
      y: -((minY + maxY) / 2) * zoom,
      zoom,
    }
    draw()
  }, [draw])

  // Ease every node toward sim.targets with a slightly under-damped spring.
  // While a node is being dragged, its position is owned by the pointer and the
  // rest of the graph chases the freshly relaxed targets.
  const startAnimation = useCallback(() => {
    const sim = simRef.current
    if (sim.raf) return
    const tick = () => {
      sim.raf = 0
      let maxMotion = 0
      for (const node of sim.nodes.values()) {
        const target = sim.targets.get(node.id)
        if (!target) continue
        if (node.id === sim.pinId) {
          node.vx = 0
          node.vy = 0
          maxMotion = Math.max(maxMotion, Math.abs(target.x - node.x), Math.abs(target.y - node.y))
          continue
        }
        node.vx = (node.vx + (target.x - node.x) * ANIM_SPRING) * ANIM_DAMP
        node.vy = (node.vy + (target.y - node.y) * ANIM_SPRING) * ANIM_DAMP
        const speed = Math.hypot(node.vx, node.vy)
        if (speed > 14) {
          node.vx = (node.vx / speed) * 14
          node.vy = (node.vy / speed) * 14
        }
        node.x += node.vx
        node.y += node.vy
        const remain = Math.hypot(target.x - node.x, target.y - node.y)
        maxMotion = Math.max(maxMotion, remain, speed)
      }
      draw()
      if (maxMotion > ANIM_EPSILON) {
        sim.raf = requestAnimationFrame(tick)
      } else {
        for (const node of sim.nodes.values()) {
          const target = sim.targets.get(node.id)
          if (!target) continue
          node.x = target.x
          node.y = target.y
          node.vx = 0
          node.vy = 0
        }
        draw()
      }
    }
    sim.raf = requestAnimationFrame(tick)
  }, [draw])

  // Stop the rAF loop if the view unmounts mid-animation.
  useEffect(() => () => {
    const sim = simRef.current
    if (sim.raf) cancelAnimationFrame(sim.raf)
    sim.raf = 0
  }, [])

  const resetLayout = useCallback(() => {
    const sim = simRef.current
    const nodes = [...sim.nodes.values()]
    if (nodes.length === 0) return
    // Compute the relaxed destination first, then let the current nodes spring
    // over to it slowly (rather than teleporting).
    const seed = ++layoutSeedRef.current
    const targetNodes = nodes.map((node, index) => {
      const p = initialPosition(node.id, index, seed)
      return { ...node, x: p.x, y: p.y, vx: 0, vy: 0 }
    })
    relax(targetNodes, sim.links, 400, null, true)
    const targets = new Map<string, { x: number; y: number }>()
    for (const node of targetNodes) targets.set(node.id, { x: node.x, y: node.y })
    sim.targets = targets
    sim.pinId = null
    if (hoverRef.current) {
      hoverRef.current = null
      setHover(null)
    }
    fitView(targetNodes)
    for (const node of nodes) {
      node.vx = 0
      node.vy = 0
    }
    startAnimation()
  }, [fitView, startAnimation])

  // Canvas sizing (layout phase so the first model effect already knows the box).
  useLayoutEffect(() => {
    const wrap = wrapRef.current
    const canvas = canvasRef.current
    if (!wrap || !canvas) return
    const resize = () => {
      const rect = wrap.getBoundingClientRect()
      const dpr = window.devicePixelRatio || 1
      const w = Math.max(1, Math.round(rect.width))
      const h = Math.max(1, Math.round(rect.height))
      sizeRef.current = { w, h, dpr }
      if (canvas.width !== Math.round(w * dpr) || canvas.height !== Math.round(h * dpr)) {
        canvas.width = Math.round(w * dpr)
        canvas.height = Math.round(h * dpr)
      }
      canvas.style.width = w + 'px'
      canvas.style.height = h + 'px'
      draw()
    }
    resize()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', resize)
      return () => window.removeEventListener('resize', resize)
    }
    const observer = new ResizeObserver(resize)
    observer.observe(wrap)
    return () => observer.disconnect()
  }, [draw])

  // Build/update the simulation from the ACL model. Positions survive worker
  // refreshes; only a topology change re-runs relaxation and re-fits the view.
  useEffect(() => {
    const sim = simRef.current
    const prev = sim.nodes
    const next = new Map<string, SimNode>()
    const workers = model.workers
    workers.forEach((worker, index) => {
      const existing = prev.get(worker.id)
      const degree = model.neighbors.get(worker.id)?.size ?? 0
      const radius = 16 + Math.min(12, Math.sqrt(degree) * 2)
      const label = (worker.label || worker.id).trim() || worker.id
      if (existing) next.set(worker.id, { ...existing, worker, label, radius, degree })
      else {
        const p = initialPosition(worker.id, index)
        next.set(worker.id, { id: worker.id, worker, label, radius, degree, x: p.x, y: p.y, vx: 0, vy: 0 })
      }
    })
    const links: SimLink[] = model.links.map((link: WorkerGraphLink) => ({
      a: link.a, b: link.b, weight: link.weight, aToB: link.aToB, bToA: link.bToA,
    }))
    const topologyKey = workers.map(w => w.id).join(',') + '|' + links.map(l => l.a + '-' + l.b).join(',')
    const topologyChanged = topologyKey !== sim.topologyKey
    const initial = prev.size === 0
    sim.nodes = next
    sim.links = links
    sim.topologyKey = topologyKey
    if (topologyChanged) {
      // Relax a copy for targets so observed positions can ease toward the new
      // equilibrium instead of snapping.
      const targetNodes = [...next.values()].map(n => ({ ...n, vx: 0, vy: 0 }))
      relax(targetNodes, links, 400, null, true)
      const targets = new Map<string, { x: number; y: number }>()
      for (const node of targetNodes) targets.set(node.id, { x: node.x, y: node.y })
      sim.targets = targets
      sim.pinId = null
      if (initial) {
        // Open with a gentle spring-in: place nodes at the relaxed layout for a
        // fitted camera, then start slightly expanded so they settle inward.
        for (const node of next.values()) {
          const target = targets.get(node.id)!
          node.x = target.x
          node.y = target.y
          node.vx = 0
          node.vy = 0
        }
        fitView([...next.values()])
        for (const node of next.values()) {
          node.x *= 1.11
          node.y *= 1.11
        }
        startAnimation()
      } else {
        fitView(targetNodes)
        startAnimation()
      }
    } else {
      draw()
    }
  }, [model, draw, fitView, startAnimation])

  // Theme / selection / archived changes repaint without touching layout.
  useEffect(() => {
    draw()
  }, [colors, selectedId, archived, draw])

  // Wheel zoom (needs a non-passive listener so the page doesn't scroll).
  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas) return
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      const rect = canvas.getBoundingClientRect()
      const px = e.clientX - rect.left
      const py = e.clientY - rect.top
      const camera = camRef.current
      const { w, h } = sizeRef.current
      const factor = Math.exp(-e.deltaY * 0.0015)
      const nextZoom = Math.max(0.2, Math.min(3.2, camera.zoom * factor))
      const worldX = (px - w / 2 - camera.x) / camera.zoom
      const worldY = (py - h / 2 - camera.y) / camera.zoom
      camRef.current = {
        zoom: nextZoom,
        x: px - w / 2 - worldX * nextZoom,
        y: py - h / 2 - worldY * nextZoom,
      }
      draw()
    }
    canvas.addEventListener('wheel', onWheel, { passive: false })
    return () => canvas.removeEventListener('wheel', onWheel)
  }, [draw])

  const hitNode = (clientX: number, clientY: number): SimNode | null => {
    const canvas = canvasRef.current
    if (!canvas) return null
    const rect = canvas.getBoundingClientRect()
    const px = clientX - rect.left
    const py = clientY - rect.top
    const { w, h } = sizeRef.current
    const camera = camRef.current
    const nodes = [...simRef.current.nodes.values()]
    for (let i = nodes.length - 1; i >= 0; i--) {
      const node = nodes[i]
      const x = node.x * camera.zoom + camera.x + w / 2
      const y = node.y * camera.zoom + camera.y + h / 2
      const r = Math.max(8, node.radius * camera.zoom) + 4
      if ((px - x) * (px - x) + (py - y) * (py - y) <= r * r) return node
    }
    return null
  }

  const localPoint = (clientX: number, clientY: number) => {
    const rect = canvasRef.current?.getBoundingClientRect()
    return { x: clientX - (rect?.left ?? 0), y: clientY - (rect?.top ?? 0) }
  }

  const onPointerDown = (e: React.PointerEvent<HTMLCanvasElement>) => {
    if (e.button !== 0) return
    try { e.currentTarget.setPointerCapture(e.pointerId) } catch { /* pointer may not be active */ }
    const node = hitNode(e.clientX, e.clientY)
    if (node) {
      const p = localPoint(e.clientX, e.clientY)
      const { w, h } = sizeRef.current
      const camera = camRef.current
      const nodeScreenX = node.x * camera.zoom + camera.x + w / 2
      const nodeScreenY = node.y * camera.zoom + camera.y + h / 2
      simRef.current.pinId = node.id
      node.vx = 0
      node.vy = 0
      dragRef.current = {
        kind: 'node', pointerId: e.pointerId, id: node.id,
        startX: p.x, startY: p.y, nodeX: nodeScreenX, nodeY: nodeScreenY, moved: false,
      }
    } else {
      const p = localPoint(e.clientX, e.clientY)
      dragRef.current = {
        kind: 'pan', pointerId: e.pointerId, startX: p.x, startY: p.y,
        camX: camRef.current.x, camY: camRef.current.y,
      }
    }
    setDragging(true)
  }

  const onPointerMove = (e: React.PointerEvent<HTMLCanvasElement>) => {
    const canvas = e.currentTarget
    const drag = dragRef.current
    if (drag && drag.pointerId === e.pointerId) {
      const p = localPoint(e.clientX, e.clientY)
      if (drag.kind === 'pan') {
        camRef.current = {
          ...camRef.current,
          x: drag.camX + (p.x - drag.startX),
          y: drag.camY + (p.y - drag.startY),
        }
        draw()
      } else {
        const dx = p.x - drag.startX
        const dy = p.y - drag.startY
        if (!drag.moved && Math.hypot(dx, dy) > 3) drag.moved = true
        if (drag.moved) {
          const sim = simRef.current
          const node = sim.nodes.get(drag.id)
          if (node) {
            const camera = camRef.current
            const worldX = (drag.nodeX + dx - sizeRef.current.w / 2 - camera.x) / camera.zoom
            const worldY = (drag.nodeY + dy - sizeRef.current.h / 2 - camera.y) / camera.zoom
            node.x = worldX
            node.y = worldY
            node.vx = 0
            node.vy = 0
            // Relax a copy around the pointer-held node, then let the spring
            // animation ease the neighbours toward the new equilibrium.
            const targetNodes = [...sim.nodes.values()].map(n => (
              n.id === node.id ? { ...n, x: worldX, y: worldY } : { ...n }
            ))
            relax(targetNodes, sim.links, 120, node.id, false)
            const targets = new Map<string, { x: number; y: number }>()
            for (const n of targetNodes) targets.set(n.id, { x: n.x, y: n.y })
            targets.set(node.id, { x: worldX, y: worldY })
            sim.targets = targets
            startAnimation()
            draw()
          }
          if (hoverRef.current) {
            hoverRef.current = null
            setHover(null)
          }
        }
      }
      return
    }
    // Hover only when not dragging.
    const node = hitNode(e.clientX, e.clientY)
    const id = node?.id ?? null
    if (id !== hoverRef.current) {
      hoverRef.current = id
      draw()
    }
    if (id) {
      const p = localPoint(e.clientX, e.clientY)
      setHover({ id, x: p.x, y: p.y })
      canvas.style.cursor = 'pointer'
    } else {
      setHover(null)
      canvas.style.cursor = 'grab'
    }
  }

  const onPointerUp = (e: React.PointerEvent<HTMLCanvasElement>) => {
    const drag = dragRef.current
    if (!drag || drag.pointerId !== e.pointerId) return
    dragRef.current = null
    setDragging(false)
    try { if (e.currentTarget.hasPointerCapture?.(e.pointerId)) e.currentTarget.releasePointerCapture(e.pointerId) } catch { /* ignore */ }
    if (drag.kind === 'node') {
      const sim = simRef.current
      sim.pinId = null
      if (!drag.moved) onSelect(drag.id)
      else startAnimation()
    }
  }

  const onPointerLeave = () => {
    if (dragRef.current) return
    if (hoverRef.current) {
      hoverRef.current = null
      draw()
    }
    setHover(null)
  }

  const hoverWorker = hover ? model.byId.get(hover.id) : null
  const hoverStats = hover ? model.stats.get(hover.id) : null

  const ctrlBtn: CSSProperties = {
    cursor: 'pointer', userSelect: 'none', border: '1px solid ' + colors.border,
    borderRadius: 4, padding: '1px 8px', lineHeight: '18px', fontSize: fontSizes.xs,
    color: colors.textDim, background: colors.bg, whiteSpace: 'nowrap',
  }
  const zoomBy = (factor: number) => {
    const zoom = Math.max(0.2, Math.min(3.2, camRef.current.zoom * factor))
    // Camera x/y are offsets around the viewport centre, so button zoom is
    // anchored at the centre without changing the pan offset.
    camRef.current = { ...camRef.current, zoom }
    draw()
  }

  return (
    <div
      ref={wrapRef}
      data-worker-graph=""
      style={{
        position: 'relative', flex: 1, minHeight: 0, minWidth: 0,
        border: '1px solid ' + colors.border, borderRadius: 4,
        overflow: 'hidden', background: colors.bg,
      }}
    >
      <canvas
        ref={canvasRef}
        data-worker-graph-canvas=""
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onPointerCancel={onPointerUp}
        onPointerLeave={onPointerLeave}
        style={{ display: 'block', width: '100%', height: '100%', cursor: dragging ? 'grabbing' : 'grab', touchAction: 'none' }}
      />
      {model.workers.length === 0 && (
        <div style={{
          position: 'absolute', inset: 0, display: 'flex', alignItems: 'center', justifyContent: 'center',
          pointerEvents: 'none', color: colors.textDimmed, fontSize: fontSizes.sm,
        }}>
          {t('workerPicker.empty')}
        </div>
      )}
      <div style={{ position: 'absolute', top: 10, right: 10, display: 'flex', gap: 4, alignItems: 'center' }}>
        <button className="btn-hover" onClick={() => zoomBy(1 / 1.25)} title={t('workers.graph.zoomOut')} style={ctrlBtn}>−</button>
        <button className="btn-hover" onClick={() => zoomBy(1.25)} title={t('workers.graph.zoomIn')} style={ctrlBtn}>+</button>
        <button className="btn-hover" onClick={() => fitView()} style={ctrlBtn}>{t('workers.graph.fit')}</button>
        <button className="btn-hover" onClick={resetLayout} style={ctrlBtn}>{t('workers.graph.reset')}</button>
      </div>
      <div style={{
        position: 'absolute', left: 12, bottom: 10, right: 12,
        display: 'flex', justifyContent: 'space-between', gap: 12, flexWrap: 'wrap',
        pointerEvents: 'none', fontSize: fontSizes.xs, color: colors.textDimmed,
      }}>
        <span>{t('workers.graph.summary', { nodes: model.workers.length, edges: model.links.length })}</span>
        <span>{t('workers.graph.hint')}</span>
      </div>
      {hover && hoverWorker && (
        <div
          data-worker-graph-tooltip=""
          style={{
            position: 'absolute', left: Math.min(hover.x + 14, Math.max(0, sizeRef.current.w - 250)),
            top: Math.max(8, Math.min(hover.y + 14, Math.max(0, sizeRef.current.h - 130))),
            width: 230, padding: '8px 10px', pointerEvents: 'none',
            background: colors.overlayBg, border: '1px solid ' + colors.border, borderRadius: 4,
            boxShadow: 'var(--niq-popup-shadow)', fontSize: fontSizes.sm, color: colors.text,
          }}
        >
          <div style={{ display: 'flex', alignItems: 'baseline', gap: 6, minWidth: 0 }}>
            <strong style={{ fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {hoverWorker.label || hoverWorker.id}
            </strong>
            {hoverWorker.label && <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{hoverWorker.id}</span>}
          </div>
          <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginTop: 2 }}>
            {hoverWorker.type || '—'} · {hoverWorker.online === false ? t('worker.offline') : t('worker.online')}
          </div>
          {hoverStats && (
            <>
              <div style={{ marginTop: 6, fontSize: fontSizes.xs, color: colors.textDim, lineHeight: 1.5 }}>
                {t('workers.graph.publishesTo', { n: hoverStats.out })} · {t('workers.graph.subscribesFrom', { n: hoverStats.in })}
              </div>
              {hoverStats.outTypes.length > 0 && (
                <div style={{ marginTop: 3, fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.45, wordBreak: 'break-word' }}>
                  {t('workers.graph.outEvents')} {hoverStats.outTypes.slice(0, 8).join(' · ')}{hoverStats.outTypes.length > 8 ? ' …' : ''}
                </div>
              )}
              {hoverStats.inTypes.length > 0 && (
                <div style={{ marginTop: 1, fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.45, wordBreak: 'break-word' }}>
                  {t('workers.graph.inEvents')} {hoverStats.inTypes.slice(0, 8).join(' · ')}{hoverStats.inTypes.length > 8 ? ' …' : ''}
                </div>
              )}
            </>
          )}
        </div>
      )}
    </div>
  )
}
