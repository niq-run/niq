// Export a rendered Pele diagram SVG as a standalone SVG, HTML document, or
// PNG download, or copy the PNG to the clipboard.
//
// Pele draws labels as native SVG <text> (no <foreignObject> for text), so the
// serialized image is safe to draw onto a canvas in WebKit/Safari as well as
// Chromium. Pele's SVG colours come from CSS variables on an ancestor; for the
// standalone formats we write the resolved theme variables into the SVG's own
// style, and inline the one app-level cluster border rule, so exports match the
// current theme on screen.

export interface DiagramPngOptions {
  background: string
  fontFamily?: string
  /** CSS custom properties (e.g. --pele-bg) that must resolve inside the SVG. */
  variables?: Record<string, string>
  padding?: number
  scale?: number
}

interface PreparedSvg {
  xml: string
  width: number
  height: number
}

function svgDimensions(svg: SVGSVGElement): { width: number; height: number } {
  const viewBox = (svg.getAttribute('viewBox') || '').trim().split(/[\s,]+/).map(Number)
  if (viewBox.length === 4 && viewBox.every(Number.isFinite) && viewBox[2] > 0 && viewBox[3] > 0) {
    return { width: viewBox[2], height: viewBox[3] }
  }
  const w = parseFloat(svg.getAttribute('width') || '')
  const h = parseFloat(svg.getAttribute('height') || '')
  if (Number.isFinite(w) && Number.isFinite(h) && w > 0 && h > 0) return { width: w, height: h }
  throw new Error('diagram svg has no dimensions')
}

function prepareSvg(svgMarkup: string, opts: DiagramPngOptions, rasterize = false): PreparedSvg {
  const doc = new DOMParser().parseFromString(svgMarkup, 'image/svg+xml')
  const svg = doc.documentElement as unknown as SVGSVGElement
  if (!svg || svg.nodeName.toLowerCase() !== 'svg') throw new Error('invalid diagram svg')
  const { width, height } = svgDimensions(svg)
  // Rasterizing an SVG image that contains <foreignObject> taints the canvas in
  // Chromium and WebKit, so PNG export/copy replaces Pele's KaTeX MathML
  // foreignObjects with their TeX source as native SVG text. The SVG/HTML
  // exports keep the original MathML markup.
  if (rasterize) {
    for (const fo of Array.from(svg.querySelectorAll('foreignObject'))) {
      const tex = fo.querySelector('annotation[encoding="application/x-tex"]')?.textContent
        || fo.textContent?.trim()
        || ''
      const x = parseFloat(fo.getAttribute('x') || '0')
      const y = parseFloat(fo.getAttribute('y') || '0')
      const w = parseFloat(fo.getAttribute('width') || '0')
      const h = parseFloat(fo.getAttribute('height') || '0')
      const size = parseFloat((fo.querySelector('div') as HTMLElement | null)?.style.fontSize || '') || 16
      const text = doc.createElementNS('http://www.w3.org/2000/svg', 'text')
      text.setAttribute('x', String(x + w / 2))
      text.setAttribute('y', String(y + h / 2))
      text.setAttribute('text-anchor', 'middle')
      text.setAttribute('dominant-baseline', 'central')
      text.setAttribute('font-size', String(size))
      text.setAttribute('fill', 'var(--pele-fg, #1f1f1f)')
      text.textContent = tex
      fo.replaceWith(text)
    }
  }

  // Keep Pele's internal custom-property aliases (--_bg, --_fg, …) and text
  // metrics, but drop the responsive sizing hints and replace them with the
  // natural width/height we serialize at.
  const style = (svg.getAttribute('style') || '')
    .split(';')
    .map(part => part.trim())
    .filter(Boolean)
    .filter(part => {
      const name = part.slice(0, part.indexOf(':')).trim().toLowerCase()
      return name !== 'max-width' && name !== 'width' && name !== 'height' && name !== 'margin' && name !== 'display'
    })
  for (const [name, value] of Object.entries(opts.variables ?? {})) {
    style.push(`${name}:${value}`)
  }
  if (opts.fontFamily) {
    style.push(`--pele-font:${opts.fontFamily}`, `font-family:${opts.fontFamily}`)
  }
  if (style.length > 0) svg.setAttribute('style', style.join(';'))
  else svg.removeAttribute('style')
  svg.setAttribute('width', String(width))
  svg.setAttribute('height', String(height))
  // The app-level stylesheet overrides Pele's cluster border with the neutral
  // divider; inline that one rule into the standalone image so exports match
  // what is on screen.
  const clusterBorder = opts.variables?.['--niq-pele-cluster-border']
  if (clusterBorder) {
    const css = doc.createElementNS('http://www.w3.org/2000/svg', 'style')
    css.textContent = `.pele-cluster>rect{stroke:${clusterBorder}}`
    svg.insertBefore(css, svg.firstChild)
  }
  return { xml: new XMLSerializer().serializeToString(svg), width, height }
}

