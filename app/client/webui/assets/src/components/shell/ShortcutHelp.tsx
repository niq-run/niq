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
    { keys: ['Ctrl', 'W', 'h / l'], label: t('shortcuts.windowSwitch') },
    { keys: ['Ctrl', 'W', 'H / L'], label: t('shortcuts.windowMoveEdge') },
    { keys: ['Ctrl', 'W', 'X'], label: t('shortcuts.windowExchange') },
    { keys: ['Ctrl', 'W', 'W'], label: t('shortcuts.windowCycle') },
    { keys: ['Ctrl', 'W', 'V'], label: t('shortcuts.windowSplit') },
    { keys: ['Ctrl', 'W', 'C'], label: t('shortcuts.windowClose') },
    { keys: ['Ctrl', 'W', 'O'], label: t('shortcuts.windowOnly') },
    { keys: ['j / k'], label: t('shortcuts.sidebarMove') },
    { keys: ['o / Enter'], label: t('shortcuts.sidebarOpen') },
    { keys: ['h / l'], label: t('shortcuts.sidebarOpenSide') },
    { keys: ['g h / g l'], label: t('shortcuts.sidebarOpenSideKeep') },
    { keys: ['m'], label: t('shortcuts.sidebarMenu') },
    { keys: ['/'], label: t('shortcuts.sidebarSearch') },
  ]
  const kbd = {
    flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    minWidth: 18, height: 18, padding: '0 5px', boxSizing: 'border-box' as const,
    border: '1px solid ' + colors.border, borderRadius: 4,
    color: colors.textDim, fontSize: fontSizes.xs, lineHeight: 1,
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
  }
  const th = {
    textAlign: 'left' as const, color: colors.textDimmed, fontWeight: 500,
    fontSize: fontSizes.xs, padding: '0 8px 7px',
  }
  const td = { padding: '7px 8px', verticalAlign: 'baseline' as const }
  return (
    <Modal onClose={onClose} title={t('shortcuts.title')} width={460}>
      {/* A table, not a list: one column for the keys, one for what they do,
          so the eye can scan either column instead of re-reading every row. */}
      <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: fontSizes.sm }}>
        <thead>
          <tr>
            <th style={{ ...th, width: 168 }}>{t('shortcuts.col.keys')}</th>
            <th style={th}>{t('shortcuts.col.action')}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={i} style={{ borderTop: '1px solid ' + colors.borderLight }}>
              <td style={td}>
                <span style={{ display: 'inline-flex', alignItems: 'center', gap: 4, flexWrap: 'wrap' }}>
                  {r.keys.map((k) => <span key={k} style={kbd}>{k}</span>)}
                </span>
              </td>
              <td style={{ ...td, color: colors.textMuted }}>{r.label}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Modal>
  )
}
