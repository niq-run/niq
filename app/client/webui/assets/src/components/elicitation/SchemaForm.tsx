import type { CSSProperties } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { Field, SelectInput, TextArea, TextInput } from '../ui/Form'

export interface FormFieldSchema {
  name: string
  schema: Record<string, any>
  required: boolean
}

// fieldsFromSchema flattens an object JSON Schema into its ordered fields.
// Unknown / non-object schemas yield an empty list (the caller shows its own
// "no fields" note instead of inventing controls).
export function fieldsFromSchema(schema: Record<string, any> | undefined): FormFieldSchema[] {
  if (!schema || typeof schema !== 'object') return []
  const props = schema.properties
  if (!props || typeof props !== 'object') return []
  const required = new Set<string>(
    Array.isArray(schema.required) ? schema.required.filter((x: unknown): x is string => typeof x === 'string') : [],
  )
  return Object.entries(props).map(([name, raw]) => ({
    name,
    schema: raw && typeof raw === 'object' && !Array.isArray(raw) ? raw as Record<string, any> : { type: 'string' },
    required: required.has(name),
  }))
}

export function schemaType(schema: Record<string, any>): string {
  const t = schema.type
  if (Array.isArray(t)) {
    const first = t.find((x) => x !== 'null')
    return typeof first === 'string' ? first : 'string'
  }
  if (typeof t === 'string') return t
  if (Array.isArray(schema.enum)) return 'string'
  if (schema.properties) return 'object'
  return 'string'
}

export function isSecretField(schema: Record<string, any>): boolean {
  return schema['x-niq-widget'] === 'secret'
}

// initialValues returns the editable control state for one schema. Arrays and
// objects are edited as text and converted back on submit.
export function initialFormValues(fields: FormFieldSchema[]): Record<string, any> {
  const out: Record<string, any> = {}
  for (const f of fields) {
    const { name, schema } = f
    if (isSecretField(schema)) continue
    const type = schemaType(schema)
    const def = schema.default
    if (type === 'boolean') {
      out[name] = def === true
    } else if (type === 'array') {
      out[name] = Array.isArray(def) ? def.join(', ') : ''
    } else if (type === 'object') {
      out[name] = def !== undefined ? JSON.stringify(def, null, 2) : ''
    } else {
      out[name] = def !== undefined && def !== null ? String(def) : ''
    }
  }
  return out
}

export interface SchemaFieldsProps {
  fields: FormFieldSchema[]
  values: Record<string, any>
  secrets: Record<string, string>
  onChange: (name: string, value: any) => void
  onSecretChange: (name: string, value: string) => void
  disabled?: boolean
}

