import type {
  PathBlockType,
  PathCandidate,
  PathHop,
  PathLane,
  PathLeg,
  PathNode,
  PathOriginKind,
  PathProfileRef,
  PathRole,
  PathSplice,
  PathStage,
  PathUnresolved,
  ServicePath,
} from '@/api/path'
import type { ServiceRelation, SharedBackup } from '@/api/relations'
import { asHealth, type HealthState } from '@/domain/health'
import { ACTIVE_ACTIVE_MARK, ACTIVE_ACTIVE_TITLE } from '@/domain/haMode'
import { netTitle, withNet, type NetEndpoint } from '@/domain/netEndpoint'
import { buildGroups, groupLines, pathIsSplicing } from './groups'
import { loopbackSentence, loopbacksByEntity, type LoopbackAt } from './loopback'
import { spliceSentence } from './splice'

/*
 * The drawing model of a service path. It is derived from the API document by pure functions, so the
 * diagram and the "Path as text" list are built from the same data in the same order
 * (docs/UI_DESIGN.md §4.3 "Path diagram rules").
 */

// Card geometry. The handles of the edges sit on the rows, so the layout and the card share these numbers.
export const CARD_W = 380
/** A card with lanes is wider: its rows also carry the origin chip. */
export const CARD_W_LANES = 440
export const HEADER_H = 38
export const ROW_H = 30
/** Lane header (label and summary on two lines) and profile (rung) sub-header. */
export const LANE_H = 44
export const PROFILE_H = 24
/** A lane with more outputs than this collapses to one summary row. */
export const COLLAPSE_AT = 6
export const NOTE_H = 24
export const CARD_PAD_B = 8
export const STUB_W = 230
export const STUB_H = 124
/** The ribbon of a backup service on a card (one line for each backup service the card holds). */
export const RIBBON_H = 24

/** Key of an unresolved stub in a layout (hops are keyed by `hopKey`). */
export const stubKey = (id: string) => `stub:${id}`

export type RowKind = 'input' | 'block' | 'output' | 'packager' | 'lane' | 'profile' | 'collapsed'

export interface Affected {
  entityId: string
  label: string
  vdcmName: string
  /** The network endpoint of an SRT, RIST or Zixi input or output; the origin chain names it after the label. */
  endpoint?: NetEndpoint
}

/** Where an output comes from, as the diagram, the side panel and the text list say it. */
export interface OriginInfo {
  kind: PathOriginKind
  /** Text of the chip on the row: "PASS-THROUGH", "1080p29.97 @ 6 Mb/s". */
  chip: string
  /** The chip starts with the gear glyph (processing). */
  gear: boolean
  /** "IN TSFILE :25000 → Passthrough → SRT"; an SRT or RIST end carries its endpoint, "OUT RIST listener :26000 (net :34004)". */
  chain: string
  /** "comes from pass-through (IN TSFILE :25000)", for the text list. */
  phrase: string
  profile?: PathProfileRef
  converted: boolean
  alternates: number
}

/** A service of a merged service's path, as the diagram names it. */
export interface SharedOwner {
  id: string
  name: string
  /** "DEC PC": the function chips, which tell two services of one name apart. */
  functions: string
}

/**
 * The path of a merged service: who the services are. A lane says which service owns it; every service is equal (there
 * is no "current" one: the page is about all of them).
 */
export interface SharedContext {
  /** The services of a merged service (empty when the path is not one). */
  services: ReadonlyMap<string, SharedOwner>
  /**
   * A backup service is a different programme that is the TS backup of this one (docs/PROPOSAL_BACKUP_SERVICE.md): the
   * services whose chain is drawn in this path (`backups` of `GET /services/{id}/shared-path`), by service id.
   */
  backups?: ReadonlyMap<string, SharedBackup>
  /** The service the page is about: an active backup reads "ACTIVE: <main> is carrying <backup>". */
  main?: string
  /** The service's relations (the detail's `relations`): a backup that is not drawn falls back to a box on its input. */
  relations?: readonly ServiceRelation[]
}

/** The backup service of a stub or a ribbon, as the box says it. */
export interface BackupFallback {
  serviceId: string
  name: string
  health: HealthState
  active: boolean
  /** "Source OUT 233.30.1.4:50000": where the stream comes from, or the label of the input it goes through. */
  from: string
  /** The role of the backup leg in its group (the relation's `legRole`); `alternate` is another programme the device can switch to. */
  legRole?: string
}

/** The ribbon on a card that holds the chain of a backup service. */
export interface BackupRibbon {
  serviceId: string
  name: string
  health: HealthState
  active: boolean
  /** `BACKUP SERVICE · Jackpot`, or `ACTIVE: FIESTA is carrying Jackpot`. */
  text: string
}

/** A lane header, or the collapsed summary of a lane. */
export interface LaneInfo {
  id: string
  /** Key of the lane in the set of expanded lanes. */
  key: string
  kind: PathLane['kind']
  label: string
  summary: string
  /** "from A, B" when the hop has several inputs. */
  from?: string
  collapsible: boolean
  expanded: boolean
  outputCount: number
  worst: HealthState
  /** Whole-input path: the services that own the lane. */
  owners?: SharedOwner[]
  /** The backup services whose chain the lane belongs to. */
  backups?: SharedBackup[]
}

export interface RowModel {
  /** Entity ID of an input or output, ID of a block. Edges attach to it. */
  id: string
  kind: RowKind
  label: string
  /** `A`, `B`… on the inputs of a hop that has several. */
  letter?: string
  role?: PathRole
  active: boolean
  health: HealthState
  rootCause: boolean
  affectedBy?: Affected
  alarmCount: number
  bitrate?: number
  protocol?: string
  /** Input and output rows: the real network port or destination of the stream, beside the label's internal port. */
  endpoint?: NetEndpoint
  blockType?: PathBlockType
  /** Everything the API said, for the side panel. */
  detail?: Record<string, unknown>
  entityKind?: string
  vdcmId: string
  vdcmName: string
  /** Top of the row inside the rows area of the card, and its height. */
  y: number
  h: number
  /** The lane the row sits in; rows of a card without lanes have none. */
  laneId?: string
  origin?: OriginInfo
  lane?: LaneInfo
  /** Output rows: IDs of the rows of its chain (input, blocks, rung, packager, itself). */
  chain?: string[]
  /** Merged service: the services that own the row. */
  owners?: SharedOwner[]
  /** The backup services whose chain the row belongs to. */
  backups?: SharedBackup[]
  /** Output rows: the live state of the splice channels of the output service (a splice is not a failover). */
  splice?: PathSplice[]
  /** Input and output rows: what each loopback of the device that this end belongs to says, one sentence each (loopback.ts). */
  loopback?: string[]
}

