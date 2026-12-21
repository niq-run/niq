// Live state for the full-screen reader, provided by TalkView and consumed
// only by a mounted reader (through its portal). Keeping it in context means
// worker activity and timeline arrivals update the reader's corner status
// without invalidating the memoized conversation rows.
import { createContext, useContext } from 'react'

export interface FullscreenLiveState {
  // Any worker in the conversation behind the reader is currently working.
  active: boolean
  // The conversation already has unread content below the reader's old place.
  unread: boolean
  // Newest relevant event id; the reader remembers its own opening value and
  // treats a later change as something new while it stays open.
  tailId?: string
  // Leave the reader and return the conversation to its live tail.
  returnToLatest?: () => void
}

const defaultValue: FullscreenLiveState = { active: false, unread: false }

export const FullscreenLiveContext = createContext<FullscreenLiveState>(defaultValue)

export function useFullscreenLive(): FullscreenLiveState {
  return useContext(FullscreenLiveContext)
}
