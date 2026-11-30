import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'
import { READ_REFETCH_MS } from './readApi'
import { normaliseRef, type NetEndpoint } from '@/domain/netEndpoint'
import type { SharedBackup } from './relations'

/*
 * The service path (`GET /services/{id}/path`, API_SPEC §2 ServicePath; internal/path/model.go).
 * Optional fields marked `?` are the additions listed in API_SPEC: `unresolved`, `Stage.haGroup`,
 * `rootCause`/`affectedBy`/`alarmCount` on blocks, and `receiveOnly` (stage and hop) and `receiversOmitted`. `origin` (on outputs), `lanes` (on hops) and
 * `lane` (on blocks and edges) say where each output comes from; paths stored before lanes existed
 * have none of them, so every consumer treats them as optional.
 *
 * Path schema v3 (docs/REDUNDANCY_REBUILD.md A.8, internal/path/model_v3.go): `groups` on hops, `groups` ids on lanes and nodes,
 * `schema` and `liveAt`/`stateFrozen` on the path, `splice` on a node. All optional: a path stored before the groups model
 * has none of them and is drawn exactly as before. The names follow the Go JSON tags.
 */

export type PathLeg = 'main' | 'backup' | 'pool'
export type PathRole = 'main' | 'backup' | 'alternate' | 'merged'
export type PathRedundancy = 'none' | 'pair' | 'pool'

/** The role of a leg of a redundancy group: a node's roles, and `virtual` (an alternate with no input, RLeg.Role). */
export type PathGroupRole = PathRole | 'virtual'
/** Levels of redundancy a group describes (redgroup.Level); `device` appears only in a served path (HA stages). */
export type PathGroupLevel = 'input_ts' | 'input_merge' | 'input_url' | 'svc_alternate' | 'out_alternate' | 'out_merge' | 'device'
export type PathGroupSelection = 'select' | 'merge'
/** Where the sender of a leg is: in this service, in another one (a backup service), or nowhere (no link). */
export type PathLegUpstream = 'in_service' | 'external' | 'none'
/** Health of one leg as the rules see it (redgroup.LegHealth); `n/a` is a leg that is not evaluated (idle alternate, virtual, inactive node). */
export type PathLegHealth = 'ok' | 'degraded' | 'lost' | 'unknown' | 'n/a'
/** State of a group (redgroup.State). */
export type PathGroupStateKind = 'ok' | 'on_backup' | 'redundancy_lost' | 'carrying_lost' | 'both_lost' | 'unknown' | 'switched'

export type PathBlockType =
  | 'passthrough'
  | 'protocol_conversion'
  | 'descrambling'
  | 'transcode'
  | 'encode'
  | 'abr'
  | 'packager'
  | 'decode'

export interface PathEntityRef {
  entityId: string
  vdcmId: string
  vdcmName: string
  kind: string
  label: string
  protocol?: string
  /** Network port or destination of an SRT, RIST or Zixi stream; the label above keeps the device's internal port. */
  endpoint?: NetEndpoint
}

export type PathOriginKind = 'passthrough' | 'processed' | 'descrambled' | 'decoded' | 'mixed' | 'unknown'

/** A profile (a rung of an ABR ladder). `label` is "1080p29.97 @ 6 Mb/s". */
export interface PathProfileRef {
  id: string
  name: string
  label: string
  width?: number
  height?: number
  frameRate?: string
  kbps?: number
  codec?: string
}

/** Where one output comes from. */
export interface PathOrigin {
  kind: PathOriginKind
  /** The lane the output is listed in (the first of them for a mixed output). */
  lane: string
  profile?: PathProfileRef
  /** Pass-through with a change of transport. */
  converted?: boolean
  /** Other routes of the output's services (alternate, backup, merge). */
  alternates?: number
  /** Packager blocks that package this output. */
  packagers?: string[]
  /**
   * The inputs (entity IDs) whose main routes carry the services of this output, set only when there are two or more:
   * the output TS is built from services of several inputs, a multiplex. Absent for an output fed from one input.
   */
  feeders?: string[]
}

/*
 * `services` (on hops, lanes, nodes, blocks and edges) is set only in the whole-input path
 * (`GET /services/{id}/shared-path`): the services that own the element. A stored path never has it.
 */