export interface HopModel {
  key: string
  stageIndex: number
  vdcmId: string
  vdcmName: string
  reachable: boolean
  leg: PathLeg
  active: boolean
  health: HealthState
  /** "pool: 2 of 3 spares available" or "Received, not forwarded", shown under the header. */
  note?: string
  /** The hop only receives the service's stream (end stage): inputs, no blocks, no outputs. */
  receiveOnly: boolean
  /** True when the stage has several legs (so MAIN/BACKUP labels mean something). */
  redundant: boolean
  /**
   * The stage is an Active / Active pair: both devices carry the service all the time, MAIN and BACKUP are role names
   * only, and an inactive hop is a device that is down, not a standby.
   */
  activeActive: boolean
  /** The backup services whose chain is drawn in this card: one ribbon each. */
  ribbons: BackupRibbon[]
  /** The card also holds elements of the service itself (a shared device card): it gets an owner chip as well as the ribbon. */
  backupShared: boolean
  rows: RowModel[]
  width: number
  height: number
}

export interface EdgeModel {
  id: string
  linkId: string
  source: string
  target: string
  sourceHandle: string
  targetHandle: string
  protocol: string
  address: string
  bitrate?: number
  active: boolean
  health: HealthState
  ambiguous: boolean
  /** The signal is lost on this connection: ✕ at the receiving end. */
  broken: boolean
  /** The link belongs to the chain of a backup service. */
  backup?: SharedBackup
}

export interface StubModel {
  id: string
  stageIndex: number
  /** Hop key and row ID of the input the stub hangs on. */
  target: string
  targetHandle: string
  reason: PathUnresolved['reason']
  candidates: PathCandidate[]
  /** A backup service feeds this input but its chain is not drawn: the stub is a box that names the backup service. */
  backup?: BackupFallback
}

export interface FlowModel {
  hops: HopModel[]
  edges: EdgeModel[]
  stubs: StubModel[]
}

const PACKAGER_ROW = (b: { type: PathBlockType }) => b.type === 'packager'

export function hopKey(stage: PathStage, hop: PathHop): string {
  return `${stage.index}:${hop.vdcm.id}`
}

/** The key of a lane in the set of expanded lanes. */
export const laneKey = (hop: string, lane: string) => `${hop}|${lane}`

/** Entities by ID, for "affected by upstream: …". */
function labelIndex(path: ServicePath): Map<string, Affected> {
  const out = new Map<string, Affected>()
  for (const stage of path.stages) {
    for (const hop of stage.hops) {
      for (const n of [...hop.inputs, ...hop.outputs]) {
        out.set(n.entity.entityId, { entityId: n.entity.entityId, label: n.entity.label, vdcmName: hop.vdcm.name, ...(n.entity.endpoint && { endpoint: n.entity.endpoint }) })
      }
      for (const b of hop.blocks) out.set(b.id, { entityId: b.id, label: b.label, vdcmName: hop.vdcm.name })
    }
  }
  return out
}

/** The flow inside hops, by receiving end: the edges with no link ID. */
function flowIndex(path: ServicePath): Map<string, string[]> {
  const preds = new Map<string, string[]>()
  for (const e of path.edges) {
    if (e.linkId !== undefined) continue
    preds.set(e.toEntity, [...(preds.get(e.toEntity) ?? []), e.fromEntity])
  }
  return preds
}

function upstreamOf(id: string, preds: Map<string, string[]>): string[] {
  const seen = new Set<string>([id])
  const queue = [id]
  while (queue.length > 0) {
    for (const p of preds.get(queue.shift() ?? '') ?? []) {
      if (!seen.has(p)) {
        seen.add(p)
        queue.push(p)
      }
    }
  }
  seen.delete(id)
  return [...seen]
}

/** "1920x1080p29.97 @ 6000 kbps", the form vDCM puts in the names of ABR output services. */
export function profileDetail(p: PathProfileRef): string {
  if (p.width && p.height) return `${String(p.width)}x${String(p.height)}p${p.frameRate ?? ''}${p.kbps ? ` @ ${String(p.kbps)} kbps` : ''}`
  return p.label
}

export const ORIGIN_NAME: Record<PathOriginKind, string> = {
  passthrough: 'Pass-through',
  processed: 'Processed',
  descrambled: 'Descrambled',
  decoded: 'Decoded',
  mixed: 'Mixed origin',
  unknown: 'Origin unknown',
}

const CHIP: Record<PathOriginKind, string> = {
  passthrough: 'PASS-THROUGH',
  processed: 'PROCESSED',
  descrambled: 'DESCRAMBLED',
  decoded: 'DECODED',
  mixed: 'MIXED',
  unknown: 'UNKNOWN ORIGIN',
}

/** A lane that joins two or more independent inputs to two or more outputs: the path does not say which input feeds which output. */
function pairingUnknown(lane: PathLane | undefined, hop: PathHop): boolean {
  if (!lane) return false
  const roles = new Map(hop.inputs.map((n) => [n.entity.entityId, n.role]))
  return lane.inputs.filter((id) => roles.get(id) !== 'backup').length >= 2 && lane.outputs.length >= 2
}

