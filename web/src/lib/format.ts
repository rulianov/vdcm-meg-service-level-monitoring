const NBSP = ' '
const groups = new Intl.NumberFormat('en-US', { useGrouping: true })

/** Counts with a no-break space as thousands separator: 1248 -> "1 248" (§4.1). */
export function formatCount(n: number): string {
  return groups.format(n).replaceAll(',', NBSP)
}

export type TimeZoneMode = 'local' | 'utc'

// One formatter per (kind, zone): building an Intl.DateTimeFormat costs about 100 us, 135 times a cached call
// (audit 2026-11-13), and these functions run per table cell tooltip, per second in the top bar and per cursor move on
// every synced chart. The "local" zone is the browser's zone at the time of the first call.
const clockFormats = new Map<TimeZoneMode, Intl.DateTimeFormat>()
const dayFormats = new Map<TimeZoneMode, Intl.DateTimeFormat>()
function cached(cache: Map<TimeZoneMode, Intl.DateTimeFormat>, zone: TimeZoneMode, make: () => Intl.DateTimeFormat) {
  let f = cache.get(zone)
  if (!f) {
    f = make()
    cache.set(zone, f)
  }
  return f
}

/** HH:mm:ss in the zone chosen by the top-bar toggle (§3.5). */
export function formatClock(date: Date, zone: TimeZoneMode): string {
  return cached(
    clockFormats,
    zone,
    () =>
      new Intl.DateTimeFormat('en-GB', {
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hourCycle: 'h23',
        timeZone: zone === 'utc' ? 'UTC' : undefined,
      }),
  ).format(date)
}

/** Age of a past time as "12 s ago", "3 min ago", "2 h ago", "4 d ago" (§3.5). Clock skew yields "just now". */
export function formatRelative(then: Date, now: Date): string {
  const seconds = Math.round((now.getTime() - then.getTime()) / 1000)
  if (seconds < 5) return 'just now'
  if (seconds < 60) return `${seconds} s ago`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes} min ago`
  const hours = Math.floor(minutes / 60)
  if (hours < 48) return `${hours} h ago`
  return `${Math.floor(hours / 24)} d ago`
}

/** Full date and time in the zone chosen by the top-bar toggle, for tooltips (§3.5). */
export function formatDateTime(date: Date, zone: TimeZoneMode): string {
  const day = cached(dayFormats, zone, () => new Intl.DateTimeFormat('en-CA', { timeZone: zone === 'utc' ? 'UTC' : undefined })).format(date)
  return `${day} ${formatClock(date, zone)}${zone === 'utc' ? ' UTC' : ''}`
}
