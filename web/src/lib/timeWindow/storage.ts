import { formatWindow, parseWindow, specKey, type TimeSpec, type WindowParams } from './spec'

/*
 * A mirror of the window in sessionStorage, per user and per browser tab. The URL stays the source of truth; the mirror
 * only brings the window back when the page is loaded again without one (a typed address, a reload), and keeps the last
 * windows for the picker. A new tab starts clean.
 */

export const RECENT_LIMIT = 8
const KEY_PREFIX = 'vdcm.window.v1.'

export const storageKey = (user: string) => KEY_PREFIX + user

interface Mirror {
  current: WindowParams | null
  recent: WindowParams[]
}

const EMPTY: Mirror = { current: null, recent: [] }

function asParams(value: unknown): WindowParams | null {
  if (typeof value !== 'object' || value === null) return null
  const { from, to } = value as Record<string, unknown>
  const spec = parseWindow({ from, to })
  return spec === undefined ? null : formatWindow(spec)
}

function read(user: string): Mirror {
  try {
    const raw = sessionStorage.getItem(storageKey(user))
    if (raw === null) return EMPTY
    const data = JSON.parse(raw) as { current?: unknown; recent?: unknown }
    const recent = Array.isArray(data.recent) ? data.recent.map(asParams).filter((p): p is WindowParams => p !== null) : []
    return { current: asParams(data.current), recent: recent.slice(0, RECENT_LIMIT) }
  } catch {
    return EMPTY // storage blocked or the value is corrupt: behave as if nothing was stored
  }
}

function write(user: string, mirror: Mirror): void {
  try {
    sessionStorage.setItem(storageKey(user), JSON.stringify(mirror))
  } catch {
    // Private mode or a full quota: the URL still carries the window.
  }
}

/** The window of this tab as it was last seen, or undefined. */
export function loadMirroredWindow(user: string): TimeSpec | undefined {
  const { current } = read(user)
  return current === null ? undefined : parseWindow(current)
}

/** Follows the URL: remembers the window now in it, or that there is none (so that a cleared window does not return). */
export function saveCurrentWindow(user: string, spec: TimeSpec | undefined): void {
  const mirror = read(user)
  write(user, { ...mirror, current: spec === undefined ? null : formatWindow(spec) })
}

/** Newest first, without repeats. */
export function loadRecentWindows(user: string): TimeSpec[] {
  return read(user)
    .recent.map((p) => parseWindow(p))
    .filter((s): s is TimeSpec => s !== undefined)
}

/** Remembers a window the user chose. */
export function rememberWindow(user: string, spec: TimeSpec): void {
  const mirror = read(user)
  const key = specKey(spec)
  const others = mirror.recent.filter((p) => {
    const other = parseWindow(p)
    return other === undefined || specKey(other) !== key
  })
  write(user, { ...mirror, recent: [formatWindow(spec), ...others].slice(0, RECENT_LIMIT) })
}
