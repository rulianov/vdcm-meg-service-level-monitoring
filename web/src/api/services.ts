import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query'
import { normaliseRef } from '@/domain/netEndpoint'
import { matchModeParams } from '@/lib/matchMode'
import { apiFetch } from './client'
import { READ_REFETCH_MS, queryString, type EntityRef, type Page } from './readApi'
import type { PathSplice } from './path'
import type { ServiceRelation } from './relations'

/** One open alarm in the words of a service (`worstIssue`, `/services/{id}/issues` is AlarmItem instead). */
export interface Issue {
  alarmId: string
  title: string
  severity: string
  where: EntityRef
  since: string
}

export interface VdcmTag {
  id: string
  name: string
}

/** One member service of a merged service, as the breakdown shows it. */
export interface MemberBrief {
  id: string
  name: string
  functions: string[]
  health: string
  alarmCount: number
  /** Names of the devices the member runs on. */
  devices: string[]
}

/**
 * Protection of a service (`redundancy` on a service of the list and the detail, docs/API_SPEC.md "Protection view"): three
 * separate statements, never one word. Present only when the server runs the groups model and has the path of the service.
 */
export type ProtectionStatus = 'protected' | 'degraded' | 'lost' | 'unknown' | 'none'
export type OnAir = 'main' | 'backup' | 'alternate' | 'unknown'

/** One thing that protects the service: a standby device, a redundancy group with backup legs, a merge. */
export interface ProtectionLayer {
  kind: 'device' | 'group' | 'merge' | (string & {})
  /** The group level: input_ts, input_url, svc_alternate, out_alternate, ... */
  level?: string
  backups: number
  status: ProtectionStatus
  /** Absent or `unknown` for an `input_url` layer: the device never says which URL is in use, so such a layer is passive and never feeds a chip. */
  onAir?: OnAir
  /** Revertive, NonRevertive, Floating or Mixed, as the device says. */
  mode?: string
}

export interface ProtectionLeg {
  label?: string
  role: string
  index: number
  /** ok | degraded | lost | unknown | n/a */
  health: string
  carrying: boolean
}

/** A device of the service that holds a group or sits in an HA stage, with its own state (independent of its pair). */
export interface ProtectionDevice {
  id: string
  name: string
  role: 'main' | 'backup'
  /** On air; false is standby. */
  carrying: boolean
  /** The input the device takes: main, backup, alternate, unknown; absent for a device that holds no group. */
  input?: OnAir
  health: string
  reachable: boolean
  status?: ProtectionStatus
  legs?: ProtectionLeg[]
}

/** The URLs of an ABR2TS HTTP source: main, backup, secondary main and secondary backup (the last two are backup CDNs); `of` is 4. */
export interface ProtectionUrls {
  configured: number
  of: number
}

export interface ServiceRedundancy {
  status: ProtectionStatus
  /** Standby devices plus the backup legs of the deepest group. */
  backups: number
  /** Absent when `status` is `none`, and for a service whose only redundancy is the URLs of its source (the device never says which URL is active). */
  onAir?: OnAir
  /** Present whenever the service has an `input_url` group. In a service with a reported switch too, status, backups and `onAir` come from the switch only. */
  urls?: ProtectionUrls
  /** What carries when on a backup, in a few words ("MUX 01: backup input 233.33.1.2:50000"). */
  by?: string[]
  mode?: string
  layers: ProtectionLayer[]
  devices: ProtectionDevice[]
}

/**
 * How far the identity of a service can be trusted (docs/DESIGN_PROGRAMME_LEVEL.md sections 6 and 8): what the correlation engine based it on
 * and the confidence it stored. Absent until the engine has assessed the service and from an older server. For a merged service the least
 * reliable member speaks (`service` names it).
 */
export interface ServiceIdentityInfo {
  basis: 'sync_id' | 'channel_id' | 'name' | 'generic_name' | 'anchor' | (string & {})
  confidence: number
  /** Confidence 0.70 or more. */
  reliable: boolean
  reason: string
  service?: string
}