/** What the card, the panel and the list say about where an output comes from. */
function originOf(hop: PathHop, node: PathNode, preds: Map<string, string[]>, labels: Map<string, Affected>): OriginInfo | undefined {
  const o = node.origin
  if (!o) return undefined
  const lanes = hop.lanes ?? []
  const lane = lanes.find((l) => l.id === o.lane)
  const name = (id: string) => labels.get(id)?.label ?? id
  const inputsOf = (l: PathLane | undefined, net = false) => (l && l.inputs.length > 0 ? l.inputs.map((id) => (net ? withNet(name(id), labels.get(id)?.endpoint) : name(id))).join(' + ') : 'IN')
  const packaged = (o.packagers ?? []).map(name)
  const tail = packaged.length > 0 ? `, packaged by ${packaged.join(', ')}` : ''
  const prof = o.profile
  const chainOf = (l: PathLane | undefined) => [
    inputsOf(l, true),
    ...(l?.blocks ?? []).map(name),
    ...(prof && l === lane ? [`${prof.name} (${profileDetail(prof)})`] : []),
  ]
  let phrase: string
  let chain: string
  switch (o.kind) {
    case 'passthrough':
      phrase = `comes from pass-through (${inputsOf(lane)})${o.converted ? ' with protocol conversion' : ''}${pairingUnknown(lane, hop) ? ' (which of these inputs feeds it is not stored)' : ''}`
      chain = chainOf(lane).join(' → ')
      break
    case 'mixed': {
      const ls = lanes.filter((l) => upstreamOf(node.entity.entityId, preds).some((id) => l.blocks.includes(id) || l.inputs.includes(id)))
      const names = (ls.length > 0 ? ls : lane ? [lane] : []).map((l) => l.label)
      phrase = `comes from several lanes: ${names.join(' + ')}`
      chain = (ls.length > 0 ? ls : lane ? [lane] : []).map((l) => chainOf(l).join(' → ')).join(' ; ')
      break
    }
    case 'unknown':
      phrase = 'comes from an unknown source (its routing is not known)'
      chain = 'unknown'
      break
    case 'descrambled':
      phrase = `comes from descrambling of ${inputsOf(lane)}${pairingUnknown(lane, hop) ? ' (which of these inputs feeds it is not stored)' : ''}`
      chain = chainOf(lane).join(' → ')
      break
    default:
      phrase = `comes from ${lane?.label ?? 'processing'}${prof ? `, profile ${prof.label} (${prof.name})` : ''}`
      chain = chainOf(lane).join(' → ')
  }
  chain = `${chain} → ${withNet(node.entity.label, node.entity.endpoint)}${tail}`
  const gear = o.kind === 'processed' || o.kind === 'decoded'
  return {
    kind: o.kind,
    chip: o.kind === 'processed' && prof ? prof.label : CHIP[o.kind],
    gear,
    chain,
    phrase: phrase + tail,
    ...(prof && { profile: prof }),
    converted: o.converted === true,
    alternates: o.alternates ?? 0,
  }
}

interface RowsCtx {
  labels: Map<string, Affected>
  preds: Map<string, string[]>
  hopKey: string
  /** Expanded lanes (laneKey), every lane, and the row to keep visible. */
  expanded: ReadonlySet<string>
  expandAll: boolean
  open?: string
  shared?: SharedContext
  /** The loopbacks of the path by the entity of each end (loopback.ts). */
  loops?: ReadonlyMap<string, LoopbackAt[]>
}

/** The loopback sentences of an input or output row. */
function loopbackOf(ctx: RowsCtx, id: string): Pick<RowModel, 'loopback'> {
  const at = ctx.loops?.get(id)
  return at && at.length > 0 ? { loopback: at.map((a) => loopbackSentence(a.loopback, a.end)) } : {}
}

interface HopRows {
  rows: RowModel[]
  /** Outputs that sit behind a collapsed lane: entity ID -> ID of the row that stands in for them. */
  hidden: Map<string, string>
}

export const worstOf = (states: HealthState[]): HealthState => {
  const rank: HealthState[] = ['ALARM', 'WARNING', 'UNKNOWN', 'MAINTENANCE', 'OK']
  return states.reduce<HealthState>((a, b) => (rank.indexOf(b) < rank.indexOf(a) ? b : a), 'OK')
}

/** The owners of an element in the path of a merged service. */
function ownersOf(ctx: RowsCtx, services: string[] | undefined): Pick<RowModel, 'owners' | 'backups'> {
  if (!ctx.shared || !services || services.length === 0) return {}
  const backups = backupsOf(ctx.shared, services)
  if (ctx.shared.services.size === 0) return backups.length > 0 ? { backups } : {}
  const owners = services.map((id) => ctx.shared?.services.get(id)).filter((o): o is SharedOwner => o !== undefined)
  return { owners, ...(backups.length > 0 && { backups }) }
}

/** The backup services among the owners of an element of a path. */
export function backupsOf(shared: SharedContext | undefined, services: readonly string[] | undefined): SharedBackup[] {
  if (!shared?.backups || !services) return []
  return services.map((id) => shared.backups?.get(id)).filter((b): b is SharedBackup => b !== undefined)
}

/** "BACKUP SERVICE · Jackpot", or while the backup is on air "ACTIVE: FIESTA is carrying Jackpot". */
export function ribbonText(b: Pick<SharedBackup, 'name' | 'active'>, main: string | undefined, legRole?: string): string {
  if (legRole === 'alternate') return b.active ? `ALTERNATE ON AIR: ${main ?? 'The service'} is on air with ${b.name}` : `ALTERNATE PROGRAMME · ${b.name}`
  return b.active ? `ACTIVE: ${main ?? 'The service'} is carrying ${b.name}` : `BACKUP SERVICE · ${b.name}`
}

/** What a backup service in a box or ribbon says about itself. */
export function backupBoxText(b: Pick<BackupFallback, 'name' | 'from' | 'health' | 'legRole'>): string {
  return `${b.legRole === 'alternate' ? 'ALTERNATE PROGRAMME' : 'BACKUP SERVICE'} · ${b.name} · from ${b.from} · ${b.health}`
}

/** Entity IDs of the inputs the backup chains of this path end in. */
function drawnVia(shared: SharedContext | undefined): Set<string> {
  return new Set([...(shared?.backups?.values() ?? [])].map((b) => b.viaEntityId))
}

/**
 * The backup services that feed this service and are not drawn (skipped, over the cap, no chain): the relations
 * `backed_up_by` the response has no backup for, by the input they go through.
 */
function undrawnBackups(shared: SharedContext | undefined): ServiceRelation[] {
  return (shared?.relations ?? []).filter((r) => r.kind === 'backed_up_by' && !shared?.backups?.has(r.serviceId))
}

/**
 * The line a receive-only card carries: "Received, not forwarded", or, for the card of a backup service that holds
 * the backup input of another service, "Used as backup input for FIESTA · standby" (or ON AIR).
 */
export function receiveOnlyNote(hop: PathHop, shared: SharedContext | undefined): string {
  const ids = new Set(hop.inputs.map((n) => n.entity.entityId))
  const used = (shared?.relations ?? []).filter((r) => r.kind === 'backup_of' && ids.has(r.via.entityId))
  if (used.length === 0) return RECEIVE_ONLY_NOTE
  const word = (r: ServiceRelation) => (r.active ? 'ON AIR' : 'standby')
  const same = used.every((r) => word(r) === word(used[0] as ServiceRelation))
  const names = same ? used.map((r) => r.name).join(', ') : used.map((r) => `${r.name} (${word(r)})`).join(', ')
  return `Used as backup input for ${names}${same ? ` · ${word(used[0] as ServiceRelation)}` : ''}`
}

