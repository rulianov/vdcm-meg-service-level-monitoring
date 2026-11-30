import type { TimeZoneMode } from '@/lib/format'
import { tickLabel } from '@/lib/timeAxis'

const STEPS_S = [
  60, 120, 300, 600, 900, 1800, 3600, 2 * 3600, 3 * 3600, 6 * 3600, 12 * 3600, 86400, 2 * 86400, 7 * 86400, 14 * 86400,
]

export interface Tick {
  time: number
  label: string
}

/** Axis ticks at round clock times in the chosen zone: about `target` of them, never fewer than two for a normal range. */
export function axisTicks(from: number, to: number, zone: TimeZoneMode, target = 7): Tick[] {
  const span = to - from
  if (!(span > 0)) return []
  const want = span / target
  const step = STEPS_S.find((s) => s >= want) ?? STEPS_S[STEPS_S.length - 1] ?? 86400
  // Clock times are round in the zone's local time, so shift by the offset at the start of the range.
  const offset = zone === 'utc' ? 0 : -new Date(from * 1000).getTimezoneOffset() * 60
  const ticks: Tick[] = []
  for (let t = Math.ceil((from + offset) / step) * step - offset; t <= to; t += step) {
    ticks.push({ time: t, label: tickLabel(t, zone, step >= 86400 || span > 36 * 3600) })
  }
  return ticks
}

/** How many ticks fit an axis `width` px wide: a label needs about 90 px, and a narrow phone screen gets two or three. */
export const tickTarget = (width: number): number => Math.max(2, Math.min(7, Math.floor(width / 90)))
