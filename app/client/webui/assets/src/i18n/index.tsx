import { createContext, useContext, useCallback, useEffect, useState, type ReactNode } from 'react'
import { en } from './en'
import { zh } from './zh'
import { getProjectStorage, setProjectStorage, useProjectScope } from '../services/projectStorage'

export type StringKey = keyof typeof en
export type Lang = 'en' | 'zh'

const STORAGE_KEY = 'niq-lang'

type Vars = Record<string, string | number>

interface I18nCtx {
  lang: Lang
  setLang: (l: Lang) => void
  t: (key: StringKey, vars?: Vars) => string
}

const Ctx = createContext<I18nCtx | null>(null)

function readInitialLang(project?: string): Lang {
  const v = getProjectStorage(STORAGE_KEY, project)
  if (v === 'zh' || v === 'en') return v
  // No explicit choice yet: follow the system language (Chinese → zh,
  // everything else → en).
  const sys = globalThis.navigator?.language
  return sys?.toLowerCase().startsWith('zh') ? 'zh' : 'en'
}

function interpolate(s: string, vars?: Vars): string {
  if (!vars) return s
  // Accept both spellings: most templates write {name}, a few older ones wrote
  // {{name}}, and a double-brace one used to render with its braces left in.
  return s.replace(/\{\{?(\w+)\}?\}/g, (m, k) => (k in vars ? String(vars[k]) : m))
}

export function LanguageProvider({ children }: { children: ReactNode }) {
  const projectScope = useProjectScope()
  const [lang, setLangState] = useState<Lang>(() => readInitialLang(projectScope))

  // Each project has its own language preference; reload when the SPA switches
  // projects.
  useEffect(() => {
    setLangState(readInitialLang(projectScope))
  }, [projectScope])

  useEffect(() => {
    document.documentElement.lang = lang
  }, [lang])

  // setLang is memoized so its identity is stable across renders (consumers
  // may use it in dependency arrays); it persists the choice to localStorage
  // under the current project's key.
  const setLang = useCallback((l: Lang) => {
    setLangState(l)
    setProjectStorage(STORAGE_KEY, l, projectScope)
  }, [projectScope])

  // t is memoized so its identity is stable across renders; consumers may use
  // it in useMemo/useEffect dependency arrays without recomputing every render.
  const t = useCallback((key: StringKey, vars?: Vars): string => {
    // Missing key falls back to English; never show the raw key name.
    const s = (lang === 'zh' ? zh : en)[key] ?? en[key]
    return interpolate(s, vars)
  }, [lang])

  return <Ctx.Provider value={{ lang, setLang, t }}>{children}</Ctx.Provider>
}

export function useI18n(): I18nCtx {
  const ctx = useContext(Ctx)
  if (!ctx) throw new Error('useI18n must be used within LanguageProvider')
  return ctx
}