function rowsOf(hop: PathHop, ctx: RowsCtx): HopRows {
  const { labels } = ctx
  const affected = (id?: string) => (id ? labels.get(id) : undefined)
  const rows: RowModel[] = []
  let y = 0
  const push = (r: Omit<RowModel, 'y' | 'h'> & { h?: number }, laneId?: string) => {
    const h = r.h ?? ROW_H
    rows.push({ ...r, y, h, ...(laneId !== undefined && { laneId }) })
    y += h
  }
  const lanes = hop.lanes ?? []
  const letterOf = new Map<string, string>()
  hop.inputs.forEach((n, i) => {
    if (hop.inputs.length > 1) letterOf.set(n.entity.entityId, String.fromCharCode(65 + i))
    push({
      id: n.entity.entityId,
      kind: 'input',
      label: n.entity.label,
      ...(hop.inputs.length > 1 && { letter: String.fromCharCode(65 + i) }),
      role: n.role,
      active: n.active,
      health: asHealth(n.health),
      rootCause: n.rootCause,
      affectedBy: affected(n.affectedBy),
      alarmCount: n.alarmCount,
      protocol: n.entity.protocol,
      ...(n.entity.endpoint && { endpoint: n.entity.endpoint }),
      entityKind: n.entity.kind,
      vdcmId: hop.vdcm.id,
      vdcmName: hop.vdcm.name,
      ...ownersOf(ctx, n.services),
      ...loopbackOf(ctx, n.entity.entityId),
    })
  })
  const blockRow = (b: PathHop['blocks'][number], kind: RowKind, laneId?: string) => {
    push(
      {
        id: b.id,
        kind,
        label: b.label,
        active: b.active ?? hop.active,
        health: asHealth(b.health),
        rootCause: b.rootCause,
        affectedBy: affected(b.affectedBy),
        alarmCount: b.alarmCount,
        blockType: b.type,
        detail: b.detail,
        vdcmId: hop.vdcm.id,
        vdcmName: hop.vdcm.name,
        ...ownersOf(ctx, b.services),
        ...(kind === 'packager' && loopbackOf(ctx, b.id)),
      },
      laneId,
    )
  }
  const outputRow = (n: PathNode, laneId?: string, extra: string[] = []) => {
    const origin = originOf(hop, n, ctx.preds, labels)
    const chain =
      origin && laneId !== undefined
        ? [
            n.entity.entityId,
            ...upstreamOf(n.entity.entityId, ctx.preds),
            ...(n.origin?.packagers ?? []),
            ...extra,
          ]
        : undefined
    push(
      {
        id: n.entity.entityId,
        kind: 'output',
        label: n.entity.label,
        role: n.role,
        active: n.active,
        health: asHealth(n.health),
        rootCause: n.rootCause,
        affectedBy: affected(n.affectedBy),
        alarmCount: n.alarmCount,
        ...(n.bitrate !== undefined && { bitrate: n.bitrate }),
        protocol: n.entity.protocol,
        ...(n.entity.endpoint && { endpoint: n.entity.endpoint }),
        entityKind: n.entity.kind,
        vdcmId: hop.vdcm.id,
        vdcmName: hop.vdcm.name,
        ...(origin && { origin }),
        ...(chain && { chain }),
        ...((n.splice?.length ?? 0) > 0 && { splice: n.splice }),
        ...ownersOf(ctx, n.services),
        ...loopbackOf(ctx, n.entity.entityId),
      },
      laneId,
    )
  }

  if (lanes.length === 0) {
    for (const b of hop.blocks.filter((x) => !PACKAGER_ROW(x))) blockRow(b, 'block')
    for (const n of hop.outputs) outputRow(n)
    for (const b of hop.blocks.filter(PACKAGER_ROW)) blockRow(b, 'packager')
    return { rows, hidden: new Map() }
  }

  const hidden = new Map<string, string>()
  const blocks = new Map(hop.blocks.map((b) => [b.id, b]))
  const outputs = new Map(hop.outputs.map((n) => [n.entity.entityId, n]))
  const placed = new Set<string>()
  const headerId = (laneId: string) => `hdr:${ctx.hopKey}:${laneId}`
  // Blocks the lanes do not name stay above them, as in a card without lanes.
  const named = new Set(lanes.flatMap((l) => [...l.blocks, ...l.packagers]))
  for (const b of hop.blocks) if (!named.has(b.id)) blockRow(b, PACKAGER_ROW(b) ? 'packager' : 'block')

  for (const lane of lanes) {
    const laneOutputs = lane.outputs.map((id) => outputs.get(id)).filter((n): n is PathNode => n !== undefined)
    const key = laneKey(ctx.hopKey, lane.id)
    const collapsible = laneOutputs.length > COLLAPSE_AT
    const expanded =
      !collapsible || ctx.expandAll || ctx.expanded.has(key) || (ctx.open !== undefined && laneOutputs.some((n) => n.entity.entityId === ctx.open))
    const from =
      hop.inputs.length > 1 && lane.inputs.length > 0
        ? `from ${lane.inputs.map((id) => letterOf.get(id) ?? '').filter(Boolean).join(', ')}`
        : undefined
    const info: LaneInfo = {
      id: lane.id,
      key,
      kind: lane.kind,
      label: lane.label,
      summary: lane.summary,
      ...(from && { from }),
      collapsible,
      expanded,
      outputCount: laneOutputs.length,
      worst: worstOf(laneOutputs.map((n) => asHealth(n.health))),
      ...(ctx.shared && lane.services && ctx.shared.services.size > 0 && { owners: ownersOf(ctx, lane.services).owners ?? [] }),
      ...(ctx.shared && lane.services && backupsOf(ctx.shared, lane.services).length > 0 && { backups: backupsOf(ctx.shared, lane.services) }),
    }
    push(
      {
        id: headerId(lane.id),
        kind: 'lane',
        label: lane.label,
        active: hop.active,
        health: info.worst,
        rootCause: false,
        alarmCount: 0,
        vdcmId: hop.vdcm.id,
        vdcmName: hop.vdcm.name,
        lane: info,
        h: LANE_H,
        ...ownersOf(ctx, lane.services),
      },
      lane.id,
    )
    for (const id of lane.blocks) {
      const b = blocks.get(id)
      if (b) blockRow(b, 'block', lane.id)
    }
    if (expanded) {
      let rung: string | undefined
      for (const n of laneOutputs) {
        const p = n.origin?.profile
        const group = p?.id ?? (rung !== undefined ? '' : undefined)
        let rungHeader: string | undefined
        if (group !== undefined && group !== rung) {
          rung = group
          rungHeader = `phdr:${ctx.hopKey}:${lane.id}:${group}`
          push(
            {
              id: rungHeader,
              kind: 'profile',
              label: p ? `${p.label} · ${p.name}` : 'Not tied to one profile',
              active: hop.active,
              health: 'OK',
              rootCause: false,
              alarmCount: 0,
              vdcmId: hop.vdcm.id,
              vdcmName: hop.vdcm.name,
              h: PROFILE_H,
            },
            lane.id,
          )
        }
        const header = rung === undefined ? [] : [`phdr:${ctx.hopKey}:${lane.id}:${rung}`]
        outputRow(n, lane.id, [headerId(lane.id), ...header, ...laneHeadersOf(n, lanes, ctx, headerId)])
        placed.add(n.entity.entityId)
      }
    } else {
      const id = `collapsed:${ctx.hopKey}:${lane.id}`
      push(
        {
          id,
          kind: 'collapsed',
          label: `${String(laneOutputs.length)} outputs, worst ${info.worst}`,
          active: hop.active,
          health: info.worst,
          rootCause: false,
          alarmCount: 0,
          vdcmId: hop.vdcm.id,
          vdcmName: hop.vdcm.name,
          lane: info,
          ...ownersOf(ctx, lane.services),
        },
        lane.id,
      )
      for (const n of laneOutputs) {
        hidden.set(n.entity.entityId, id)
        placed.add(n.entity.entityId)
      }
    }
    for (const id of lane.packagers) {
      const b = blocks.get(id)
      if (b) blockRow(b, 'packager', lane.id)
    }
  }
  for (const n of hop.outputs) if (!placed.has(n.entity.entityId)) outputRow(n)
  return { rows, hidden }
}

