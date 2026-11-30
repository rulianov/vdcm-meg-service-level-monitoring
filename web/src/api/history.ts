import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query'
import { withDeviceTags } from '@/lib/deviceTags/transport'
import { API_BASE, apiFetch } from './client'
import { READ_REFETCH_MS, queryString } from './readApi'

/*
 * Service history and reports (API_SPEC §3.3 /timeline and /availability, §3.11; internal/timeline,
 * internal/reports). Availability is a fraction 0..1, or null when nothing was monitored: a
 * subject with no history never reads as 100 %.
 */

export const TIMELINE_KINDS = ['state', 'incident', 'alarm', 'failover', 'config_change', 'maintenance', 'notification', 'ack'] as const
export type TimelineKind = (typeof TIMELINE_KINDS)[number]

export interface TimelineItem {
  id: string
  at: string
  kind: TimelineKind
  sub?: string
  title: string
  detail?: string
  severity?: string
  state?: string
  fromState?: string
  until?: string
  entityId?: string
  entity?: string
  vdcmId?: string
  vdcmName?: string
  alarmId?: string
  incidentId?: string
  actor?: string
  source: string
}

/** A stretch of the health band: a health state, or UNMONITORED for time the monitor was not watching. */
export interface TimelineBand {
  state: string
  from: string
  to: string
}

export interface Timeline {
  from: string
  to: string
  items: TimelineItem[]
  total: number
  nextCursor?: string
  bands: TimelineBand[]
  collectingSince: string | null
  notes: string[]
}

export interface TimelineFilter {
  /** Start of the period. The end is "now" unless `to` is set. */
  from: string
  to?: string
  kind?: readonly string[]
  severity?: readonly string[]
  q?: string
}

export const historyKeys = {
  timeline: (serviceId: string, filter: TimelineFilter) => ['services', 'timeline', serviceId, filter] as const,
  report: (name: string, params: object) => ['reports', name, params] as const,
  availability: (serviceId: string, params: object) => ['services', 'availability', serviceId, params] as const,
}

export const timelineQuery = (serviceId: string, filter: TimelineFilter) =>
  infiniteQueryOptions({
    queryKey: historyKeys.timeline(serviceId, filter),
    queryFn: ({ pageParam, signal }) =>
      apiFetch<Timeline>(
        `/services/${encodeURIComponent(serviceId)}/timeline${queryString({
          from: filter.from,
          to: filter.to,
          kind: filter.kind,
          severity: filter.severity,
          q: filter.q,
          limit: '200',
          cursor: pageParam,
        })}`,
        { signal },
      ),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor,
    refetchInterval: READ_REFETCH_MS,
  })

// ---- reports -------------------------------------------------------------------------------------

/**
 * `tag` groups by the tags of the services; `deviceTag` by the tags of the devices (API_SPEC: a device counts in every one of
 * its tags, so the sums of the groups can exceed the totals; devices without a tag are the "Untagged" group).
 */
export const GROUP_BYS = ['service', 'tag', 'deviceTag', 'haGroup', 'vdcm'] as const
export type GroupBy = (typeof GROUP_BYS)[number]

export interface WorstIncident {
  id: string
  title: string
  severity: string
  openedAt: string
  resolvedAt?: string
  durationSeconds: number
}

export interface AvailabilityRow {
  key: string
  name: string
  serviceId?: string
  vdcmId?: string
  /** Devices on a service's path, so services that share a name can be told apart. */
  vdcms?: string[]
  count: number
  availability: number | null
  hasData: boolean
  collectingSince: string | null
  periodSeconds: number
  monitoredSeconds: number
  /** Share of the period the history covers, 0..1. */
  coverage: number
  okSeconds: number
  warningSeconds: number
  alarmSeconds: number
  unknownSeconds: number
  maintenanceSeconds: number
  unmonitoredSeconds: number
  outages: number
  outageSeconds: number
  longestOutageSeconds: number
  restored: number
  mttrSeconds: number | null
  failovers: number
  incidents: number
  worstIncidents: WorstIncident[]
  /** Not computed (needs the metric store): always null. */
  erroredSeconds: number | null
}

export interface ReportPolicy {
  includeMaintenance: boolean
  unknownAsDown: boolean
}

export interface AvailabilityReport {
  from: string
  to: string
  groupBy: GroupBy
  policy: ReportPolicy
  items: AvailabilityRow[]
  total: number
  totals: AvailabilityRow
  collectingSince: string | null
  notes: string[]
}

export interface Offender {
  kind: 'service' | 'vdcm'
  id: string
  name: string
  incidents: number
  outages: number
  downtimeSeconds: number
  longestOutageSeconds: number
  availability: number | null
}

export interface TopOffendersReport {
  from: string
  to: string
  by: 'downtime' | 'incidents'
  items: Offender[]
  notes: string[]
}

export interface FailoverService {
  serviceId: string
  name: string
  failovers: number
  switchBacks: number
  last: string | null
}

export interface FailoverEvent {
  at: string
  serviceId: string
  name: string
  kind: 'failover' | 'switch_back'
  stage: number
  from?: string
  to?: string
  source: string
}

export interface FailoversReport {
  from: string
  to: string
  items: FailoverService[]
  events: FailoverEvent[]
  notes: string[]
}

export interface ReportParams {
  from: string
  to?: string
  groupBy?: GroupBy
  by?: 'downtime' | 'incidents'
  tag?: string
  q?: string
  includeMaintenance?: boolean
  unknownAsDown?: boolean
}

function reportQuery(name: string, p: ReportParams): string {
  return queryString({
    from: p.from,
    to: p.to,
    groupBy: name === 'availability' ? p.groupBy : undefined,
    by: name === 'top-offenders' ? p.by : undefined,
    tag: p.tag,
    q: p.q,
    includeMaintenance: p.includeMaintenance ? 'true' : undefined,
    unknownAsDown: p.unknownAsDown ? 'true' : undefined,
    limit: name === 'top-offenders' ? '20' : undefined,
  })
}

export const availabilityReportQuery = (p: ReportParams) =>
  queryOptions({
    queryKey: historyKeys.report('availability', p),
    queryFn: ({ signal }) => apiFetch<AvailabilityReport>(`/reports/availability${reportQuery('availability', p)}`, { signal }),
  })

export const topOffendersQuery = (p: ReportParams) =>
  queryOptions({
    queryKey: historyKeys.report('top-offenders', p),
    queryFn: ({ signal }) => apiFetch<TopOffendersReport>(`/reports/top-offenders${reportQuery('top-offenders', p)}`, { signal }),
  })

export const failoversReportQuery = (p: ReportParams) =>
  queryOptions({
    queryKey: historyKeys.report('failovers', p),
    queryFn: ({ signal }) => apiFetch<FailoversReport>(`/reports/failovers${reportQuery('failovers', p)}`, { signal }),
  })

/** Where the CSV of a report is downloaded from (same filters, same session cookie; the tag filter too, so that the file is what the page shows). */
export function reportCsvHref(name: 'availability' | 'top-offenders' | 'failovers', p: ReportParams, extra = ''): string {
  const query = reportQuery(name, p)
  return API_BASE + withDeviceTags(`/reports/${name}${query === '' ? '?' : `${query}&`}format=csv${extra}`, 'GET')
}
