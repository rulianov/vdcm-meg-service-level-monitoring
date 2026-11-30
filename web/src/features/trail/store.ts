import { ROUTE_MIN_ROLE } from '@/app/nav'
import { hasRole, type Role } from '@/domain/roles'
import { matchPlace, placeKey, type PlaceRoute } from './routes'

/*
 * The trail as plain data and pure functions: what an entry is, how a visit changes the list, what is allowed into storage.
 * The list is oldest first. A place that is already in it is updated where it stands; a new place goes last and pushes the
 * oldest out. Nothing here reads a browser API, except that URLs are parsed with the URL class.
 */

/** How many places the trail keeps. */
export const TRAIL_LIMIT = 5
/** The most a stored address, or one value in it, may take. */
export const MAX_URL_LENGTH = 2048

export interface TrailEntry {
  /** placeKey: path plus tab. Recomputed from `url` when read from storage, never trusted. */
  id: string
  /** Path, the whole search and the hash, exactly as the router wrote them; always a path of this app. */
  url: string
  title: string
  /** The filters behind the title, one per line, for the tooltip. */
  summary: string
  /** When the place was last visited (ms). */
  at: number
}

const ORIGIN = 'http://trail.invalid'
/** A key that carries a credential or an OAuth grant. `state` is also a filter of Alarms and Services, so it goes only next to `code`. */
const SECRET_KEY = /token|password|passwd|secret|api[-_]?key|authorization|^code$/i
const SECRET_HASH = /(token|password|passwd|secret|code|state)=/i

export interface ParsedUrl {
  /** The address to store: secrets stripped, same-origin path form. */
  url: string
  pathname: string
  search: Record<string, unknown>
  route: PlaceRoute
}

function decodePart(part: string): string {
  try {
    return decodeURIComponent(part.replace(/\+/g, ' '))
  } catch {
    return part
  }
}

/**
 * The address as the trail may keep it, or undefined when it must not be kept: not a path of this app (anything but one
 * leading slash, a scheme, a host, a backslash), not a route the trail knows, or too long. Keys that can hold a secret
 * (`token`, `password`, `code`, ...) and values over 2 KB are removed; the other keys stay exactly as written.
 */
export function sanitizeUrl(raw: unknown): ParsedUrl | undefined {
  if (typeof raw !== 'string' || raw.length > 16 * MAX_URL_LENGTH) return undefined
  if (!raw.startsWith('/') || raw.startsWith('//') || raw.includes('\\')) return undefined
  // eslint-disable-next-line no-control-regex -- a control character in an address is never legitimate
  if (/[\u0000-\u001f\u007f]/.test(raw)) return undefined
  let parsed: URL
  try {
    parsed = new URL(raw, ORIGIN)
  } catch {
    return undefined
  }
  if (parsed.origin !== ORIGIN) return undefined
  const route = matchPlace(parsed.pathname)
  if (!route) return undefined

  const pairs = parsed.search === '' ? [] : parsed.search.slice(1).split('&').filter((p) => p !== '')
  const keyOf = (pair: string) => decodePart(pair.split('=', 1)[0] ?? '')
  const hasCode = pairs.some((p) => keyOf(p).toLowerCase() === 'code')
  const kept = pairs.filter((pair) => {
    const key = keyOf(pair)
    if (SECRET_KEY.test(key) || (hasCode && key.toLowerCase() === 'state')) return false
    return pair.length - key.length <= MAX_URL_LENGTH
  })
  const hash = SECRET_HASH.test(decodePart(parsed.hash)) ? '' : parsed.hash
  const url = `${parsed.pathname}${kept.length > 0 ? `?${kept.join('&')}` : ''}${hash}`
  if (url.length > MAX_URL_LENGTH) return undefined

  const search: Record<string, unknown> = {}
  for (const pair of kept) {
    const [k = '', ...rest] = pair.split('=')
    const key = decodePart(k)
    const value = decodePart(rest.join('='))
    const previous = search[key]
    search[key] = previous === undefined ? value : Array.isArray(previous) ? [...(previous as string[]), value] : [previous, value]
  }
  return { url, pathname: parsed.pathname, search, route }
}

const clip = (value: unknown, max: number): string => (typeof value === 'string' ? value.slice(0, max) : '')

/** Reads what storage held, keeping only entries that are still places this role may open. Never throws. */
export function parseEntries(raw: unknown, role: Role, limit = TRAIL_LIMIT): readonly TrailEntry[] {
  const source = typeof raw === 'object' && raw !== null ? (raw as { entries?: unknown }).entries : undefined
  if (!Array.isArray(source)) return []
  let entries: readonly TrailEntry[] = []
  for (const item of source as unknown[]) {
    if (typeof item !== 'object' || item === null) continue
    const candidate = item as Record<string, unknown>
    const parsed = sanitizeUrl(candidate.url)
    if (!parsed || !hasRole(role, ROUTE_MIN_ROLE[parsed.route.nav])) continue
    const title = clip(candidate.title, 200).trim()
    entries = upsert(
      entries,
      {
        id: placeKey(parsed.pathname, parsed.search),
        url: parsed.url,
        title: title === '' ? parsed.pathname : title,
        summary: clip(candidate.summary, 600),
        at: typeof candidate.at === 'number' && Number.isFinite(candidate.at) ? candidate.at : 0,
      },
      limit,
    )
  }
  return entries
}

export function sameEntry(a: TrailEntry, b: TrailEntry): boolean {
  return a.id === b.id && a.url === b.url && a.title === b.title && a.summary === b.summary
}

export function sameEntries(a: readonly TrailEntry[], b: readonly TrailEntry[]): boolean {
  return a.length === b.length && a.every((entry, i) => sameEntry(entry, b[i] as TrailEntry))
}

/**
 * A visit. A place already in the trail is replaced where it stands (its saved filters are refreshed, nothing moves); when
 * nothing about it changed the same array comes back. A new place goes last and the oldest leave when there are too many,
 * unless `add` is false: then an unknown place is left out (a refresh of a title must not bring back an evicted place).
 */
export function upsert(entries: readonly TrailEntry[], entry: TrailEntry, limit = TRAIL_LIMIT, add = true): readonly TrailEntry[] {
  const index = entries.findIndex((e) => e.id === entry.id)
  if (index >= 0) {
    if (sameEntry(entries[index] as TrailEntry, entry)) return entries
    return entries.map((e, i) => (i === index ? entry : e))
  }
  if (!add) return entries
  const next = [...entries, entry]
  return next.length > limit ? next.slice(next.length - limit) : next
}

export function removeEntry(entries: readonly TrailEntry[], id: string): readonly TrailEntry[] {
  return entries.some((e) => e.id === id) ? entries.filter((e) => e.id !== id) : entries
}

/**
 * The entry before (-1) or after (+1) the current place in the strip, or undefined at its end. When the current place is
 * not in the trail (not recorded yet, or removed) "previous" is the newest entry and "next" does not exist.
 */
export function neighbour(entries: readonly TrailEntry[], currentId: string | undefined, direction: -1 | 1): TrailEntry | undefined {
  const index = currentId === undefined ? -1 : entries.findIndex((e) => e.id === currentId)
  if (index < 0) return direction === -1 ? entries.at(-1) : undefined
  return entries[index + direction]
}
