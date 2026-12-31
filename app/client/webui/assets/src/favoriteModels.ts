// Favorite models, remembered across all projects on this origin.
//
// Unlike the project-scoped view preferences, this deliberately uses the bare
// localStorage key so switching projects keeps the same curated model list.
// Entries are keyed by "provider::model"; a provider's list changes between
// projects and unknown IDs are simply ignored by the picker.
import { useCallback, useEffect, useState } from 'react'

const FAVORITE_MODELS_KEY = 'niq.favorite-models'
const FAVORITE_MODELS_EVENT = 'niq:favorite-models'

export function favoriteModelKey(provider: string, model: string): string {
  return provider + '::' + model
}

export function getFavoriteModels(): string[] {
  try {
    const raw = globalThis.localStorage?.getItem(FAVORITE_MODELS_KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : []
  } catch {
    return []
  }
}

export function isFavoriteModel(provider: string, model: string): boolean {
  return getFavoriteModels().includes(favoriteModelKey(provider, model))
}

export function toggleFavoriteModel(provider: string, model: string): boolean {
  const key = favoriteModelKey(provider, model)
  const cur = getFavoriteModels()
  const nextFavorite = !cur.includes(key)
  const next = nextFavorite ? [...cur, key] : cur.filter((x) => x !== key)
  try {
    globalThis.localStorage?.setItem(FAVORITE_MODELS_KEY, JSON.stringify(next))
  } catch { /* storage unavailable: still update subscribers in memory */ }
  if (typeof window !== 'undefined') window.dispatchEvent(new Event(FAVORITE_MODELS_EVENT))
  return nextFavorite
}

export function useFavoriteModels() {
  const [favorites, setFavorites] = useState<string[]>(getFavoriteModels)
  useEffect(() => {
    const sync = () => setFavorites(getFavoriteModels())
    window.addEventListener(FAVORITE_MODELS_EVENT, sync)
    window.addEventListener('storage', sync)
    return () => {
      window.removeEventListener(FAVORITE_MODELS_EVENT, sync)
      window.removeEventListener('storage', sync)
    }
  }, [])
  const isFavorite = useCallback((provider: string, model: string) => (
    favorites.includes(favoriteModelKey(provider, model))
  ), [favorites])
  const toggle = useCallback((provider: string, model: string) => {
    return toggleFavoriteModel(provider, model)
  }, [])
  return { favorites, isFavorite, toggle }
}
