import { useSyncExternalStore } from 'react'
import { isMacPlatform } from '../shortcuts'

// useMetaKey tracks the platform's full-screen modifier (⌘ on macOS, Ctrl
// elsewhere) while it is held, so a reply card or mermaid block shows its
// click affordance only in that state. The state is shared across all mounted
// cards instead of installing a listener per reply.
//
// Modifier flags come from the actual keyboard/pointer events, not just
// keyup of the modifier key itself: WebViews can miss that keyup when focus
// moves (for example across a fullscreen portal or app switch), which used to
// leave every reply tinted and handleless while the real Command key was up.
let held = false
let listening = false
const subscribers = new Set<() => void>()

function publish(next: boolean): void {
  if (held === next) return
  held = next
  for (const listener of subscribers) listener()
}

function syncFromEvent(e: KeyboardEvent | MouseEvent): void {
  // On the modifier's own keyup the event's modifier flag can still read true
  // in some engines; the key identity and type are authoritative there.
  const modKey = isMacPlatform() ? 'Meta' : 'Control'
  if ((e as KeyboardEvent).key === modKey || (e as KeyboardEvent).key === 'OS') {
    if (e.type === 'keydown' || e.type === 'keyup') {
      publish(e.type === 'keydown')
      return
    }
  }
  publish(isMacPlatform() ? e.metaKey : e.ctrlKey)
}

function reset(): void {
  publish(false)
}

function onVisibility(): void {
  if (document.visibilityState === 'hidden') reset()
}

function subscribe(listener: () => void): () => void {
  subscribers.add(listener)
  if (!listening && typeof window !== 'undefined') {
    listening = true
    // Capture phase ensures a focused control that stops propagation cannot
    // hide a modifier change from the shared state.
    window.addEventListener('keydown', syncFromEvent, true)
    window.addEventListener('keyup', syncFromEvent, true)
    window.addEventListener('pointermove', syncFromEvent, true)
    window.addEventListener('mousemove', syncFromEvent, true)
    window.addEventListener('pointerdown', syncFromEvent, true)
    window.addEventListener('mousedown', syncFromEvent, true)
    window.addEventListener('blur', reset)
    document.addEventListener('visibilitychange', onVisibility)
  }
  return () => {
    subscribers.delete(listener)
    if (subscribers.size === 0 && listening && typeof window !== 'undefined') {
      listening = false
      window.removeEventListener('keydown', syncFromEvent, true)
      window.removeEventListener('keyup', syncFromEvent, true)
      window.removeEventListener('pointermove', syncFromEvent, true)
      window.removeEventListener('mousemove', syncFromEvent, true)
      window.removeEventListener('pointerdown', syncFromEvent, true)
      window.removeEventListener('mousedown', syncFromEvent, true)
      window.removeEventListener('blur', reset)
      document.removeEventListener('visibilitychange', onVisibility)
      reset()
    }
  }
}

export function useMetaKey(): boolean {
  return useSyncExternalStore(subscribe, () => held, () => false)
}
