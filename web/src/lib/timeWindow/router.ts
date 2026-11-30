import { formatWindow, isDateOnly, parseInstant, parseWindow } from './spec'
import { loadMirroredWindow } from './storage'

/*
 * What the router needs: the validation of the window keys (every authenticated route), the one-time restore from the
 * session mirror, and a guard for pages that still read `from` / `to` in their own way.
 */

export interface WindowSearch {
  from?: string
  to?: string
}

/**
 * Keeps `from` and `to` when they form a usable window and drops them otherwise. Values are passed through as typed (a date
 * stays a date), because Reports still reads its own dates from them.
 */
export function validateWindowSearch(search: Record<string, unknown>): WindowSearch {
  const spec = parseWindow({ from: search.from, to: search.to })
  if (spec === undefined) return { from: undefined, to: undefined }
  const to = typeof search.to === 'string' && search.to !== '' && search.to.trim() !== 'now' ? search.to.trim() : undefined
  return { from: (search.from as string).trim(), to }
}

export function hasWindowKeys(search: Record<string, unknown>): boolean {
  return parseWindow({ from: search.from, to: search.to }) !== undefined
}

/**
 * Restore on the first page load of a tab: the search to redirect to (the same page with the mirrored window), or undefined
 * when the URL has a window already or nothing is mirrored. Navigation inside the app never restores: Back to an address
 * without a window must stay without one.
 */
export function createWindowRestorer() {
  let done = false
  return (user: string, search: Record<string, unknown>): Record<string, unknown> | undefined => {
    if (done) return undefined
    done = true
    if (hasWindowKeys(search)) return undefined
    const mirrored = loadMirroredWindow(user)
    if (mirrored === undefined) return undefined
    const { from, to } = formatWindow(mirrored)
    return { ...search, from, to }
  }
}

/**
 * Pages that read `from` / `to` themselves (Alarms: RFC 3339 instants; Reports: dates) get the window only in the form they
 * understand, so that `now-6h` never reaches an API call before the page has adopted the shared window. Pass the test for
 * values the page can read; the others are removed from what the page sees (the URL keeps them).
 */
export function withoutUnreadableWindow<T extends { from?: string; to?: string }>(search: T, readable: (value: string) => boolean): T {
  const ok = (v: string | undefined) => v === undefined || readable(v)
  if (ok(search.from) && ok(search.to)) return search
  return { ...search, from: undefined, to: undefined }
}

/** An instant or a date: what the Alarms page reads. */
export const isAbsoluteValue = (value: string): boolean => parseInstant(value.trim()) !== undefined
export const isDateValue = isDateOnly

/**
 * The search of a page that does not read the window by itself, without `from` and `to`. The window is still in the URL and
 * kept by the router; the page asks `useTimeWindow()` if it needs it. `tags` (the device-tag filter, lib/deviceTags) is the
 * shell's too, so it is left out as well.
 */
// eslint-disable-next-line @typescript-eslint/no-unnecessary-type-parameters -- the caller names the page's own search type
export function omitWindow<T extends object>(search: object): T {
  return Object.fromEntries(Object.entries(search).filter(([key]) => key !== 'from' && key !== 'to' && key !== 'tags')) as T
}