export interface ServiceSummary {
  id: string
  name: string
  channelId?: string
  health: string
  healthSince: string
  protected: boolean
  functions: string[]
  vdcms: VdcmTag[]
  worstIssue?: Issue
  alarmCount: number
  tags: string[]
  /** Why a protected service is WARNING when no alarm says so: a backup leg or backup input carries it. */
  notes?: string[]
  /** The union of the tags of its devices (case-insensitively distinct); empty or absent when none has a tag. */
  deviceTags?: string[]
  /**
   * The merged service: services that read the same input service are one entry. `id` is then the canonical id (the
   * smallest member id; every member id opens the same page). A service that shares its input with nobody has
   * `memberCount` 1 and nothing in `members` and `names`.
   */
  memberCount: number
  /** The breakdown, worst first; empty for a single service, capped (`membersTruncated`). */
  members: MemberBrief[]
  membersTruncated?: boolean
  /** The other distinct names of the members, when they are not all the same. */
  names: string[]
  /** Members per health state, e.g. `{ OK: 3, ALARM: 1 }`. */
  healthCounts: Record<string, number>
  /**
   * The services this one is the backup of, or is backed up by, when the backup carries a different programme
   * (docs/PROPOSAL_BACKUP_SERVICE.md). Absent or empty for every other service: those render as before.
   */
  relations?: ServiceRelation[]
  /** The protection and on-air state of the service; absent when the server does not say (legacy model, no path). */
  redundancy?: ServiceRedundancy
  identity?: ServiceIdentityInfo
}

/**
 * One channel in the service list (`GET /services?group=channel`): every instance of it, on whatever
 * gateways or outputs carry it, with the health and issue of the worst one.
 */
export interface ServiceGroup {
  key: string
  name: string
  channelId?: string
  health: string
  healthSince: string
  functions: string[]
  vdcms: VdcmTag[]
  worstIssue?: Issue
  alarmCount: number
  notes?: string[]
  /** The union of the tags of its instances' devices. */
  deviceTags?: string[]
  count: number
  /** The instances, worst first. */
  services: ServiceSummary[]
}

export interface ServiceMember extends EntityRef {
  role: string
  attrs?: Record<string, unknown>
  /** The member services the entity belongs to (the shared input belongs to all of them). */
  serviceIds?: string[]
}

export interface ServiceDetail {
  /** The id the request asked for; `service.id` is the canonical one. */
  requestedId?: string
  /** Set when the requested service was retired because it was merged into this one (GET /services/{id}). */
  forwardedFrom?: { id: string; name: string }
  /** Set when the service was retired without being merged into another (GET /services/{id}); its health is the UNKNOWN it was reset to. */
  retiredAt?: string
  /** With `retiredAt`: the live service that holds at least half of the retired one's members. */
  successor?: { id: string; name: string }
  service: ServiceSummary
  members: ServiceMember[]
  /** The same as `service.deviceTags`, at the top level. */
  deviceTags?: string[]
  /** The same as `service.relations`, if the server puts them at the top level of the detail. */
  relations?: ServiceRelation[]
  /** The splice channels of the service (an output service with DPI or LSS configured), live; absent when it has none. */
  splice?: PathSplice[]
  /** Any splice channel is in insertion now. Information only: it never changes the health. */
  splicing?: boolean
}

/** Functions the backend emits (internal/service/build.go). */
export const SERVICE_FUNCTIONS = [
  'passthrough',
  'protocol_conversion',
  'descrambling',
  'transcode',
  'encode',
  'abr',
  'hls',
  'dash',
  'cmaf',
  'decode',
] as const

export interface ServiceFilter {
  state?: readonly string[]
  q?: string
  /** How `q` is matched: as whole words, or as a regular expression (lib/matchMode.ts). */
  qWord?: true
  qRegex?: true
  vdcmId?: string
  function?: readonly string[]
  /** Service tag (the server matches it without regard to case). */
  tag?: string
  /** Only the services whose identity is not reliable (confidence below 0.70; a merged service when any member is). */
  identity?: 'unreliable'
}

/** A list as the API sent it: a nil Go slice is `null` in JSON. */
export const listOf = <T>(v: readonly T[] | null | undefined): T[] => (v ? [...v] : [])