/**
 * Outputs that share a feeder: the pass-through route of one input (a device that plays two inputs to two outputs has two
 * lanes, `lane:passthrough:<entity id>`; a single one is `lane:passthrough`), or one processing service. A path stored before
 * the engine paired the pass-through outputs has one lane that joins every input to every output.
 */
export interface PathLane {
  id: string
  kind: Exclude<PathOriginKind, 'mixed'>
  label: string
  summary: string
  inputs: string[]
  blocks: string[]
  outputs: string[]
  packagers: string[]
  /** Rungs of the processing service that feed no output. */
  unrouted?: PathProfileRef[]
  services?: string[]
  /** PathGroup IDs shown in this lane (model "groups" only). */
  groups?: string[]
}

export interface PathNode {
  entity: PathEntityRef
  health: string
  role: PathRole
  active: boolean
  rootCause: boolean
  /** Entity ID of the root cause this node fails because of. */
  affectedBy?: string
  bitrate?: number
  alarmCount: number
  origin?: PathOrigin
  services?: string[]
  /** RGroup IDs this node is a leg of (model "groups" only). */
  groups?: string[]
  /** Live state of the splice channels of the output service this node is (never stored); a splice is not a redundancy group. */
  splice?: PathSplice[]
}

/** redgroup.SpliceState: one splice channel (an output service with DPI or LSS configured). */
export interface PathSplice {
  serviceEntityId: string
  name: string
  /** dpi.mode as the device says it; empty when only LSS is configured. */
  mode: string
  lssMode?: string
  /** `primary`, `insertion`, `alternate`; empty or absent when unknown. */
  state: 'primary' | 'insertion' | 'alternate' | ''
  since?: string
  lastError?: number
  nextSpliceS?: number
  paused?: boolean
  observedAt: string
}

/**
 * redgroup.Policy: how the device switches. Everything is optional: a field the device does not report is no judgement. Sources: `input_ts`
 * the TS backup settings, `svc_alternate` the processing service's serviceBackup, `out_alternate` the output service's own serviceBackup
 * (only when the group has a backup service; an older stored path, a device that does not report it, or a group of alternates alone has
 * `{}` and is drawn as PROGRAM SWITCH). No wire change: the same fields at every level.
 */
export interface PathGroupPolicy {
  /** Revertive | NonRevertive | Floating | Mixed, as the device says. */
  mode?: string
  /** Always | Auto. */
  activation?: string
  delayMainToBackupS?: number
  delayBackupToMainS?: number
}

/** A leg of a redundancy group (RLeg). */
export interface PathGroupLeg {
  /** The node (a Source for an input service) that draws the leg; empty for a virtual alternate. */
  entity: string
  /** The leg endpoint when it differs from `entity` (an input service). */
  via?: string
  sub?: string
  role: PathGroupRole
  index: number
  /** Position in the group's `legs` of the leg this one backs up. */
  parent?: number
  /** The device says it carries (stored with the topology). */
  active: boolean
  upstream: PathLegUpstream
  name?: string
  /** The sender when `upstream` is `external`. */
  candidates?: PathCandidate[]
}

/** One block of the chain that feeds a leg from another device (the backup service's own path behind its sender). */
export interface LegFeedNode {
  kind: 'input' | 'block' | 'output'
  entityId: string
  vdcmId: string
  vdcmName: string
  label: string
  sub?: string
  /** OK, WARNING, ALARM or UNKNOWN. */
  health: string
}

/** The chain behind the sender of an `external` leg, in signal order, ending at the output that feeds the leg. */
export interface LegFeed {
  nodes: LegFeedNode[]
  /** The worst health of the nodes. */
  health: string
  /** Why the chain is not OK, one line per problem (the first alarm or the unhealthy block). */
  reasons?: string[]
}

/** The live state of one leg (redgroup.LegState). */
export interface PathLegState {
  pos: number
  entityId: string
  sub?: string
  role: PathGroupRole
  health: PathLegHealth
  carrying: boolean
  /** A standby that is legitimately idle (the device's receive state is Inactive, activation Auto). */
  idle?: boolean
  reasons?: string[] | null
  /** Position of the root of the chain the leg belongs to. */
  chain: number
  /** Only for an `external` leg whose sender chain is known. `degraded` health and `lost` health can come from here. */
  feed?: LegFeed
  /** The leg's device is the inactive (standby) node of a Main/Backup HA pair: the leg is not judged (`n/a`) and nothing from it is on air. */
  nodeStandby?: boolean
  /** Only with `nodeStandby`: the standby device's own selector uses this leg (as the device reports it). Never counts as carrying. */
  selected?: boolean
}

