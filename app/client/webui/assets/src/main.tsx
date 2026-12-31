import { createRoot } from 'react-dom/client'
import { ThemeProvider } from './theme'
import { LanguageProvider } from './i18n'
import App from './App'
import { isDesktopShell } from './services/desktop'
import './styles.css'

// macOS WKWebView treats an unhandled Escape as AppKit's cancelOperation:.
// In the Tauri shell that can be routed through the native window/menu, beep,
// or leave full screen before the page's own Escape handlers run. Mark Escape
// handled in the capture phase so WebKit keeps it inside the page, but do not
// stop propagation: dialogs, pickers and the composer's normal-mode handler
// still receive the same event.
if (isDesktopShell()) {
  window.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' || e.key === 'Esc' || e.keyCode === 27) e.preventDefault()
  }, true)
  // The desktop webview otherwise shows its native context menu (Reload,
  // Inspect, ...) on right-click. Keep it only inside text entry fields so
  // cut/copy/paste, spelling and OS text services remain available there;
  // everywhere else the app's own context menus are the only menus.
  window.addEventListener('contextmenu', (e) => {
    const target = e.target instanceof Element ? e.target : null
    const textEntry = target?.closest('input, textarea') != null
      || (target instanceof HTMLElement && target.isContentEditable)
    if (textEntry) return
    e.preventDefault()
  }, true)
}


createRoot(document.getElementById('root')!).render(
  <LanguageProvider><ThemeProvider><App /></ThemeProvider></LanguageProvider>
)