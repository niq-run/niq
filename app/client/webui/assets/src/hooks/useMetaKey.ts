import { useEffect, useState } from 'react'

// useMetaKey tracks the macOS Command key while it is held, so a reply card (or
// a mermaid block) can show a click affordance only while the modifier is down.
// It resets on window blur, so Cmd+Tab away does not leave a stuck tint.
export function useMetaKey(): boolean {
  const [down, setDown] = useState(false)
  useEffect(() => {
    const kd = (e: KeyboardEvent) => { if (e.key === 'Meta') setDown(true) }
    const ku = (e: KeyboardEvent) => { if (e.key === 'Meta') setDown(false) }
    const blur = () => setDown(false)
    window.addEventListener('keydown', kd)
    window.addEventListener('keyup', ku)
    window.addEventListener('blur', blur)
    return () => {
      window.removeEventListener('keydown', kd)
      window.removeEventListener('keyup', ku)
      window.removeEventListener('blur', blur)
    }
  }, [])
  return down
}
