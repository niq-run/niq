// Two full-screen reading suites: "narrow" for a reader confined to one pane
// of a split layout, and "wide" for an app-level reader (or a reader opened
// from a single-pane layout). They are persisted independently and selected at
// open time from the actual fullscreen placement, not from layout state.
import { createContext, useContext, type ReactNode } from 'react'
import { FONT_SCALE_MAX, FONT_SCALE_MIN } from './components/theme/FontSizeChoices'

export interface FullscreenReaderProfile {
  fontScale: number
  width: number
}

export type FullscreenProfileKind = 'narrow' | 'wide'

export const DEFAULT_FULLSCREEN_PROFILE: FullscreenReaderProfile = { fontScale: 1, width: 65 }

export function normalizeFullscreenProfile(value: Partial<FullscreenReaderProfile> | null | undefined): FullscreenReaderProfile {
  const fs = Number(value?.fontScale)
  const width = Number(value?.width)
  return {
    fontScale: Number.isFinite(fs)
      ? Math.min(FONT_SCALE_MAX, Math.max(FONT_SCALE_MIN, fs))
      : DEFAULT_FULLSCREEN_PROFILE.fontScale,
    width: Number.isFinite(width)
      ? Math.min(100, Math.max(30, width))
      : DEFAULT_FULLSCREEN_PROFILE.width,
  }
}

export interface FullscreenProfilesValue {
  profiles: Record<FullscreenProfileKind, FullscreenReaderProfile>
  updateProfile: (kind: FullscreenProfileKind, patch: Partial<FullscreenReaderProfile>) => void
}

const FullscreenProfilesContext = createContext<FullscreenProfilesValue>({
  profiles: { narrow: DEFAULT_FULLSCREEN_PROFILE, wide: DEFAULT_FULLSCREEN_PROFILE },
  updateProfile: () => {},
})

export function FullscreenProfilesProvider({ value, children }: { value: FullscreenProfilesValue; children: ReactNode }) {
  return <FullscreenProfilesContext.Provider value={value}>{children}</FullscreenProfilesContext.Provider>
}

export function useFullscreenProfiles(): FullscreenProfilesValue {
  return useContext(FullscreenProfilesContext)
}
