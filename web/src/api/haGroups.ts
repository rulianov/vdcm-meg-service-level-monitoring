import { queryOptions } from '@tanstack/react-query'
import type { HaMode } from '@/domain/haMode'
import type { HaGroupType, HaRole } from '@/domain/vdcm'
import { apiFetch } from './client'

/*
 * HA groups (API_SPEC §3.5, `internal/correlation/http.go`). A group is a 1:1 pair or an N:M pool; a pair has an
 * operating mode, `active_standby` (default) or `active_active`. The server only suggests a mode (`modeHint`), it never
 * changes one by itself.
 */

export type { HaGroupType }

export interface HaGroupMember {
  vdcmId: string
  name: string
  role: HaRole
  active: boolean | null
  reachable: boolean
  state: 'active' | 'standby' | 'unreachable' | 'unknown'
}

export interface HaGroup {
  id: string
  name: string
  type: HaGroupType
  /** Absent from a backend older than the mode: active/standby. */
  mode?: HaMode
  detected: boolean
  members: HaGroupMember[]
  spares: number
  spareTotal: number
  activeLegs: string[]
  warning?: string
  /** Where a device reports another peer or role than the group says, and similar; absent from an older backend. */
  warnings?: string[]
  /** `active_active` when the two devices of an active/standby pair look like an active/active pair. A suggestion only. */
  modeHint?: HaMode
  modeHintReason?: string
}

/** A pair uses main and backup, a pool member and spare. */
export type HaMemberRole = Exclude<HaRole, 'standalone'>

export interface HaMemberSpec {
  vdcmId: string
  role: HaMemberRole
}

export interface HaGroupCreateRequest {
  name: string
  type: HaGroupType
  mode?: HaMode
  members: HaMemberSpec[]
}

/** PATCH /ha-groups/{id}: only what changed; `members` is the whole member list and is left alone when absent. */
export interface HaGroupUpdateRequest {
  name?: string
  mode?: HaMode
  members?: HaMemberSpec[]
}

/**
 * A pair or pool the monitor found from what the devices report (GET /ha-groups/suggestions). Nothing is a group until
 * it is confirmed. `reasons`: backup_role (the devices report matching redundancy roles and one names the other as its
 * peer) and declared_roles (two ungrouped devices with a declared role) each justify a suggestion; shared_outputs is
 * supporting evidence only, listed next to one of them (two setups fed by the same sources share outputs too).
 */
export interface HaSuggestion {
  id: string
  type: HaGroupType
  reasons: string[]
  members: { vdcmId: string; name: string; role?: HaMemberRole | '' }[]
  /** The evidence, one sentence per reason. */
  detail: string[]
  sharedOutputs?: number
  ofOutputs?: number
}

/** POST /ha-groups/suggestions/{id}/confirm: both fields optional, the server proposes a name from the members. */
export interface HaSuggestionConfirmRequest {
  name?: string
  mode?: HaMode
}

/** A suggestion an engineer dismissed ("Not a pair"): never proposed again until restored. */
export interface HaDismissedSuggestion {
  id: string
  members: { vdcmId: string; name: string }[]
  note: string
  dismissedBy: string
  dismissedAt: string
}

/** The longest note of a dismissal (the server answers 422 above it). */
export const HA_DISMISS_NOTE_MAX = 500

export const haGroupKeys = { all: ['ha-groups'] as const }

export const haSuggestionsQuery = queryOptions({
  queryKey: [...haGroupKeys.all, 'suggestions'] as const,
  queryFn: ({ signal }) => apiFetch<{ items: HaSuggestion[]; total: number }>('/ha-groups/suggestions', { signal }),
  refetchInterval: 30_000,
})

export const haDismissedQuery = queryOptions({
  queryKey: [...haGroupKeys.all, 'suggestions', 'dismissed'] as const,
  queryFn: ({ signal }) => apiFetch<{ items: HaDismissedSuggestion[]; total: number }>('/ha-groups/suggestions/dismissed', { signal }),
})

export const haGroupsQuery = queryOptions({
  queryKey: haGroupKeys.all,
  queryFn: ({ signal }) => apiFetch<{ items: HaGroup[]; total: number }>('/ha-groups', { signal }),
  refetchInterval: 15_000,
})

export const createHaGroup = (body: HaGroupCreateRequest, csrfToken: string) =>
  apiFetch<HaGroup>('/ha-groups', { method: 'POST', body, csrfToken })

export const updateHaGroup = (id: string, body: HaGroupUpdateRequest, csrfToken: string) =>
  apiFetch<HaGroup>(`/ha-groups/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body,
    csrfToken,
  })

export const deleteHaGroup = (id: string, csrfToken: string) =>
  apiFetch<undefined>(`/ha-groups/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    csrfToken,
  })

/** The only call that turns a detected suggestion into a group. Answers with the new group. */
export const confirmHaSuggestion = (id: string, body: HaSuggestionConfirmRequest, csrfToken: string) =>
  apiFetch<HaGroup>(`/ha-groups/suggestions/${encodeURIComponent(id)}/confirm`, { method: 'POST', body, csrfToken })

/** "Not a pair": the suggestion is not proposed again, whatever its evidence, until it is restored. */
export const dismissHaSuggestion = (id: string, note: string, csrfToken: string) =>
  apiFetch<HaDismissedSuggestion>(`/ha-groups/suggestions/${encodeURIComponent(id)}/dismiss`, {
    method: 'POST',
    body: note.trim() === '' ? {} : { note: note.trim() },
    csrfToken,
  })

/** Undo a dismissal: the suggestion may be proposed again when its evidence is still there. */
export const restoreHaSuggestion = (id: string, csrfToken: string) =>
  apiFetch<undefined>(`/ha-groups/suggestions/dismissed/${encodeURIComponent(id)}`, { method: 'DELETE', csrfToken })

/** The mode of a group as the UI reads it. */
export const modeOf = (g: Pick<HaGroup, 'mode'>): HaMode => g.mode ?? 'active_standby'
