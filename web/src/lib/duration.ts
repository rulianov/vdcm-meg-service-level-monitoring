/**
 * A length of time as "45 s", "12 min", "3 h 05 min", "2 d 4 h". Used for outage lengths and
 * mean time to restore, where the two largest units are enough.
 */
export function formatDuration(totalSeconds: number): string {
  const s = Math.max(0, Math.round(totalSeconds))
  if (s < 60) return `${String(s)} s`
  const minutes = Math.floor(s / 60)
  if (minutes < 60)
    return s % 60 === 0 || minutes >= 10 ? `${String(minutes)} min` : `${String(minutes)} min ${String(s % 60).padStart(2, '0')} s`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${String(hours)} h ${String(minutes % 60).padStart(2, '0')} min`
  const days = Math.floor(hours / 24)
  return `${String(days)} d ${String(hours % 24)} h`
}

/**
 * Availability as a percentage with the precision that matters at the top end: 99.9871 %, not 100 %.
 * A value that rounds to 100 but is not 100 is shown as 99.9999 so that a failure is never hidden.
 */
export function formatAvailability(fraction: number | null | undefined): string {
  if (fraction === null || fraction === undefined) return '–'
  const pct = fraction * 100
  if (pct >= 100) return '100 %'
  const text = pct.toFixed(4)
  return `${text === '100.0000' ? '99.9999' : text} %`
}
