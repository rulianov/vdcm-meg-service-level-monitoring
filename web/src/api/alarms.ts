import { infiniteQueryOptions, queryOptions, useMutation, useQueryClient } from '@tanstack/react-query'
import { normaliseRef } from '@/domain/netEndpoint'
import { matchModeParams } from '@/lib/matchMode'
import { ApiError, apiFetch } from './client'
import { useSession } from './session'
import { READ_REFETCH_MS, pollWhileShallow, queryString, type EntityRef, type Page } from './readApi'

export interface ServiceRef {
  id: string
  name: string
  health: string
}

export type ClearedBy = 'device' | 'inferred' | 'mask' | 'merged' | 'monitor'

export interface AlarmItem {
  id: string
  origin: string
  name: string
  severity: string
  vdcmSeverity?: string
  category: string
  state: string
  impact: string
  role: string
  subject: EntityRef
  subjectText?: string
  /** Raw alarm detail as the vDCM reported it; shape varies per alarm type. */
  detail: unknown
  openedAt: string
  clearedAt?: string
  clearInferred?: boolean
  flapCount: number
  /** The PIDs the alarm is about (`["481"]`); empty when it has none. Absent from servers older than this field. */
  pids?: string[]
  /** The vDCM sends no id of its own for an alarm: this identity key is what its raise and its clear share. */
  identityKey?: string
  /** The identity in words: "type 933, board 1, port 0, TS ref 1". Empty for the monitor's own alarms. */
  identityText?: string
  /** Seconds from the raise to the clear; absent while the alarm is not cleared. */
  durationSeconds?: number
  /** What ended the alarm: the vDCM's Cleared message, an inference from the open set, a mask, a merge into the vDCM's alarm, or the monitor's own rule. */
  clearedBy?: ClearedBy
  /** The vDCM's own sequence numbers of the raise and of the clear message; absent when not known. */
  raiseNumber?: number
  clearNumber?: number
  /** The tags of the alarm's device; empty when it has none. */
  deviceTags?: string[]
  /** Services the alarm affects. Present in the list and in the single-alarm response; absent (omitted by the server) when there is none. */
  services?: ServiceRef[]
  /** The incident the alarm belongs to (absent for a standalone alarm). */
  incidentId?: string
  /** For a consequential alarm: the root-cause alarm that explains it. */
  rootCauseId?: string
  ack?: AckInfo
  /** When the alarm entered its state; the soak and hold-down timers run from it. */
  stateSince?: string
  /** An occurrence that ended inside its raise soak and never opened. */
  suppressed?: boolean
  /** The raw condition: false while a cleared alarm is held (clearing) or a flapping alarm is between two raises. */
  raised?: boolean
}

export interface AckInfo {
  by: string
  at: string
  comment?: string
  /** The incident escalated after the acknowledgement. */
  stale: boolean
}

export interface CommentItem {
  id: string
  author: string
  text: string
  at: string
  alarmId?: string
  alarmName?: string
}

export interface AlarmEvent {
  at: string
  kind: string
  source: string
  payload: unknown
}

export interface AlarmDetail {
  alarm: AlarmItem
  events: AlarmEvent[]
  comments?: CommentItem[]
  /** The tags of the alarm's device (also `alarm.deviceTags`). */
  deviceTags?: string[]
}

export const ALARM_STATES = ['open', 'soaking', 'flapping', 'clearing', 'cleared', 'all'] as const
export type AlarmStateFilter = (typeof ALARM_STATES)[number]

export const ALARM_BOUND = ['true', 'false'] as const
export type AlarmBound = (typeof ALARM_BOUND)[number]

/**
 * Relative time ranges: they end now and begin this long ago. The server reads a range as "was open at any time in
 * [from, to]" (API_SPEC §3.4), so a range that ends now includes everything still open.
 */
export const ALARM_RANGES = {
  '15m': 900_000,
  '1h': 3_600_000,
  '6h': 21_600_000,
  '24h': 86_400_000,
  '7d': 604_800_000,
  '30d': 2_592_000_000,
} as const
export type AlarmRange = keyof typeof ALARM_RANGES

/** The time window of a list: a preset that ends now, or absolute RFC 3339 times (either may be left out). */
export interface TimeWindow {
  range?: AlarmRange
  /** A live window of the shared time window (`from=now-6h`): this many seconds back from now, resolved at every fetch like `range`. */
  lastSeconds?: number
  from?: string
  to?: string
}

/** The `from` / `to` query values of a window. A relative window is turned into absolute times at every fetch, so a polled list slides with the clock. */
export function windowParams(w: TimeWindow, now = Date.now()): { from?: string; to?: string } {
  if (w.from !== undefined || w.to !== undefined) return { from: w.from, to: w.to }
  if (w.lastSeconds !== undefined) return { from: new Date(now - w.lastSeconds * 1000).toISOString() }
  if (w.range !== undefined) return { from: new Date(now - ALARM_RANGES[w.range]).toISOString() }
  return {}
}