/** Headers of the other lanes that feed a mixed output. */
function laneHeadersOf(n: PathNode, lanes: PathLane[], ctx: RowsCtx, headerId: (lane: string) => string): string[] {
  if (n.origin?.kind !== 'mixed') return []
  const up = new Set(upstreamOf(n.entity.entityId, ctx.preds))
  return lanes.filter((l) => l.blocks.some((b) => up.has(b))).map((l) => headerId(l.id))
}

function poolNote(stage: PathStage): string | undefined {
  const g = stage.haGroup
  if (g?.type !== 'pool') return undefined
  return `Pool ${g.name}: ${String(g.spares)} of ${String(g.spareTotal)} ${g.spareTotal === 1 ? 'spare' : 'spares'} available`
}

/**
 * Which hops are drawn. A standby leg can be hidden, but never the last hop of a stage: a stage
 * whose legs are all standby (a failed service) keeps showing them.
 */
function visible(stage: PathStage, hop: PathHop, showStandby: boolean): boolean {
  return showStandby || hop.active || !stage.hops.some((h) => h.active) || hopActiveActive(stage, hop)
}

/**
 * The stage is the 1:1 pair of an HA group that runs Active / Active (`haGroup.mode`). A stage with one device of such a pair also has the
 * mode (the device is no backup of anything), but it is no pair: nothing on it is drawn as one.
 */
export function isActiveActive(stage: PathStage): boolean {
  return stage.haGroup?.mode === 'active_active' && stage.redundancy === 'pair'
}

/**
 * The hop is a member of an Active / Active pair. A stage can also hold a device that is not in the pair (a sibling fed by the same
 * output): the server then lists the devices of the group in `haGroup.devices`, and only those hops carry the pair's mode.
 */
export function hopActiveActive(stage: PathStage, hop: PathHop): boolean {
  if (!isActiveActive(stage)) return false
  const devices = stage.haGroup?.devices
  return devices === undefined || devices.includes(hop.vdcm.id)
}

export interface ModelOptions {
  /** Lanes (by laneKey) the operator opened. */
  expanded?: ReadonlySet<string>
  /** Open every lane: the side panel looks rows up in a model of this kind. */
  expandAll?: boolean
  /** A lane that holds this row is open. */
  open?: string
  /** The path of a merged service: who owns what. */
  shared?: SharedContext
}

const NO_LANES: ReadonlySet<string> = new Set()

/** A service id list is the backup's alone (no id of the service itself or of a merged one). */
const backupOnly = (shared: SharedContext, services: readonly string[] | undefined) =>
  services !== undefined && services.length > 0 && services.every((id) => shared.backups?.has(id) === true)

/**
 * The backup services whose chain a hop holds, in the order of the response, and whether the card is shared with
 * the service itself (some element is not the backup's alone).
 */
function ribbonsOf(hop: PathHop, shared: SharedContext | undefined): { ribbons: BackupRibbon[]; backupShared: boolean } {
  if (!shared?.backups || shared.backups.size === 0) return { ribbons: [], backupShared: false }
  const owned = [
    hop.services,
    ...hop.inputs.map((n) => n.services),
    ...hop.outputs.map((n) => n.services),
    ...hop.blocks.map((b) => b.services),
    ...(hop.lanes ?? []).map((l) => l.services),
  ]
  const ids = new Set(owned.flatMap((s) => backupsOf(shared, s).map((b) => b.serviceId)))
  const ribbons = [...shared.backups.values()]
    .filter((b) => ids.has(b.serviceId))
    .map(
      (b): BackupRibbon => ({
        serviceId: b.serviceId,
        name: b.name,
        health: asHealth(b.health),
        active: b.active,
        text: ribbonText(b, shared.main, shared.relations?.find((r) => r.kind === 'backed_up_by' && r.serviceId === b.serviceId)?.legRole),
      }),
    )
  const elements = [...hop.inputs.map((n) => n.services), ...hop.outputs.map((n) => n.services), ...hop.blocks.map((b) => b.services)]
  const backupShared = ribbons.length > 0 && elements.some((s) => !backupOnly(shared, s))
  return { ribbons, backupShared }
}

