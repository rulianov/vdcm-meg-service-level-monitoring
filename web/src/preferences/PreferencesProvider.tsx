import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { loadPreferences, savePreferences, type Preferences } from './preferences'

interface PreferencesContextValue {
  preferences: Preferences
  update: (patch: Partial<Preferences>) => void
}

const PreferencesContext = createContext<PreferencesContextValue | null>(null)

interface ProviderProps {
  /** Storage scope, normally the signed-in username. */
  scope: string
  /** Apply data-theme / data-density to <html>. Off for isolated tests. */
  applyToDocument?: boolean
  children: ReactNode
}

export function PreferencesProvider({ scope, applyToDocument = true, children }: ProviderProps) {
  const [state, setState] = useState(() => ({ scope, preferences: loadPreferences(scope) }))

  // Switching user (login/logout) loads that user's preferences.
  let current = state
  if (state.scope !== scope) {
    current = { scope, preferences: loadPreferences(scope) }
    setState(current)
  }
  const { preferences } = current

  useEffect(() => {
    if (!applyToDocument) return
    document.documentElement.dataset.theme = preferences.theme
    document.documentElement.dataset.density = preferences.density
  }, [applyToDocument, preferences.theme, preferences.density])

  useEffect(() => {
    savePreferences(current.scope, preferences)
  }, [current.scope, preferences])

  const update = useCallback((patch: Partial<Preferences>) => {
    setState((s) => ({ scope: s.scope, preferences: { ...s.preferences, ...patch } }))
  }, [])

  const value = useMemo(() => ({ preferences, update }), [preferences, update])
  return <PreferencesContext value={value}>{children}</PreferencesContext>
}

export function usePreferences(): PreferencesContextValue {
  const ctx = useContext(PreferencesContext)
  if (!ctx) throw new Error('usePreferences must be used inside <PreferencesProvider>')
  return ctx
}
