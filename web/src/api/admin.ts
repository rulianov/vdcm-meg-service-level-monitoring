import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query'
import type { Role } from '@/domain/roles'
import { apiFetch } from './client'
import { queryString, type Page } from './readApi'

/*
 * Admin API: users (internal/auth/http.go), audit log (internal/audit/http.go) and the monitor's own health
 * (internal/selfmon). Shapes follow the Go handlers, which are the source of truth until api/openapi.yaml exists.
 *
 * TODO(M1-12 follow-up): replace these hand-written types with the generated client.
 *
 * Passwords are write-only: no response carries one, and the audit log never stores one.
 */

// ---- users ----------------------------------------------------------------------------

export interface AdminUser {
  id: string
  username: string
  displayName: string
  email: string
  role: Role
  disabled: boolean
  /** Locked out for a while after repeated failed sign-ins. */
  locked: boolean
  createdAt: string
  lastLoginAt: string | null
  passwordChangedAt: string | null
}

export interface UserList {
  items: AdminUser[]
}

export interface UserCreateRequest {
  username: string
  displayName: string
  email?: string
  role: Role
  password: string
}

export interface UserPatch {
  displayName?: string
  email?: string
  role?: Role
  disabled?: boolean
}

export const adminKeys = {
  users: ['admin', 'users'] as const,
  audit: ['admin', 'audit-log'] as const,
  system: ['admin', 'system'] as const,
  summary: ['admin', 'health-summary'] as const,
}

export const usersQuery = () =>
  queryOptions({
    queryKey: adminKeys.users,
    queryFn: ({ signal }) => apiFetch<UserList>('/users', { signal }),
  })

export const createUser = (body: UserCreateRequest, csrfToken: string) =>
  apiFetch<AdminUser>('/users', { method: 'POST', body, csrfToken })

export const updateUser = (id: string, body: UserPatch, csrfToken: string) =>
  apiFetch<AdminUser>(`/users/${encodeURIComponent(id)}`, { method: 'PATCH', body, csrfToken })

/** Ends the user's sessions. The administrator chooses the password; the server never returns it. */
export const resetPassword = (id: string, password: string, csrfToken: string) =>
  apiFetch<AdminUser>(`/users/${encodeURIComponent(id)}/reset-password`, { method: 'POST', body: { password }, csrfToken })

/** `confirm` must be the user name of the account (the server refuses otherwise). */
export const deleteUser = (id: string, confirm: string, csrfToken: string) =>
  apiFetch<undefined>(`/users/${encodeURIComponent(id)}`, { method: 'DELETE', body: { confirm }, csrfToken })

// ---- audit log ------------------------------------------------------------------------

export interface AuditEntry {
  id: string
  at: string
  actor: string
  ip: string
  action: string
  /** The part of the action before the first dot: `vdcm` for `vdcm.create`. */
  category: string
  target: string
  hasBefore: boolean
  hasAfter: boolean
  /** Only on the detail response. */
  before?: unknown
  after?: unknown
}

export interface AuditLogPage extends Page<AuditEntry> {
  /** `total` stops at 10 000; this says it was cut. */
  totalCapped: boolean
}

export interface AuditFacets {
  actors: string[]
  actions: string[]
  categories: string[]
}

export interface AuditFilter {
  actor?: string
  /** An exact action, or a prefix when it ends in `*`. */
  action?: string
  category?: string
  target?: string
  q?: string
  /** RFC 3339; `to` is exclusive. */
  from?: string
  to?: string
}

const filterParams = (f: AuditFilter) => ({
  actor: f.actor,
  action: f.action,
  category: f.category,
  target: f.target,
  q: f.q,
  from: f.from,
  to: f.to,
})

