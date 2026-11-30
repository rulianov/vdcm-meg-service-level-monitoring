import { queryOptions } from '@tanstack/react-query'
import { API_BASE, apiFetch } from './client'

/*
 * Rebuild of discovery, services and paths (API_SPEC §3.12.9, docs/DESIGN_REBUILD_DISCOVERY.md). Shapes follow internal/rebuild/model.go.
 * Admin only. Not a wipe: service IDs and their history stay, user-made settings are never deleted, devices are only read.
 */

export interface RebuildOptions {
  /** Read every enabled device again first (read-only requests). */
  rediscover: boolean
  /** Form the services as a fresh installation would, instead of keeping the groupings the engine's sticky rules hold. */
  regroup: boolean
}

export interface RebuildServiceRef {
  id: string
  name: string
}

export type RebuildCause = 'pending' | 'history'

export interface RebuildServiceChange {
  id: string
  name: string
  newName?: string
  added: number
  removed: number
  devices: string[]
  cause: RebuildCause
}

export interface RebuildNewService {
  name: string
  members: number
  devices: string[]
  from: RebuildServiceRef[]
  cause: RebuildCause
}

export interface RebuildRetired {
  id: string
  name: string
  /** id is '' when the successor is created by the run. */
  forwardTo: RebuildServiceRef | null
  cause: RebuildCause
}

export interface RebuildCount {
  key: string
  label: string
  count: number
}

export interface RebuildPathRef {
  /** '' for a service the run creates. */
  serviceId: string
  name: string
  version: number
}

export interface RebuildJobSummary {
  id: string
  state: 'running' | 'done' | 'failed' | 'interrupted'
  requestedBy: string
  options: RebuildOptions
  startedAt: string
  finishedAt: string | null
  error: string
}

export interface RebuildPlan {
  options: RebuildOptions
  computedAt: string
  model: string
  digest: string
  confirmWith: string
  inventory: {
    devices: number
    devicesEnabled: number
    entities: number
    servicesLive: number
    servicesRetired: number
    pathVersions: number
    oldestDiscovery: string | null
    newestDiscovery: string | null
  }
  services: {
    live: number
    after: number
    unchanged: number
    changed: RebuildServiceChange[]
    created: RebuildNewService[]
    retired: RebuildRetired[]
    forwardsMoved: number
  }
  paths: { services: number; unchanged: number; empty: number; new: RebuildPathRef[] }
  kept: RebuildCount[]
  history: RebuildCount[]
  notes: string[]
  running: RebuildJobSummary | null
}

export interface RebuildStep {
  id: 'snapshot' | 'discover' | 'sync' | 'group' | 'paths' | 'verify'
  label: string
  state: 'pending' | 'running' | 'done' | 'skipped' | 'failed'
  detail: string
  startedAt: string | null
  finishedAt: string | null
}

export interface RebuildResult {
  devices: number
  discovered: number
  discoverFailed: number
  servicesCreated: number
  servicesUpdated: number
  servicesRetired: number
  forwardsMoved: number
  pathsNew: number
  pathsUnchanged: number
  /** What a fresh computation would still change after the run (0: none). */
  remaining: number
  settled: boolean
}

export interface RebuildJob extends RebuildJobSummary {
  plan: { digest: string; servicesLive: number; changed: number; created: number; retired: number; pathsNew: number; forwardsMoved: number }
  steps: RebuildStep[]
  result: RebuildResult | null
  hasSnapshot: boolean
}

export const rebuildPlan = (options: RebuildOptions, csrfToken: string) =>
  apiFetch<RebuildPlan>('/admin/rebuild/plan', { method: 'POST', body: options, csrfToken })

export const rebuildStart = (options: RebuildOptions, digest: string, confirm: string, csrfToken: string) =>
  apiFetch<RebuildJob>('/admin/rebuild', { method: 'POST', body: { ...options, digest, confirm }, csrfToken })

export const rebuildJobsQuery = () =>
  queryOptions({
    queryKey: ['admin', 'rebuild', 'jobs'] as const,
    queryFn: ({ signal }) => apiFetch<{ items: RebuildJobSummary[] }>('/admin/rebuild/jobs', { signal }),
  })

export const rebuildJobQuery = (id: string | undefined) =>
  queryOptions({
    queryKey: ['admin', 'rebuild', 'job', id ?? ''] as const,
    queryFn: ({ signal }) => apiFetch<RebuildJob>(`/admin/rebuild/jobs/${encodeURIComponent(id ?? '')}`, { signal }),
    enabled: id !== undefined,
    refetchInterval: (query) => (query.state.data?.state === 'running' ? 1_500 : false),
  })

/** The snapshot point of a run, as a file to save. */
export const rebuildSnapshotUrl = (id: string) => `${API_BASE}/admin/rebuild/jobs/${encodeURIComponent(id)}/snapshot`
