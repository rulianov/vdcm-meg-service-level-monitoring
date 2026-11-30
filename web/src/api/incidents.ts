import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query'
import { normaliseRef } from '@/domain/netEndpoint'
import { normaliseAlarm, windowParams, type AckInfo, type AlarmItem, type CommentItem, type TimeWindow } from './alarms'
import { matchModeParams } from '@/lib/matchMode'
import { apiFetch } from './client'
import { READ_REFETCH_MS, pollWhileShallow, queryString, type EntityRef, type Page } from './readApi'
import { listOf } from './services'

/*
 * Incidents (docs/API_SPEC.md §3.4, internal/query/incidents.go): a root-cause alarm with the alarms it explains
 * and the services they affect.
 */

export interface AffectedService {
  serviceId: string
  name: string
  health?: string
  impact: 'service' | 'redundancy' | 'receiver'
}

export interface Incident {
  id: string
  title: string
  /** `alarm`, or `connectivity` for many vDCMs unreachable at once. */
  kind: string
  severity: string
  state: 'open' | 'acknowledged' | 'resolved'
  root: { alarmId: string; name: string; category?: string; subject: EntityRef }
  openedAt: string
  resolvedAt?: string
  ack?: AckInfo
  affectedServices: { count: number; items?: AffectedService[] }
  alarmCount: number
  flapping: boolean
}

export interface HopAlarms {
  vdcmId: string
  vdcmName: string
  alarms: AlarmItem[]
}

export interface TimelineItem {
  at: string
  kind: string
  text: string
  actor?: string
  alarmId?: string
}

export interface IncidentDetail {
  incident: Incident
  /** Null when the root alarm is no longer among the incident's alarms. */
  rootAlarm: AlarmItem | null
  consequential: HopAlarms[]
  services: AffectedService[]
  timeline: TimelineItem[]
  comments: CommentItem[]
  /** Tags of the root device and of the affected services' devices; empty when none has a tag. */
  deviceTags?: string[]
}

export const INCIDENT_STATES = ['open', 'acknowledged', 'resolved', 'all'] as const

export interface IncidentFilter extends TimeWindow {
  /** Absent means open (open and acknowledged). */
  state?: string
  severity?: readonly string[]
  vdcmId?: string
  serviceId?: string
  /** `false`: only incidents nobody has acknowledged. */
  acknowledged?: boolean
  /** Free text: the words all have to match the title, root cause, vDCM or affected services (API_SPEC §3.4). */
  q?: string
  /** How `q` is matched: as whole words, or as a regular expression (lib/matchMode.ts). */
  qWord?: true
  qRegex?: true
}

/** The incident with the `endpoint` of its root subject read defensively. */
export function normaliseIncident(i: Incident): Incident {
  const subject = normaliseRef(i.root.subject)
  return subject === i.root.subject ? i : { ...i, root: { ...i.root, subject } }
}

export const incidentKeys = {
  all: ['incidents'] as const,
  list: (filter: IncidentFilter) => ['incidents', 'list', filter] as const,
  detail: (id: string) => ['incidents', 'detail', id] as const,
}

export const incidentsQuery = (filter: IncidentFilter) =>
  infiniteQueryOptions({
    queryKey: incidentKeys.list(filter),
    queryFn: ({ pageParam, signal }) =>
      apiFetch<Page<Incident>>(
        `/incidents${queryString({
          state: filter.state,
          severity: filter.severity,
          vdcmId: filter.vdcmId,
          serviceId: filter.serviceId,
          acknowledged: filter.acknowledged === undefined ? undefined : String(filter.acknowledged),
          ...windowParams(filter),
          q: filter.q,
          ...matchModeParams(filter),
          cursor: pageParam,
        })}`,
        { signal },
      ).then((page) => ({ ...page, items: page.items.map(normaliseIncident) })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor,
    refetchInterval: pollWhileShallow,
  })

export const incidentQuery = (id: string) =>
  queryOptions({
    queryKey: incidentKeys.detail(id),
    queryFn: ({ signal }) =>
      apiFetch<IncidentDetail>(`/incidents/${encodeURIComponent(id)}`, { signal }).then((d) => ({
        ...d,
        incident: normaliseIncident(d.incident),
        rootAlarm: d.rootAlarm ? normaliseAlarm(d.rootAlarm) : d.rootAlarm,
        consequential: listOf(d.consequential).map((h) => ({ ...h, alarms: listOf(h.alarms).map(normaliseAlarm) })),
      })),
    refetchInterval: READ_REFETCH_MS,
  })

// ---- mutations (operator and above) -------------------------------------------------------

const path = (id: string) => `/incidents/${encodeURIComponent(id)}`

export const ackIncident = (id: string, comment: string | undefined, csrfToken: string) =>
  apiFetch<Incident>(`${path(id)}/ack`, { method: 'POST', body: comment ? { comment } : {}, csrfToken })

export const unackIncident = (id: string, csrfToken: string) =>
  apiFetch<Incident>(`${path(id)}/ack`, { method: 'DELETE', csrfToken })

export const commentIncident = (id: string, text: string, csrfToken: string) =>
  apiFetch<CommentItem>(`${path(id)}/comments`, { method: 'POST', body: { text }, csrfToken })
