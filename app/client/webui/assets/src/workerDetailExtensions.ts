// Worker-type-specific additions to the detail view.
//
// The base WorkerDetail already covers the generic tabs (info, readme, events,
// permissions) and the built-in type tabs. Special workers can register extra
// tabs here so feature UI (for example a workspace file viewer, git diff or
// file preview) lives beside the generic detail without adding conditions all
// over WorkerDetail. Entries are keyed by worker type; the returned `id` is the
// tab key and can also be used as a deep-link target.
import type { ReactNode } from 'react'
import type { WorkerDetailTab, WorkerInfo } from './types'

export interface WorkerDetailExtensionContext {
  worker: WorkerInfo
  allWorkers: WorkerInfo[]
  onRefresh?: () => void
}

export interface WorkerDetailExtension {
  /** Stable tab key for this extension (also used by deep links). */
  id: WorkerDetailTab
  /** Text shown in the detail tab strip. */
  label: string
  render: (ctx: WorkerDetailExtensionContext) => ReactNode
}

const registry = new Map<string, WorkerDetailExtension[]>()

/** Register (or replace by id) an extra tab for one worker type. */
export function registerWorkerDetailExtension(workerType: string, extension: WorkerDetailExtension): void {
  const list = (registry.get(workerType) ?? []).filter((item) => item.id !== extension.id)
  list.push(extension)
  registry.set(workerType, list)
}

/** Extra tabs for a worker type, in registration order. */
export function workerDetailExtensionsFor(workerType: string): WorkerDetailExtension[] {
  return registry.get(workerType) ?? []
}