export function buildModel(path: ServicePath, showStandby: boolean, options: ModelOptions = {}): FlowModel {
  const labels = labelIndex(path)
  const preds = flowIndex(path)
  const loops = loopbacksByEntity(path)
  const hops: HopModel[] = []
  const owner = new Map<string, string>() // row ID -> hop key
  const handleOf = new Map<string, string>() // output behind a collapsed lane -> the row that carries its edges
  for (const stage of path.stages) {
    for (const hop of stage.hops) {
      if (!visible(stage, hop, showStandby)) continue
      const key = hopKey(stage, hop)
      const { rows, hidden } = rowsOf(hop, {
        labels,
        preds,
        hopKey: key,
        expanded: options.expanded ?? NO_LANES,
        expandAll: options.expandAll === true,
        ...(options.open !== undefined && { open: options.open }),
        ...(options.shared && { shared: options.shared }),
        ...(loops.size > 0 && { loops }),
      })
      const receiveOnly = hop.receiveOnly === true
      const note = [receiveOnly ? receiveOnlyNote(hop, options.shared) : undefined, poolNote(stage)].filter((x): x is string => x !== undefined).join(' · ') || undefined
      const { ribbons, backupShared } = ribbonsOf(hop, options.shared)
      const rowsH = rows.reduce((sum, r) => sum + r.h, 0)
      hops.push({
        key,
        stageIndex: stage.index,
        vdcmId: hop.vdcm.id,
        vdcmName: hop.vdcm.name,
        reachable: hop.vdcm.reachable,
        leg: hop.leg,
        active: hop.active,
        health: asHealth(hop.health),
        ...(note && { note }),
        receiveOnly,
        redundant: stage.hops.length > 1,
        activeActive: hopActiveActive(stage, hop),
        ribbons,
        backupShared,
        rows,
        width: (hop.lanes?.length ?? 0) > 0 ? CARD_W_LANES : CARD_W,
        height: HEADER_H + ribbons.length * RIBBON_H + (note ? NOTE_H : 0) + rowsH + CARD_PAD_B,
      })
      for (const r of rows) owner.set(r.id, key)
      for (const [id, row] of hidden) {
        owner.set(id, key)
        handleOf.set(id, row)
      }
    }
  }

  const edges: EdgeModel[] = []
  for (const e of path.edges) {
    const source = owner.get(e.fromEntity)
    const target = owner.get(e.toEntity)
    if (e.linkId === undefined || !source || !target || source === target) continue
    const health = asHealth(e.health)
    const backup = backupsOf(options.shared, e.services)[0]
    edges.push({
      id: e.id,
      linkId: e.linkId,
      source,
      target,
      sourceHandle: handleOf.get(e.fromEntity) ?? e.fromEntity,
      targetHandle: e.toEntity,
      protocol: e.protocol,
      address: e.label,
      ...(e.bitrate !== undefined && { bitrate: e.bitrate }),
      active: e.active,
      health,
      ambiguous: e.ambiguous,
      broken: health === 'ALARM',
      ...(backup && { backup }),
    })
  }

  // An unresolved input whose stream is a backup service's: the chain is drawn (no stub), or the stub names the backup
  // service. A backup service that is not drawn and has no stub still gets its box on the input it goes through.
  const stubs: StubModel[] = []
  const drawn = drawnVia(options.shared)
  const undrawn = undrawnBackups(options.shared)
  const boxed = new Set<string>()
  const fallbackOf = (r: ServiceRelation, candidates: PathCandidate[]): BackupFallback => {
    const c = candidates[0]
    return {
      serviceId: r.serviceId,
      name: r.name,
      health: asHealth(r.health),
      active: r.active,
      from: c ? `${c.vdcmName} ${c.label}` : r.via.label,
      ...(r.legRole !== undefined && { legRole: r.legRole }),
    }
  }
  for (const u of path.unresolved) {
    const target = owner.get(u.entity)
    if (!target || drawn.has(u.entity)) continue
    const rel = undrawn.find((r) => r.via.entityId === u.entity)
    if (rel) boxed.add(rel.serviceId)
    stubs.push({
      id: u.id,
      stageIndex: u.stage,
      target,
      targetHandle: u.entity,
      reason: u.reason,
      candidates: u.candidates,
      ...(rel && { backup: fallbackOf(rel, u.candidates) }),
    })
  }
  for (const r of undrawn) {
    const target = owner.get(r.via.entityId)
    const host = hops.find((h) => h.key === target)
    if (boxed.has(r.serviceId) || !target || !host || !host.rows.some((row) => row.id === r.via.entityId && row.kind === 'input')) continue
    boxed.add(r.serviceId)
    stubs.push({
      id: `backup:${r.serviceId}`,
      stageIndex: host.stageIndex,
      target,
      targetHandle: r.via.entityId,
      reason: 'unmatched_service',
      candidates: [],
      backup: fallbackOf(r, []),
    })
  }
  return { hops, edges, stubs }
}

/** Y offset of the middle of a row inside its card, where the edge handles sit. */
export function rowCenter(hop: HopModel, rowIndex: number): number {
  const row = hop.rows[rowIndex]
  return HEADER_H + hop.ribbons.length * RIBBON_H + (hop.note ? NOTE_H : 0) + (row?.y ?? rowIndex * ROW_H) + (row?.h ?? ROW_H) / 2
}

/** Bit/s as "11.6 Mb/s". */
export function formatBitrate(bps: number): string {
  if (bps >= 1e9) return `${(bps / 1e9).toFixed(2)} Gb/s`
  if (bps >= 1e6) return `${(bps / 1e6).toFixed(2)} Mb/s`
  if (bps >= 1e3) return `${(bps / 1e3).toFixed(0)} kb/s`
  return `${Math.round(bps)} b/s`
}

/** The chip on the card of a hop that only receives, and what the card, the list and the page say about it. */
export const RECEIVE_ONLY_CHIP = 'Receive only'
export const RECEIVE_ONLY_NOTE = 'Received, not forwarded'

/**
 * "Received at MUX 01 and MUX 02, not forwarded": the end stage in a sentence, for the line above the diagram.
 * `undefined` when the path has no receive-only hop.
 */
export function receiveOnlySummary(path: ServicePath): string | undefined {
  const names: string[] = []
  for (const stage of path.stages) {
    for (const hop of stage.hops) {
      if (hop.receiveOnly === true && !names.includes(hop.vdcm.name)) names.push(hop.vdcm.name)
    }
  }
  if (names.length === 0) return undefined
  const last = names[names.length - 1] ?? ''
  const list = names.length === 1 ? last : `${names.slice(0, -1).join(', ')} and ${last}`
  return `Received at ${list}, not forwarded`
}