/**
 * Fills what the API may leave out: a Go slice that is nil is `null` in JSON, and an older backend does not know the
 * merged-service fields. A service without them is a merged service of one.
 */
export function normalizeService<T extends Partial<ServiceSummary>>(s: T): T & Pick<ServiceSummary, 'memberCount' | 'members' | 'names' | 'healthCounts'> {
  return {
    ...s,
    memberCount: s.memberCount ?? 1,
    members: s.members ?? [],
    names: s.names ?? [],
    healthCounts: s.healthCounts ?? (s.health ? { [s.health]: 1 } : {}),
    ...(s.worstIssue != null && { worstIssue: { ...s.worstIssue, where: normaliseRef(s.worstIssue.where) } }),
    // A Go nil slice is null; a service without relations keeps the field absent.
    ...(s.relations != null && { relations: listOf(s.relations) }),
    ...(s.redundancy != null && {
      redundancy: {
        ...s.redundancy,
        layers: listOf(s.redundancy.layers),
        devices: listOf(s.redundancy.devices).map((d) => ({ ...d, ...(d.legs != null && { legs: listOf(d.legs) }) })),
        ...(s.redundancy.by != null && { by: listOf(s.redundancy.by) }),
      },
    }),
  }
}

export const serviceKeys = {
  all: ['services'] as const,
  list: (filter: ServiceFilter) => ['services', 'list', filter] as const,
  groups: (filter: ServiceFilter) => ['services', 'groups', filter] as const,
  detail: (id: string) => ['services', 'detail', id] as const,
}

export const servicesQuery = (filter: ServiceFilter) =>
  infiniteQueryOptions({
    queryKey: serviceKeys.list(filter),
    queryFn: ({ pageParam, signal }) =>
      apiFetch<Page<ServiceSummary>>(
        `/services${queryString({ state: filter.state, q: filter.q, ...matchModeParams(filter), vdcmId: filter.vdcmId, function: filter.function, tag: filter.tag, identity: filter.identity, cursor: pageParam })}`,
        { signal },
      ).then((page) => ({ ...page, items: page.items.map(normalizeService) })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor,
    refetchInterval: READ_REFETCH_MS,
  })

/** The same list, one entry per channel; the page cursor counts channels. */
export const serviceGroupsQuery = (filter: ServiceFilter) =>
  infiniteQueryOptions({
    queryKey: serviceKeys.groups(filter),
    queryFn: ({ pageParam, signal }) =>
      apiFetch<Page<ServiceGroup> & { grouping?: { groupBy: string; nameFrom: string } }>(
        `/services${queryString({ group: 'channel', state: filter.state, q: filter.q, ...matchModeParams(filter), vdcmId: filter.vdcmId, function: filter.function, tag: filter.tag, identity: filter.identity, cursor: pageParam })}`,
        { signal },
      ).then((page) => ({ ...page, items: page.items.map((g) => ({ ...g, services: g.services.map(normalizeService) })) })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor,
    refetchInterval: READ_REFETCH_MS,
  })

/** A short list of services for a picker: the first 20 that match the text (merged services, the id is the canonical one). */
export const serviceSearchQuery = (q: string) =>
  queryOptions({
    queryKey: ['services', 'search', q] as const,
    queryFn: ({ signal }) =>
      apiFetch<Page<ServiceSummary>>(`/services${queryString({ q, limit: '20' })}`, { signal }).then((page) => page.items.map(normalizeService)),
    staleTime: 30_000,
  })

export const serviceQuery = (id: string) =>
  queryOptions({
    queryKey: serviceKeys.detail(id),
    queryFn: ({ signal }) => apiFetch<ServiceDetail>(`/services/${encodeURIComponent(id)}`, { signal }),
    // Also for data that was put in the cache by something other than this query.
    select: (d): ServiceDetail => ({
      ...d,
      service: normalizeService({ ...d.service, ...(d.service.relations == null && d.relations != null && { relations: d.relations }) }),
      members: listOf(d.members).map((m) => normaliseRef({ ...m, serviceIds: listOf(m.serviceIds) })),
    }),
    refetchInterval: READ_REFETCH_MS,
  })
