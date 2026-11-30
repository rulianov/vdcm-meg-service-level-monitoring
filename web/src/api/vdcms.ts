import { queryOptions } from '@tanstack/react-query'
import type { HealthState } from '@/domain/health'
import type { HaGroupType, HaRole, HaState, Product, ReachabilityState, TlsMode } from '@/domain/vdcm'
import { matchModeParams } from '@/lib/matchMode'
import { apiFetch } from './client'

/*
 * Device registry API (API_SPEC §2 `Vdcm`, §3.5). Shapes follow internal/registry/http.go, which is the
 * source of truth until api/openapi.yaml exists.
 *
 * TODO(M1-12 follow-up): replace these hand-written types with the generated client.
 *
 * Secrets are write-only: responses carry `passwordSet`, never a password.
 */

/** How often the list and detail queries refetch until the WebSocket feed exists. */
export const VDCM_REFETCH_MS = 15_000

export interface VdcmCredentialOut {
  username: string
  passwordSet: boolean
}

export interface Vdcm {
  id: string
  name: string
  mgmtHost: string
  restPort: number
  metricsServicePort: number
  metricsHostPort: number
  tls: { mode: TlsMode; fingerprint?: string }
  credentials: { read: VdcmCredentialOut; privileged?: VdcmCredentialOut }
  ha: {
    groupId: string | null
    role: HaRole
    /** Added with the single-place HA model; absent from an older backend (the UI derives them from groupId and role). */
    groupName?: string
    groupType?: HaGroupType
    state?: HaState
    warnings?: string[]
  }
  deviceName?: string
  swVersion?: string
  health: HealthState
  reachability: {
    rest: ReachabilityState
    serviceMetrics: ReachabilityState
    hostMetrics: ReachabilityState
    since?: string
  }
  nodeActiveState?: string
  lastDiscoveryAt?: string
  tags: string[]
  /** vDCM or MEG: a label chosen when the device is added. */
  product: Product
  /** What the device itself reported in discovery, raw; absent before the first discovery. */
  nodeType?: string
  enabled: boolean
  createdAt: string
}

export interface VdcmList {
  items: Vdcm[]
  total: number
}

/** Server-side list filters. The registry accepts one value per field; `tag` is matched without regard to case. */
export interface VdcmFilter {
  health?: string
  haGroupId?: string
  tag?: string
  q?: string
  /** How `q` is matched: as whole words, or as a regular expression (lib/matchMode.ts). */
  qWord?: true
  qRegex?: true
  product?: Product
}

export interface CredentialIn {
  username: string
  password: string
}

/** POST /vdcms and POST /vdcms/test. */
export interface VdcmCreateRequest {
  name?: string
  mgmtHost: string
  restPort?: number
  metricsServicePort?: number
  metricsHostPort?: number
  tls: { mode: TlsMode; fingerprint?: string }
  credentials: { read: CredentialIn; privileged?: CredentialIn }
  /** Not sent by the UI any more: membership is edited in the HA group dialog. Kept for the API's sake. */
  ha?: { groupId?: string; role: HaRole }
  tags?: string[]
  product?: Product
  enabled?: boolean
}

/** PATCH /vdcms/{id}: only changed fields; a password is sent only when the user typed one. */
export interface VdcmUpdateRequest {
  name?: string
  mgmtHost?: string
  restPort?: number
  metricsServicePort?: number
  metricsHostPort?: number
  tls?: { mode?: TlsMode; fingerprint?: string }
  credentials?: {
    read?: { username?: string; password?: string }
    privileged?: { username?: string; password?: string }
  }
  removePrivileged?: boolean
  ha?: { role?: HaRole }
  tags?: string[]
  product?: Product
  enabled?: boolean
}

export interface TestStep {
  name: string
  ok: boolean
  detail: string
  durationMs: number
}

export interface TestResult {
  ok: boolean
  steps: TestStep[]
  fingerprint?: string
  appState?: string
  restGroup?: string
  deviceName?: string
  nodeUuid?: string
  version?: string
  haRole?: string
}

export interface DiscoverResponse {
  status: string
}

// ---- query keys and options -----------------------------------------------------------

export const vdcmKeys = {
  all: ['vdcms'] as const,
  lists: () => ['vdcms', 'list'] as const,
  list: (filter: VdcmFilter) => ['vdcms', 'list', filter] as const,
  detail: (id: string) => ['vdcms', 'detail', id] as const,
}

function queryString(filter: VdcmFilter): string {
  const params = new URLSearchParams()
  for (const key of ['health', 'haGroupId', 'tag', 'q'] as const) {
    const value = filter[key]
    if (value !== undefined && value !== '') params.set(key, value)
  }
  for (const [k, v] of Object.entries(matchModeParams(filter))) params.set(k, v)
  if (filter.product !== undefined) params.set('product', filter.product)
  const text = params.toString()
  return text === '' ? '' : `?${text}`
}

export const vdcmsQuery = (filter: VdcmFilter = {}) =>
  queryOptions({
    queryKey: vdcmKeys.list(filter),
    queryFn: ({ signal }) => apiFetch<VdcmList>(`/vdcms${queryString(filter)}`, { signal }),
    refetchInterval: VDCM_REFETCH_MS,
  })

export const vdcmQuery = (id: string) =>
  queryOptions({
    queryKey: vdcmKeys.detail(id),
    queryFn: ({ signal }) => apiFetch<Vdcm>(`/vdcms/${encodeURIComponent(id)}`, { signal }),
    refetchInterval: VDCM_REFETCH_MS,
  })

// ---- mutations (engineer and above; all need the CSRF token) --------------------------

const path = (id: string) => `/vdcms/${encodeURIComponent(id)}`

export const createVdcm = (body: VdcmCreateRequest, csrfToken: string) =>
  apiFetch<Vdcm>('/vdcms', { method: 'POST', body, csrfToken })

export const updateVdcm = (id: string, body: VdcmUpdateRequest, csrfToken: string) =>
  apiFetch<Vdcm>(path(id), { method: 'PATCH', body, csrfToken })

export const deleteVdcm = (id: string, csrfToken: string) =>
  apiFetch<undefined>(path(id), { method: 'DELETE', csrfToken })

/** Tests an unsaved definition. */
export const testVdcmDefinition = (body: VdcmCreateRequest, csrfToken: string) =>
  apiFetch<TestResult>('/vdcms/test', { method: 'POST', body, csrfToken })

/** Tests the stored definition. */
export const testStoredVdcm = (id: string, csrfToken: string) =>
  apiFetch<TestResult>(`${path(id)}/test`, { method: 'POST', csrfToken })

/** Queues an immediate discovery: 202 `{status: "queued"}`, or 503 when discovery is not running. */
export const rediscoverVdcm = (id: string, csrfToken: string) =>
  apiFetch<DiscoverResponse>(`${path(id)}/discover`, { method: 'POST', csrfToken })
