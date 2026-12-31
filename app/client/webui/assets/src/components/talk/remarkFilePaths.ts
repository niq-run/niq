// Remark plugin that turns plain file paths in markdown prose into links.
//
// It only touches text nodes outside existing links/code/html and only for
// explicit file:// / workspace:// URLs or absolute POSIX paths, so ordinary
// prose and URL path segments are left alone. The resulting <link> nodes are
// rendered by MdA, which intercepts previewable targets for the file preview.
import { filePreviewUrlFromText } from '../../services/filePreview'

interface MdNode {
  type?: string
  value?: string
  url?: string
  children?: MdNode[]
}

// Only explicit protocol URLs or absolute POSIX paths with ASCII segments and
// at least two segments qualify. A bare slash in prose (CJK "启动/恢复动作",
// "A/B", url segments, ratios) must never become a link.
const PATH_RE = /(?:(?<![A-Za-z0-9_:/.-])(?:file:\/\/[^\s<>"'`]+|workspace:\/\/[^\s<>"'`]+)|(?<![\p{L}\p{N}_:/.-])\/(?:[A-Za-z0-9._~@%+=-]+\/)+[A-Za-z0-9._~@%+=-]+)/gu

function splitText(value: string): MdNode[] | null {
  const nodes: MdNode[] = []
  let last = 0
  let matched = false
  PATH_RE.lastIndex = 0
  let m: RegExpExecArray | null
  while ((m = PATH_RE.exec(value))) {
    const raw = m[0]
    const trimmed = raw.replace(/[.,;:!?]+$/, '')
    if (!trimmed) continue
    // Reject a partial ASCII match that actually continues into a non-ASCII
    // segment (e.g. /Users/pin/项目/a.md must not link only /Users/pin).
    const nextChar = value[m.index + trimmed.length] ?? ''
    if (nextChar === '/' || /[\p{L}\p{N}]/u.test(nextChar)) continue
    const url = filePreviewUrlFromText(trimmed)
    if (!url) continue
    matched = true
    if (m.index > last) nodes.push({ type: 'text', value: value.slice(last, m.index) })
    nodes.push({
      type: 'link',
      url,
      children: [{ type: 'text', value: trimmed }],
    })
    last = m.index + trimmed.length
  }
  if (!matched) return null
  if (last < value.length) nodes.push({ type: 'text', value: value.slice(last) })
  return nodes
}

function walk(node: MdNode): void {
  if (!Array.isArray(node.children)) return
  const next: MdNode[] = []
  for (const child of node.children) {
    if (child.type === 'text' && typeof child.value === 'string') {
      const parts = splitText(child.value)
      if (parts) { next.push(...parts); continue }
    } else if (child.type && !['link', 'code', 'inlineCode', 'html'].includes(child.type)) {
      walk(child)
    }
    next.push(child)
  }
  node.children = next
}

export default function remarkFilePaths() {
  return (tree: MdNode) => { walk(tree) }
}
