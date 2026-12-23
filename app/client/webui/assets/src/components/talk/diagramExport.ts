// Rasterize a rendered Pele diagram SVG to PNG and put it on the clipboard.
//
// Pele draws labels as native SVG <text> (no <foreignObject> for text), so the
// serialized image is safe to draw onto a canvas in WebKit/Safari as well as
// Chromium. Pele's SVG colours come from CSS variables on an ancestor; for the
// standalone image we write the resolved theme variables into the SVG's own
// style so the exported PNG keeps the current theme.

export interface DiagramPngOptions {
  background: string
  fontFamily?: string
  /** CSS custom properties (e.g. --pele-bg) that must resolve inside the SVG. */
  variables?: Record<string, string>
  padding?: number
  scale?: number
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

export async function svgToPngBlob(svgMarkup: string, opts: DiagramPngOptions): Promise<Blob> {
  const doc = new DOMParser().parseFromString(svgMarkup, 'image/svg+xml')
  const svg = doc.documentElement as unknown as SVGSVGElement
  if (!svg || svg.nodeName.toLowerCase() !== 'svg') throw new Error('invalid diagram svg')
  const { width, height } = svgDimensions(svg)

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
  // divider; inline that one rule into the standalone image so exported PNGs
  // match what is on screen.
  const clusterBorder = opts.variables?.['--niq-pele-cluster-border']
  if (clusterBorder) {
    const css = doc.createElementNS('http://www.w3.org/2000/svg', 'style')
    css.textContent = `.pele-cluster>rect{stroke:${clusterBorder}}`
    svg.insertBefore(css, svg.firstChild)
  }

  const xml = new XMLSerializer().serializeToString(svg)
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
