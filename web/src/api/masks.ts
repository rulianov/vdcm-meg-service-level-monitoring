import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Alarm masks (API_SPEC "Alarm masks"). Shapes follow internal/mask/{rule,http,service}.go.
 * All routes need the engineer role. A mask stops a known alarm from being stored: the alarm is
 * neither listed, nor does it change service health or notify.
 */

export const MASK_SCOPES = ['source', 'vdcm', 'service'] as const
export type MaskScopeKind = (typeof MASK_SCOPES)[number]

export interface MaskSelector {
  /** The vDCM alarm ID. */
  alarmId?: number
  /** The alarm name, case-insensitive. At least one of `alarmId` and `name` is required. */
  name?: string
  pid?: number
  port?: number
  /** Exact values of the alarm's measure detail, for example `{ "Source IP": "10.0.0.1" }`. */
  detail?: Record<string, string>
}

export interface MaskTarget {
  kind: MaskScopeKind
  vdcmId?: string
  entityId?: string
  serviceId?: string
}

/** Names behind the ids of the scope, for display. */
export interface MaskScopeRefs {
  vdcmName?: string
  entityName?: string
  entityKind?: string
  entityVdcmName?: string
  /** The name of the merged service the scope's service belongs to. */
  serviceName?: string
  /** How many services that merged service has (absent or 1: the service stands alone). */
  serviceMemberCount?: number
  /** The scope refers to something retired or removed: the mask matches nothing. */
  gone?: boolean
}

export type MaskStatus = 'active' | 'disabled' | 'expired'

export interface Mask {
  id: string
  selector: MaskSelector
  scope: MaskTarget
  reason: string
  createdBy: string
  createdAt: string
  updatedAt: string
  expiresAt: string | null
  enabled: boolean
  /** Observations suppressed since creation (written in batches, so a little behind). */
  hits: number
  lastHitAt: string | null
  status: MaskStatus
  scopeRefs: MaskScopeRefs
}

export interface MaskList {
  items: Mask[]
  total: number
}

/** Body of POST /alarm-masks and /alarm-masks/dry-run (the dry run needs no reason). */
export interface MaskInput {
  selector: MaskSelector
  scope: MaskTarget
  reason?: string
  expiresAt?: string | null
}

export interface DryRunAlarm {
  id: string
  name: string
  severity: string
  state: string
  openedAt: string
  vdcmId: string
  vdcmName: string
  entityId?: string
  entityName?: string
  entityKind?: string
}

export interface DryRunResult {
  scope: {
    kind: MaskScopeKind
    entityCount: number
    vdcms: { id: string; name: string; entities: number; alarms: number }[]
    /** For a service scope: every service it covers (the merged service of the one picked). */
    services?: { id: string; name: string }[]
    truncated?: boolean
  }
  /** Open alarms the mask would close at once. */
  openAlarms: number
  /** The newest 50 of them. */
  alarms: DryRunAlarm[]
  /** Entities with matching open alarms, most first (at most 50). */
  entities: { entityId: string; name: string; kind: string; vdcmId: string; vdcmName: string; alarms: number }[]
}

export interface MaskWriteResult {
  mask: Mask
  /** Open alarms that were closed with the reason `masked`. */
  closedAlarms: number
}

export interface MaskPatch {
  /** A selector or scope replaces the whole one; the hit counters stay with the mask. */
  selector?: MaskSelector
  scope?: MaskTarget
  reason?: string
  enabled?: boolean
  /** An RFC 3339 time sets the expiry, `null` removes it. */
  expiresAt?: string | null
}

export const maskKeys = {
  all: ['alarm-masks'] as const,
  list: () => ['alarm-masks', 'list'] as const,
}

export const masksQuery = () =>
  queryOptions({
    queryKey: maskKeys.list(),
    queryFn: ({ signal }) => apiFetch<MaskList>('/alarm-masks', { signal }),
    refetchInterval: 30_000,
  })

export const dryRunMask = (body: MaskInput, csrfToken: string, signal?: AbortSignal) =>
  apiFetch<DryRunResult>('/alarm-masks/dry-run', { method: 'POST', body, csrfToken, signal })

export const createMask = (body: MaskInput, csrfToken: string) =>
  apiFetch<MaskWriteResult>('/alarm-masks', { method: 'POST', body, csrfToken })

export const patchMask = (id: string, body: MaskPatch, csrfToken: string) =>
  apiFetch<MaskWriteResult>(`/alarm-masks/${encodeURIComponent(id)}`, { method: 'PATCH', body, csrfToken })

export const deleteMask = (id: string, csrfToken: string) =>
  apiFetch<undefined>(`/alarm-masks/${encodeURIComponent(id)}`, { method: 'DELETE', csrfToken })
