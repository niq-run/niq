// Render a rendered markdown table to a PNG image on the clipboard.
//
// Unlike diagrams, a markdown table is live HTML: SVG <foreignObject>
// rasterization is blocked/tainted in WebKit and Chromium, so this lays the
// table out on a canvas directly from the computed cell styles, including
// inline code chips, bold/italic runs, links and wrapped text.
import type { Palette } from '../../theme'

const EXPORT_PADDING = 24
const CODE_PAD_X = 4

interface RunStyle {
  font: string
  fontSize: number
  color: string
  code: boolean
  codeBg: string
  underline: boolean
  strike: boolean
}

interface Token {
  kind: 'word' | 'space' | 'break'
  text: string
  style?: RunStyle
}

interface Fragment {
  text: string
  x: number
  width: number
  textWidth: number
  padLeft: number
  padRight: number
  style: RunStyle
}

interface Line {
  fragments: Fragment[]
  width: number
}

interface CellLayout {
  row: number
  col: number
  bg: string
  align: 'left' | 'center' | 'right'
  padLeft: number
  padRight: number
  padTop: number
  padBottom: number
  lineHeight: number
  baselineOffset: number
  lines: Line[]
  height: number
}

function isVisibleColor(color: string): boolean {
  if (!color || color === 'transparent') return false
  const m = color.match(/rgba?\(([^)]+)\)/i)
  if (!m) return true
  const parts = m[1].split(/[,\s/]+/).filter(Boolean).map(Number)
  if (parts.length < 4) return true
  return parts[3] > 0.01
}

function styleForElement(el: Element, colors: Palette): RunStyle {
  const cs = getComputedStyle(el)
  const fontSize = parseFloat(cs.fontSize) || 12
  const codeEl = el.closest('code')
  const code = !!codeEl
  const codeCs = code ? getComputedStyle(codeEl) : null
  const codeBg = code && codeCs && isVisibleColor(codeCs.backgroundColor) ? codeCs.backgroundColor : colors.bgLighter
  return {
    font: `${cs.fontStyle || 'normal'} ${cs.fontWeight || '400'} ${fontSize}px ${cs.fontFamily || 'sans-serif'}`,
    fontSize,
    color: cs.color || colors.textMuted,
    code,
    codeBg,
    underline: (cs.textDecorationLine || '').includes('underline'),
    strike: (cs.textDecorationLine || '').includes('line-through'),
  }
}

function collectTokens(cell: HTMLTableCellElement, colors: Palette): Token[] {
  const tokens: Token[] = []
  const visit = (node: Node) => {
    if (node.nodeType === Node.TEXT_NODE) {
      const parent = node.parentElement
      if (!parent) return
      const style = styleForElement(parent, colors)
      const text = (node.textContent || '').replace(/\s+/g, ' ')
      if (!text) return
      for (const part of text.split(/(\s+)/)) {
        if (!part) continue
        if (/^\s+$/.test(part)) tokens.push({ kind: 'space', text: ' ', style })
        else tokens.push({ kind: 'word', text: part, style })
      }
      return
    }
    if (node.nodeType !== Node.ELEMENT_NODE) return
    const el = node as HTMLElement
    if (el.tagName === 'BR') {
      tokens.push({ kind: 'break', text: '' })
      return
    }
    if (el.tagName === 'IMG') {
      const alt = (el.getAttribute('alt') || '').replace(/\s+/g, ' ').trim()
      if (alt) tokens.push({ kind: 'word', text: alt, style: styleForElement(el, colors) })
      return
    }
    for (const child of Array.from(el.childNodes)) visit(child)
  }
  for (const child of Array.from(cell.childNodes)) visit(child)
  return tokens
}

function measure(ctx: CanvasRenderingContext2D, text: string, style: RunStyle): number {
  ctx.font = style.font
  return ctx.measureText(text).width
}