/** The live state of a group (redgroup.GroupState): set by the serving store, never part of a stored version. */
export interface PathGroupState {
  groupId: string
  state: PathGroupStateKind
  /** Carrying positions; null or empty while unknown. */
  active: number[] | null
  activeKnown: boolean
  /** `rest`, `gauge`, `inferred` or `merge`. */
  basis: string
  conflict?: boolean
  onBackup: boolean
  redundancyLost: boolean
  protected: boolean
  /** OK, WARNING, ALARM or UNKNOWN: the group's advisory contribution. */
  health: string
  note?: string
  legs: PathLegState[] | null
  /** Position of the program root on air. */
  program: number
  switched?: boolean
  /** Mixed: the fallback leg carries. */
  fallback?: boolean
  /** `failure`, `other` or `unknown`. */
  cause?: string
  /** A standby leg is not healthy: `lost` (no signal, or its feed chain is in ALARM) or `degraded` (its feed chain is in WARNING). The group health is WARNING either way. */
  backupIssue?: 'lost' | 'degraded'
}

/** A redundancy group of a hop (RGroup): the legs a device chooses between or merges for one protected owner. */
export interface PathGroup {
  id: string
  level: PathGroupLevel
  selection: PathGroupSelection
  policy: PathGroupPolicy
  /** Entity id of the node or block the group protects. */
  owner: string
  /** The lane the group is shown in. */
  lane?: string
  legs: PathGroupLeg[]
  /** Absent in a stored version and when the server could not evaluate the group: it is then drawn neutral, never OK. */
  state?: PathGroupState
}

export interface PathBlock {
  id: string
  type: PathBlockType
  label: string
  health: string
  detail: Record<string, unknown>
  rootCause: boolean
  affectedBy?: string
  alarmCount: number
  lane?: string
  services?: string[]
  /** Never sent: the Path tab sets it (features/path/liveCarry.ts) on a block that is not on air while its device is, so that it is drawn as standby. */
  active?: boolean
}

export interface PathHop {
  vdcm: { id: string; name: string; reachable: boolean }
  leg: PathLeg
  active: boolean
  health: string
  inputs: PathNode[]
  blocks: PathBlock[]
  outputs: PathNode[]
  lanes?: PathLane[]
  services?: string[]
  /** Receives the service's stream and forwards none of it: inputs only, health WARNING at most. */
  receiveOnly?: boolean
  /** The redundancy groups of the hop (model "groups" only). A hop without them is drawn as it always was. */
  groups?: PathGroup[]
}

export interface PathStage {
  index: number
  redundancy: PathRedundancy
  hops: PathHop[]
  /** The end stage of receive-only hops (every hop of it is one); always the last stage. */
  receiveOnly?: boolean
  /** `mode` is present when the HA group runs active/active (both devices carry the service), also on a stage that holds only one of its devices (`redundancy` none); absent means active/standby. */
  haGroup?: { id: string; name: string; type: 'pair' | 'pool'; spares: number; spareTotal: number; mode?: 'active_active'; devices?: string[] }
}

export interface PathEdge {
  id: string
  fromEntity: string
  toEntity: string
  protocol: string
  label: string
  active: boolean
  health: string
  bitrate?: number
  /** Present on an edge between vDCMs; edges inside a hop have none. */
  linkId?: string
  ambiguous: boolean
  /** Edges inside a hop that has lanes: the origin kind and the lane. */
  origin?: PathOriginKind
  lane?: string
  services?: string[]
}

export interface PathCandidate {
  linkId: string
  entityId: string
  vdcmId: string
  vdcmName: string
  label: string
  confidence: number
}

/** An input whose upstream could not be placed in the path: the diagram ends with a dashed stub. */
export interface PathUnresolved {
  id: string
  side: 'upstream'
  stage: number
  entity: string
  reason: 'unmatched_service' | 'ambiguous'
  candidates: PathCandidate[]
}

/**
 * What the path check (internal/path/check.go) found wrong with the inputs or the picture, for example a link between the two
 * devices of one HA pair that only a channel ID supports and that was therefore left out of the drawing. Absent on a clean path.
 */
export interface PathDiagnostic {
  code: string
  detail: string
  devices?: string[]
}

