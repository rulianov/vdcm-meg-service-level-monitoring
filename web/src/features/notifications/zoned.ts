/*
 * Wall-clock times in a named time zone, without a date library. A maintenance window is entered as the local time
 * of its zone ("02:00 in Europe/Berlin") and stored as an instant; the server expands a recurring window in the
 * same zone, so the two must agree.
 */

const parts = (date: Date, tz: string) => {
  const out: Record<string, number> = {}
  for (const p of new Intl.DateTimeFormat('en-US', {
    timeZone: tz, hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit',
  }).formatToParts(date)) {
    if (p.type !== 'literal') out[p.type] = Number(p.value)
  }
  return out
}

/** The zone's offset from UTC at an instant, in minutes. */
function offsetMinutes(date: Date, tz: string): number {
  const p = parts(date, tz)
  const asUtc = Date.UTC(p.year ?? 0, (p.month ?? 1) - 1, p.day ?? 1, p.hour ?? 0, p.minute ?? 0, p.second ?? 0)
  return Math.round((asUtc - Math.floor(date.getTime() / 1000) * 1000) / 60000)
}

/** "2026-11-06T02:00" read as local time in `tz`, as an instant. A time the clocks skip is read as just after the gap. */
export function zonedToInstant(naive: string, tz: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/.exec(naive)
  if (!m) return null
  const [y, mo, d, h, mi] = m.slice(1).map(Number)
  const guess = Date.UTC(y ?? 0, (mo ?? 1) - 1, d ?? 1, h ?? 0, mi ?? 0)
  let t = guess - offsetMinutes(new Date(guess), tz) * 60000
  t = guess - offsetMinutes(new Date(t), tz) * 60000 // the offset at the first answer may differ across a change
  const result = new Date(t)
  return Number.isNaN(result.getTime()) ? null : result
}

/** An instant as "2026-11-06T02:00", the wall clock of `tz` (for datetime-local inputs). */
export function instantToZoned(iso: string, tz: string): string {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  const p = parts(date, tz)
  const two = (n: number | undefined) => String(n ?? 0).padStart(2, '0')
  return `${String(p.year ?? 0).padStart(4, '0')}-${two(p.month)}-${two(p.day)}T${two(p.hour)}:${two(p.minute)}`
}
