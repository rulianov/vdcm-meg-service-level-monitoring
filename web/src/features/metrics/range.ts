import { METRICS_MAX_RANGE_S, type MetricsRange } from '@/api/metrics'
import type { TimeZoneMode } from '@/lib/format'

/** Range presets of the selector (UI_DESIGN §4.5 "History"): they end now and refresh. */
export const RANGE_PRESETS = [
  { id: '15m', label: '15 m', seconds: 15 * 60 },
  { id: '1h', label: '1 h', seconds: 3600 },
  { id: '6h', label: '6 h', seconds: 6 * 3600 },
  { id: '24h', label: '24 h', seconds: 24 * 3600 },
  { id: '7d', label: '7 d', seconds: 7 * 24 * 3600 },
] as const

export const DEFAULT_PRESET_ID = '1h'

/** Shortest window the UI asks for (a drag-zoom narrower than this is ignored). */
export const MIN_RANGE_S = 60

export function presetRange(id: string): MetricsRange {
  const preset = RANGE_PRESETS.find((p) => p.id === id) ?? RANGE_PRESETS[1]
  return { kind: 'preset', id: preset.id, seconds: preset.seconds }
}

export const DEFAULT_RANGE: MetricsRange = presetRange(DEFAULT_PRESET_ID)

const pad = (n: number) => String(n).padStart(2, '0')

/** Value of a `datetime-local` input for a time, in the zone the charts use. */
export function toInputValue(unixSeconds: number, zone: TimeZoneMode): string {
  const d = new Date(unixSeconds * 1000)
  if (zone === 'utc') return d.toISOString().slice(0, 16)
  return `${String(d.getFullYear())}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

/** Unix seconds for the value of a `datetime-local` input read in the zone the charts use; NaN if it is not a date. */
export function fromInputValue(value: string, zone: TimeZoneMode): number {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(value)) return NaN
  const ms = new Date(zone === 'utc' ? `${value}:00Z` : `${value}:00`).getTime()
  return Math.floor(ms / 1000)
}

export type RangeCheck = { ok: true; range: MetricsRange } | { ok: false; message: string }

/** Checks a custom window against the backend limits (internal/metrics: from before to, at most 31 days). */
export function checkCustomRange(from: number, to: number): RangeCheck {
  if (!Number.isFinite(from) || !Number.isFinite(to)) return { ok: false, message: 'Enter both a start and an end time.' }
  if (to <= from) return { ok: false, message: 'The start must be before the end.' }
  if (to - from < MIN_RANGE_S) return { ok: false, message: 'The range must be at least 1 minute.' }
  if (to - from > METRICS_MAX_RANGE_S) return { ok: false, message: 'The range can be at most 31 days.' }
  return { ok: true, range: { kind: 'custom', from, to } }
}

/** A drag-zoom selection as a range, or null when it is too narrow to be meant. */
export function zoomRange(from: number, to: number): MetricsRange | null {
  const f = Math.floor(from)
  const t = Math.ceil(to)
  const check = checkCustomRange(f, t)
  return check.ok ? check.range : null
}
