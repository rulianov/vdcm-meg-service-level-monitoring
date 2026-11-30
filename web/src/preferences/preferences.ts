import type { TimeZoneMode } from '@/lib/format'

export const DENSITIES = ['compact', 'comfortable', 'wall'] as const
export type Density = (typeof DENSITIES)[number]
export const THEMES = ['dark', 'light'] as const
export type Theme = (typeof THEMES)[number]
/** How the Path tab draws a service: the flow of functional blocks (default) or the rows of the device cards. */
export const PATH_VIEWS = ['flow', 'table'] as const
export type PathView = (typeof PATH_VIEWS)[number]

export interface Preferences {
  theme: Theme
  density: Density
  timeZone: TimeZoneMode
  railCollapsed: boolean
  pathView: PathView
}

export const DEFAULT_PREFERENCES: Preferences = {
  theme: 'dark',
  density: 'compact',
  timeZone: 'local',
  railCollapsed: false,
  pathView: 'flow',
}

/** Table row height in px per density (§3.4). Must match --row-h in tokens.css. */
export const ROW_HEIGHT_PX: Record<Density, number> = { compact: 28, comfortable: 36, wall: 48 }

const KEY_PREFIX = 'vdcm.preferences.v1.'

/** Preferences are stored per user; before sign-in the scope is "anonymous". */
export function storageKey(scope: string): string {
  return KEY_PREFIX + scope
}

function isOneOf<T extends string>(list: readonly T[], value: unknown): value is T {
  return typeof value === 'string' && (list as readonly string[]).includes(value)
}

/** Read stored preferences; invalid or unavailable storage yields defaults. */
export function loadPreferences(scope: string): Preferences {
  try {
    const raw = localStorage.getItem(storageKey(scope))
    if (raw === null) return DEFAULT_PREFERENCES
    const parsed: unknown = JSON.parse(raw)
    if (typeof parsed !== 'object' || parsed === null) return DEFAULT_PREFERENCES
    const p = parsed as Record<string, unknown>
    return {
      theme: isOneOf(THEMES, p.theme) ? p.theme : DEFAULT_PREFERENCES.theme,
      density: isOneOf(DENSITIES, p.density) ? p.density : DEFAULT_PREFERENCES.density,
      timeZone: p.timeZone === 'utc' || p.timeZone === 'local' ? p.timeZone : DEFAULT_PREFERENCES.timeZone,
      railCollapsed: typeof p.railCollapsed === 'boolean' ? p.railCollapsed : DEFAULT_PREFERENCES.railCollapsed,
      pathView: isOneOf(PATH_VIEWS, p.pathView) ? p.pathView : DEFAULT_PREFERENCES.pathView,
    }
  } catch {
    return DEFAULT_PREFERENCES
  }
}

/** Persist preferences; failures (private mode, quota) are ignored. */
export function savePreferences(scope: string, prefs: Preferences): void {
  try {
    localStorage.setItem(storageKey(scope), JSON.stringify(prefs))
  } catch {
    /* storage unavailable: preferences stay in memory for this session */
  }
}