export const auditLogQuery = (filter: AuditFilter) =>
  infiniteQueryOptions({
    queryKey: [...adminKeys.audit, 'list', filter] as const,
    queryFn: ({ pageParam, signal }) =>
      apiFetch<AuditLogPage>(`/audit-log${queryString({ ...filterParams(filter), cursor: pageParam, limit: '50' })}`, { signal }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor,
  })

export const auditEntryQuery = (id: string) =>
  queryOptions({
    queryKey: [...adminKeys.audit, 'entry', id] as const,
    queryFn: ({ signal }) => apiFetch<AuditEntry>(`/audit-log/${encodeURIComponent(id)}`, { signal }),
    staleTime: Infinity, // an audit record never changes
  })

export const auditFacetsQuery = () =>
  queryOptions({
    queryKey: [...adminKeys.audit, 'facets'] as const,
    queryFn: ({ signal }) => apiFetch<AuditFacets>('/audit-log/facets', { signal }),
    staleTime: 60_000,
  })

/** The URL that downloads the filtered log as CSV (a plain link: the browser sends the session cookie). */
export const auditExportUrl = (filter: AuditFilter) => `/api/v1/audit-log/export.csv${queryString(filterParams(filter))}`

// ---- system health --------------------------------------------------------------------

export type OverallStatus = 'ok' | 'degraded' | 'critical'
export type LoopStatus = 'ok' | 'degraded' | 'failing' | 'stale' | 'idle'

export interface HealthIssue {
  code: string
  severity: 'critical' | 'warning'
  message: string
}

/** GET /health-summary: what any signed-in user may see. */
export interface HealthSummary {
  status: OverallStatus
  checkedAt: string
  issues: HealthIssue[]
}

export interface LoopReport {
  name: string
  kind: 'collector' | 'engine'
  critical: boolean
  intervalSeconds: number
  staleAfterSeconds: number
  status: LoopStatus
  lastRunAt: string | null
  lastSuccessAt: string | null
  lastDurationMs: number
  lagSeconds: number
  runs: number
  errors: number
  lastError?: string
  lastErrorAt: string | null
  /** Collector loops: vDCMs that have run this loop, and how many failed their last run. */
  targets?: number
  failingTargets?: number
}

export interface PollStats {
  runs: number
  errors: number
  avgMs: number
  p95Ms: number
  lastMs: number
  lastError?: string
  lastOk: boolean
}

export interface VdcmPollReport {
  id: string
  name?: string
  errorRate: number
  runs: number
  breakerOpen: boolean
  lastError?: string
  lastActivity: string | null
  polls: Record<string, PollStats>
}

export interface WriterStats {
  queuedBytes: number
  queuedChunks: number
  samplesQueued: number
  samplesSent: number
  samplesDropped: number
  samplesRejected: number
  failures: number
  consecutiveFailures: number
  lastSuccess: string | null
  lastError?: string
  targets: number
}

export interface SystemReport extends HealthSummary {
  version: string
  buildTag?: string
  goVersion: string
  startedAt: string
  uptimeSeconds: number
  roles: string[]
  /** Roles this process does not run: their loops are not visible here. */
  absentRoles: string[]
  database: {
    ok: boolean
    latencyMs: number
    error?: string
    schemaVersion: number | null
    migrationsPending: boolean
  }
  tsdb: {
    configured: boolean
    ok: boolean
    latencyMs: number
    error?: string
    writer: WriterStats | null
  }
  loops: LoopReport[]
  vdcms: VdcmPollReport[]
  vdcmsPolled: number
  vdcmsFailing: number
  /** How many results the per-vDCM figures are computed over. */
  observedWindow: number
  notifications: { available: boolean; queue?: { depth: number; oldestAgeSeconds: number; deadLast24h: number } }
  alarms: Record<string, number> | null
}

export const SYSTEM_REFETCH_MS = 15_000

export const systemQuery = () =>
  queryOptions({
    queryKey: adminKeys.system,
    queryFn: ({ signal }) => apiFetch<SystemReport>('/admin/system', { signal }),
    refetchInterval: SYSTEM_REFETCH_MS,
  })

export const healthSummaryQuery = () =>
  queryOptions({
    queryKey: adminKeys.summary,
    queryFn: ({ signal }) => apiFetch<HealthSummary>('/health-summary', { signal }),
    refetchInterval: SYSTEM_REFETCH_MS,
    // The banner is a safety net: a failed check must neither retry noisily nor take the page down.
    retry: false,
  })