function layoutCell(
  cell: HTMLTableCellElement,
  row: number,
  col: number,
  colWidth: number,
  ctx: CanvasRenderingContext2D,
  colors: Palette,
): CellLayout {
  const cs = getComputedStyle(cell)
  const padLeft = parseFloat(cs.paddingLeft) || 0
  const padRight = parseFloat(cs.paddingRight) || 0
  const padTop = parseFloat(cs.paddingTop) || 0
  const padBottom = parseFloat(cs.paddingBottom) || 0
  const fontSize = parseFloat(cs.fontSize) || 12
  const rawLineHeight = parseFloat(cs.lineHeight)
  const lineHeight = Number.isFinite(rawLineHeight) && rawLineHeight > 0 ? rawLineHeight : fontSize * 1.5
  const alignRaw = cs.textAlign
  const align: CellLayout['align'] = alignRaw === 'center' ? 'center' : (alignRaw === 'right' || alignRaw === 'end') ? 'right' : 'left'
  const available = Math.max(24, colWidth - padLeft - padRight - 2)
  const tokens = collectTokens(cell, colors)
  const lines: Line[] = []
  let current: Fragment[] = []
  let x = 0
  let pendingSpace = 0

  const finishLine = () => {
    lines.push({ fragments: current, width: x })
    current = []
    x = 0
    pendingSpace = 0
  }
  const pushFragment = (text: string, style: RunStyle, textWidth: number, padL: number, padR: number) => {
    const width = textWidth + padL + padR
    current.push({ text, x, width, textWidth, padLeft: padL, padRight: padR, style })
    x += width
  }
  const addWord = (text: string, style: RunStyle) => {
    const textWidth = measure(ctx, text, style)
    const pad = style.code ? CODE_PAD_X : 0
    const total = textWidth + pad * 2
    if (total <= available) {
      if (current.length > 0 && x + pendingSpace + total > available) finishLine()
      if (current.length > 0 && pendingSpace > 0) x += pendingSpace
      pendingSpace = 0
      pushFragment(text, style, textWidth, pad, pad)
      return
    }
    if (current.length > 0) finishLine()
    pendingSpace = 0
    for (const ch of Array.from(text)) {
      const charWidth = measure(ctx, ch, style)
      if (x + charWidth > available && current.length > 0) finishLine()
      pushFragment(ch, style, charWidth, 0, 0)
    }
  }

  for (const token of tokens) {
    if (token.kind === 'break') {
      finishLine()
      continue
    }
    if (!token.style) continue
    if (token.kind === 'space') {
      if (current.length > 0 && pendingSpace === 0) pendingSpace = measure(ctx, ' ', token.style)
      continue
    }
    addWord(token.text, token.style)
  }
  if (current.length > 0 || lines.length === 0) finishLine()

  const bg = isVisibleColor(cs.backgroundColor) ? cs.backgroundColor : ''
  return {
    row, col, bg, align, padLeft, padRight, padTop, padBottom, lineHeight,
    baselineOffset: lineHeight / 2 + fontSize * 0.34,
    lines,
    height: lines.length * lineHeight + padTop + padBottom,
  }
}

function resolveBackdrop(table: HTMLTableElement, fallback: string): string {
  let node: HTMLElement | null = table.parentElement
  while (node) {
    const bg = getComputedStyle(node).backgroundColor
    if (isVisibleColor(bg)) return bg
    node = node.parentElement
  }
  return fallback
}

function roundedRect(ctx: CanvasRenderingContext2D, x: number, y: number, w: number, h: number, r: number) {
  const radius = Math.min(r, w / 2, h / 2)
  ctx.beginPath()
  ctx.moveTo(x + radius, y)
  ctx.lineTo(x + w - radius, y)
  ctx.quadraticCurveTo(x + w, y, x + w, y + radius)
  ctx.lineTo(x + w, y + h - radius)
  ctx.quadraticCurveTo(x + w, y + h, x + w - radius, y + h)
  ctx.lineTo(x + radius, y + h)
  ctx.quadraticCurveTo(x, y + h, x, y + h - radius)
  ctx.lineTo(x, y + radius)
  ctx.quadraticCurveTo(x, y, x + radius, y)
  ctx.closePath()
  ctx.fill()
}

function canvasToBlob(canvas: HTMLCanvasElement): Promise<Blob> {
  return new Promise((resolve, reject) => {
    canvas.toBlob(blob => {
      if (blob) resolve(blob)
      else reject(new Error('failed to encode table png'))
    }, 'image/png')
  })
}

