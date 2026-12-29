import { createContext, useContext } from 'react'
import type { FilePreviewRenderType } from '../../services/filePreview'

export interface OpenFilePreviewOptions {
  /** Force a render type for a newly opened tab (defaults by extension). */
  renderType?: FilePreviewRenderType
  /** The pane containing the clicked path (the preview opens in another pane). */
  sourcePane?: 0 | 1
  /** Explicit target pane, when the caller wants a specific split side. */
  targetPane?: 0 | 1
}

export type OpenFilePreview = (rawUrl: string, opts?: OpenFilePreviewOptions) => void

// Provided once at the App root so markdown links and inline code can turn
// file paths into preview actions without threading callbacks through every
// talk row.
export const FilePreviewOpenContext = createContext<OpenFilePreview | null>(null)

export function useOpenFilePreview(): OpenFilePreview | null {
  return useContext(FilePreviewOpenContext)
}
