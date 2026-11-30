import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Monitoring readiness of a vDCM (API_SPEC §3.10a, internal/readiness): what the monitor needs switched on to see the
 * device (its alarms, the thumbnail service, the metrics exposure of the REST agent) and a way to switch it on.
 * Viewers get the state per item; engineers also get the reasons and the exact request, may check a device live and
 * may switch thumbnails and metrics on; switching alarms on is for administrators. No credential appears in these shapes.
 */

export const READINESS_ITEMS = ['alarms', 'thumbnails', 'metrics'] as const
export type ReadinessItem = (typeof READINESS_ITEMS)[number]

export const ITEM_LABEL: Record<ReadinessItem, string> = {
  alarms: 'Alarms',
  thumbnails: 'Thumbnails',
  metrics: 'Metrics exposure',
}

/** The setting each item switches, in words, for the confirmation dialog. */
export const ITEM_CHANGE: Record<ReadinessItem, string> = {
  alarms: 'Alarm settings: set enable and enableNorthbound on every alarm of the default audit profile that is off (only those).',
  thumbnails: 'Node configuration, Thumbnail: set enable to true.',
  metrics: 'REST configuration (RestConfig): set ApiMetricsMode from Disabled to DataPreloadAndParse, so the REST metric calls answer instead of 409.',
}

export type ReadinessState = 'ok' | 'needs_enable' | 'unknown' | 'not_supported'

export interface ReadinessItemState {
  item: ReadinessItem
  label: string
  state: ReadinessState
  /** Stable code; typed as string because a newer backend may add codes. Engineers only. */
  reasonCode?: string
  reason?: string
  current?: string
  wanted?: string
  /** The request that switching the item on would write. */
  change?: string
  /** `audit`, `rest_config`, `live` or `none`. */
  source: string
  checkedAt: string | null
}

export interface ReadinessVdcm {
  id: string
  name: string
  mgmtHost: string
  enabled: boolean
  /** Engineers only. */
  hasPrivilegedCredential?: boolean
}

export interface Readiness {
  vdcm: ReadinessVdcm
  overall: ReadinessState
  canEnable: boolean
  /** Why not: `vdcm_disabled`, `rest_down`, `no_privileged_credential`, `no_master_key`. */
  canEnableCode?: string
  canEnableReason?: string
  items: ReadinessItemState[]
  checked: boolean
}

export type RunItemStatus = 'done' | 'unchanged' | 'failed' | 'unverified' | 'planned'

export interface RunChange {
  scope: string
  name: string
  before: string
  after: string
  error?: string
}

export interface RunItem {
  item: ReadinessItem
  label: string
  status: RunItemStatus
  message: string
  before?: string
  after?: string
  changes?: RunChange[]
}

export interface Refusal {
  code: string
  message: string
}

export interface RunResult {
  vdcm: { id: string; name: string; mgmtHost: string; enabled: boolean }
  dryRun: boolean
  /** The most serious item status, or `refused`. */
  status: RunItemStatus | 'refused'
  refused?: Refusal
  items: RunItem[]
  readiness?: Readiness
}

export interface EnableRequest {
  items: ReadinessItem[]
  confirm: boolean
  reason: string
  dryRun?: boolean
}

export interface BulkResult {
  dryRun: boolean
  items: ReadinessItem[]
  results: RunResult[]
  totals: { vdcms: number; done: number; unchanged: number; planned: number; failed: number; unverified: number; refused: number }
}

export const MAX_BULK = 50

export const readinessKeys = {
  all: ['readiness'] as const,
  detail: (vdcmId: string) => ['readiness', vdcmId] as const,
}

export const vdcmReadinessQuery = (vdcmId: string) =>
  queryOptions({
    queryKey: readinessKeys.detail(vdcmId),
    queryFn: ({ signal }) => apiFetch<Readiness>(`/vdcms/${encodeURIComponent(vdcmId)}/readiness`, { signal }),
    // Stored facts: they change with the hourly audit and after a switch-on, so no polling.
    staleTime: 30_000,
  })

/** Engineer and above. Reads the device with the read credential and writes nothing. */
export const checkReadiness = (vdcmId: string, csrfToken: string) =>
  apiFetch<Readiness>(`/vdcms/${encodeURIComponent(vdcmId)}/readiness/check`, { method: 'POST', csrfToken })

/** Engineer and above (administrator when `alarms` is included, except for a dry run). It can take several seconds. */
export const enableReadiness = (vdcmId: string, body: EnableRequest, csrfToken: string) =>
  apiFetch<RunResult>(`/vdcms/${encodeURIComponent(vdcmId)}/readiness/enable`, { method: 'POST', body, csrfToken })

export const enableReadinessMany = (vdcmIds: string[], body: EnableRequest, csrfToken: string) =>
  apiFetch<BulkResult>('/vdcms/readiness/enable', { method: 'POST', body: { ...body, vdcmIds }, csrfToken })
