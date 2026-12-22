// Rasterize a rendered mermaid SVG to PNG and put it on the clipboard.
//
// Mermaid is initialized with htmlLabels:false (see MermaidBlock) so the SVG
// only uses native SVG text/shapes, no <foreignObject>; that keeps the
// serialized image safe to draw onto a canvas in WebKit/Safari as well as
// Chromium. The SVG's own embedded <style> carries the mermaid theme, so the
// exported image looks like the diagram on screen.

export interface MermaidPngOptions {
  background: string
  fontFamily?: string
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
  throw new Error('mermaid svg has no dimensions')
}

export async function svgToPngBlob(svgMarkup: string, opts: MermaidPngOptions): Promise<Blob> {
  const doc = new DOMParser().parseFromString(svgMarkup, 'image/svg+xml')
  const svg = doc.documentElement as unknown as SVGSVGElement
  if (!svg || svg.nodeName.toLowerCase() !== 'svg') throw new Error('invalid mermaid svg')
  const { width, height } = svgDimensions(svg)

  // Serialize at its natural size with the page font made explicit: the
  // rendered SVG uses font-family:inherit, which has no parent to inherit from
  // once it is loaded as a standalone image.
  svg.removeAttribute('style')
  svg.setAttribute('width', String(width))
  svg.setAttribute('height', String(height))
  if (opts.fontFamily) svg.style.fontFamily = opts.fontFamily

  const xml = new XMLSerializer().serializeToString(svg)
  const url = URL.createObjectURL(new Blob([xml], { type: 'image/svg+xml;charset=utf-8' }))
  try {
    const img = new Image()
    img.decoding = 'async'
    await new Promise<void>((resolve, reject) => {
      img.onload = () => resolve()
      img.onerror = () => reject(new Error('failed to load mermaid svg'))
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
export async function copySvgAsPng(svgMarkup: string, opts: MermaidPngOptions): Promise<void> {
  const clipboard = globalThis.navigator?.clipboard as Clipboard | undefined
  if (!clipboard?.write || typeof ClipboardItem === 'undefined') {
    throw new Error('image clipboard is unavailable')
  }
  const png = svgToPngBlob(svgMarkup, opts)
  const item = new ClipboardItem({ 'image/png': png as unknown as Blob })
  await clipboard.write([item])
}
