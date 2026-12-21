// Shared form primitives: the input / label / field / hint shapes every dialog
// and detail panel uses, the two outline button variants, and the components
// built on the same shapes.
//
// They used to be declared inline in each caller — nine byte-identical input
// blocks across six files, with the label margin drifting between 3 and 4 and
// the buttons between radius 2, 3 and 4. One factory keeps them in step; a
// component that genuinely needs a different shape (the picker's search box,
// the approvals row input) still declares its own.
//
// Call sites that predate the components keep using the factory's style keys;
// new fields should prefer <Field> + <TextInput>/<TextArea>/<SelectInput> so
// the label/control/hint arrangement is declared once as well.
import {
  forwardRef,
  type CSSProperties,
  type InputHTMLAttributes,
  type ReactNode,
  type TextareaHTMLAttributes,
} from 'react'
import { fontSizes, useTheme, type Palette } from '../../theme'
import Dropdown from './Dropdown'

export interface FormStyles {
  // Standard field surface: the page/dialog background.
  input: CSSProperties
  // Field on a raised card (the provider cards): the card's own background.
  inputOnCard: CSSProperties
  // Single-line field that shares a row with a button (mount path, event args).
  inlineInput: CSSProperties
  // Monospace multi-line editor (params / JSON-ish input).
  textarea: CSSProperties
  label: CSSProperties
  field: CSSProperties
  hint: CSSProperties
}

// The height of one single-line control. A text field, a dropdown trigger and
// a button that shares their row all sit on this line; the padding and line
// box below are derived from it, so none of them can drift taller than another.
export const CONTROL_H = 34
// The compact scale: the worker list's filters and the picker's search row.
export const COMPACT_CONTROL_H = 30

export function formStyles(colors: Palette): FormStyles {
  const base: CSSProperties = {
    width: '100%',
    boxSizing: 'border-box',
    background: colors.bg,
    border: '1px solid ' + colors.border,
    borderRadius: 4,
    padding: '6px 12px',
    minHeight: CONTROL_H,
    color: colors.text,
    fontSize: fontSizes.md,
    lineHeight: 1.4,
    outline: 'none',
  }
  return {
    input: base,
    inputOnCard: { ...base, background: colors.bgLight },
    inlineInput: { ...base, width: undefined, flex: 1, minWidth: 0, background: colors.bgLight },
    textarea: {
      ...base,
      padding: '8px 12px',
      borderRadius: 4,
      fontSize: fontSizes.sm,
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
      lineHeight: 1.6,
      resize: 'vertical',
    },
    // Field titles are a step brighter and larger than metadata labels: they
    // name the control the eye should land on, not annotate it.
    label: {
      display: 'block',
      fontSize: fontSizes.md,
      fontWeight: 600,
      color: colors.textMuted,
      marginBottom: 6,
      letterSpacing: '0.2px',
    },
    field: { marginBottom: 16 },
    hint: { fontSize: fontSizes.sm, color: colors.textDim, marginTop: 6, lineHeight: 1.6 },
  }
}

// ── Components ──
// The trio below all read the same factory, so a field, a textarea and a native
// select in one dialog share a height, radius, padding and font. `variant`
// picks the page surface or the raised-card surface.

export interface FieldProps {
  label?: ReactNode
  hint?: ReactNode
  // An optional control on the label line (a picker, an add action). It shares
  // the label row so the action and the field it acts on stay one block.
  right?: ReactNode
  children: ReactNode
  htmlFor?: string
  style?: CSSProperties
}

// Field is label + control + optional hint in one block. It owns the vertical
// rhythm (label gap, field gap, hint gap), which is what used to drift between
// callers that inlined the three divs separately.
export function Field({ label, hint, right, children, htmlFor, style }: FieldProps) {
  const { colors } = useTheme()
  const fs = formStyles(colors)
  return (
    <div style={{ ...fs.field, ...style }}>
      {label !== undefined && label !== '' && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: fs.label.marginBottom }}>
          {htmlFor
            ? <label htmlFor={htmlFor} style={{ ...fs.label, marginBottom: 0 }}>{label}</label>
            : <div style={{ ...fs.label, marginBottom: 0 }}>{label}</div>}
          {right && <span style={{ marginLeft: 'auto' }}>{right}</span>}
        </div>
      )}
      {children}
      {hint !== undefined && hint !== '' && <div style={fs.hint}>{hint}</div>}
    </div>
  )
}

type FieldVariant = 'page' | 'card'

function controlStyle(fs: FormStyles, variant: FieldVariant): CSSProperties {
  return variant === 'card' ? fs.inputOnCard : fs.input
}

export interface TextInputProps extends InputHTMLAttributes<HTMLInputElement> {
  variant?: FieldVariant
}

