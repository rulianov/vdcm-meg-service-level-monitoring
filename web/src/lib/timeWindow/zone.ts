import type { TimeZoneMode } from '@/lib/format'

/*
 * Reading and writing times in the zone of the top-bar toggle. The URL never changes with the toggle; only these
 * conversions do. "Local" is the browser's zone, with its daylight-saving rules.
 */

const pad = (n: number) => String(n).padStart(2, '0')

/** Value of a `datetime-local` input (minutes) for an instant. */
export function toInputValue(ms: number, zone: TimeZoneMode): string {
  const d = new Date(ms)
  if (zone === 'utc') return d.toISOString().slice(0, 16)
  return `${String(d.getFullYear())}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

const INPUT = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/

/**
 * The instant of a `datetime-local` value read in `zone`, or NaN when it is not a time. In the hour that repeats when clocks
 * go back this is the first occurrence (summer time); a time that does not exist when clocks go forward moves to the
 * next valid minute (the engine's rule), which `inputNote` reports.
 */
export function fromInputValue(value: string, zone: TimeZoneMode): number {
  const m = INPUT.exec(value)
  if (!m) return NaN
  const [y, mo, d, h, mi] = m.slice(1).map(Number) as [number, number, number, number, number]
  if (zone === 'utc') {
    const ms = Date.UTC(y, mo - 1, d, h, mi)
    return new Date(ms).toISOString().slice(0, 16) === value ? ms : NaN
  }
  const date = new Date(y, mo - 1, d, h, mi)
  // A date that wrapped (30 February) or an hour above 23 does not round-trip to a different calendar day.
  return date.getFullYear() === y && date.getMonth() === mo - 1 && date.getDate() === d ? date.getTime() : NaN
}

export type InputNote = 'ambiguous' | 'skipped' | null

/** What a daylight-saving change does to a local time typed by the user. UTC has no such cases. */
export function inputNote(value: string, zone: TimeZoneMode): InputNote {
  if (zone === 'utc') return null
  const ms = fromInputValue(value, zone)
  if (Number.isNaN(ms)) return null
  if (toInputValue(ms, 'local') !== value) return 'skipped'
  for (const shift of [3_600_000, 1_800_000]) if (toInputValue(ms + shift, 'local') === value) return 'ambiguous'
  return null
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

interface Parts {
  year: number
  month: number
  day: number
  hour: number
  minute: number
  second: number
}

function partsOf(ms: number, zone: TimeZoneMode): Parts {
  const d = new Date(ms)
  return zone === 'utc'
    ? { year: d.getUTCFullYear(), month: d.getUTCMonth(), day: d.getUTCDate(), hour: d.getUTCHours(), minute: d.getUTCMinutes(), second: d.getUTCSeconds() }
    : { year: d.getFullYear(), month: d.getMonth(), day: d.getDate(), hour: d.getHours(), minute: d.getMinutes(), second: d.getSeconds() }
}

const dayKey = (p: Parts) => p.year * 10_000 + p.month * 100 + p.day

/** `07 Nov 09:00`, with the year when it is not `refMs`'s year and the seconds when they are not zero. */
export function formatInstantShort(ms: number, zone: TimeZoneMode, refMs: number, opts: { date?: boolean } = {}): string {
  const p = partsOf(ms, zone)
  const time = `${pad(p.hour)}:${pad(p.minute)}${p.second === 0 ? '' : `:${pad(p.second)}`}`
  if (opts.date === false) return time
  const year = p.year === partsOf(refMs, zone).year ? '' : ` ${String(p.year)}`
  return `${pad(p.day)} ${MONTHS[p.month] ?? ''}${year} ${time}`
}

/** `07 Nov 09:00–10:00` on one day, `07 Nov 09:00 – 08 Nov 10:00` across days. The zone name is added by the caller. */
export function formatSpanText(fromMs: number, toMs: number, zone: TimeZoneMode, refMs: number): string {
  const a = partsOf(fromMs, zone)
  const b = partsOf(toMs, zone)
  if (dayKey(a) === dayKey(b)) return `${formatInstantShort(fromMs, zone, refMs)}–${formatInstantShort(toMs, zone, refMs, { date: false })}`
  return `${formatInstantShort(fromMs, zone, refMs)} – ${formatInstantShort(toMs, zone, refMs)}`
}

/** The same instant in UTC, as the echo under a local input: `= 08:00 UTC`, with the date when it is another day. */
export function utcEcho(ms: number): string {
  if (Number.isNaN(ms)) return ''
  const p = partsOf(ms, 'utc')
  return `= ${pad(p.day)} ${MONTHS[p.month] ?? ''} ${pad(p.hour)}:${pad(p.minute)} UTC`
}

export const zoneName = (zone: TimeZoneMode) => (zone === 'utc' ? 'UTC' : 'Local')

export type CalendarId = 'today' | 'yesterday' | 'thisMonth' | 'lastMonth'

/** Midnight of the day `offsetDays` from the day of `ms`, in `zone`. */
export function startOfDay(ms: number, zone: TimeZoneMode, offsetDays = 0): number {
  const p = partsOf(ms, zone)
  return zone === 'utc' ? Date.UTC(p.year, p.month, p.day + offsetDays) : new Date(p.year, p.month, p.day + offsetDays).getTime()
}

function startOfMonth(ms: number, zone: TimeZoneMode, offsetMonths = 0): number {
  const p = partsOf(ms, zone)
  return zone === 'utc' ? Date.UTC(p.year, p.month + offsetMonths, 1) : new Date(p.year, p.month + offsetMonths, 1).getTime()
}

/** The span of a calendar preset in the zone of the top bar. The current day or month ends now. */
export function calendarWindow(id: CalendarId, nowMs: number, zone: TimeZoneMode): { fromMs: number; toMs: number } {
  const now = Math.floor(nowMs / 1000) * 1000
  switch (id) {
    case 'today':
      return { fromMs: startOfDay(now, zone), toMs: now }
    case 'yesterday':
      return { fromMs: startOfDay(now, zone, -1), toMs: startOfDay(now, zone) }
    case 'thisMonth':
      return { fromMs: startOfMonth(now, zone), toMs: now }
    case 'lastMonth':
      return { fromMs: startOfMonth(now, zone, -1), toMs: startOfMonth(now, zone) }
  }
}