export async function tableToPngBlob(table: HTMLTableElement, colors: Palette): Promise<Blob> {
  await document.fonts?.ready
  const rows = Array.from(table.rows)
  if (rows.length === 0) throw new Error('empty table')
  const firstRow = table.tHead?.rows[0] ?? rows[0]
  const colCount = firstRow.cells.length
  if (colCount === 0) throw new Error('empty table')
  const colWidths = Array.from(firstRow.cells).map(cell => Math.max(24, cell.getBoundingClientRect().width))
  const tableWidth = colWidths.reduce((sum, width) => sum + width, 0)

  const measureCanvas = document.createElement('canvas')
  const measureCtx = measureCanvas.getContext('2d')
  if (!measureCtx) throw new Error('canvas 2d context unavailable')

  const cellLayouts: (CellLayout | null)[][] = rows.map((row, r) => {
    const cells = Array.from(row.cells)
    return Array.from({ length: colCount }, (_, c) => {
      const cell = cells[c]
      return cell ? layoutCell(cell, r, c, colWidths[c], measureCtx, colors) : null
    })
  })
  const rowHeights = rows.map((_, r) => {
    const heights = cellLayouts[r].map(cell => cell?.height ?? 0)
    const tallest = Math.max(0, ...heights)
    return Math.max(24, Math.ceil(tallest + 2))
  })
  const tableHeight = rowHeights.reduce((sum, height) => sum + height, 0)
  const width = tableWidth + EXPORT_PADDING * 2
  const height = tableHeight + EXPORT_PADDING * 2
  const scale = Math.min(2, 8192 / Math.max(width, height))

  const canvas = document.createElement('canvas')
  canvas.width = Math.max(1, Math.ceil(width * scale))
  canvas.height = Math.max(1, Math.ceil(height * scale))
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('canvas 2d context unavailable')
  ctx.scale(scale, scale)

  const backdrop = resolveBackdrop(table, colors.inputBg)
  ctx.fillStyle = backdrop
  ctx.fillRect(0, 0, width, height)

  const prefixSums = (values: number[]) => {
    const out = [0]
    for (const value of values) out.push(out[out.length - 1] + value)
    return out
  }
  const colTops = prefixSums(colWidths)
  const rowTops = prefixSums(rowHeights)
  const left = (c: number) => EXPORT_PADDING + colTops[c]
  const topOf = (r: number) => EXPORT_PADDING + rowTops[r]

  // Cell fills first, then one clean shared grid over them.
  for (let r = 0; r < rows.length; r++) {
    for (let c = 0; c < colCount; c++) {
      const cell = cellLayouts[r][c]
      if (!cell) continue
      ctx.fillStyle = cell.bg || backdrop
      ctx.fillRect(left(c), topOf(r), colWidths[c], rowHeights[r])
    }
  }
  const firstCell = firstRow.cells[0]
  const borderColorRaw = firstCell ? getComputedStyle(firstCell).borderTopColor : ''
  const borderColor = isVisibleColor(borderColorRaw) ? borderColorRaw : colors.border
  ctx.strokeStyle = borderColor
  ctx.lineWidth = 1
  for (let c = 0; c <= colCount; c++) {
    const gx = left(c)
    ctx.beginPath()
    ctx.moveTo(gx, EXPORT_PADDING)
    ctx.lineTo(gx, EXPORT_PADDING + tableHeight)
    ctx.stroke()
  }
  for (let r = 0; r <= rows.length; r++) {
    const gy = topOf(r)
    ctx.beginPath()
    ctx.moveTo(EXPORT_PADDING, gy)
    ctx.lineTo(EXPORT_PADDING + tableWidth, gy)
    ctx.stroke()
  }

  ctx.textBaseline = 'alphabetic'
  ctx.textAlign = 'left'
  for (let r = 0; r < rows.length; r++) {
    const rowTop = topOf(r)
    const rowHeight = rowHeights[r]
    for (let c = 0; c < colCount; c++) {
      const cell = cellLayouts[r][c]
      if (!cell) continue
      const colLeft = left(c)
      const contentWidth = Math.max(24, colWidths[c] - cell.padLeft - cell.padRight - 2)
      const contentTop = rowTop + (rowHeight - cell.height) / 2 + cell.padTop
      for (let li = 0; li < cell.lines.length; li++) {
        const line = cell.lines[li]
        const offset = cell.align === 'center'
          ? Math.max(0, (contentWidth - line.width) / 2)
          : cell.align === 'right'
            ? Math.max(0, contentWidth - line.width)
            : 0
        const lineTop = contentTop + li * cell.lineHeight
        const baseline = lineTop + cell.baselineOffset
        for (const frag of line.fragments) {
          const fx = colLeft + 1 + cell.padLeft + offset + frag.x
          if (frag.style.code && frag.text.trim()) {
            const chipH = Math.min(cell.lineHeight - 2, frag.style.fontSize * 1.8)
            ctx.fillStyle = frag.style.codeBg
            roundedRect(ctx, fx, lineTop + (cell.lineHeight - chipH) / 2, frag.width, chipH, 3)
          }
          if (frag.text.trim()) {
            ctx.font = frag.style.font
            ctx.fillStyle = frag.style.color
            ctx.fillText(frag.text, fx + frag.padLeft, baseline)
          }
          if (frag.style.underline || frag.style.strike) {
            const ux1 = fx + frag.padLeft
            const ux2 = ux1 + frag.textWidth
            ctx.strokeStyle = frag.style.color
            ctx.lineWidth = 1
            if (frag.style.underline) {
              ctx.beginPath()
              ctx.moveTo(ux1, baseline + 2)
              ctx.lineTo(ux2, baseline + 2)
              ctx.stroke()
            }
            if (frag.style.strike) {
              ctx.beginPath()
              ctx.moveTo(ux1, baseline - frag.style.fontSize * 0.28)
              ctx.lineTo(ux2, baseline - frag.style.fontSize * 0.28)
              ctx.stroke()
            }
          }
        }
      }
    }
  }
  return canvasToBlob(canvas)
}

// Hand the PNG promise straight to ClipboardItem and call write() synchronously
// inside the caller's click handler: WebKit/Safari requires the clipboard
// write to start in the user gesture before the async rasterization resolves.
export async function copyTableAsPng(table: HTMLTableElement, colors: Palette): Promise<void> {
  const clipboard = globalThis.navigator?.clipboard as Clipboard | undefined
  if (!clipboard?.write || typeof ClipboardItem === 'undefined') {
    throw new Error('image clipboard is unavailable')
  }
  const png = tableToPngBlob(table, colors)
  const item = new ClipboardItem({ 'image/png': png as unknown as Blob })
  await clipboard.write([item])
}
