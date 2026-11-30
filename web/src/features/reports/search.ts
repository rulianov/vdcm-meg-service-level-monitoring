import { GROUP_BYS, type GroupBy } from '@/api/history'
import { isLegacyPeriod, type LegacyPeriod } from './legacyPeriod'

export const REPORTS = [
  { id: 'availability', label: 'Availability' },
  { id: 'top-offenders', label: 'Top offenders' },
  { id: 'failovers', label: 'Failovers' },
] as const
export type ReportId = (typeof REPORTS)[number]['id']

/** Length of the window Reports shows when the URL has none. */
export const DEFAULT_PERIOD_SECONDS = 30 * 86_400
export const DEFAULT_GROUP_BY: GroupBy = 'service'

/**
 * URL state of the Reports page (UI_DESIGN §1.7). Defaults are left out of the URL. The period is the shared window
 * (`from` / `to`, UI_DESIGN §3.5a); `period` is only read from old links and rewritten to it.
 */
export interface ReportsSearch {
  report?: Exclude<ReportId, 'availability'>
  /** Old links only (`period=7d`, `period=custom&from=2026-10-01&to=2026-10-31`). */
  period?: LegacyPeriod
  groupBy?: Exclude<GroupBy, 'service'>
  by?: 'incidents'
  tag?: string
  q?: string
  /** Count maintenance as available time. */
  maint?: 'on'
  /** Count UNKNOWN as downtime. */
  unk?: 'on'
}

const text = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' ? v.trim() : undefined)

export function validateReportsSearch(search: Record<string, unknown>): ReportsSearch {
  const report = REPORTS.find((r) => r.id === search.report)
  const period = isLegacyPeriod(search.period) ? search.period : undefined
  const groupBy = GROUP_BYS.find((g): g is Exclude<GroupBy, 'service'> => g === search.groupBy && g !== DEFAULT_GROUP_BY)
  return {
    ...(report && report.id !== 'availability' && { report: report.id }),
    ...(period && { period }),
    ...(groupBy && { groupBy }),
    ...(search.by === 'incidents' && { by: 'incidents' as const }),
    ...(text(search.tag) !== undefined && { tag: text(search.tag) }),
    ...(text(search.q) !== undefined && { q: text(search.q) }),
    ...(search.maint === 'on' && { maint: 'on' as const }),
    ...(search.unk === 'on' && { unk: 'on' as const }),
  }
}
