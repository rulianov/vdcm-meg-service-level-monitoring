import { formatInstant, parseInstant } from './spec'

/*
 * "Jump to this alarm's time" (docs/UI_DESIGN.md "Global time window"): the frozen window that shows an alarm with some
 * context on both sides, for the Metrics tab of a service or a vDCM.
 */

/** The shortest padding on each side. */
export const AROUND_MIN_PAD_MS = 5 * 60_000
/** Padding as a share of the alarm's duration, when that is more than the minimum. */
export const AROUND_PAD_FRACTION = 0.25

export interface AlarmSpan {
  openedAt: string
  clearedAt?: string
}

export interface WindowAround {
  fromMs: number
  toMs: number
  /** The instant the marker goes on: when the alarm was raised. */
  atMs: number
  /** The URL search values of the link: `from`, `to` (a frozen window) and `at`. */
  params: { from: string; to: string; at: string }
}

/**
 * From `openedAt - pad` to `(clearedAt ?? now) + pad`, pad = max(5 min, 25 % of the duration). The end is never after
 * `now`: a window that reaches into the future would only show empty space (a deviation from the first design text, which
 * did not cut it). Returns undefined for an alarm without a usable raise time.
 */
export function windowAround(alarm: AlarmSpan, nowMs: number): WindowAround | undefined {
  const opened = Date.parse(alarm.openedAt)
  if (Number.isNaN(opened)) return undefined
  const clearedMs = alarm.clearedAt === undefined ? Number.NaN : Date.parse(alarm.clearedAt)
  // A few alarms have a clear a second before their raise (device and monitor clocks); the duration is never negative.
  const end = Math.max(Number.isNaN(clearedMs) ? nowMs : clearedMs, opened)
  const pad = Math.max(AROUND_MIN_PAD_MS, (end - opened) * AROUND_PAD_FRACTION)
  const fromMs = Math.floor((opened - pad) / 1000) * 1000
  const toMs = Math.ceil(Math.min(end + pad, Math.max(nowMs, end)) / 1000) * 1000
  return { fromMs, toMs, atMs: opened, params: { from: formatInstant(fromMs), to: formatInstant(toMs), at: formatInstant(opened) } }
}

/** The `at` search value of a detail page: an RFC 3339 instant, or undefined (junk is dropped, like the window keys). */
export function validAt(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined
  const text = value.trim()
  return parseInstant(text) === undefined ? undefined : text
}