export interface AlarmFilter extends TimeWindow {
  /** Passed to the server as is: an unknown value is answered with a 400 that the page shows. */
  state?: string
  severity?: readonly string[]
  bound?: AlarmBound
  vdcmId?: string
  serviceId?: string
  /** Free text: the words all have to match the alarm, its vDCM, entity or services (API_SPEC §3.4). */
  q?: string
  /** How `q` is matched: as whole words, or as a regular expression (lib/matchMode.ts). */
  qWord?: true
  qRegex?: true
}

/** The alarm with its subject's `endpoint` read defensively (an older server sends none); the same object when there is nothing to read. */
export function normaliseAlarm(a: AlarmItem): AlarmItem {
  const subject = normaliseRef(a.subject)
  return subject === a.subject ? a : { ...a, subject }
}

export const alarmKeys = {
  all: ['alarms'] as const,
  list: (filter: AlarmFilter) => ['alarms', 'list', filter] as const,
  detail: (id: string) => ['alarms', 'detail', id] as const,
}

export const alarmsQuery = (filter: AlarmFilter) =>
  infiniteQueryOptions({
    queryKey: alarmKeys.list(filter),
    queryFn: ({ pageParam, signal }) =>
      apiFetch<Page<AlarmItem>>(
        `/alarms${queryString({
          state: filter.state,
          severity: filter.severity,
          bound: filter.bound,
          vdcmId: filter.vdcmId,
          serviceId: filter.serviceId,
          ...windowParams(filter),
          q: filter.q,
          ...matchModeParams(filter),
          cursor: pageParam,
        })}`,
        { signal },
      ).then((page) => ({ ...page, items: page.items.map(normaliseAlarm) })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor,
    refetchInterval: pollWhileShallow,
  })

export const alarmQuery = (id: string) =>
  queryOptions({
    queryKey: alarmKeys.detail(id),
    queryFn: ({ signal }) => apiFetch<AlarmDetail>(`/alarms/${encodeURIComponent(id)}`, { signal }).then((d) => ({ ...d, alarm: normaliseAlarm(d.alarm) })),
    refetchInterval: READ_REFETCH_MS,
  })

/** Open issues of one service, worst first (`/services/{id}/issues`). */
export const serviceIssuesQuery = (serviceId: string) =>
  queryOptions({
    queryKey: ['services', 'issues', serviceId] as const,
    queryFn: ({ signal }) =>
      apiFetch<Page<AlarmItem>>(`/services/${encodeURIComponent(serviceId)}/issues`, { signal }).then((page) => ({ ...page, items: page.items.map(normaliseAlarm) })),
    refetchInterval: READ_REFETCH_MS,
  })

// ---- acknowledge and comments (operator and above; all need the CSRF token) ---------------

const alarmPath = (id: string) => `/alarms/${encodeURIComponent(id)}`

export const ackAlarm = (id: string, comment: string | undefined, csrfToken: string) =>
  apiFetch<AlarmItem>(`${alarmPath(id)}/ack`, { method: 'POST', body: comment ? { comment } : {}, csrfToken })

export const unackAlarm = (id: string, csrfToken: string) =>
  apiFetch<AlarmItem>(`${alarmPath(id)}/ack`, { method: 'DELETE', csrfToken })

export const commentAlarm = (id: string, text: string, csrfToken: string) =>
  apiFetch<CommentItem>(`${alarmPath(id)}/comments`, { method: 'POST', body: { text }, csrfToken })

// ---- delete (engineer and above; needs the CSRF token) ---------------------------------------

/** What happens when a deleted alarm's condition is still there: keep it away until the device stops reporting it, or let it come back. */
export type Reraise = 'hold' | 'allow'

export interface DeleteAlarmResult {
  id: string
  deleted: true
  /** The alarm was open and `reraise=hold`: the same condition raises no new alarm until the device stops reporting it. */
  held: boolean
  wasState: 'open' | 'soaking' | 'flapping' | 'clearing' | 'cleared'
  incidentId: string | null
}

/** `DELETE /alarms/{id}`: removes the alarm with its history, comments and acknowledgement. `reraise` is left out for an alarm that is not raised. */
export const deleteAlarm = (id: string, reraise: Reraise | undefined, csrfToken: string) =>
  apiFetch<DeleteAlarmResult>(`${alarmPath(id)}${queryString({ reraise })}`, { method: 'DELETE', csrfToken })

export interface DeleteAlarmVariables {
  id: string
  reraise?: Reraise | undefined
}

/**
 * Delete one alarm in any state. A 404 means somebody else deleted it first: it counts as done (`alreadyDeleted`).
 * Refreshes the same views as an acknowledge (alarms, incidents, services) and the overview, except the detail of the
 * deleted alarm itself, which would only answer 404.
 */
export function useDeleteAlarm() {
  const session = useSession()
  const client = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, reraise }: DeleteAlarmVariables): Promise<DeleteAlarmResult & { alreadyDeleted?: true }> => {
      try {
        return await deleteAlarm(id, reraise, session.csrfToken)
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) {
          return { id, deleted: true, held: false, wasState: 'cleared', incidentId: null, alreadyDeleted: true }
        }
        throw error
      }
    },
    onSuccess: (_result, { id }) =>
      Promise.all([
        client.invalidateQueries({ queryKey: ['incidents'] }),
        client.invalidateQueries({
          queryKey: alarmKeys.all,
          predicate: (q) => !(q.queryKey[1] === 'detail' && q.queryKey[2] === id),
        }),
        client.invalidateQueries({ queryKey: ['services'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ]),
  })
}

