// Empty pane placeholders: the fourth pane view. It gives the reader a way to
// choose what the newly opened split pane should become (talk, file preview or
// a worker's detail), and clicking a sidebar worker while it is focused also
// turns the pane into that worker's conversation (App wires that path).
import { useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import type { WorkerInfo } from '../types'

interface EmptyPaneViewProps {
  paneIndex: 0 | 1
  workers: WorkerInfo[]
  onChooseTalk: () => void
  onChooseFiles: () => void
  onChooseDetail: (workerId: string) => void
}

export default function EmptyPaneView({ paneIndex, workers, onChooseTalk, onChooseFiles, onChooseDetail }: EmptyPaneViewProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [pickingWorker, setPickingWorker] = useState(false)
  const detailWorkers = workers
    .filter((w) => w.type !== 'reason')
    .slice()
    .sort((a, b) => (a.label || a.id).localeCompare(b.label || b.id))

  const optionStyle = {
    display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    padding: '8px 14px', borderRadius: 6, cursor: 'pointer', userSelect: 'none' as const,
    border: '1px solid ' + colors.border, background: colors.inputBg, color: colors.text,
    fontSize: fontSizes.sm,
  }

  return (
    <div
      data-empty-pane=""
      data-pane-index={paneIndex}
      style={{
        position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column',
        alignItems: 'center', justifyContent: 'center', gap: 12, padding: 24,
        overflow: 'auto', background: colors.panelBg, color: colors.text, textAlign: 'center',
      }}
    >
      <div style={{ fontSize: fontSizes.md, fontWeight: 600 }}>{t('emptyPane.title')}</div>
      <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, maxWidth: 360 }}>{t('emptyPane.hint')}</div>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, justifyContent: 'center', marginTop: 4 }}>
        <span role="button" className="btn-hover" onClick={onChooseTalk} style={optionStyle}>
          {t('emptyPane.talk')}
        </span>
        <span role="button" className="btn-hover" onClick={onChooseFiles} style={optionStyle}>
          {t('emptyPane.files')}
        </span>
        <span
          role="button"
          className={(pickingWorker ? 'btn-hover is-active' : 'btn-hover')}
          onClick={() => setPickingWorker((v) => !v)}
          style={optionStyle}
        >
          {t('emptyPane.detail')}
        </span>
      </div>
      {pickingWorker && (
        <div style={{
          width: 'min(360px, 100%)', maxHeight: 260, overflowY: 'auto',
          border: '1px solid ' + colors.border, borderRadius: 6, background: colors.inputBg, padding: 4,
          textAlign: 'left',
        }}>
          <div style={{ padding: '4px 8px', fontSize: fontSizes.xs, color: colors.textDimmed }}>
            {t('emptyPane.detailPick')}
          </div>
          {detailWorkers.length === 0 ? (
            <div style={{ padding: '8px', fontSize: fontSizes.sm, color: colors.textDimmed }}>{t('emptyPane.noWorkers')}</div>
          ) : detailWorkers.map((worker) => (
            <div
              key={worker.id}
              role="button"
              className="btn-hover"
              onClick={() => onChooseDetail(worker.id)}
              style={{
                display: 'flex', alignItems: 'baseline', gap: 8, padding: '6px 8px', borderRadius: 4,
                cursor: 'pointer', fontSize: fontSizes.sm, minWidth: 0,
              }}
            >
              <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>
                {worker.label || worker.id}
              </span>
              <span style={{ marginLeft: 'auto', flexShrink: 0, fontSize: fontSizes.xs, color: colors.textDimmed }}>
                {worker.id}
              </span>
              <span style={{ flexShrink: 0, fontSize: fontSizes.xs, color: colors.textDimmed }}>
                [{worker.type}]
              </span>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