export const TextInput = forwardRef<HTMLInputElement, TextInputProps>(function TextInput(
  { style, className, variant = 'page', ...rest }, ref,
) {
  const { colors } = useTheme()
  return (
    <input
      ref={ref}
      {...rest}
      className={className ? `niq-input ${className}` : 'niq-input'}
      style={{ ...controlStyle(formStyles(colors), variant), ...style }}
    />
  )
})

export interface TextAreaProps extends TextareaHTMLAttributes<HTMLTextAreaElement> {
  variant?: FieldVariant
}

export const TextArea = forwardRef<HTMLTextAreaElement, TextAreaProps>(function TextArea(
  { style, className, variant = 'page', ...rest }, ref,
) {
  const { colors } = useTheme()
  const fs = formStyles(colors)
  return (
    <textarea
      ref={ref}
      {...rest}
      className={className ? `niq-input ${className}` : 'niq-input'}
      style={{ ...(variant === 'card' ? { ...fs.textarea, background: colors.bgLight } : fs.textarea), ...style }}
    />
  )
})

export interface SelectInputProps {
  value: string
  options: Array<string | { value: string; label: ReactNode; disabled?: boolean }>
  onChange: (v: string) => void
  placeholder?: string
  variant?: FieldVariant
  disabled?: boolean
  title?: string
  style?: CSSProperties
  // Long option lists (models, providers) get a filter box and a taller panel.
  searchable?: boolean
  searchPlaceholder?: string
  maxHeight?: number
}

// SelectInput is a form-sized dropdown: the shared Dropdown wearing the same box
// as TextInput, so a form row of inputs and selects lines up and every list in
// the app opens the same panel with the same row hover.
export function SelectInput({ value, options, onChange, placeholder, variant = 'page', disabled, title, style, searchable, searchPlaceholder, maxHeight }: SelectInputProps) {
  const { colors } = useTheme()
  const fs = formStyles(colors)
  return (
    <Dropdown
      size="field"
      options={options}
      value={value}
      onChange={onChange}
      placeholder={placeholder}
      disabled={disabled}
      title={title}
      style={{ ...(variant === 'card' ? fs.inputOnCard : fs.input), ...style }}
      searchable={searchable}
      searchPlaceholder={searchPlaceholder}
      maxHeight={maxHeight}
    />
  )
}

// The two outline buttons every dialog footer ends with: the accent "commit"
// action and the neutral "cancel/close" one.
/** A control that sits BESIDE a form field: the same box as an input (border,
 *  padding, line box), square corners, so an input + buttons row reads as one
 *  line at a consistent height. */
export function controlButtonStyles(colors: Palette): { base: CSSProperties; accent: CSSProperties } {
  const box: CSSProperties = {
    boxSizing: 'border-box',
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    height: CONTROL_H,
    padding: '0 14px',
    fontSize: fontSizes.md,
    lineHeight: 1.4,
    border: '1px solid ' + colors.border,
    borderRadius: 4,
    whiteSpace: 'nowrap',
    userSelect: 'none',
    cursor: 'pointer',
  }
  return {
    // A secondary action: transparent with the field's own border. The fill is
    // a variable so the shared .btn-hover band can paint over it: a plain
    // 'transparent' inline background would override the hover rule, and no
    // background at all lets a native <button> show the platform's own face
    // (a light plate in dark mode).
    base: { ...box, background: 'var(--btn-bg, transparent)', color: colors.textDim },
    // The row's primary action.
    accent: { ...box, background: colors.accent, border: '1px solid ' + colors.accent, color: colors.onAccent },
  }
}

export function buttonStyles(colors: Palette): { accent: CSSProperties; ghost: CSSProperties; danger: CSSProperties } {
  // Same box as controlButtonStyles: a dialog footer's buttons line up with the
  // fields above them instead of sitting a few pixels shorter.
  const box: CSSProperties = {
    boxSizing: 'border-box',
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    height: CONTROL_H,
    padding: '0 16px',
    borderRadius: 4,
    fontSize: fontSizes.md,
    lineHeight: 1.4,
    whiteSpace: 'nowrap',
    cursor: 'pointer',
    userSelect: 'none',
  }
  return {
    accent: { ...box, background: 'var(--btn-bg, transparent)', border: '1px solid ' + colors.accent, color: colors.accent },
    ghost: { ...box, background: 'var(--btn-bg, transparent)', border: '1px solid ' + colors.border, color: colors.textDim },
    // A destructive action: same box, the failure tone instead of a neutral frame.
    danger: { ...box, background: 'var(--btn-bg, transparent)', border: '1px solid ' + colors.toolFailed, color: colors.toolFailed },
  }
}
