/** A secret that expires soon enough to warn about (design 7.3, OD-10): this many days ahead, and any time after. */
export const EXPIRY_WARNING_DAYS = 30

export interface SecretExpiry {
  /** Whole calendar days from today (UTC) to the date; negative once it has passed. */
  days: number
  state: 'expired' | 'today' | 'soon'
  message: string
}

const DAY_MS = 86_400_000

/**
 * The warning for a channel whose `secretExpiresAt` (YYYY-MM-DD) is within 30 days or past; undefined when there is nothing to
 * say (no date, a date that is not one, or more than 30 days away). Days are counted between calendar dates in UTC, so the
 * answer does not change with the hour of the day.
 */
export function secretExpiry(date: string | undefined, now: Date): SecretExpiry | undefined {
  const m = date === undefined ? null : /^(\d{4})-(\d{2})-(\d{2})$/.exec(date)
  if (m === null) return undefined
  const due = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  if (Number.isNaN(due)) return undefined
  const today = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate())
  const days = Math.round((due - today) / DAY_MS)
  if (days > EXPIRY_WARNING_DAYS) return undefined
  const plural = (n: number) => `${n} ${n === 1 ? 'day' : 'days'}`
  if (days < 0) return { days, state: 'expired', message: `The secret expired on ${date ?? ''} (${plural(-days)} ago). Messages through this channel are failing until a new secret is saved.` }
  if (days === 0) return { days, state: 'today', message: `The secret expires today (${date ?? ''}). Replace it now or messages through this channel will fail.` }
  return { days, state: 'soon', message: `The secret expires on ${date ?? ''}, in ${plural(days)}. Create a new one and save it in this channel before then.` }
}