export { ACTIVE_ACTIVE_MARK, ACTIVE_ACTIVE_TITLE }

export const LEG_LABEL: Record<PathLeg, string> = { main: 'MAIN', backup: 'BACKUP', pool: 'POOL' }

export const REASON_TEXT: Record<PathUnresolved['reason'], string> = {
  unmatched_service: 'Unresolved upstream: the stream on this input carries a service that is not part of this one',
  ambiguous: 'Unresolved upstream: several devices could feed this input',
}

export interface TextHop {
  key: string
  heading: string
  lines: string[]
}

const healthWord = (h: string) => asHealth(h)

/**
 * "Path as text": the hops in the order of the diagram (stage by stage, main leg first), each with its
 * inputs, blocks, outputs and the connections that leave it. Standby legs are always listed.
 */
export function pathAsText(path: ServicePath, shared?: SharedContext): TextHop[] {
  const labels = labelIndex(path)
  const preds = flowIndex(path)
  const out: TextHop[] = []
  const ownedBy = (services: string[] | undefined) => {
    const names = (services ?? []).map((id) => shared?.services.get(id)).filter((o): o is SharedOwner => o !== undefined)
    const backups = backupsOf(shared, services)
    const parts = [
      ...(names.length > 0 ? [`service: ${names.map((o) => `${o.name} (${o.functions})`).join(', ')}`] : []),
      ...backups.map((b) => `backup service ${b.name}${b.active ? ', active' : ', standby'}`),
    ]
    return parts.length > 0 ? parts.join(', ') : undefined
  }
  const drawnVias = drawnVia(shared)
  const undrawn = undrawnBackups(shared)
  const edgesFrom = new Map<string, ServicePath['edges']>()
  for (const e of path.edges) {
    if (e.linkId === undefined) continue
    edgesFrom.set(e.fromEntity, [...(edgesFrom.get(e.fromEntity) ?? []), e])
  }
  const vdcmOf = new Map<string, string>()
  for (const stage of path.stages) {
    for (const hop of stage.hops) {
      for (const n of hop.inputs) vdcmOf.set(n.entity.entityId, hop.vdcm.name)
    }
  }
  const unresolved = new Map<string, PathUnresolved>(path.unresolved.map((u) => [u.entity, u]))
  const loops = loopbacksByEntity(path)
  const loopLines = (id: string) => (loops.get(id) ?? []).map((a) => loopbackSentence(a.loopback, a.end))

  for (const stage of path.stages) {
    for (const hop of stage.hops) {
      const redundant = stage.hops.length > 1
      const parts = [`Stage ${stage.index}`, hop.vdcm.name]
      if (hop.receiveOnly === true) parts.push('receive only')
      if (redundant) parts.push(hop.leg.toUpperCase())
      if (hopActiveActive(stage, hop)) parts.push(ACTIVE_ACTIVE_MARK)
      parts.push(hop.active ? 'active' : hopActiveActive(stage, hop) ? 'not carrying' : 'standby')
      if (!hop.vdcm.reachable) parts.push('unreachable')
      parts.push(healthWord(hop.health))
      const lines: string[] = []
      if (hop.receiveOnly === true) lines.push(receiveOnlyNote(hop, shared))
      for (const r of ribbonsOf(hop, shared).ribbons) lines.push(`${r.text} (${r.active ? 'on air' : 'standby'}, ${r.health})`)
      const note = poolNote(stage)
      if (note) lines.push(note)
      hop.inputs.forEach((n, i) => {
        const bits = [withNet(n.entity.label, n.entity.endpoint)]
        if (hop.inputs.length > 1) bits.push(`input ${String.fromCharCode(65 + i)} (${n.role}${n.active ? ', active' : ''})`)
        bits.push(healthWord(n.health))
        if (n.rootCause) bits.push('ROOT CAUSE')
        const by = n.affectedBy ? labels.get(n.affectedBy) : undefined
        if (by) bits.push(`affected by upstream: ${by.label} at ${by.vdcmName}`)
        lines.push(`Input: ${bits.join(', ')}`)
        if (n.entity.endpoint) lines.push(`Network of ${n.entity.label}: ${netTitle(n.entity.endpoint)}`)
        lines.push(...loopLines(n.entity.entityId))
        const u = unresolved.get(n.entity.entityId)
        const rel = undrawn.find((r) => r.via.entityId === n.entity.entityId)
        if (rel) {
          const c = u?.candidates[0]
          lines.push(`${backupBoxText({ name: rel.name, from: c ? `${c.vdcmName} ${c.label}` : rel.via.label, health: asHealth(rel.health), ...(rel.legRole !== undefined && { legRole: rel.legRole }) })}${rel.active ? ', on air' : ', standby'}`)
        } else if (u && !drawnVias.has(u.entity)) {
          const names = u.candidates.map((c) => `${c.vdcmName} ${c.label}`).join('; ')
          lines.push(`${REASON_TEXT[u.reason]}${names ? `: ${names}` : ''}`)
        }
      })
      lines.push(...groupLines(buildGroups(hop, { relations: shared?.relations ?? [], splicing: pathIsSplicing(path) })))
      for (const l of hop.lanes ?? []) {
        const by = shared ? ownedBy(l.services) : undefined
        lines.push(`Lane: ${l.label}${l.summary ? `, ${l.summary}` : ''}${by ? `, ${by}` : ''}`)
        for (const p of l.unrouted ?? []) lines.push(`Unrouted rung: ${p.label} (${p.name}) feeds no output`)
      }
      for (const b of hop.blocks) {
        const bits = [b.label, healthWord(b.health)]
        if (b.rootCause) bits.push('ROOT CAUSE')
        const by = b.affectedBy ? labels.get(b.affectedBy) : undefined
        if (by) bits.push(`affected by upstream: ${by.label} at ${by.vdcmName}`)
        lines.push(`Block: ${bits.join(', ')}`)
      }
      const leaving = (id: string, label: string) =>
        (edgesFrom.get(id) ?? []).map((e) => {
          const to = vdcmOf.get(e.toEntity)
          return `${label} goes to ${to ?? 'another device'} over ${[e.protocol, e.label].filter(Boolean).join(' ')} (${e.active ? 'active' : 'inactive'}${e.ambiguous ? ', ambiguous' : ''}, ${healthWord(e.health)})`
        })
      for (const n of hop.outputs) {
        const bits = [withNet(n.entity.label, n.entity.endpoint), healthWord(n.health)]
        if (n.rootCause) bits.push('ROOT CAUSE')
        if (n.bitrate !== undefined) bits.push(formatBitrate(n.bitrate))
        const origin = originOf(hop, n, preds, labels)
        if (origin) bits.push(origin.phrase)
        const by = shared ? ownedBy(n.services) : undefined
        if (by) bits.push(by)
        lines.push(`Output: ${bits.join(', ')}`)
        if (n.entity.endpoint) lines.push(`Network of ${n.entity.label}: ${netTitle(n.entity.endpoint)}`)
        for (const sp of n.splice ?? []) lines.push(`Splice: ${spliceSentence(sp)}`)
        lines.push(...loopLines(n.entity.entityId))
        lines.push(...leaving(n.entity.entityId, n.entity.label))
      }
      for (const b of hop.blocks.filter(PACKAGER_ROW)) lines.push(...loopLines(b.id), ...leaving(b.id, b.label))
      out.push({ key: hopKey(stage, hop), heading: parts.join(' · '), lines })
    }
  }
  return out
}

