import { useEffect } from 'react'

// Mirror the visual viewport onto the document root as --niq-vv-height /
// --niq-vv-top (styles.css sizes .app-shell from them).
//
// The on-screen keyboard shrinks only the visual viewport on phones: iOS
// Safari overlays the keyboard on the layout viewport, and Android Chrome
// keeps the layout viewport too under its default interactive-widget=resizes-
// visual. A shell sized by 100dvh therefore still reaches behind the keyboard,
// hiding the bottom composer while you type. The visual viewport is the part
// of the page actually on screen, so following its height — and its offsetTop,
// when the browser scrolls the visual viewport to reveal a focused field —
// keeps the app, and the composer at its bottom edge, above the keyboard.
//
// With no keyboard up the same value is right: the visual viewport tracks the
// dynamic browser toolbars just like dvh does.
export function useVisualViewport(): void {
  useEffect(() => {
    const vv = window.visualViewport
    if (!vv) return
    const root = document.documentElement
    const sync = () => {
      root.style.setProperty('--niq-vv-height', `${vv.height}px`)
      root.style.setProperty('--niq-vv-top', `${vv.offsetTop}px`)
    }
    sync()
    vv.addEventListener('resize', sync)
    vv.addEventListener('scroll', sync)
    window.addEventListener('resize', sync)
    window.addEventListener('orientationchange', sync)
    return () => {
      vv.removeEventListener('resize', sync)
      vv.removeEventListener('scroll', sync)
      window.removeEventListener('resize', sync)
      window.removeEventListener('orientationchange', sync)
      root.style.removeProperty('--niq-vv-height')
      root.style.removeProperty('--niq-vv-top')
    }
  }, [])
}