// ---- bulk delete (engineer and above; needs the CSRF token) ----------------------------------

/** The most ids one `POST /alarms/delete` may carry (the server answers 422 above it). */
export const MAX_BULK_DELETE = 200

export type BulkDeleteStatus = 'deleted' | 'notFound' | 'error'

export interface BulkDeleteItem {
  id: string
  status: BulkDeleteStatus
  /** The state the alarm was in when it was deleted. */
  wasState?: string
  /** The alarm was raised and `reraise=hold`: the same condition raises no new alarm until the device stops reporting it. */
  held?: boolean
  message?: string
}

export interface BulkDeleteCounts {
  requested: number
  deleted: number
  notFound: number
  errors: number
  held: number
}

export interface BulkDeleteResponse {
  results: BulkDeleteItem[]
  counts: BulkDeleteCounts
}

/** `POST /alarms/delete`: removes up to 200 alarms in any state; every id is answered on its own. `reraise` is left out when no alarm in it is raised. */
export const deleteAlarmsBulk = (ids: readonly string[], reraise: Reraise | undefined, csrfToken: string) =>
  apiFetch<BulkDeleteResponse>('/alarms/delete', { method: 'POST', body: { ids, ...(reraise && { reraise }) }, csrfToken })

/** What the report shows per id: the server's statuses, and `not_sent` for ids that a failed request never confirmed. */
export type BulkDeleteReportStatus = BulkDeleteStatus | 'not_sent'

export interface BulkDeleteReportItem extends Omit<BulkDeleteItem, 'status'> {
  status: BulkDeleteReportStatus
}

export interface ChunkedDelete {
  results: BulkDeleteReportItem[]
  /** Set when a request failed as a whole: its ids and those after it are reported `not_sent`, those before it as answered. */
  error?: unknown
}

/**
 * Deletes any number of ids in requests of at most MAX_BULK_DELETE, one after the other. If a request fails as a whole
 * (403, 5xx, network), its ids and the ones after it are reported as not confirmed, never dropped. An id the server
 * left out of its answer is reported as an error, so that nothing is taken for deleted without being said so.
 */
export async function deleteAlarmsChunked(
  ids: readonly string[],
  reraise: Reraise | undefined,
  csrfToken: string,
  onProgress?: (done: number, total: number) => void,
): Promise<ChunkedDelete> {
  const results: BulkDeleteReportItem[] = []
  onProgress?.(0, ids.length)
  for (let at = 0; at < ids.length; at += MAX_BULK_DELETE) {
    const chunk = ids.slice(at, at + MAX_BULK_DELETE)
    try {
      const res = await deleteAlarmsBulk(chunk, reraise, csrfToken)
      const answered = new Set(res.results.map((r) => r.id))
      results.push(...res.results, ...chunk.filter((id) => !answered.has(id)).map((id) => ({ id, status: 'error' as const, message: 'the server gave no answer for this alarm' })))
      onProgress?.(Math.min(at + chunk.length, ids.length), ids.length)
    } catch (error) {
      for (const id of ids.slice(at)) results.push({ id, status: 'not_sent' })
      return { results, error }
    }
  }
  return { results }
}

/**
 * Delete the selected alarms. Never throws for a failed request: the answer carries the per-id results and the
 * `error`, so the dialog can show what happened to each alarm. Refreshes the same views as the single delete (alarms,
 * incidents, services, overview) also after a partial failure, except the detail of an alarm that is gone.
 */
export function useBulkDeleteAlarms() {
  const session = useSession()
  const client = useQueryClient()
  return useMutation({
    mutationFn: ({ ids, reraise, onProgress }: { ids: readonly string[]; reraise?: Reraise | undefined; onProgress?: (done: number, total: number) => void }) =>
      deleteAlarmsChunked(ids, reraise, session.csrfToken, onProgress),
    onSuccess: (res) => {
      const gone = new Set(res.results.filter((r) => r.status === 'deleted' || r.status === 'notFound').map((r) => r.id))
      return Promise.all([
        client.invalidateQueries({ queryKey: ['incidents'] }),
        client.invalidateQueries({
          queryKey: alarmKeys.all,
          predicate: (q) => !(q.queryKey[1] === 'detail' && typeof q.queryKey[2] === 'string' && gone.has(q.queryKey[2])),
        }),
        client.invalidateQueries({ queryKey: ['services'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
    },
  })
}
