import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * GET /correlation/explain?entityId= (API_SPEC §3.5, `internal/correlation/explain.go`): why an input was matched to its
 * upstream, or left without one. Read only, computed on the stored state.
 */

export interface ExplainEntity {
  entityId: string
  vdcmId: string
  vdcmName: string
  kind: string
  name: string
  address?: string
}

export interface ExplainKey {
  type: string
  value: string
  confidence: number
  skipped?: 'non_identifying'
  holders?: number
}

export type CandidateFate =
  | 'kept'
  | 'same_device'
  | 'not_complementary'
  | 'rejected'
  | 'label_only'
  | 'sender_other'
  | 'below_min_confidence'
  | 'other_group'
  | 'loopback'
  | ''

export interface ExplainCandidate {
  output: string
  vdcmId: string
  matched: string[]
  fate: CandidateFate
  confidence?: number
  status?: string
  sender?: { named: string[]; state: string; address?: string }
}

export interface ExplainLinkStep {
  from: ExplainEntity
  status: string
  confidence: number
  resolution: string
  method: '' | 'direct' | 'backup_group'
  result: 'joined' | 'receiver' | 'not_joined'
  reason?: string
  outputServices: string[]
  inputServices: string[]
}

export interface Explained {
  input: ExplainEntity
  class: string
  trace: { keys: ExplainKey[]; candidates: ExplainCandidate[]; named?: string[]; resolution: string }
  links: ExplainLinkStep[]
  tsBackup?: { role: 'main' | 'backup'; main: string; backups: string[] }
  candidates: Record<string, ExplainEntity>
  summary: string[]
}

export const explainQuery = (entityId: string) =>
  queryOptions({
    queryKey: ['correlation', 'explain', entityId] as const,
    queryFn: ({ signal }) => apiFetch<Explained>(`/correlation/explain?entityId=${encodeURIComponent(entityId)}`, { signal }),
    staleTime: 30_000,
  })

/** What a candidate's fate means, in words. */
export const FATE_TEXT: Record<string, string> = {
  kept: 'linked',
  same_device: 'dropped: it is on the same device',
  not_complementary: 'dropped: SRT/RIST modes or stream IDs do not pair',
  rejected: 'dropped: an operator rejected this link',
  label_only: 'dropped: only the channel ID matches and another sender is backed by an address',
  sender_other: 'dropped: the input names another sender address',
  below_min_confidence: 'dropped: confidence below 0.60',
  other_group: 'dropped: an operator pinned a sender of another group',
  loopback: 'dropped: the input names its own device as the sender',
}

/*
 * GET /correlation/identity (API_SPEC §3.5, `internal/correlation/identity_basis.go`): what makes the monitor believe a service is one
 * programme, and how far to trust it. `unreliable=true` lists only the services without a reliable identity.
 */
export interface ServiceIdentity {
  serviceId?: string
  anchor: string
  name: string
  basis: 'sync_id' | 'channel_id' | 'name' | 'generic_name' | 'anchor'
  confidence: number
  reliable: boolean
  generated: boolean
  reasons: string[]
  vdcms: string[]
}

export interface IdentityReport {
  counts: Record<string, number>
  unreliable: number
  services: number
  total: number
  items: ServiceIdentity[]
}

export const identityQuery = (unreliableOnly: boolean) =>
  queryOptions({
    queryKey: ['correlation', 'identity', unreliableOnly],
    queryFn: ({ signal }) => apiFetch<IdentityReport>(`/correlation/identity?limit=1000${unreliableOnly ? '&unreliable=true' : ''}`, { signal }),
    staleTime: 30_000,
  })

/*
 * GET/POST /correlation/overrides, PATCH and DELETE /correlation/overrides/{id} (API_SPEC §3.6, `internal/correlation/overrides_http.go`): the operator's
 * statements about services. `different_programme` and `one_programme` are about entities of one vDCM and are decided by the single-device
 * builder (docs/DESIGN_PROGRAMME_LEVEL.md section 8, P4); `same_service` and `never_merge` join and keep apart services across vDCMs.
 * Reading needs the viewer role, writing the engineer role.
 */
export type OverrideType = 'different_programme' | 'one_programme' | 'same_service' | 'never_merge'

export const OVERRIDE_TYPE_LABEL: Record<OverrideType, string> = {
  different_programme: 'Different programmes',
  one_programme: 'One programme',
  same_service: 'Same service',
  never_merge: 'Never merge',
}

/** What the engine made of a programme override. */
export type OverrideResult = 'applied' | 'already' | 'overridden' | 'not_possible' | 'no_entities'

export interface OverrideEntity {
  entityId: string
  kind: string
  name: string
  vdcmId: string
  vdcmName: string
  removed?: boolean
}

export interface OverrideItem {
  id: string
  type: OverrideType
  entities: OverrideEntity[]
  createdBy: string
  createdAt: string
  /** Only for the two programme kinds, and only when the engine runs in the answering process. */
  result?: OverrideResult
  reason?: string
  /** The override that wins over this one (`overridden`). */
  by?: string
  sentence?: string
  /** The name the operator gave to the service of a `one_programme` override; absent: the automatic name. */
  serviceName?: string
  /** The service that holds the entities has that name (with a `result`). */
  named?: boolean
  /** Why the name is not used although the override is applied. */
  nameNote?: string
}

/** The longest service name the server accepts (characters, after trimming). */
export const SERVICE_NAME_MAX = 120

/** What is wrong with a service name, in words for the operator; `undefined` when it is fine (the server checks again). Empty is fine: no name. */
export function serviceNameProblem(name: string): string | undefined {
  const n = name.trim()
  if (Array.from(n).length > SERVICE_NAME_MAX) return `At most ${String(SERVICE_NAME_MAX)} characters.`
  if (/[\p{Cc}\u2028\u2029]/u.test(n)) return 'No line breaks, tabs or other control characters.'
  return undefined
}

export interface OverrideList {
  items: OverrideItem[]
  total: number
}

export interface OverrideCreated {
  override: OverrideItem
  /** The same override existed already; nothing was stored. */
  existing: boolean
  /** The ids of the older overrides this one contradicts and now hides (the newer wins). */
  supersedes: string[]
}

export const overrideKeys = { all: ['correlation', 'overrides'] as const }

export const overridesQuery = () =>
  queryOptions({
    queryKey: overrideKeys.all,
    queryFn: ({ signal }) => apiFetch<OverrideList>('/correlation/overrides', { signal }),
    staleTime: 10_000,
  })

export const createOverride = (body: { type: OverrideType; entityIds: string[]; serviceName?: string }, csrfToken: string) =>
  apiFetch<OverrideCreated>('/correlation/overrides', { method: 'POST', body, csrfToken })

export interface OverrideUpdated {
  override: OverrideItem
  /** False when the override had that name already: nothing was written. */
  changed: boolean
}

/** Sets the service name of a `one_programme` override; `null` gives the automatic name back at the next run of the engine. */
export const updateOverrideName = (id: string, serviceName: string | null, csrfToken: string) =>
  apiFetch<OverrideUpdated>(`/correlation/overrides/${encodeURIComponent(id)}`, { method: 'PATCH', body: { serviceName }, csrfToken })

export const deleteOverride = (id: string, csrfToken: string) =>
  apiFetch<{ id: string; removed: boolean }>(`/correlation/overrides/${encodeURIComponent(id)}`, { method: 'DELETE', csrfToken })