/** One connection between two vDCMs, as the links table and the accessible names of the diagram say it. */
export interface LinkRow {
  /** Edge ID: the same as `data-edge` on the tag in the diagram. */
  id: string
  linkId: string
  fromEntity: string
  toEntity: string
  fromDevice: string
  /** "OUT 233.33.1.2:50000". */
  fromLabel: string
  toDevice: string
  /** "IN 233.33.1.2:50000". */
  toLabel: string
  /** `A`, `B`... when the receiving device has several inputs. */
  toLetter?: string
  protocol: string
  address: string
  bitrate?: number
  /** Role of the receiving input: the main route or the backup one. */
  role: PathRole
  active: boolean
  ambiguous: boolean
  health: HealthState
  /** Name of the backup service whose chain the link belongs to. */
  backup?: string
}

const SEVERITY_RANK: HealthState[] = ['ALARM', 'WARNING', 'UNKNOWN', 'MAINTENANCE', 'OK']

/** 0 for the worst state, 4 for OK: the order in which the links table lists connections. */
export const severityRank = (h: HealthState): number => SEVERITY_RANK.indexOf(h)

/**
 * Every connection between devices of the path, standby ones included, in the order of "Path as text".
 * It reads the same edges and the same entities as `pathAsText`.
 */
export function linkRows(path: ServicePath, shared?: SharedContext): LinkRow[] {
  const labels = labelIndex(path)
  interface InputInfo {
    letter?: string
    role: PathRole
  }
  const inputs = new Map<string, InputInfo>()
  for (const stage of path.stages) {
    for (const hop of stage.hops) {
      hop.inputs.forEach((n, i) => {
        inputs.set(n.entity.entityId, { ...(hop.inputs.length > 1 && { letter: String.fromCharCode(65 + i) }), role: n.role })
      })
    }
  }
  const out: LinkRow[] = []
  for (const e of path.edges) {
    if (e.linkId === undefined) continue
    const from = labels.get(e.fromEntity)
    const to = labels.get(e.toEntity)
    const input = inputs.get(e.toEntity)
    const backup = backupsOf(shared, e.services)[0]
    out.push({
      id: e.id,
      linkId: e.linkId,
      fromEntity: e.fromEntity,
      toEntity: e.toEntity,
      fromDevice: from?.vdcmName ?? 'another device',
      fromLabel: from?.label ?? e.fromEntity,
      toDevice: to?.vdcmName ?? 'another device',
      toLabel: to?.label ?? e.toEntity,
      ...(input?.letter !== undefined && { toLetter: input.letter }),
      protocol: e.protocol,
      address: e.label,
      ...(e.bitrate !== undefined && { bitrate: e.bitrate }),
      role: input?.role ?? 'main',
      active: e.active,
      ambiguous: e.ambiguous,
      health: asHealth(e.health),
      ...(backup && { backup: backup.name }),
    })
  }
  return out
}

/** What the diagram knows about the two ends of a drawn connection. */
export interface EdgeEnds {
  fromDevice: string
  fromLabel: string
  /** "OUT" for an output, "packager" for a packager, "outputs" for a folded lane. */
  fromWord: string
  toDevice: string
  toLabel: string
  toLetter?: string
  role: PathRole
  /** The receiving row, for selecting it. */
  toRow?: RowModel
}

/** The ends of every edge of a model, by edge ID. */
export function edgeEnds(model: FlowModel): Map<string, EdgeEnds> {
  const rows = new Map<string, { hop: HopModel; row: RowModel }>()
  for (const hop of model.hops) for (const row of hop.rows) rows.set(row.id, { hop, row })
  const out = new Map<string, EdgeEnds>()
  for (const e of model.edges) {
    const from = rows.get(e.sourceHandle)
    const to = rows.get(e.targetHandle)
    const fromKind = from?.row.kind
    out.set(e.id, {
      fromDevice: from?.hop.vdcmName ?? e.source,
      fromLabel: from?.row.label ?? e.sourceHandle,
      fromWord: fromKind === 'packager' ? 'packager' : fromKind === 'collapsed' ? 'outputs' : 'OUT',
      toDevice: to?.hop.vdcmName ?? e.target,
      toLabel: to?.row.label ?? e.targetHandle,
      ...(to?.row.letter !== undefined && { toLetter: to.row.letter }),
      role: to?.row.role ?? 'main',
      ...(to && { toRow: to.row }),
    })
  }
  return out
}

/** "Link UDP 233.32.1.8:50000, Source OUT to MUX 01 IN B, standby, WARNING": the name of the tag of a connection. */
export function tagLabel(edge: EdgeModel, ends: EdgeEnds): string {
  return [
    `Link ${[edge.protocol, edge.address].filter(Boolean).join(' ')}`,
    `${ends.fromDevice} ${ends.fromWord} to ${ends.toDevice} IN${ends.toLetter ? ` ${ends.toLetter}` : ''}`,
    ...(edge.bitrate !== undefined ? [formatBitrate(edge.bitrate)] : []),
    ...(edge.active ? [] : ['standby']),
    ...(edge.ambiguous ? ['ambiguous'] : []),
    edge.health,
  ].join(', ')
}