/**
 * A device that takes one of its own outputs back in on one of its inputs (internal/path/loopback.go), for example to watch or
 * re-process what it sends. It is not a link and not a step of the path: it changes no stage, no wire and no health. `side` says
 * which end this path holds; `services` hold the other end (absent when the path holds both ends, or no service holds it).
 */
export interface PathLoopback {
  id: string
  side: 'output' | 'input' | 'both'
  output: PathEntityRef
  input: PathEntityRef
  /** What both ends carry, "232.100.1.1:50000". */
  address: string
  services?: { id: string; name: string }[]
}

export interface ServicePath {
  serviceId: string
  /** 0 when the service has no members yet (no stages). */
  version: number
  computedAt: string
  stages: PathStage[]
  edges: PathEdge[]
  unresolved: PathUnresolved[]
  /** The path check's findings; absent when the path is clean. */
  diagnostics?: PathDiagnostic[]
  /** The loopbacks of the devices of the path; absent when there is none. */
  loopbacks?: PathLoopback[]
  /** Receive-only inputs the service has but the path does not list (the cap); absent when none. */
  receiversOmitted?: number
  /** 3 when the path was built in model "groups" and holds at least one group; absent otherwise. */
  schema?: number
  /** When the live state was computed (the served path merges it fresh; `computedAt` is the stored version's time). */
  liveAt?: string
  /** A historic version is served: its health and group states are as of the write. */
  stateFrozen?: boolean
}

/** A service in the whole-input path, with its own health. */
export interface SharedService {
  id: string
  name: string
  functions: string[]
  health: string
}

/**
 * The path of a merged service (`GET /services/{id}/shared-path`): the paths of every service that reads the same input
 * service, as one picture. `serviceId` is the canonical id. The graph is a ServicePath whose elements say which services
 * own them.
 */
export interface SharedPath extends ServicePath {
  /** The shared input service, as the vDCM names it. */
  label: string
  /** The services in the picture: the anchor (the one with the longest path) first, then the others by name. */
  services: SharedService[]
  /** Lanes in the picture. */
  branches: number
  /** Services of the merged service that are left out by the cap of 8 (the worst stay). */
  omitted: number
  /** Services that could not be placed without guessing, or have no path yet (a backup service whose chain is not drawn is listed here too). */
  skipped: { id: string; name: string; reason: string }[]
  /**
   * The backup services whose chain is drawn in the picture (a different programme that is the TS backup of this service);
   * every element of the chain says so in its `services`. Omitted when there is none.
   */
  backups?: SharedBackup[]
  /** Backup chains left out by the cap of 5; omitted when 0. */
  backupsOmitted?: number
}

const nodesOf = (nodes: PathNode[]): PathNode[] =>
  nodes.some((n) => 'endpoint' in n.entity) ? nodes.map((n) => ({ ...n, entity: normaliseRef(n.entity) })) : nodes

/** The path with the `endpoint` of its inputs and outputs read defensively (an older server sends none, a newer one a shape this page does not know); the same object when no node has one. */
export function normalisePath<T extends ServicePath>(path: T): T {
  if (!path.stages.some((s) => s.hops.some((h) => [...h.inputs, ...h.outputs].some((n) => 'endpoint' in n.entity)))) return path
  return { ...path, stages: path.stages.map((s) => ({ ...s, hops: s.hops.map((h) => ({ ...h, inputs: nodesOf(h.inputs), outputs: nodesOf(h.outputs) })) })) }
}

export const pathKeys = {
  detail: (serviceId: string) => ['services', 'path', serviceId] as const,
  shared: (serviceId: string) => ['services', 'shared-path', serviceId] as const,
}

export const sharedPathQuery = (serviceId: string) =>
  queryOptions({
    queryKey: pathKeys.shared(serviceId),
    queryFn: ({ signal }) => apiFetch<SharedPath>(`/services/${encodeURIComponent(serviceId)}/shared-path`, { signal }).then(normalisePath),
    refetchInterval: READ_REFETCH_MS,
  })

export const servicePathQuery = (serviceId: string) =>
  queryOptions({
    queryKey: pathKeys.detail(serviceId),
    queryFn: ({ signal }) => apiFetch<ServicePath>(`/services/${encodeURIComponent(serviceId)}/path`, { signal }).then(normalisePath),
    refetchInterval: READ_REFETCH_MS,
  })
