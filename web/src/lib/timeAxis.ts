import type { TimeZoneMode } from './format'

const pad = (n: number) => String(n).padStart(2, '0')

/**
 * The label of a time axis tick (Unix seconds): a 24-hour clock in the zone chosen in the top bar, with the day in front
 * when the axis spans more than one day. Every chart axis uses it, so the alarm graphs and the metric charts read the same.
 */
export function tickLabel(time: number, zone: TimeZoneMode, withDate: boolean): string {
  const d = new Date(time * 1000)
  const h = zone === 'utc' ? d.getUTCHours() : d.getHours()
  const m = zone === 'utc' ? d.getUTCMinutes() : d.getMinutes()
  const clock = `${pad(h)}:${pad(m)}`
  if (!withDate) return clock
  const month = zone === 'utc' ? d.getUTCMonth() : d.getMonth()
  const day = zone === 'utc' ? d.getUTCDate() : d.getDate()
  return `${pad(month + 1)}-${pad(day)} ${clock}`
}
