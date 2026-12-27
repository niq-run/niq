import { useSyncExternalStore } from 'react'
import { isMacPlatform } from '../shortcuts'

// useMetaKey tracks the platform's full-screen modifier (⌘ on macOS, Ctrl
// elsewhere) while it is held, so a reply card or mermaid block shows its
// click affordance only in that state. The state is shared across all mounted
// cards instead of installing a listener per reply.
//
// Keyboard transitions are the only thing that may ARM the state: a keydown of
// the modifier (or of another key while the modifier is down). Pointer events
// only ever CLEAR it. Some engines occasionally report a stale `metaKey`/`ctrlKey`
// flag on pointer/mouse events after the modifier was released; letting those
// events publish `true` made a reply card show its hand cursor and tint on a
// plain hover with no modifier held. A missed modifier keyup is still recovered
// on the next pointer move/hover, keydown, blur, focus or hidden tab.
const KEY = (): 'Meta' | 'Control' => (isMacPlatform() ? 'Meta' : 'Control')

let held = false
let listening = false
const subscribers = new Set<() => void>()

function publish(next: boolean): void {
  if (held === next) return
  held = next
  for (const listener of subscribers) listener()
}

function modifierDown(e: Event): boolean {
  const key = KEY()
  const getState = (e as MouseEvent).getModifierState
  if (typeof getState === 'function') {
    try {
      return getState.call(e, key)
    } catch {
      /* fall through to the event flag */
    }
  }
  return isMacPlatform() ? !!(e as MouseEvent).metaKey : !!(e as MouseEvent).ctrlKey
}

function syncFromEvent(e: Event): void {
  if (e instanceof KeyboardEvent) {
    const modKey = KEY()
    if (e.key === modKey) {
      if (e.type === 'keydown') publish(true)
      else if (e.type === 'keyup') publish(false)
      return
    }
    // Any other keydown is a fresh keyboard read: arm only while the modifier
    // is really down. A keyup can only clear once the modifier is up, so
    // releasing an ordinary key while still holding ⌘ keeps the affordance.
    if (e.type === 'keydown') publish(modifierDown(e))
    else if (e.type === 'keyup' && !modifierDown(e)) publish(false)
    return
  }
  // Pointer, wheel and focus events never arm the modifier — only clear it.
  if (!modifierDown(e)) publish(false)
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
    window.addEventListener('pointerover', syncFromEvent, true)
    window.addEventListener('mouseover', syncFromEvent, true)
    window.addEventListener('pointerdown', syncFromEvent, true)
    window.addEventListener('mousedown', syncFromEvent, true)
    window.addEventListener('wheel', syncFromEvent, true)
    window.addEventListener('blur', reset)
    window.addEventListener('focus', reset)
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
      window.removeEventListener('pointerover', syncFromEvent, true)
      window.removeEventListener('mouseover', syncFromEvent, true)
      window.removeEventListener('pointerdown', syncFromEvent, true)
      window.removeEventListener('mousedown', syncFromEvent, true)
      window.removeEventListener('wheel', syncFromEvent, true)
      window.removeEventListener('blur', reset)
      window.removeEventListener('focus', reset)
      document.removeEventListener('visibilitychange', onVisibility)
      reset()
    }
  }
}

export function useMetaKey(): boolean {
  return useSyncExternalStore(subscribe, () => held, () => false)
}
