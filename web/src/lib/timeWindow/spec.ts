/*
 * The shared time window (docs/UI_DESIGN.md "Global time window"). It lives in the URL as two search parameters on every
 * page, `from` and `to`, so it can be shared, survives reloads and is undone by Back:
 *
 *   from = `now-6h`            a length that ends at `to` (sliding when `to` is now)
 *        | `2026-11-07T09:00:00Z`   an instant (RFC 3339 with Z or an offset), or a date `2026-11-07` (UTC midnight)
 *   to   = absent | `now`     the window ends now: live, it slides and pages poll
 *        | an instant         frozen
 *
 * The URL always holds UTC instants; the time zone chosen in the top bar only changes how they are shown and typed (zone.ts).
 */

export const WINDOW_MIN_SECONDS = 60
/** The longest window any page can show (reports and history ask the server for at most 400 days). */
export const WINDOW_MAX_SECONDS = 400 * 86_400

export type FromSpec = { kind: 'rel'; seconds: number } | { kind: 'abs'; ms: number }
export type ToSpec = { kind: 'now' } | { kind: 'abs'; ms: number }

export interface TimeSpec {
  from: FromSpec
  to: ToSpec
}

/** The two URL parameters of a window. `to` is absent while the window is live. */
export interface WindowParams {
  from: string
  to?: string
}

export interface ResolvedWindow {
  fromMs: number
  toMs: number
}

const UNIT_SECONDS = { s: 1, m: 60, h: 3600, d: 86_400, w: 604_800 } as const
type Unit = keyof typeof UNIT_SECONDS

const RELATIVE = /^now-(\d{1,6})([smhdw])$/
const DATE_ONLY = /^(\d{4})-(\d{2})-(\d{2})$/
const INSTANT = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?(Z|[+-]\d{2}:\d{2})$/

/** Whether a string is a valid window parameter at all (used to drop junk from the URL). */
export function isDateOnly(value: string): boolean {
  return DATE_ONLY.test(value)
}

function parseRelative(value: string): number | undefined {
  const m = RELATIVE.exec(value)
  if (!m) return undefined
  const seconds = Number(m[1]) * UNIT_SECONDS[m[2] as Unit]
  return seconds > 0 && seconds <= WINDOW_MAX_SECONDS ? seconds : undefined
}

/** Milliseconds of a date `YYYY-MM-DD` at UTC midnight, or undefined for a date that does not exist (2026-02-30). */
function parseDateOnly(value: string): number | undefined {
  const m = DATE_ONLY.exec(value)
  if (!m) return undefined
  const ms = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  return new Date(ms).toISOString().slice(0, 10) === value ? ms : undefined
}

/** Milliseconds of an RFC 3339 instant (zone designator required: the URL is UTC), or of a UTC date; undefined otherwise. */
export function parseInstant(value: string): number | undefined {
  const day = parseDateOnly(value)
  if (day !== undefined) return day
  const m = INSTANT.exec(value)
  if (!m) return undefined
  const [, y, mo, d, h, mi, sec, fraction, zone] = m
  if (Number(h) > 23 || Number(mi) > 59 || Number(sec ?? 0) > 59) return undefined
  // Reject wrapped calendar dates (2026-02-30T10:00:00Z would parse as 2 March).
  if (parseDateOnly(`${y}-${mo}-${d}`) === undefined) return undefined
  const whole = Date.parse(`${y}-${mo}-${d}T${h}:${mi}:${sec ?? '00'}${zone}`)
  if (Number.isNaN(whole)) return undefined
  return whole + Number((fraction ?? '').padEnd(3, '0').slice(0, 3))
}

export function formatInstant(ms: number): string {
  const iso = new Date(ms).toISOString()
  return ms % 1000 === 0 ? iso.replace('.000Z', 'Z') : iso
}

export function parseFrom(value: unknown): FromSpec | undefined {
  if (typeof value !== 'string') return undefined
  const text = value.trim()
  const seconds = parseRelative(text)
  if (seconds !== undefined) return { kind: 'rel', seconds }
  const ms = parseInstant(text)
  return ms === undefined ? undefined : { kind: 'abs', ms }
}

/** A date alone as `to` means that whole day (old Reports links name the last day, inclusive): it ends at the next midnight. */
export function parseTo(value: unknown): ToSpec | undefined {
  if (value === undefined || value === null || value === '') return { kind: 'now' }
  if (typeof value !== 'string') return undefined
  const text = value.trim()
  if (text === 'now') return { kind: 'now' }
  const ms = parseInstant(text)
  if (ms === undefined) return undefined
  return { kind: 'abs', ms: isDateOnly(text) ? ms + 86_400_000 : ms }
}

/**
 * The window of a URL's search, or undefined when there is none or it is not usable (junk, `to` before `from`, longer than
 * the maximum). Pages then fall back to their own default.
 */
