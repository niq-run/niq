// Small settings + preview dialog for the live-text sweep effect, opened from
// the View settings popover beside Streaming Mode. The preview streams three
// longer batches into a bounded scroller so duration, angle and height-growth
// speed can be compared against multi-output text that really scrolls.
import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { POPUP_RADIUS, fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from '../ui/escapeStack'
import { STREAM_LAYOUT_EVENT, useStreamSweep } from '../../services/streamSweep'
import StreamingText from './StreamingText'

const DURATION_PRESETS = [300, 600, 1000]
const ANGLE_PRESETS = [180, 170, 165, 155]
const SPEED_PRESETS = [1, 2, 3]
const PREVIEW_BATCH_KEYS = [
  'view.streaming.preview1',
  'view.streaming.preview2',
  'view.streaming.preview3',
] as const

export default function StreamSweepDialog({ onClose }: { onClose: () => void }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [sweep, updateSweep] = useStreamSweep()
  const [run, setRun] = useState(0)
  const [text, setText] = useState('')
  const [part, setPart] = useState(0)
  const previewRef = useRef<HTMLDivElement>(null)
  const timersRef = useRef<number[]>([])
  const sweepRef = useRef(sweep)
  sweepRef.current = sweep

  useEffect(() => pushEscape(onClose), [onClose])

  // Replay exactly once per explicit change: updating config and bumping the
  // preview key in the same click batch restarts the batch schedule once. An
  // effect watching the sweep values would also fire on mount and replay the
  // same text a second time.
  const replay = () => setRun(v => v + 1)
  const changeSweep = (patch: { durationMs?: number; angleDeg?: number }) => {
    updateSweep(patch)
    replay()
  }
  const changeSpeed = (followSpeed: number) => {
    updateSweep({ followSpeed })
    replay()
  }

  // Schedule the three batches; each new batch is appended so StreamingText
  // sweeps only the freshly added slice while earlier text stays still.
  useEffect(() => {
    timersRef.current.forEach((id) => window.clearTimeout(id))
    timersRef.current = []
    if (previewRef.current) previewRef.current.scrollTop = 0
    setText('')
    setPart(0)
    const batches = PREVIEW_BATCH_KEYS.map((key) => t(key))
    const step = Math.max(760, sweepRef.current.durationMs + 320)
    let acc = ''
    batches.forEach((batch, i) => {
      const id = window.setTimeout(() => {
        acc += (acc ? '\n\n' : '') + batch
        setText(acc)
        setPart(i + 1)
      }, 260 + i * step)
      timersRef.current.push(id)
    })
    return () => {
      timersRef.current.forEach((id) => window.clearTimeout(id))
      timersRef.current = []
    }
    // Only a bump of `run` replays: settings are read through sweepRef, so an
    // option change replays once together with the state update, not twice.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [run])

  // Keep the bounded preview box strictly pinned to its real bottom: the
  // smooth emergence comes from StreamingText easing the newly added height,
  // and each height write bubbles STREAM_LAYOUT_EVENT so we pin in the same
  // task, before paint.
  useEffect(() => {
    const box = previewRef.current
    if (!box) return
    const pin = () => { box.scrollTop = box.scrollHeight }
    box.addEventListener(STREAM_LAYOUT_EVENT, pin)
    return () => box.removeEventListener(STREAM_LAYOUT_EVENT, pin)
  }, [])

  const pill = (active: boolean): React.CSSProperties => ({
    padding: '3px 8px', borderRadius: 4, cursor: 'pointer', fontSize: fontSizes.xs,
    border: '1px solid ' + (active ? colors.accent : colors.border),
    background: active ? colors.accentBg : 'transparent',
    color: active ? colors.accent : colors.textDim,
    userSelect: 'none', whiteSpace: 'nowrap',
  })
  const rowLabel: React.CSSProperties = {
    fontSize: fontSizes.xs, color: colors.textMuted, width: 52, flexShrink: 0,
  }

  return createPortal(
    <div
      className="niq-drawer-backdrop"
      onClick={onClose}
      style={{ position: 'fixed', inset: 0, zIndex: 520, background: 'rgba(0,0,0,0.42)', display: 'flex', alignItems: 'center', justifyContent: 'center', padding: 16 }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={t('view.streaming.title')}
        onClick={(e) => e.stopPropagation()}
        style={{
          width: 'min(560px, calc(100vw - 32px))',
          background: colors.overlayBg, color: colors.text,
          border: '1px solid ' + colors.border, borderRadius: POPUP_RADIUS,
          boxShadow: 'var(--niq-popup-shadow)', padding: 14,
          display: 'flex', flexDirection: 'column', gap: 10,
          boxSizing: 'border-box',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <strong style={{ fontSize: fontSizes.md, flex: 1 }}>{t('view.streaming.title')}</strong>
          <span
            role="button"
            className="btn-hover"
            onClick={replay}
            style={{ cursor: 'pointer', padding: '2px 8px', borderRadius: 4, fontSize: fontSizes.xs, color: colors.textDim, border: '1px solid ' + colors.border, userSelect: 'none' }}
          >
            {t('view.streaming.replay')}
          </span>
          <span
            role="button"
            className="btn-hover"
            onClick={onClose}
            aria-label={t('view.streaming.close')}
            title={t('view.streaming.close')}
            style={{ cursor: 'pointer', padding: '2px 7px', borderRadius: 4, fontSize: fontSizes.sm, color: colors.textDim, userSelect: 'none' }}
          >
            {'\u2715'}
          </span>
        </div>

        <p style={{ margin: 0, fontSize: fontSizes.xs, lineHeight: 1.55, color: colors.textMuted }}>
          {t('view.streaming.desc')}
        </p>

        <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
          <span style={rowLabel}>{t('view.streaming.duration')}</span>
          {DURATION_PRESETS.map((ms) => (
            <span key={ms} onClick={() => changeSweep({ durationMs: ms })} style={pill(sweep.durationMs === ms)}>{ms}ms</span>
          ))}
          <input
            type="range" min={100} max={2000} step={20} value={sweep.durationMs}
            onChange={(e) => changeSweep({ durationMs: Number(e.target.value) })}
            style={{ width: 110, accentColor: colors.accent, cursor: 'pointer', marginLeft: 'auto' }}
          />
          <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, width: 42, textAlign: 'right', fontVariantNumeric: 'tabular-nums' }}>
            {sweep.durationMs}ms
          </span>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
          <span style={rowLabel}>{t('view.streaming.angle')}</span>
          {ANGLE_PRESETS.map((deg) => (
            <span key={deg} onClick={() => changeSweep({ angleDeg: deg })} style={pill(sweep.angleDeg === deg)}>{deg}°</span>
          ))}
          <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginLeft: 'auto' }}>
            {t('view.streaming.angleHint')}
          </span>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
          <span style={rowLabel}>{t('view.streaming.followSpeed')}</span>
          {SPEED_PRESETS.map((v) => (
            <span key={v} onClick={() => changeSpeed(v)} style={pill(sweep.followSpeed === v)}>{v}</span>
          ))}
          <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginLeft: 'auto' }}>
            {t('view.streaming.speedHint')}
          </span>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
          <span style={{ fontSize: fontSizes.xs, color: colors.textMuted }}>{t('view.streaming.previewCaption')}</span>
          <span style={{ marginLeft: 'auto', fontSize: fontSizes.xs, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}>
            {part} / {PREVIEW_BATCH_KEYS.length}
          </span>
        </div>

        <div
          ref={previewRef}
          data-stream-preview=""
          style={{
            background: colors.bg, border: '1px solid ' + colors.border, borderRadius: 4,
            padding: '10px 12px', height: 208, overflowY: 'auto', boxSizing: 'border-box',
          }}
        >
          {text ? (
            <StreamingText
              text={text}
              className="md-content"
              style={{
                whiteSpace: 'pre-wrap', wordBreak: 'break-word',
                fontSize: fontSizes.sm, lineHeight: 1.7, color: colors.replyText,
              }}
            />
          ) : (
            <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('app.loading')}</span>
          )}
        </div>
      </div>
    </div>,
    document.body,
  )
}
