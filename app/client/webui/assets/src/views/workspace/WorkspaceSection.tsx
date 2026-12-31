// Shared card shell for workspace-view sections. Keeps the view's growing
// surface visually consistent (mounts, branches, diff stats, later files and
// terminal panels) without each section inventing its own frame.
import type { ReactNode } from 'react'
import { fontSizes, useTheme } from '../../theme'

export default function WorkspaceSection({
  id, title, icon, aside, children,
}: {
  id: string
  title: string
  icon?: ReactNode
  aside?: ReactNode
  children: ReactNode
}) {
  const { colors } = useTheme()
  return (
    <section
      data-workspace-section={id}
      style={{
        border: '1px solid ' + colors.border, borderRadius: 8,
        background: colors.panelBg, overflow: 'hidden', minWidth: 0,
      }}
    >
      <div style={{
        display: 'flex', alignItems: 'center', gap: 8, padding: '10px 14px',
        borderBottom: '1px solid ' + colors.border, minWidth: 0,
      }}>
        {icon && (
          <span style={{ display: 'inline-flex', alignItems: 'center', color: colors.textDimmed, flexShrink: 0 }}>
            {icon}
          </span>
        )}
        <span style={{ fontSize: fontSizes.md, fontWeight: 600, color: colors.text, whiteSpace: 'nowrap' }}>
          {title}
        </span>
        {aside && <span style={{ marginLeft: 'auto', display: 'inline-flex', alignItems: 'center', gap: 8, flexShrink: 0 }}>{aside}</span>}
      </div>
      <div style={{ minWidth: 0 }}>{children}</div>
    </section>
  )
}
