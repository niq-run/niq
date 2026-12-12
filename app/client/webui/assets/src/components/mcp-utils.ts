import type { McpServerInfo } from '../types'

// Helpers shared by the MCP view and its create form. An mcp worker is an
// ordinary worker whose config lives in `params`, so these mirror what
// core/impl/workers/mcp does when it parses a declaration — including the
// legacy nested `params.mcp` form, with flat keys winning.

// DeclaredMcpServer is a server as it appears in the declaration, which (unlike
// mcp.server.list) carries its headers. Edits made against the declaration keep
// them; runtime management cannot, since the list never reports them.
export interface DeclaredMcpServer extends McpServerInfo {
  headers?: Record<string, string>
  allowedTools?: string[]
}

export interface DeclaredMcp {
  fixed: boolean
  expose: string
  servers: DeclaredMcpServer[]
  allowedTools: string[]
}

// mcpMergedParams flattens a declaration's mcp params: the legacy nested
// params.mcp object is merged underneath the flat keys (flat wins), the same
// rule mcp.ParseConfig applies worker-side.
function mcpMergedParams(params?: Record<string, unknown>): Record<string, unknown> {
  const p = params ?? {}
  const nested =
    p.mcp && typeof p.mcp === 'object' && !Array.isArray(p.mcp) ? (p.mcp as Record<string, unknown>) : {}
  return { ...nested, ...p }
}

// mcpDeclared reads an mcp worker's build-time params.
export function mcpDeclared(params?: Record<string, unknown>): DeclaredMcp {
  const merged = mcpMergedParams(params)
  return {
    fixed: merged.fixed === true,
    expose: typeof merged.expose === 'string' && merged.expose ? merged.expose : 'agentic',
    servers: mcpServersParam(merged),
    allowedTools: Array.isArray(merged.allowed_tools) ? (merged.allowed_tools as unknown[]).map(String) : [],
  }
}

// mcpServersParam normalizes a params object's `servers` array (already
// flattened by mcpMergedParams) into the editable shape.
export function mcpServersParam(params?: Record<string, unknown>): DeclaredMcpServer[] {
  const raw = (params ?? {}).servers
  if (!Array.isArray(raw)) return []
  return raw
    .filter((s): s is Record<string, unknown> => !!s && typeof s === 'object' && typeof (s as Record<string, unknown>).name === 'string')
    .map((s) => {
      const headers =
        s.headers && typeof s.headers === 'object' && !Array.isArray(s.headers)
          ? (s.headers as Record<string, string>)
          : undefined
      const allowedTools = Array.isArray(s.allowed_tools)
        ? (s.allowed_tools as unknown[]).map(String)
        : undefined
      return {
        name: String(s.name),
        url: typeof s.url === 'string' ? s.url : '',
        protocol: typeof s.protocol === 'string' ? s.protocol : undefined,
        headers,
        allowedTools,
      }
    })
}

// mcpWriteParams returns the params map to persist back: the merged form, with
// the legacy `mcp` key dropped (its values are now flat). Everything else — e.g.
// a custom `readme` — is preserved.
export function mcpWriteParams(params?: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = { ...mcpMergedParams(params) }
  delete out.mcp
  return out
}

// isValidMcpURL checks the only transport the worker speaks today: a remote
// Streamable HTTP endpoint. Local (stdio) MCP servers are not supported yet.
export function isValidMcpURL(url: string): boolean {
  return /^https?:\/\/\S+/i.test(url.trim())
}

// splitList splits a comma-separated field into bare values.
export function splitList(text: string): string[] {
  return text.split(',').map((x) => x.trim()).filter(Boolean)
}

// ImportedMcpServer is one server read from a pasted JSON snippet.
export interface ImportedMcpServer {
  name: string
  url: string
  protocol?: string
  headers?: Record<string, string>
  allowedTools?: string[]
}

// parseMcpServersJSON accepts the shapes providers actually publish: Claude /
// Cursor's `{"mcpServers": {"name": {...}}}`, a plain array of server objects,
// or one object with name+url. It returns as many usable servers as it can and
// an error only when none have both a name and a url.
export function parseMcpServersJSON(text: string): { servers: ImportedMcpServer[]; error?: string } {
  let doc: unknown
  try {
    doc = JSON.parse(text)
  } catch {
    return { servers: [], error: 'invalid JSON' }
  }
  const out: ImportedMcpServer[] = []
  const push = (name: string, raw: any) => {
    if (!raw || typeof raw !== 'object' || !name) return
    const url = typeof raw.url === 'string' ? raw.url : typeof raw.serverUrl === 'string' ? raw.serverUrl : ''
    if (!url) return
    let headers: Record<string, string> | undefined
    if (raw.headers && typeof raw.headers === 'object' && !Array.isArray(raw.headers)) {
      headers = {}
      for (const [k, v] of Object.entries(raw.headers)) {
        if (typeof v === 'string') headers[k] = v
      }
    }
    out.push({
      name,
      url,
      protocol: typeof raw.protocol === 'string' ? raw.protocol : undefined,
      headers,
      allowedTools: Array.isArray(raw.allowed_tools)
        ? (raw.allowed_tools as unknown[]).map(String)
        : undefined,
    })
  }
  const obj = doc as Record<string, any>
  if (obj && typeof obj === 'object' && obj.mcpServers && typeof obj.mcpServers === 'object') {
    for (const [name, raw] of Object.entries(obj.mcpServers)) push(name, raw)
  } else {
    const list = Array.isArray(doc) ? doc : Array.isArray(obj?.servers) ? obj.servers : [doc]
    for (const raw of list) {
      push(typeof raw?.name === 'string' ? raw.name : '', raw)
    }
  }
  if (out.length === 0) return { servers: [], error: 'no server with name + url found' }
  return { servers: out }
}
