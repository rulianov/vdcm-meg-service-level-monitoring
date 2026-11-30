import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Alarm policy overrides (docs/API_SPEC.md §3.12.7, internal/alarmpolicy). Engineer and above. An override changes
 * how one kind of alarm is classified and timed; it never stops the alarm from being recorded (that is a mask).
 */

/** The settings in force for an alarm kind. */
export interface PolicyValues {
  category: string
  severity: string
  /** Follows the category: major and critical alarms of a service-affecting category put a service in ALARM. */
  serviceAffecting: boolean
  raiseSoakS: number
  clearSoakS: number
  flapCount: number
  flapWindowS: number
  flapHoldS: number
}

export interface PolicyOverride {
  severity: string | null
  category: string | null
  raiseSoakS: number | null
  clearSoakS: number | null
  flapCount: number | null
  flapWindowS: number | null
  flapHoldS: number | null
  /** False: kept, but the defaults apply. */
  enabled: boolean
  note: string
  updatedAt: string
  updatedBy: string
}

export type PolicyField = keyof PolicyValues
export type PolicySource = 'default' | 'override'

export interface PolicyEntry {
  /** `id:<alarm ID>` or `name:<base64url>`; the path segment of the entry. */
  key: string
  typeId?: number
  name: string
  /** False for an alarm the built-in classification does not know. */
  mapped: boolean
  default: PolicyValues
  override: PolicyOverride | null
  effective: PolicyValues
  sources: Record<PolicyField, PolicySource>
  seen?: { total: number; open: number; lastSeen?: string }
  /** Send as `If-Match` when changing or resetting. */
  etag: string
}

export interface Bound {
  min: number
  max: number
}

export interface PolicyBounds {
  raiseSoakS: Bound
  clearSoakS: Bound
  flapCount: Bound
  flapWindowS: Bound
  flapHoldS: Bound
  noteLength: number
}

export interface PolicyList {
  items: PolicyEntry[]
  total: number
  truncated: boolean
  bounds: PolicyBounds
  categories: string[]
  severities: string[]
}

/** The body of a PUT: a field that is null inherits. */
export interface PolicyBody {
  severity: string | null
  category: string | null
  raiseSoakS: number | null
  clearSoakS: number | null
  flapCount: number | null
  flapWindowS: number | null
  flapHoldS: number | null
  enabled: boolean
  note: string
}

export interface PolicyWrite {
  entry: PolicyEntry
  /** Stored alarms that had not cleared and changed severity or category with this write. */
  reclassified: number
  /** False when the request left the override as it was. */
  changed: boolean
}

export const policyKeys = {
  all: ['alarm-policy'] as const,
  list: ['alarm-policy', 'list'] as const,
}

export const policyQuery = () =>
  queryOptions({
    queryKey: policyKeys.list,
    queryFn: ({ signal }) => apiFetch<PolicyList>('/alarm-policy/alarms', { signal }),
    // The catalogue is large and changes when an engineer saves; the page refreshes it itself.
    staleTime: 30_000,
  })

const path = (key: string) => `/alarm-policy/alarms/${encodeURIComponent(key)}`

export const putOverride = (key: string, body: PolicyBody, etag: string, csrfToken: string) =>
  apiFetch<PolicyWrite>(path(key), { method: 'PUT', body, ifMatch: etag, csrfToken })

export const resetOverride = (key: string, etag: string, csrfToken: string) =>
  apiFetch<PolicyWrite>(path(key), { method: 'DELETE', ifMatch: etag, csrfToken })

export const getEntry = (key: string, signal?: AbortSignal) =>
  apiFetch<{ entry: PolicyEntry }>(path(key), signal ? { signal } : {})