export function parseWindow(search: { from?: unknown; to?: unknown }, nowMs: number = Date.now()): TimeSpec | undefined {
  const from = parseFrom(search.from)
  const to = parseTo(search.to)
  if (from === undefined || to === undefined) return undefined
  const spec = { from, to }
  // Since an instant, up to now: only a start in the far future is junk.
  if (to.kind === 'now' && from.kind === 'abs') return from.ms < nowMs + 86_400_000 ? spec : undefined
  const { fromMs, toMs } = resolveSpec(spec, nowMs)
  const length = (toMs - fromMs) / 1000
  return length > 0 && length <= WINDOW_MAX_SECONDS ? spec : undefined
}

export function formatRelative(seconds: number): string {
  const unit: Unit =
    seconds % 86_400 === 0 && seconds >= 2 * 86_400 ? 'd' : seconds % 3600 === 0 ? 'h' : seconds % 60 === 0 ? 'm' : 's'
  return `now-${String(seconds / UNIT_SECONDS[unit])}${unit}`
}

/** The URL parameters of a window in their canonical form. A live window has no `to`. */
export function formatWindow(spec: TimeSpec): WindowParams {
  const from = spec.from.kind === 'rel' ? formatRelative(spec.from.seconds) : formatInstant(spec.from.ms)
  return spec.to.kind === 'now' ? { from } : { from, to: formatInstant(spec.to.ms) }
}

/** The window as a string for comparisons and storage. */
export function specKey(spec: TimeSpec): string {
  const p = formatWindow(spec)
  return `${p.from}|${p.to ?? ''}`
}

export function isLive(spec: TimeSpec): boolean {
  return spec.to.kind === 'now'
}

/** Start and end of a window at `nowMs`, in whole seconds. A relative start counts back from the end. */
export function resolveSpec(spec: TimeSpec, nowMs: number): ResolvedWindow {
  const toMs = spec.to.kind === 'now' ? Math.floor(nowMs / 1000) * 1000 : spec.to.ms
  const fromMs = spec.from.kind === 'rel' ? toMs - spec.from.seconds * 1000 : spec.from.ms
  return { fromMs, toMs }
}

export function liveSpec(seconds: number): TimeSpec {
  return { from: { kind: 'rel', seconds: Math.round(seconds) }, to: { kind: 'now' } }
}

export function absoluteSpec(fromMs: number, toMs: number): TimeSpec {
  return { from: { kind: 'abs', ms: Math.round(fromMs / 1000) * 1000 }, to: { kind: 'abs', ms: Math.round(toMs / 1000) * 1000 } }
}

/** From an instant to now: live, but with a fixed start. */
export function sinceSpec(fromMs: number): TimeSpec {
  return { from: { kind: 'abs', ms: Math.round(fromMs / 1000) * 1000 }, to: { kind: 'now' } }
}

export type WindowCheck = { ok: true; spec: TimeSpec } | { ok: false; message: string }

/** Checks a window typed or chosen by the user against the limits every page shares. */
export function checkAbsolute(fromMs: number, toMs: number | 'now', nowMs: number): WindowCheck {
  if (!Number.isFinite(fromMs) || (toMs !== 'now' && !Number.isFinite(toMs))) return { ok: false, message: 'Enter both a start and an end time.' }
  const end = toMs === 'now' ? nowMs : toMs
  if (end <= fromMs) return { ok: false, message: 'The start must be before the end.' }
  const seconds = (end - fromMs) / 1000
  if (seconds < WINDOW_MIN_SECONDS) return { ok: false, message: 'The window must be at least 1 minute.' }
  if (seconds > WINDOW_MAX_SECONDS) return { ok: false, message: `The window can be at most ${String(WINDOW_MAX_SECONDS / 86_400)} days.` }
  return { ok: true, spec: toMs === 'now' ? sinceSpec(fromMs) : absoluteSpec(fromMs, toMs) }
}

/**
 * Window of an old `range=24h` parameter (Alarms, Deliveries): the same length ending now. Pages that still own a `range`
 * rewrite it to this with a history replace.
 */
export function specFromLegacyRange(range: unknown): TimeSpec | undefined {
  if (typeof range !== 'string') return undefined
  const seconds = parseRelative(`now-${range.trim()}`)
  return seconds === undefined ? undefined : liveSpec(seconds)
}

/** `now-6h/now` or `2026-11-07T08:00:00Z/2026-11-07T09:00:00Z`: the text "Copy range" puts on the clipboard. */
export function formatRangeText(spec: TimeSpec): string {
  const p = formatWindow(spec)
  return `${p.from}/${p.to ?? 'now'}`
}

/** Reads what formatRangeText wrote, also with `..`, " to " or an en dash between the two ends; or a lone `now-6h`. */
export function parseRangeText(text: string): TimeSpec | undefined {
  const trimmed = text.trim()
  const parts = trimmed.split(/\s*(?:\/|\.\.|\s+to\s+|\s+–\s+)\s*/)
  if (parts.length > 2 || parts[0] === undefined || parts[0] === '') return undefined
  return parseWindow({ from: parts[0], to: parts[1] })
}
