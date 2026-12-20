// ShortcutHelp: the WebUI's key list, the browser counterpart of the TUI's
// help page. Opened with "?" (outside a text field) and closed like any dialog.
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import Modal from '../ui/Modal'
import { isDesktopShell } from '../../services/desktop'
import { modSymbol } from '../../shortcuts'

export default function ShortcutHelp({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  if (!open) return null
  const mod = modSymbol()
  const rows: { keys: string[]; label: string }[] = [
    { keys: [mod + 'P'], label: t('shortcuts.palette') },
    ...(isDesktopShell()
      ? [{ keys: [mod + 'B'], label: t('shortcuts.sidebar') }]
      : []),
    { keys: ['?'], label: t('shortcuts.help') },
    { keys: ['Esc'], label: t('shortcuts.escape') },
    { keys: ['Enter'], label: t('shortcuts.send') },
    { keys: ['Shift', 'Enter'], label: t('shortcuts.newline') },
    { keys: [':', '/'], label: t('shortcuts.ex') },
    { keys: ['i'], label: t('shortcuts.insert') },
    { keys: [mod + t('shortcuts.wheel')], label: t('shortcuts.fontZoom') },
    { keys: ['PageUp', 'PageDown'], label: t('shortcuts.page') },
    { keys: ['Ctrl', 'U / D'], label: t('shortcuts.page') },
    { keys: ['Ctrl', 'Y / E'], label: t('shortcuts.line') },
    { keys: ['k / j'], label: t('shortcuts.line') },
    { keys: ['g / G'], label: t('shortcuts.topBottom') },
    { keys: ['p / n'], label: t('shortcuts.messageNav') },
    { keys: ['Ctrl', 'W', 'H / L'], label: t('shortcuts.windowSwitch') },
    { keys: ['Ctrl', 'W', 'V'], label: t('shortcuts.windowSplit') },
  ]
  const kbd = {
    flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    minWidth: 18, height: 18, padding: '0 5px', boxSizing: 'border-box' as const,
    border: '1px solid ' + colors.border, borderRadius: 4,
    color: colors.textDim, fontSize: fontSizes.xs, lineHeight: 1,
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
  }
  return (
    <Modal onClose={onClose} title={t('shortcuts.title')} width={400}>
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        {rows.map((r, i) => (
          <div key={i} style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 4, flexShrink: 0 }}>
              {r.keys.map((k) => <span key={k} style={kbd}>{k}</span>)}
            </span>
            <span style={{ color: colors.textMuted, fontSize: fontSizes.sm, minWidth: 0 }}>
              {r.label}
            </span>
          </div>
        ))}
      </div>
    </Modal>
  )
}
