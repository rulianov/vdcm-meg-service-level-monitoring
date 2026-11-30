import { absoluteSpec, liveSpec, sinceSpec, type TimeSpec } from '@/lib/timeWindow/spec'

/*
 * Old Reports links name the period with `period=7d` (or `thisMonth`, `lastMonth`, `custom` with date-only `from` / `to`).
 * The page now reads the shared window; these links keep working and are rewritten to it once (useLegacyWindowRewrite).
 * Months were always cut at UTC midnight, and an old link means the same days it always did.
 */

export const LEGACY_PERIODS = ['24h', '7d', '30d', '90d', 'thisMonth', 'lastMonth', 'custom'] as const
export type LegacyPeriod = (typeof LEGACY_PERIODS)[number]

export function isLegacyPeriod(v: unknown): v is LegacyPeriod {
  return LEGACY_PERIODS.some((p) => p === v)
}

const HOURS = { '24h': 24, '7d': 7 * 24, '30d': 30 * 24, '90d': 90 * 24 } as const

/**
 * The window an old period stands for, or undefined for `custom`: its dates are `from` / `to` of the same link, which the
 * shared window reads already (a date as `to` is the end of that day).
 */
export function legacyPeriodSpec(period: LegacyPeriod, nowMs: number): TimeSpec | undefined {
  switch (period) {
    case 'custom':
      return undefined
    case 'thisMonth': {
      const now = new Date(nowMs)
      return sinceSpec(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1))
    }
    case 'lastMonth': {
      const now = new Date(nowMs)
      return absoluteSpec(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 1), Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1))
    }
    default:
      return liveSpec(HOURS[period] * 3600)
  }
}