// SchemaFields renders controls for an elicitation's requested_schema.
// Secret fields are marked in the schema (x-niq-widget=secret) and their raw
// values stay in `secrets`, never in the ordinary form content.
export default function SchemaFields({ fields, values, secrets, onChange, onSecretChange, disabled }: SchemaFieldsProps) {
  const { colors } = useTheme()
  const { t } = useI18n()

  if (fields.length === 0) {
    return <div style={{ color: colors.textDim, fontSize: fontSizes.sm }}>{t('elicitations.noFields')}</div>
  }

  const labelOf = (f: FormFieldSchema) => {
    const title = typeof f.schema.title === 'string' && f.schema.title ? f.schema.title : f.name
    return (
      <span>
        {title}
        {f.required && <span style={{ color: colors.accent }}> *</span>}
      </span>
    )
  }
  const hintOf = (f: FormFieldSchema): string | undefined => {
    const bits: string[] = []
    if (typeof f.schema.description === 'string' && f.schema.description) bits.push(f.schema.description)
    if (isSecretField(f.schema)) {
      const store = typeof f.schema['x-niq-secret-store'] === 'string' ? f.schema['x-niq-secret-store'] : f.name
      bits.push(t('elicitations.secretStore', { name: store }))
    }
    return bits.length ? bits.join(' · ') : undefined
  }

  const inputFor = (f: FormFieldSchema) => {
    const { name, schema } = f
    const type = schemaType(schema)
    const common = {
      id: 'elicit-' + name,
      disabled,
      placeholder: typeof schema.placeholder === 'string' ? schema.placeholder : undefined,
    }
    if (isSecretField(schema)) {
      return (
        <TextInput
          {...common}
          type="password"
          autoComplete="off"
          value={secrets[name] ?? ''}
          placeholder={t('elicitations.secretPlaceholder')}
          onChange={(e) => onSecretChange(name, e.target.value)}
        />
      )
    }
    if (type === 'boolean') {
      return (
        <label style={{ display: 'inline-flex', alignItems: 'center', gap: 8, minHeight: 34, color: colors.text, fontSize: fontSizes.md }}>
          <input
            id={common.id}
            type="checkbox"
            disabled={disabled}
            checked={!!values[name]}
            onChange={(e) => onChange(name, e.target.checked)}
          />
          <span>{typeof schema.title === 'string' && schema.title ? schema.title : name}</span>
        </label>
      )
    }
    if (Array.isArray(schema.enum) && type !== 'array') {
      const options = schema.enum.map((v: any) => String(v))
      return (
        <SelectInput
          value={values[name] ?? ''}
          options={options}
          onChange={(v) => onChange(name, v)}
          placeholder={t('elicitations.selectPlaceholder')}
          disabled={disabled}
        />
      )
    }
    if (type === 'array') {
      const itemType = typeof schema.items?.type === 'string' ? schema.items.type : 'string'
      return (
        <TextInput
          {...common}
          value={values[name] ?? ''}
          placeholder={itemType === 'number' || itemType === 'integer' ? '1, 2, 3' : 'a, b, c'}
          onChange={(e) => onChange(name, e.target.value)}
        />
      )
    }
    if (type === 'object') {
      return (
        <TextArea
          id={common.id}
          disabled={disabled}
          value={values[name] ?? ''}
          rows={4}
          placeholder={'{\n  "key": "value"\n}'}
          onChange={(e) => onChange(name, e.target.value)}
        />
      )
    }
    if (type === 'number' || type === 'integer') {
      return (
        <TextInput
          {...common}
          type="number"
          value={values[name] ?? ''}
          onChange={(e) => onChange(name, e.target.value)}
        />
      )
    }
    const format = typeof schema.format === 'string' ? schema.format : ''
    const inputType = format === 'email' ? 'email' : format === 'uri' ? 'url' : format === 'date' ? 'date' : format === 'date-time' ? 'datetime-local' : 'text'
    return (
      <TextInput
        {...common}
        type={inputType}
        value={values[name] ?? ''}
        onChange={(e) => onChange(name, e.target.value)}
      />
    )
  }

  const selectStyle: CSSProperties = { marginBottom: 12 }
  return (
    <div>
      {fields.map((f) => {
        const type = schemaType(f.schema)
        if (type === 'boolean' && !isSecretField(f.schema)) {
          return (
            <div key={f.name} style={selectStyle}>
              {inputFor(f)}
              {typeof f.schema.description === 'string' && f.schema.description && (
                <div style={{ fontSize: fontSizes.sm, color: colors.textDim, marginTop: 2 }}>{f.schema.description}</div>
              )}
            </div>
          )
        }
        return (
          <Field key={f.name} label={labelOf(f)} hint={hintOf(f)} htmlFor={'elicit-' + f.name} style={selectStyle}>
            {inputFor(f)}
          </Field>
        )
      })}
    </div>
  )
}

// buildFormContent validates the current state against the schema and returns
// the non-secret content plus the raw secret values for the direct-write path.
// Required/type failures throw an Error carrying a localized message.
export function buildFormContent(
  fields: FormFieldSchema[],
  values: Record<string, any>,
  secrets: Record<string, string>,
  t: (key: any, vars?: Record<string, string | number>) => string,
): { content: Record<string, any>; secretValues: Record<string, string> } {
  const content: Record<string, any> = {}
  const secretValues: Record<string, string> = {}
  for (const f of fields) {
    const { name, schema, required } = f
    const label = typeof schema.title === 'string' && schema.title ? schema.title : name
    if (isSecretField(schema)) {
      const raw = (secrets[name] ?? '').trim()
      if (!raw) {
        if (required) throw new Error(t('elicitations.formError.required', { field: label }))
        continue
      }
      secretValues[name] = raw
      continue
    }
    if (schemaType(schema) === 'boolean') {
      content[name] = !!values[name]
      continue
    }
    const raw = values[name]
    const text = typeof raw === 'string' ? raw.trim() : raw == null ? '' : String(raw)
    if (text === '') {
      if (required) throw new Error(t('elicitations.formError.required', { field: label }))
      continue
    }
    if (schemaType(schema) === 'number' || schemaType(schema) === 'integer') {
      const n = Number(text)
      if (!Number.isFinite(n) || (schemaType(schema) === 'integer' && !Number.isInteger(n))) {
        throw new Error(t('elicitations.formError.number', { field: label }))
      }
      content[name] = n
    } else if (schemaType(schema) === 'array') {
      const parts = text.split(',').map((s) => s.trim()).filter(Boolean)
      const itemType = typeof schema.items?.type === 'string' ? schema.items.type : 'string'
      if (itemType === 'number' || itemType === 'integer') {
        content[name] = parts.map(Number)
      } else if (itemType === 'boolean') {
        content[name] = parts.map((s) => s.toLowerCase() === 'true')
      } else {
        content[name] = parts
      }
    } else if (schemaType(schema) === 'object') {
      try {
        const parsed = JSON.parse(text)
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('not object')
        content[name] = parsed
      } catch {
        throw new Error(t('elicitations.formError.json', { field: label }))
      }
    } else {
      content[name] = text
    }
  }
  return { content, secretValues }
}
