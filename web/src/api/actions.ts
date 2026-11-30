import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Redundancy actions of a service (API_SPEC §3.3, "Redundancy actions"; internal/actions). Operators list them,
 * engineers run them. Switching writes to the vDCM with its privileged credential, which the API never shows.
 */

export type ActionKind = 'switch_leg' | 'activate_input' | 'switch_processing'
export type ActionLevel = 'input' | 'output' | 'processing' | 'device'
export type LegRole = 'main' | 'backup' | 'alternate'

/** Why an action cannot run. Unknown codes from a newer backend are shown by their `reason` text. */
export type ReasonCode =
  | 'device_unreachable'
  | 'device_disabled'
  | 'no_privileged_credential'
  | 'already_active'
  | 'ambiguous'
  | 'not_supported'
  | 'active_active'

export interface ActionLeg {
  role: LegRole
  label: string
  entityId?: string
}

export interface ActionEntity {
  entityId: string
  kind: string
  label: string
}

export interface RedundancyAction {
  id: string
  /** The service whose plan the action came from: for a merged service the member that owns it. Run the action on it. */
  serviceId?: string
  kind: ActionKind
  level: ActionLevel
  /** Button text, e.g. "Use input 233.33.1.2:50000 on MUX 01". */
  title: string
  /** What changes on which device. */
  description: string
  vdcmId: string
  vdcmName: string
  entity: ActionEntity
  /** The leg that carries the service now (empty label when unknown) and the leg this action activates. */
  from: ActionLeg
  to: ActionLeg
  currentlyActive: boolean
  /**
   * Where `currentlyActive` came from: `rest` or `gauge` (the live state of the groups, as the header reads it) or `edge` (the last inventory's edge,
   * which can be minutes old: unconfirmed). Absent from an older server and in the legacy model.
   */
  activeBasis?: 'rest' | 'gauge' | 'edge'
  hopLeg: string
  hopActive: boolean
  /** `active_active` when the device is one of an active/active pair: both carry the service, so `hopActive` false means down, not standby. */
  haMode?: 'active_active'
  available: boolean
  /** One of `ReasonCode`; typed as string because a newer backend may add codes. */
  reasonCode?: string
  reason?: string
  warnings?: string[]
}

export interface ActionList {
  serviceId: string
  pathVersion: number
  computedAt: string
  /** The moment of the live state the list was planned from (the `liveAt` of the path); absent in the legacy model and when no live graph was available. */
  liveAt?: string
  /** True for engineers and admins; operators see the list read-only. */
  canExecute: boolean
  items: RedundancyAction[]
  total: number
}

export interface ActionState {
  active: ActionLeg
  legs: ActionLeg[]
  detail?: string
}

export type ActionStatus = 'done' | 'failed' | 'unverified'

export interface ActionOutcome {
  status: ActionStatus
  dryRun: boolean
  /** True when a request was sent to the device. */
  changed: boolean
  message: string
  action: RedundancyAction
  before?: ActionState
  after?: ActionState
  payload?: string
  warnings?: string[]
  at: string
}

/** Where a switch was asked for; the audit log records it (`via`). */
export type ActionVia = 'path' | 'panel'

export interface ExecuteRequest {
  confirm: boolean
  /** Optional note for the audit log (at most 500 characters). The UI does not ask for one. */
  reason?: string
  via?: ActionVia
  dryRun?: boolean
}

export const actionKeys = {
  list: (serviceId: string) => ['services', 'actions', serviceId] as const,
}

export const serviceActionsQuery = (serviceId: string) =>
  queryOptions({
    queryKey: actionKeys.list(serviceId),
    queryFn: ({ signal }) => apiFetch<ActionList>(`/services/${encodeURIComponent(serviceId)}/actions`, { signal }),
    // The list is cheap but only changes with the inventory (minutes) and after an action: no polling.
    staleTime: 15_000,
  })

/** Engineer and above. Reads the device, switches, reads it again: it can take several seconds. */
export const runServiceAction = (serviceId: string, actionId: string, body: ExecuteRequest, csrfToken: string, signal?: AbortSignal) =>
  apiFetch<ActionOutcome>(`/services/${encodeURIComponent(serviceId)}/actions/${encodeURIComponent(actionId)}`, {
    method: 'POST',
    body,
    csrfToken,
    ...(signal && { signal }),
  })
