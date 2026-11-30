import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Retention and purge (API_SPEC "Retention" and "Purge"). Shapes follow internal/retention/*.go.
 * Admin only. Configuration (vDCMs, services, users, rules, masks, settings, correlation links, profiles)
 * is never removed by any of this.
 */

export interface RetentionSetting {
  key: string
  title: string
  description: string
  group: string
  /** Days in force; 0 keeps the data forever. */
  days: number
  defaultDays: number
  /** Shortest period that may be set (0 = forever is always allowed). */
  minDays: number
  custom: boolean
  updatedAt: string | null
  updatedBy?: string
}

export interface RetentionResult {
  key: string
  title?: string
  days: number
  cutoff?: string
  deleted: number
  batches: number
  skipped?: boolean
  unfinished?: boolean
  error?: string
}

export interface RetentionRun {
  id: number
  startedAt: string
  finishedAt: string | null
  trigger: 'schedule' | 'api'
  startedBy?: string
  status: 'running' | 'ok' | 'error'
  results: RetentionResult[]
  error?: string
}

/** What VictoriaMetrics reports. The monitor cannot change it. */
export interface MetricsRetention {
  configured: boolean
  reachable: boolean
  /** The flag value as printed, for example `90d`. */
  retention?: string
  days?: number
  error?: string
  flag: string
  deployVariable: string
  explanation: string
}

export interface RetentionResponse {
  items: RetentionSetting[]
  /** Send as `If-Match` when saving. */
  etag: string
  lastRun: RetentionRun | null
  running: boolean
  runs: RetentionRun[]
  victoriaMetrics: MetricsRetention
  scheduleEveryHours: number
}

export interface RetentionChange {
  key: string
  days: number
}

export const retentionKeys = { all: ['admin', 'retention'] as const }

export const retentionQuery = () =>
  queryOptions({
    queryKey: retentionKeys.all,
    queryFn: ({ signal }) => apiFetch<RetentionResponse>('/admin/retention', { signal }),
    // A run in progress is followed until it ends.
    refetchInterval: (query) => (query.state.data?.running ? 3_000 : false),
  })

export const saveRetention = (items: RetentionChange[], etag: string, csrfToken: string) =>
  apiFetch<RetentionResponse>('/admin/retention', { method: 'PUT', body: { items }, ifMatch: etag, csrfToken })

export const runRetention = (csrfToken: string) =>
  apiFetch<{ runId: number }>('/admin/retention/run', { method: 'POST', csrfToken })

// ---- purge ------------------------------------------------------------------------

export type PurgeScopeKind = 'services' | 'filter' | 'all'

export interface PurgeScope {
  kind: PurgeScopeKind
  serviceIds?: string[]
  tags?: string[]
  nameContains?: string
  /** The `digest` of the plan that was reviewed: a purge that is carried out sends it, and the server refuses it when the services changed since. */
  expectDigest?: string
}

export interface PurgeServiceRef {
  id: string
  name: string
  retired?: boolean
}

export interface PurgeTableCount {
  key: string
  title: string
  rows: number
  estimated?: boolean
  error?: string
}

export interface PurgeMetricsPlan {
  enabled: boolean
  selectors: string[]
  series: number | null
  seriesCapped?: boolean
  warning?: string
}

/** A service the request named, as the merged service it stands for. */
export interface PurgeRequestedRef {
  id: string
  name: string
  /** How many services the merged service has: all of them are purged. */
  serviceCount: number
}

export interface PurgeResolvedScope {
  kind: PurgeScopeKind
  /** Every service whose data is removed: all the members of each merged service that was picked. */
  services: PurgeServiceRef[]
  /** The services that were picked (kind `services`), by merged name. */
  requested?: PurgeRequestedRef[]
  serviceCount: number
  /** Identifies the exact set of services; send it back in `scope.expectDigest` to purge. */
  digest?: string
}

export interface PurgePlan {
  scope: PurgeResolvedScope
  /** The exact text to type to apply. */
  confirmWith: string
  tables: PurgeTableCount[]
  totalRows: number
  metrics: PurgeMetricsPlan
}

export interface PurgeRequest {
  scope: PurgeScope
  includeMetrics: boolean
  dryRun: boolean
  confirm?: string
}

export interface PurgeJob {
  jobId: string
  state: 'running' | 'done' | 'failed'
  startedAt: string
  finishedAt: string | null
  by: string
  scope: PurgeResolvedScope
  outcome: {
    tables: { key: string; title: string; deleted: number; error?: string }[]
    metrics: { attempted: boolean; deleted: boolean; warning?: string; error?: string }
    failed: boolean
  } | null
}

export const purgePlan = (scope: PurgeScope, includeMetrics: boolean, csrfToken: string) =>
  apiFetch<{ dryRun: true; plan: PurgePlan }>('/admin/purge', {
    method: 'POST',
    body: { scope, includeMetrics, dryRun: true } satisfies PurgeRequest,
    csrfToken,
  })

export const purgeApply = (scope: PurgeScope, includeMetrics: boolean, confirm: string, csrfToken: string) =>
  apiFetch<{ dryRun: false; jobId: string; state: string }>('/admin/purge', {
    method: 'POST',
    body: { scope, includeMetrics, dryRun: false, confirm } satisfies PurgeRequest,
    csrfToken,
  })

export const purgeJobQuery = (jobId: string | undefined) =>
  queryOptions({
    queryKey: ['admin', 'purge', jobId ?? ''] as const,
    queryFn: ({ signal }) => apiFetch<PurgeJob>(`/admin/purge/${encodeURIComponent(jobId ?? '')}`, { signal }),
    enabled: jobId !== undefined,
    refetchInterval: (query) => (query.state.data?.state === 'running' ? 2_000 : false),
  })
