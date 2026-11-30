import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'
import { normaliseIncident, type Incident } from './incidents'
import { READ_REFETCH_MS, type Page } from './readApi'
import { listOf, normalizeService, type ServiceSummary } from './services'

export interface Overview {
  generatedAt: string
  /** Counts per health state plus `total`. */
  services: Record<string, number>
  vdcms: { total: number; up: number; down: number; degraded: number }
  alarms: { open: number }
  unhealthy: Pick<Page<ServiceSummary>, 'items' | 'total'> & {
    /**
     * The same services grouped by the open incident that explains them, in display order. Absent when an older
     * server answered, or when the grouping failed on the server: `items` still holds the flat list.
     */
    groups?: UnhealthyGroup[]
    /** Groups there are in all, which may be more than `groups` holds. */
    groupTotal?: number
    /** Services in the returned groups (the lead and the others of each). */
    groupedServices?: number
  }
  activity: ActivityItem[]
}

/**
 * One row of the grouped unhealthy list (docs/API_SPEC.md §3.2): the worst service of an incident, how many other
 * unhealthy services share it, and those. A service no incident explains is a group of its own (`incident: null`).
 */
export interface UnhealthyGroup {
  incident: Incident | null
  lead: ServiceSummary
  /** Unhealthy services of the group besides the lead. */
  others: number
  /** The other services, worst first; fewer than `others` when `membersTruncated`. */
  members: ServiceSummary[]
  membersTruncated?: boolean
}

export interface ActivityItem {
  at: string
  /** `alarm.raised`, `alarm.cleared`, `alarm.flapping` or `config_change`. */
  kind: string
  text: string
  vdcmId?: string
  /** The vDCM that produced the entry. */
  vdcmName?: string
  /** Alarm entries: the alarm the line is about and the PIDs it concerns. */
  alarmId?: string
  pids?: string[]
}

export const overviewQuery = () =>
  queryOptions({
    queryKey: ['overview'] as const,
    queryFn: ({ signal }) =>
      apiFetch<Overview>('/overview', { signal }).then((o) => ({
        ...o,
        unhealthy: {
          ...o.unhealthy,
          items: listOf(o.unhealthy.items).map(normalizeService),
          ...(o.unhealthy.groups && {
            groups: o.unhealthy.groups.map((g) => ({
              ...g,
              incident: g.incident ? normaliseIncident(g.incident) : g.incident,
              lead: normalizeService(g.lead),
              members: listOf(g.members).map(normalizeService),
            })),
          }),
        },
      })),
    refetchInterval: READ_REFETCH_MS,
  })
