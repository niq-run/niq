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

const PATH_RE = /(?<![\w:/])(?:file:\/\/[^\s<>"'`]+|workspace:\/\/[^\s<>"'`]+|\/(?:[^\s<>"'`()[\]{}]+\/?)+)/g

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