/** Standalone SVG markup with the current theme variables resolved inside. */
export function diagramSvgMarkup(svgMarkup: string, opts: DiagramPngOptions): string {
  return prepareSvg(svgMarkup, opts).xml
}

export function diagramHtmlMarkup(svgMarkup: string, opts: DiagramPngOptions): string {
  const xml = diagramSvgMarkup(svgMarkup, opts)
  const escape = (value: string) => value.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
  const background = escape(opts.background || '#ffffff')
  const fontFamily = escape(opts.fontFamily || 'sans-serif')
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Diagram</title>
<style>html,body{margin:0;background:${background};}body{box-sizing:border-box;display:flex;justify-content:center;padding:24px;font-family:${fontFamily};}svg{max-width:100%;height:auto;}</style>
</head>
<body>
${xml}
</body>
</html>
`
}

export async function svgToPngBlob(svgMarkup: string, opts: DiagramPngOptions): Promise<Blob> {
  const { xml, width, height } = prepareSvg(svgMarkup, opts, true)
  const url = URL.createObjectURL(new Blob([xml], { type: 'image/svg+xml;charset=utf-8' }))
  try {
    const img = new Image()
    img.decoding = 'async'
    await new Promise<void>((resolve, reject) => {
      img.onload = () => resolve()
      img.onerror = () => reject(new Error('failed to load diagram svg'))
      img.src = url
    })

    const pad = opts.padding ?? 24
    const maxDim = Math.max(width + pad * 2, height + pad * 2)
    const scale = Math.max(1, Math.min(opts.scale ?? 2, 8192 / maxDim))
    const canvas = document.createElement('canvas')
    canvas.width = Math.ceil((width + pad * 2) * scale)
    canvas.height = Math.ceil((height + pad * 2) * scale)
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new Error('canvas 2d context unavailable')
    ctx.imageSmoothingEnabled = true
    ctx.fillStyle = opts.background || '#ffffff'
    ctx.fillRect(0, 0, canvas.width, canvas.height)
    ctx.drawImage(img, pad * scale, pad * scale, width * scale, height * scale)

    return await new Promise<Blob>((resolve, reject) => {
      canvas.toBlob((blob) => {
        if (blob) resolve(blob)
        else reject(new Error('failed to encode png'))
      }, 'image/png')
    })
  } finally {
    URL.revokeObjectURL(url)
  }
}

// Hand the PNG promise straight to ClipboardItem and call write() synchronously
// inside the caller's click handler: Safari/WKWebView requires the clipboard
// write to happen in the user gesture, before the image has finished loading.
export async function copySvgAsPng(svgMarkup: string, opts: DiagramPngOptions): Promise<void> {
  const clipboard = globalThis.navigator?.clipboard as Clipboard | undefined
  if (!clipboard?.write || typeof ClipboardItem === 'undefined') {
    throw new Error('image clipboard is unavailable')
  }
  const png = svgToPngBlob(svgMarkup, opts)
  const item = new ClipboardItem({ 'image/png': png as unknown as Blob })
  await clipboard.write([item])
}

function copyTextFallback(text: string): void {
  const area = document.createElement('textarea')
  area.value = text
  area.setAttribute('readonly', '')
  area.style.cssText = 'position:fixed;left:-9999px;top:0;opacity:0;'
  document.body.append(area)
  area.select()
  const ok = document.execCommand('copy')
  area.remove()
  if (!ok) throw new Error('clipboard write failed')
}

export async function copyPlainText(text: string): Promise<void> {
  const clipboard = globalThis.navigator?.clipboard as Clipboard | undefined
  if (!clipboard?.writeText) {
    copyTextFallback(text)
    return
  }
  try {
    await clipboard.writeText(text)
  } catch {
    copyTextFallback(text)
  }
}

function timestampedDiagramName(ext: string, now = new Date()): string {
  const pad = (value: number, width = 2) => String(value).padStart(width, '0')
  const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}-${pad(now.getMilliseconds(), 3)}`
  return `niq-diagram-${stamp}.${ext}`
}

function downloadBlob(filename: string, blob: Blob): void {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.style.display = 'none'
  document.body.append(link)
  link.click()
  link.remove()
  // Give the browser a moment to start the download before revoking the URL.
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export function downloadDiagramSvg(svgMarkup: string, opts: DiagramPngOptions, filename = timestampedDiagramName('svg')): void {
  downloadBlob(filename, new Blob([diagramSvgMarkup(svgMarkup, opts)], { type: 'image/svg+xml;charset=utf-8' }))
}

export function downloadDiagramHtml(svgMarkup: string, opts: DiagramPngOptions, filename = timestampedDiagramName('html')): void {
  downloadBlob(filename, new Blob([diagramHtmlMarkup(svgMarkup, opts)], { type: 'text/html;charset=utf-8' }))
}

export async function downloadDiagramPng(svgMarkup: string, opts: DiagramPngOptions, filename = timestampedDiagramName('png')): Promise<void> {
  downloadBlob(filename, await svgToPngBlob(svgMarkup, opts))
}
