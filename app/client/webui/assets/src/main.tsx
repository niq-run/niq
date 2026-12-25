import { createRoot } from 'react-dom/client'
import { ThemeProvider } from './theme'
import { LanguageProvider } from './i18n'
import App from './App'
import ProcessRevealDemo from './components/talk/ProcessRevealDemo'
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
}


createRoot(document.getElementById('root')!).render(
  <LanguageProvider><ThemeProvider><App /><ProcessRevealDemo /></ThemeProvider></LanguageProvider>
)