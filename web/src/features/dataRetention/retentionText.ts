import { formatCount } from '@/lib/format'

/** The largest period the server accepts (100 years of days). */
export const MAX_DAYS = 36500

/** 395 -> "395 days (about 13 months)", 0 -> "Forever". */
export function describeDays(days: number): string {
  if (days === 0) return 'Forever'
  const parts = `${formatCount(days)} ${days === 1 ? 'day' : 'days'}`
  if (days >= 730) return `${parts} (about ${(days / 365).toFixed(1).replace(/\.0$/, '')} years)`
  if (days >= 60) return `${parts} (about ${Math.round(days / 30.4)} months)`
  return parts
}

/** Why the text is not a valid retention period, or undefined. Mirrors the checks of the server. */
export function daysError(text: string, minDays: number): string | undefined {
  const t = text.trim()
  if (t === '') return 'Enter a number of days, or 0 to keep forever.'
  if (!/^\d+$/.test(t)) return 'Whole days only.'
  const n = Number(t)
  if (n > MAX_DAYS) return `At most ${formatCount(MAX_DAYS)} days.`
  if (n !== 0 && n < minDays) return `At least ${minDays} days (or 0 to keep forever).`
  return undefined
}
