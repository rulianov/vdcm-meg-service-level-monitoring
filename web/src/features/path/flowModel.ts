import type { PathHop, PathNode, PathRole, ServicePath } from '@/api/path'
import type { SharedBackup } from '@/api/relations'
import type { HealthState } from '@/domain/health'
import { netText, netTitle, type NetEndpoint } from '@/domain/netEndpoint'
import { buildGroups, legFact, legFactLabel, legPillsOf, pathIsSplicing, urlsText, type GroupView } from './groups'
import { LOOPBACK_MARK } from './loopback'
import { spliceSentence, splicePills } from './splice'
import {
  COLLAPSE_AT,
  backupsOf,
  buildModel,
  edgeEnds,
  formatBitrate,
  hopKey,
  laneKey,
  worstOf,
  type EdgeEnds,
  type EdgeModel,
  type HopModel,
  type BackupRibbon,
  type OriginInfo,
  type RowModel,
  type SharedContext,
  type SharedOwner,
  type StubModel,
} from './model'

/*
 * The flow view of the Path tab (docs/UI_DESIGN.md §4.3, "Flow view"): the same path graph as the table, drawn as
 * functional blocks. This file turns the stored graph into what the flow draws, with pure functions:
 *
 *  - nodes are the inputs, blocks and outputs of a hop (the rows of the table), edges are the in-device edges of the
 *    path as stored. Nothing is invented: no node and no edge that the graph does not have;
 *  - a pure pass-through block is a wire, not a step, so it is contracted into the edge (the edge remembers it);
 *  - a lane with many outputs folds into one node;
 *  - a lane that joins several main inputs to several outputs with one shared chain does not say which input feeds which
 *    output (the paths stored before the engine paired them, and the rare lane where outputs share inputs). It is drawn as
 *    what it is: the inputs, the shared steps (the pass-through is kept as a step, not contracted into N x M wires), the
 *    outputs, dotted wires and a note, `pairing: 'unknown'` on its edges, and no AFFECTED carried across it;
 *  - a multiplexer is drawn only where the path stores one: an output TS whose services come from several inputs
 *    (`origin.feeders`), alone in its lane. Several inputs sharing a pass-through block are not a multiplexer;
 *  - a few labels are INFERRED and marked so everywhere they are shown: ABR2TS (from an HTTP, HLS or DASH input transport,
 *    which the adapter reports only for ABR2TS sources), the scrambled and clear marks on the wires into and out of a
 *    descrambler, and "affected" blocks downstream of a loss. They are a presentation: stored health is never changed.
 */

export type FlowKind = 'input' | 'block' | 'output' | 'fold'
/** Where a fact comes from: the path stores it, the browser works it out, or nobody knows (the path does not store it). */
export type Basis = 'stored' | 'inferred' | 'unknown'

export type FlowIconName =
  | 'http'
  | 'udp'
  | 'srt'
  | 'asi'
  | 'sdi'
  | 'hdmi'
  | 'file'
  | 'input'
  | 'output'
  | 'abr'
  | 'conv'
  | 'pass'
  | 'unlock'
  | 'decode'
  | 'transcode'
  | 'mux'
  | 'pack'
  | 'fold'

export type PillTone =
  | 'neutral'
  | 'descrambled'
  | 'decoded'
  | 'format'
  | 'role'
  | 'mux'
  | 'root'
  | 'affected'
  | 'standby'
  | 'unknown'
  | 'info'
  | 'warning'
  | 'alarm'
  | 'loopback'

/** A small tag on a node: PASS-THROUGH, DESCRAMBLED, ABR2TS, MAIN, STANDBY... `inferred` pills are drawn dashed. */
export interface FlowPill {
  id: string
  text: string
  tone: PillTone
  inferred: boolean
  /** Drawn dashed like an inferred one: what it says is that the path does not store the answer. */
  unknown?: boolean
  /** What it means, and for an inferred one why it is shown. */
  title: string
  /** The origin pill of an output carries the origin kind, for its glyph. */
  origin?: OriginInfo['kind']
  /** A wide chip (a name): it may be cut with an ellipsis instead of growing past the block. */
  wide?: boolean
}

/** One line of the "Selected block" panel, with where it comes from. */
export interface FlowFact {
  label: string
  value: string
  basis: Basis
  /** The value is a name to read as it is, in mono type (a masked URL). */
  mono?: boolean
}

export interface FlowAffected {
  /** ID and label of the block whose failure this one is downstream of. */
  by: string
  byLabel: string
  /** `stored`: the path says so (`affectedBy`); `inferred`: derived here along the wires of one service. */
  basis: Basis
}

export interface FlowNode {
  /** The ID of the row (entity or block ID); a folded lane has `collapsed:<hop>:<lane>`. */
  id: string
  kind: FlowKind
  hop: string
  /** The table's row; a folded lane has none. */
  row: RowModel | undefined
  title: string
  /** The key parameter, in mono type. An SRT or RIST end of a device says its network endpoint here instead of the protocol word the title already has. */
  param: string
  /** The endpoint behind `param` of an input or output, and what follows it on the line (bit rate, role): the compact tile cuts the endpoint to its width. */
  net?: { endpoint: NetEndpoint; rest: string }
  icon: FlowIconName
  /** The stored health, as it is: AFFECTED never changes it. */
  health: HealthState
  /** Not carrying the service: a standby input, or any block of a standby device. */
  standby: boolean
  rootCause: boolean
  affected: FlowAffected | undefined
  /** `unknown`: a wire into or out of it does not say which input feeds which output (the path does not store it). */
  pairing: 'unknown' | undefined
  pills: FlowPill[]
  owners: SharedOwner[]
  /** The backup services whose chain the block belongs to: dashed while they are on standby, with the health kept. */
  backups: SharedBackup[]
  /** `A`, `B`... on the inputs of a hop that has several. */
  letter: string | undefined
  /** Redundancy groups (path schema v3): what the legs of an input say, one sentence each; empty in a path without groups. */
  redundancy: string[]
  /** The splice channels of an output service, one sentence each (a splice is not a failover); empty when none. */
  splice: string[]
  /** The loopbacks this input or output is an end of, one sentence each (loopback.ts); empty when none. */
  loopback: string[]
  /** IDs of the nodes that feed it and that it feeds, in drawing order. */
  fedBy: string[]
  feeds: string[]
  /** Wires from and to other devices (`FlowWire.id`) and what they say, for reading and for the arrow keys. */
  inWires: string[]
  outWires: string[]
  inLinks: string[]
  outLinks: string[]
  facts: FlowFact[]
  /** A folded lane: the lane, how many outputs it holds and which they are. */
  fold?: { key: string; count: number; ids: string[] }
}

export type EdgeState = 'ok' | 'standby' | 'broken' | 'dead'

export interface FlowEdge {
  id: string
  from: string
  to: string
  active: boolean
  state: EdgeState
  /** Inferred: a wire into a descrambler is expected to carry a scrambled stream, a wire out of it a clear one. */
  lock: 'scrambled' | 'clear' | undefined
  /** `unknown`: the wire only says that the lane joins these two ends; which input feeds which output is not stored. */
  pairing: 'stored' | 'unknown'
  /** Labels of the pass-through blocks this wire stands for. */
  via: string[]
  lane: string | undefined
  /** The wire belongs to the chain of a backup service. */
  backup: SharedBackup | undefined
}

/**
 * A connection from another device into an input of this one that the flow cannot draw as a wire (an end that is not a
 * node of the flow, or a link that does not run from an earlier stage to a later one): it stays a chip on the card.
 */
export interface FlowLink {
  edge: EdgeModel
  ends: EdgeEnds
  /** The input it feeds. */
  toId: string
}

/** A lane with many outputs: the control that folds and unfolds it. */
export interface FlowFold {
  key: string
  label: string
  count: number
  open: boolean
}

export interface FlowHop {
  key: string
  stageIndex: number
  vdcmId: string
  vdcmName: string
  reachable: boolean
  leg: HopModel['leg']
  active: boolean
  health: HealthState
  note: string | undefined
  receiveOnly: boolean
  redundant: boolean
  /** The stage is an Active / Active pair (see HopModel.activeActive). */
  activeActive: boolean
  /** One ribbon for each backup service whose chain the card holds, and whether the card is shared with the service itself. */
  ribbons: BackupRibbon[]
  backupShared: boolean
  nodes: FlowNode[]
  edges: FlowEdge[]
  incoming: FlowLink[]
  stubs: StubModel[]
  /** The lanes that can be folded, open or not. */
  folds: FlowFold[]
  /** One line for each lane that does not say which input feeds which output: shown on the card. */
  pairingNotes: PairingNote[]
  /** The redundancy groups of the device (path schema v3), in drawing order; empty for a path without them. */
  groups: GroupView[]
}

/** A lane (or a hop without lanes) that joins several main inputs to several outputs without saying which feeds which. */
export interface PairingNote {
  /** The lane ID; `hop` for a hop that has no lanes. */
  lane: string
  inputs: string[]
  outputs: string[]
  /** The line on the card. */
  text: string
  /** Which inputs and outputs, for the tooltip and the screen reader. */
  detail: string
}

/**
 * A stored link between two devices, drawn as one curve from the output block of the upstream card to the input block of
 * the downstream card. Exactly the stored edge (`linkId`): nothing is joined that the path does not join.
 */
export interface FlowWire {
  /** The stored edge ID (`x:<from>><to>`). */
  id: string
  linkId: string
  edge: EdgeModel
  ends: EdgeEnds
  fromHop: string
  /** The node it leaves: the output, or the fold that holds it. */
  fromId: string
  toHop: string
  toId: string
  state: EdgeState
  /** The link belongs to the chain of a backup service. */
  backup: SharedBackup | undefined
  /** What the pill on the curve says: protocol, port, bit rate, and the health word when it is not OK. */
  text: string
  /** The accessible name: "SRT link from Source output 233.32.1.8:50000 to MUX 01 input A, OK". */
  label: string
}

export interface FlowGraph {
  hops: FlowHop[]
  /** The links between devices that are drawn as wires, in the order of the stored path. */
  wires: FlowWire[]
  /** Nodes over every hop, for the "too big to draw" rule. */
  nodeCount: number
}

/** More nodes than this and the flow gives way to the table (docs/UI_DESIGN.md §4.3). */
export const FLOW_MAX_NODES = 60

export interface FlowOptions {
  shared?: SharedContext
  /** Folded lanes (by `laneKey`) the operator opened. */
  opened?: ReadonlySet<string>
  /** A row to keep visible: its folded lane opens. */
  reveal?: string
  /** Open every lane: the "Selected block" panel looks a block up in a graph of this kind. */
  expandAll?: boolean
}

const NO_LANES: ReadonlySet<string> = new Set()

/** Transports of an ABR source (HTTP, HLS, DASH) that the vDCM calls ABR2TS; the path stores only the transport. */
const ABR_TRANSPORTS: ReadonlySet<string> = new Set(['HTTP', 'HLS', 'DASH'])

const ROLE_WORD: Record<PathRole, string> = { main: 'MAIN', backup: 'BACKUP', alternate: 'ALTERNATE', merged: 'MERGED' }

function iconOfProtocol(protocol: string | undefined, fallback: FlowIconName): FlowIconName {
  switch ((protocol ?? '').toUpperCase()) {
    case 'HTTP':
    case 'HLS':
    case 'DASH':
      return 'http'
    case 'UDP':
    case 'RTP':
      return 'udp'
    case 'SRT':
    case 'RIST':
    case 'ZIXI':
    case 'RTMP':
      return 'srt'
    case 'ASI':
      return 'asi'
    case 'SDI':
      return 'sdi'
    case 'HDMI':
      return 'hdmi'
    case 'TSFILE':
      return 'file'
    default:
      return fallback
  }
}

const BLOCK_ICON: Record<string, FlowIconName> = {
  passthrough: 'pass',
  protocol_conversion: 'conv',
  descrambling: 'unlock',
  transcode: 'transcode',
  encode: 'transcode',
  abr: 'abr',
  packager: 'pack',
  decode: 'decode',
}

const KIND_WORD: Record<FlowKind, string> = { input: 'input', block: 'processing block', output: 'output', fold: 'folded outputs' }

/** "HTTP → UDP", from the stored detail of a protocol conversion. */
function conversionOf(row: RowModel): string {
  const list = (v: unknown) => (Array.isArray(v) ? v.map(String).join(', ') : typeof v === 'string' ? v : '')
  const from = list(row.detail?.from)
  const to = list(row.detail?.to)
  if (from && to) return `${from} → ${to}`
  const m = /^Protocol conversion (.+)$/.exec(row.label)
  return m?.[1] ?? ''
}

/** What follows the protocol word (or the endpoint) on the parameter line of an input or output: the role of one of several inputs, the bit rate. */
function paramRest(row: RowModel, hopInputs: number): string[] {
  if (row.kind === 'input') return hopInputs > 1 ? [row.role ?? '', row.active ? 'active' : 'standby'] : []
  return row.bitrate !== undefined ? [formatBitrate(row.bitrate)] : []
}

function paramOf(row: RowModel, hopInputs: number): string {
  switch (row.kind) {
    case 'input':
    case 'output': {
      // The title already says the protocol; an endpoint takes its place so that the line says where the stream is on the network.
      const lead = row.endpoint ? netText(row.endpoint) : (row.protocol ?? '')
      return [lead, ...paramRest(row, hopInputs)].filter(Boolean).join(' · ')
    }
    default: {
      if (row.blockType === 'protocol_conversion') return conversionOf(row)
      const name = row.detail?.name
      if (typeof name === 'string' && name !== '') return name
      return ''
    }
  }
}

function titleOf(row: RowModel): string {
  if (row.blockType === 'protocol_conversion') return 'Protocol conversion'
  return row.label
}

interface RawEdge {
  id: string
  from: string
  to: string
  active: boolean
  via: string[]
  lane: string | undefined
  services: string[] | undefined
  /** The path does not store which input feeds which output across this edge. */
  unknown: boolean
}

/** Replaces each pure pass-through block by the wires through it, keeping the order of the stored edges. */
function contract(nodes: RowModel[], edges: RawEdge[], keep: ReadonlySet<string>): { nodes: RowModel[]; edges: RawEdge[] } {
  let es = edges
  const gone = new Set<string>()
  for (const n of nodes) {
    if (n.blockType !== 'passthrough' || keep.has(n.id)) continue
    const ins = es.filter((e) => e.to === n.id)
    const outs = es.filter((e) => e.from === n.id)
    if (ins.length === 0 || outs.length === 0) continue
    const at = es.findIndex((e) => e.to === n.id || e.from === n.id)
    const merged: RawEdge[] = []
    for (const i of ins) {
      for (const o of outs) {
        merged.push({
          id: `c:${i.from}>${o.to}`,
          from: i.from,
          to: o.to,
          active: i.active && o.active,
          via: [...i.via, n.label, ...o.via],
          lane: o.lane ?? i.lane,
          services: o.services ?? i.services,
          unknown: i.unknown || o.unknown,
        })
      }
    }
    es = [...es.slice(0, at), ...merged, ...es.slice(at).filter((e) => e.to !== n.id && e.from !== n.id)]
    gone.add(n.id)
  }
  return { nodes: nodes.filter((n) => !gone.has(n.id)), edges: es }
}

/** What the stored hop says about a lane that has several inputs and outputs. */
interface Pairing {
  /** Lanes (by ID; `hop` for a hop without lanes) that do not say which input feeds which output. */
  unpaired: Map<string, PairingNote>
  /** Pass-through blocks that are a multiplexer: the output TS they feed carries services of these inputs. */
  muxes: Map<string, { inputs: string[]; output: string }>
}

/** An input that stands for itself: a TS backup is the same input on another leg, so it is not counted. */
const independent = (n: PathNode | undefined) => n !== undefined && n.role !== 'backup'

/**
 * Where the stored hop is silent or explicit about who feeds whom.
 *
 *  - A lane of pass-through (or descrambled, or untraced) outputs with two or more independent inputs and two or more
 *    outputs has one shared chain: the path does not say which input feeds which output. It is "unpaired". The same goes
 *    for a hop without lanes (an old inventory) that has the same shape.
 *  - A pass-through lane with one output that says it carries services of several inputs (`origin.feeders`) is a
 *    multiplexer, and its pass-through block is the step to draw as one.
 *
 * A processing lane is neither: its service is the shared step, and the inputs are its alternates.
 */
function pairingOf(stored: PathHop | undefined, rows: readonly RowModel[]): Pairing {
  const out: Pairing = { unpaired: new Map(), muxes: new Map() }
  if (!stored || stored.receiveOnly === true) return out
  const ids = new Set(rows.map((r) => r.id))
  const input = new Map(stored.inputs.map((n) => [n.entity.entityId, n]))
  const output = new Map(stored.outputs.map((n) => [n.entity.entityId, n]))
  const label = (id: string) => (input.get(id) ?? output.get(id))?.entity.label.replace(/^(IN|OUT)\s+/, '') ?? id
  const note = (lane: string, kind: string, inputs: string[], outputs: string[]): PairingNote => ({
    lane,
    inputs,
    outputs,
    text: `${kind}: which input feeds which output is not stored (${String(inputs.length)} inputs, ${String(outputs.length)} outputs share one chain).`,
    detail: `${kind}: which input feeds which output is not stored. Inputs ${inputs.map(label).join(', ')} and outputs ${outputs.map(label).join(', ')} share this chain, so the dotted wires only show what is joined.`,
  })
  const lanes = stored.lanes ?? []
  if (lanes.length === 0) {
    const ins = stored.inputs.filter((n) => independent(n) && ids.has(n.entity.entityId)).map((n) => n.entity.entityId)
    const outs = stored.outputs.filter((n) => ids.has(n.entity.entityId)).map((n) => n.entity.entityId)
    if (ins.length >= 2 && outs.length >= 2) out.unpaired.set('hop', note('hop', 'This device', ins, outs))
    return out
  }
  for (const lane of lanes) {
    if (lane.kind === 'processed' || lane.kind === 'decoded') continue
    const ins = lane.inputs.filter((id) => independent(input.get(id)) && ids.has(id))
    const outs = lane.outputs.filter((id) => ids.has(id))
    if (ins.length >= 2 && outs.length >= 2) {
      out.unpaired.set(lane.id, note(lane.id, lane.label, ins, outs))
      continue
    }
    const only = outs.length === 1 ? output.get(outs[0] ?? '') : undefined
    const feeders = only?.origin?.feeders ?? []
    const block = lane.kind === 'passthrough' ? rows.find((r) => r.blockType === 'passthrough' && lane.blocks.includes(r.id)) : undefined
    if (block && only && feeders.filter((id) => ids.has(id)).length >= 2) out.muxes.set(block.id, { inputs: feeders, output: only.entity.entityId })
  }
  return out
}

/**
 * Downstream blocks of a loss. A failure that has its own loss alarm (`ALARM`, the stored root cause, no `affectedBy`, not
 * a standby leg) makes what it feeds AFFECTED, along carrying wires only, and only where nothing else carries the stream:
 * a block that another active, healthy input also feeds is not affected (an alternate input takes over), except a
 * multiplexer, which lacks the programs of the failed input. A wire that does not say who feeds whom (`unknown`) carries
 * no failure. In the path of a merged service the failure goes only along wires that share a service with it, so a
 * service's blocks never take the failure of another service's.
 */
function deriveAffected(
  nodes: Map<string, FlowNode>,
  edges: RawEdge[],
  muxIds: ReadonlySet<string>,
): Map<string, { by: string; byLabel: string }> {
  const out = new Map<string, { by: string; byLabel: string }>()
  const succ = new Map<string, RawEdge[]>()
  const pred = new Map<string, RawEdge[]>()
  for (const e of edges) {
    if (e.unknown) continue
    succ.set(e.from, [...(succ.get(e.from) ?? []), e])
    pred.set(e.to, [...(pred.get(e.to) ?? []), e])
  }
  const origins = new Set<string>()
  for (const origin of nodes.values()) {
    // The stored root cause is the loss-family alarm with nothing upstream of it: any other ALARM says nothing about the
    // signal downstream.
    if (origin.kind === 'fold' || origin.health !== 'ALARM' || origin.affected || origin.standby || !origin.rootCause) continue
    origins.add(origin.id)
    const mine = origin.owners.map((o) => o.id)
    const seen = new Set<string>([origin.id])
    const queue = [origin.id]
    while (queue.length > 0) {
      const id = queue.shift() ?? ''
      for (const e of succ.get(id) ?? []) {
        if (!e.active || seen.has(e.to)) continue
        if (mine.length > 0 && e.services !== undefined && !e.services.some((s) => mine.includes(s))) continue
        seen.add(e.to)
        queue.push(e.to)
        const target = nodes.get(e.to)
        if (target && !target.affected && !out.has(target.id) && !(target.health === 'ALARM' && target.row?.affectedBy === undefined)) {
          out.set(target.id, { by: origin.id, byLabel: origin.title })
        }
      }
    }
  }
  // Only what nothing healthy feeds: drop the blocks that an active input outside the failure also carries, and what
  // follows only them. Until nothing changes.
  for (let changed = true; changed; ) {
    changed = false
    for (const id of [...out.keys()]) {
      if (muxIds.has(id)) continue
      const fed = (pred.get(id) ?? []).filter((e) => e.active)
      if (fed.some((e) => !origins.has(e.from) && !out.has(e.from) && nodes.get(e.from)?.health !== 'ALARM')) {
        out.delete(id)
        changed = true
      }
    }
  }
  return out
}

function originPill(o: OriginInfo): FlowPill {
  const tone: PillTone = o.kind === 'descrambled' ? 'descrambled' : o.kind === 'decoded' || o.kind === 'processed' ? 'decoded' : o.kind === 'mixed' ? 'mux' : 'neutral'
  return { id: 'origin', text: o.chip, tone, inferred: false, title: o.phrase, origin: o.kind }
}

/** Blocks that make something of their input (a pass-through, a conversion or a descrambler only hands it on). */
const PROCESSING_BLOCKS = new Set(['transcode', 'encode', 'abr', 'decode'])

const DEAD_END_TITLE =
  'The device runs this processing on the input but routes none of its result to an output, so nothing it makes leaves the device. The outputs on this card come from other branches.'

/** A branch the device runs but routes to no output: a lane that is not a pass-through and holds no output and no packager. */
function deadEndLane(hop: PathHop | undefined, laneId: string | undefined): boolean {
  if (!hop || laneId === undefined) return false
  const lane = hop.lanes?.find((l) => l.id === laneId)
  return lane !== undefined && lane.kind !== 'passthrough' && lane.outputs.length === 0 && lane.packagers.length === 0
}

/** Whether the path has a processing branch that feeds no output: the legend explains the pill only then. */
export function hasDeadEndProcessing(path: ServicePath): boolean {
  return path.stages.some((st) =>
    st.hops.some((h) => h.blocks.some((b) => PROCESSING_BLOCKS.has(b.type) && b.lane !== undefined && deadEndLane(h, b.lane))),
  )
}

function buildHop(hop: HopModel, path: ServicePath, model: ReturnType<typeof buildModel>, options: FlowOptions): FlowHop {
  const opened = options.opened ?? NO_LANES
  const rows = hop.rows.filter((r) => r.kind === 'input' || r.kind === 'block' || r.kind === 'output' || r.kind === 'packager')
  const ids = new Set(rows.map((r) => r.id))
  const hopInputs = rows.filter((r) => r.kind === 'input').length
  const storedHop = path.stages.find((st) => st.index === hop.stageIndex)?.hops.find((h) => h.vdcm.id === hop.vdcmId)
  const pairing = pairingOf(storedHop, rows)
  const groups = storedHop ? buildGroups(storedHop, { relations: options.shared?.relations ?? [], splicing: pathIsSplicing(path) }) : []
  const unpairedLane = (lane: string | undefined) => pairing.unpaired.has('hop') || (lane !== undefined && pairing.unpaired.has(lane))

  // The wires of the device as stored, once each.
  const seen = new Set<string>()
  let edges: RawEdge[] = []
  for (const e of path.edges) {
    if (e.linkId !== undefined || !ids.has(e.fromEntity) || !ids.has(e.toEntity) || seen.has(e.id)) continue
    seen.add(e.id)
    edges.push({ id: e.id, from: e.fromEntity, to: e.toEntity, active: e.active, via: [], lane: e.lane, services: e.services, unknown: unpairedLane(e.lane) })
  }

  // The steps that stay steps although they are only a pass-through: a multiplexer, and the shared step of a lane whose
  // pairing is not stored (contracting it would draw one wire for every input and output pair). Found on the stored
  // graph, before the pass-through blocks are contracted.
  const muxIds = new Set(pairing.muxes.keys())
  const keepIds = new Set(muxIds)
  for (const r of rows) {
    if (r.blockType === 'passthrough' && (pairing.unpaired.has('hop') || (r.laneId !== undefined && pairing.unpaired.has(r.laneId)))) keepIds.add(r.id)
  }
  const contracted = contract(rows, edges, keepIds)
  let order = contracted.nodes.map((r) => r.id)
  edges = contracted.edges

  // Folded lanes: a lane with more outputs than COLLAPSE_AT is one node until the operator opens it.
  const foldNodes = new Map<string, FlowNode>()
  for (const lr of hop.rows) {
    const lane = lr.kind === 'lane' ? lr.lane : undefined
    if (!lane?.collapsible) continue
    const revealed = options.reveal !== undefined && rows.some((r) => r.id === options.reveal && r.laneId === lane.id && r.kind === 'output')
    if (options.expandAll === true || opened.has(lane.key) || revealed) continue
    const members = rows.filter((r) => r.kind === 'output' && r.laneId === lane.id && order.includes(r.id))
    if (members.length <= COLLAPSE_AT) continue
    const foldId = `collapsed:${hop.key}:${lane.id}`
    const memberIds = new Set(members.map((m) => m.id))
    const into = new Map<string, RawEdge>()
    for (const e of edges.filter((x) => memberIds.has(x.to))) {
      const have = into.get(e.from)
      into.set(e.from, have ? { ...have, active: have.active || e.active } : { ...e, id: `f:${e.from}>${foldId}`, to: foldId, via: [] })
    }
    edges = [...edges.filter((e) => !memberIds.has(e.to)), ...into.values()]
    const at = order.findIndex((id) => memberIds.has(id))
    order = order.filter((id) => !memberIds.has(id))
    order.splice(at, 0, foldId)
    const worst = worstOf(members.map((m) => m.health))
    foldNodes.set(foldId, {
      id: foldId,
      kind: 'fold',
      hop: hop.key,
      row: undefined,
      title: `${String(members.length)} outputs`,
      param: `worst ${worst}`,
      icon: 'fold',
      health: worst,
      standby: !hop.active,
      rootCause: false,
      affected: undefined,
      pairing: undefined,
      pills: [],
      owners: lr.lane?.owners ?? [],
      backups: lr.lane?.backups ?? [],
      letter: undefined,
      redundancy: [],
      splice: [],
      loopback: [],
      fedBy: [],
      feeds: [],
      inWires: [],
      outWires: [],
      inLinks: [],
      outLinks: [],
      facts: [],
      fold: { key: lane.key, count: members.length, ids: members.map((m) => m.id) },
    })
  }

  const rowById = new Map(rows.map((r) => [r.id, r]))
  const nodes = new Map<string, FlowNode>()
  for (const id of order) {
    const fold = foldNodes.get(id)
    if (fold) {
      nodes.set(fold.id, fold)
      continue
    }
    const row = rowById.get(id)
    if (!row) continue
    const kind: FlowKind = row.kind === 'input' ? 'input' : row.kind === 'output' ? 'output' : 'block'
    const pills: FlowPill[] = []
    const facts: FlowFact[] = []
    // The legs this input is in the groups of the hop: they say its role and state, instead of the stored role.
    const legs = row.kind === 'input' ? groups.flatMap((g) => g.legs.filter((l) => l.nodeId === row.id).map((leg) => ({ g, leg }))) : []
    const redundancy: string[] = []
    if (row.kind === 'input') {
      if (legs.length > 0) {
        if (row.letter) pills.push({ id: 'letter', text: row.letter, tone: 'role', inferred: false, title: `Input ${row.letter} of this device` })
        for (const { g, leg } of legs) {
          for (const p of legPillsOf(g, leg)) {
            // An input that is a leg of two groups with the same role and state says it once.
            if (pills.some((x) => x.text === p.text)) continue
            pills.push({ id: p.id, text: p.text, tone: p.tone === 'role' ? 'role' : p.tone === 'standby' ? 'standby' : p.tone, inferred: false, title: p.title, ...(p.text.includes(':') && { wide: true }) })
          }
          if (g.passive) {
            // The URLs of a source: one row per URL, the masked URL as sent; no state words, the device never says which one is in use.
            if (g.legs[0]?.pos === leg.pos && g.urls) redundancy.push(`${g.levelLabel}: ${urlsText(g.urls)}`)
            facts.push({ label: legFactLabel(g, leg), value: legFact(g, leg), basis: 'stored', mono: true })
            continue
          }
          redundancy.push(`${leg.roleLabel.toLowerCase()} leg of ${g.levelLabel.toLowerCase()}: ${leg.status.text.toLowerCase().replace(' · ', ', ')}${leg.chip ? `, ${leg.chip.text}` : ''}`)
          facts.push({ label: 'Redundancy', value: legFact(g, leg), basis: 'stored' })
        }
      } else if (row.letter) {
        pills.push({ id: 'role', text: `${row.letter} · ${ROLE_WORD[row.role ?? 'main']}`, tone: 'role', inferred: false, title: `${row.role ?? 'main'} input of this device${row.active ? ', carrying the service' : ', standby'}` })
      }
      if (row.protocol && ABR_TRANSPORTS.has(row.protocol.toUpperCase())) {
        pills.push({
          id: 'abr2ts',
          text: 'ABR2TS',
          tone: 'format',
          inferred: true,
          title: `Inferred: the input arrives over ${row.protocol}, a transport the vDCM adapter reports only for ABR2TS sources. The path does not store the input type`,
        })
        facts.push({ label: 'Input type', value: `ABR2TS (from the ${row.protocol} transport, which only an ABR2TS source reports; the path stores no input type)`, basis: 'inferred' })
      }
    }
    const splice: string[] = []
    if (row.kind === 'output' && row.splice) {
      for (const sp of row.splice) {
        pills.push(...splicePills(sp))
        splice.push(spliceSentence(sp))
        facts.push({ label: 'Splice', value: spliceSentence(sp), basis: 'stored' })
      }
    }
    if (row.kind === 'output' && row.origin) pills.push(originPill(row.origin))
    const loopback = row.loopback ?? []
    for (const [i, sentence] of loopback.entries()) {
      // A loopback is not a wire: the device takes its own output back in. The mark is on both ends; the sentence names the other one.
      if (i === 0) pills.push({ id: 'loopback', text: LOOPBACK_MARK, tone: 'loopback', inferred: false, title: sentence })
      facts.push({ label: 'Loopback', value: sentence, basis: 'stored' })
    }
    const mux = pairing.muxes.get(row.id)
    if (mux) {
      pills.push({
        id: 'mux',
        text: 'MUX',
        tone: 'mux',
        inferred: false,
        title: `The output TS carries services of ${String(mux.inputs.length)} different inputs (stored on the output), which makes it a multiplexer. The path stores the step as Passthrough`,
      })
      facts.push({
        label: 'Multiplexer',
        value: `the output TS is built from services of ${String(mux.inputs.length)} inputs (stored on the output); the path stores this step as Passthrough`,
        basis: 'stored',
      })
    }
    const unpaired = (row.laneId !== undefined ? pairing.unpaired.get(row.laneId) : undefined) ?? pairing.unpaired.get('hop')
    if (unpaired && row.kind === 'block' && rows.find((r) => r.kind === 'block' && (unpaired.lane === 'hop' || r.laneId === unpaired.lane))?.id === row.id) {
      pills.push({
        id: 'pairing',
        text: 'PAIRING NOT STORED',
        tone: 'unknown',
        inferred: false,
        unknown: true,
        title: 'Which input feeds which output is not stored: the path keeps one shared chain for all of them. The wires are dotted and say only what the chain joins',
      })
    }
    if (row.blockType === 'descrambling') {
      facts.push({ label: 'Stream in', value: 'expected scrambled (a descrambler is configured on it; the path stores no scrambling state)', basis: 'inferred' })
      facts.push({ label: 'Stream out', value: 'clear (what a descrambler delivers)', basis: 'inferred' })
      facts.push({ label: 'Own alarms', value: 'none are stored for this block: its health is derived from the signal reaching it', basis: 'stored' })
    } else if (row.blockType === 'protocol_conversion' || row.blockType === 'passthrough') {
      facts.push({ label: 'Own alarms', value: 'none are stored for this block: its health is derived (worst active input, at most WARNING)', basis: 'stored' })
    }
    if (row.kind === 'block' && deadEndLane(storedHop, row.laneId) && PROCESSING_BLOCKS.has(row.blockType ?? '')) {
      // The device runs it but routes nothing it makes to an output (an internal note that is not part of this repository section 10): the Table
      // view says it in the lane header; here the block says it, so that nothing after it does not read as a missing output.
      pills.push({ id: 'no-output', text: 'FEEDS NO OUTPUT', tone: 'neutral', inferred: false, title: DEAD_END_TITLE })
      facts.push({ label: 'Output', value: 'none: the device routes no output from this block', basis: 'stored' })
    }
    if (!row.active && legs.length === 0) pills.push({ id: 'standby', text: 'STANDBY', tone: 'standby', inferred: false, title: 'Not carrying the service' })
    if (row.rootCause) pills.push({ id: 'root', text: 'ROOT CAUSE', tone: 'root', inferred: false, title: 'Furthest upstream point with a loss alarm (provisional)' })
    const stored = row.affectedBy
    nodes.set(row.id, {
      id: row.id,
      kind,
      hop: hop.key,
      row,
      title: mux ? 'Multiplexer' : titleOf(row),
      param: mux ? `${String(mux.inputs.length)} inputs → 1 output` : unpaired && row.blockType === 'passthrough' ? `${String(unpaired.inputs.length)} inputs · ${String(unpaired.outputs.length)} outputs` : paramOf(row, legs.length > 0 ? 1 : hopInputs),
      ...(row.endpoint && kind !== 'block' && { net: { endpoint: row.endpoint, rest: paramRest(row, legs.length > 0 ? 1 : hopInputs).filter(Boolean).join(' · ') } }),
      icon: mux ? 'mux' : kind === 'input' ? iconOfProtocol(row.protocol, 'input') : kind === 'output' ? iconOfProtocol(row.protocol, 'output') : (BLOCK_ICON[row.blockType ?? ''] ?? 'pass'),
      health: row.health,
      standby: !row.active,
      rootCause: row.rootCause,
      affected: stored ? { by: stored.entityId, byLabel: stored.label, basis: 'stored' } : undefined,
      pairing: undefined,
      pills,
      owners: row.owners ?? [],
      backups: row.backups ?? [],
      letter: row.letter,
      redundancy,
      splice,
      loopback,
      fedBy: [],
      feeds: [],
      inWires: [],
      outWires: [],
      inLinks: [],
      outLinks: [],
      facts,
    })
  }

  // The drawn wires, with their state. Only edges between drawn nodes; a standby wire is just that.
  const place = new Map(order.map((id, i) => [id, i]))
  const drawn = edges
    .filter((e) => nodes.has(e.from) && nodes.has(e.to))
    .sort((a, b) => (place.get(a.from) ?? 0) - (place.get(b.from) ?? 0) || (place.get(a.to) ?? 0) - (place.get(b.to) ?? 0))
  const derived = deriveAffected(nodes, drawn, muxIds)
  for (const [id, by] of derived) {
    const n = nodes.get(id)
    if (!n) continue
    n.affected = { ...by, basis: 'inferred' }
    n.pills.push({
      id: 'affected',
      text: 'AFFECTED',
      tone: 'affected',
      inferred: true,
      title: `Inferred: downstream of ${by.byLabel}, which is in ALARM. Its own health is unchanged`,
    })
    n.facts.push({ label: 'Affected', value: `downstream of ${by.byLabel}, which is in ALARM (its own health stays ${n.health})`, basis: 'inferred' })
  }
  for (const n of nodes.values()) {
    if (n.affected?.basis === 'stored') {
      n.pills.push({ id: 'affected', text: 'AFFECTED', tone: 'affected', inferred: false, title: `Affected by upstream: ${n.affected.byLabel}` })
    }
  }
  const flowEdges: FlowEdge[] = drawn.map((e) => {
    const from = nodes.get(e.from)
    const to = nodes.get(e.to)
    // A wire that does not say who feeds whom says nothing about a failure either: it is neither broken nor dead.
    const state: EdgeState = !e.active
      ? 'standby'
      : e.unknown
        ? 'ok'
        : from && from.health === 'ALARM' && !from.affected
          ? 'broken'
          : from?.affected
            ? 'dead'
            : 'ok'
    const lock = to?.row?.blockType === 'descrambling' ? 'scrambled' : from?.row?.blockType === 'descrambling' ? 'clear' : undefined
    const backup = backupsOf(options.shared, e.services)[0]
    return { id: e.id, from: e.from, to: e.to, active: e.active, state, lock, pairing: e.unknown ? 'unknown' : 'stored', via: e.via, lane: e.lane, backup }
  })
  for (const e of flowEdges) {
    nodes.get(e.from)?.feeds.push(e.to)
    nodes.get(e.to)?.fedBy.push(e.from)
    if (e.pairing === 'unknown') {
      for (const id of [e.from, e.to]) {
        const n = nodes.get(id)
        if (n && n.pairing === undefined) {
          n.pairing = 'unknown'
          const value =
            n.kind === 'input'
              ? 'which of the outputs of this chain this input feeds is not stored'
              : n.kind === 'output'
                ? 'which of the inputs of this chain feeds this output is not stored'
                : 'shared by several inputs and outputs: which input feeds which output is not stored; the wires only show what is joined'
          n.facts.push({ label: 'Pairing', value, basis: 'unknown' })
        }
      }
    }
  }
  for (const n of nodes.values()) {
    if (n.row?.blockType === 'descrambling' && n.fedBy.length === 0) n.facts = n.facts.filter((f) => f.label !== 'Stream in')
  }

  return {
    key: hop.key,
    stageIndex: hop.stageIndex,
    vdcmId: hop.vdcmId,
    vdcmName: hop.vdcmName,
    reachable: hop.reachable,
    leg: hop.leg,
    active: hop.active,
    health: hop.health,
    note: hop.note,
    receiveOnly: hop.receiveOnly,
    redundant: hop.redundant,
    activeActive: hop.activeActive,
    ribbons: hop.ribbons,
    backupShared: hop.backupShared,
    nodes: [...nodes.values()],
    edges: flowEdges,
    incoming: [],
    stubs: model.stubs.filter((s) => s.target === hop.key),
    folds: hop.rows.flatMap((r) =>
      r.kind === 'lane' && r.lane?.collapsible
        ? [{ key: r.lane.key, label: r.lane.label, count: r.lane.outputCount, open: !foldNodes.has(`collapsed:${hop.key}:${r.lane.id}`) }]
        : [],
    ),
    pairingNotes: [...pairing.unpaired.values()],
    // The drawings never see a passive group (the URLs of a source): it only puts a pill and rows on its source node, above.
    groups: groups.filter((g) => !g.passive),
  }
}

/** "UDP :50000", "SRT :34003": the words on the pill of a link (the full address is in its name and tooltip). */
function shortAddress(address: string): string {
  const at = address.lastIndexOf(':')
  return at >= 0 ? address.slice(at) : address.length > 14 ? `${address.slice(0, 13)}…` : address
}

/** The words on the pill: protocol, port, bit rate, then the health word when it is not OK and `ambiguous`. */
export function wireText(e: Pick<EdgeModel, 'protocol' | 'address' | 'bitrate' | 'health' | 'ambiguous'>): string {
  const parts = [e.protocol || 'LINK']
  if (e.address) parts.push(shortAddress(e.address))
  if (e.bitrate !== undefined) parts.push(`· ${formatBitrate(e.bitrate)}`)
  if (e.health !== 'OK') parts.push(e.health)
  if (e.ambiguous) parts.push('ambiguous')
  return parts.join(' ')
}

const bare = (label: string) => label.replace(/^(OUT|IN)\s+/, '')

/** "SRT link from Source output 233.32.1.8:50000 to MUX 01 input A, standby, WARNING": the accessible name of a link. */
export function wireLabel(edge: EdgeModel, ends: EdgeEnds): string {
  const input = ends.toLetter ? `input ${ends.toLetter} ${bare(ends.toLabel)}` : `input ${bare(ends.toLabel)}`
  return [
    `${edge.protocol || 'Link'}${edge.protocol ? ' link' : ''} from ${ends.fromDevice} ${ends.fromWord === 'packager' ? 'packager' : 'output'} ${bare(ends.fromLabel)} to ${ends.toDevice} ${input}`,
    ...(edge.address && !ends.fromLabel.includes(edge.address) && !ends.toLabel.includes(edge.address) ? [edge.address] : []),
    ...(edge.bitrate !== undefined ? [formatBitrate(edge.bitrate)] : []),
    ...(edge.active ? [] : ['standby']),
    ...(edge.ambiguous ? ['ambiguous'] : []),
    edge.health,
  ].join(', ')
}

/** The state of a link, by the rules of the wires inside a card, with the stored health of the link itself. */
function wireState(edge: EdgeModel, from: FlowNode): EdgeState {
  if (!edge.active) return 'standby'
  if (edge.health === 'ALARM' || (from.health === 'ALARM' && !from.affected)) return 'broken'
  return from.affected ? 'dead' : 'ok'
}

/**
 * The flow of a path: one graph per device (hop), in stage order, main leg first, and the links between devices as wires
 * from an output of one to an input of another. A link that cannot be placed (an end that is not drawn, or one that does
 * not run from an earlier stage to a later one) stays a chip on the card it ends in; an unresolved stub stays a stub.
 */
export function buildFlow(path: ServicePath, showStandby: boolean, options: FlowOptions = {}): FlowGraph {
  const model = buildModel(path, showStandby, { expandAll: true, ...(options.shared && { shared: options.shared }) })
  const ends = edgeEnds(model)
  const hops = model.hops.map((h) => buildHop(h, path, model, options))
  const byKey = new Map(hops.map((h) => [h.key, h]))
  const wires: FlowWire[] = []
  for (const e of model.edges) {
    const en = ends.get(e.id)
    const src = byKey.get(e.source)
    const dst = byKey.get(e.target)
    if (!en || !dst) continue
    // A folded lane holds its outputs in one node: the link leaves that node.
    const from = src?.nodes.find((n) => n.id === e.sourceHandle || n.fold?.ids.includes(e.sourceHandle) === true)
    const to = dst.nodes.find((n) => n.id === e.targetHandle)
    if (!src || !from || !to || src.stageIndex >= dst.stageIndex) {
      dst.incoming.push({ edge: e, ends: en, toId: e.targetHandle })
      continue
    }
    const wire: FlowWire = {
      id: e.id,
      linkId: e.linkId,
      edge: e,
      ends: en,
      fromHop: src.key,
      fromId: from.id,
      toHop: dst.key,
      toId: to.id,
      state: wireState(e, from),
      backup: e.backup,
      text: wireText(e),
      label: wireLabel(e, en),
    }
    wires.push(wire)
    from.outWires.push(wire.id)
    from.outLinks.push(`${e.protocol || 'link'} link to ${en.toDevice} input ${en.toLetter ?? bare(en.toLabel)}`)
    to.inWires.push(wire.id)
    to.inLinks.push(`${e.protocol || 'link'} link from ${en.fromDevice} output ${bare(en.fromLabel)}`)
  }
  return { hops, wires, nodeCount: hops.reduce((n, h) => n + h.nodes.length, 0) }
}

/** The node a row is drawn as, for the "Selected block" panel. */
export function flowNodeOf(graph: FlowGraph, id: string): FlowNode | undefined {
  for (const h of graph.hops) {
    const n = h.nodes.find((x) => x.id === id)
    if (n) return n
  }
  return undefined
}

/** The ID of a folded lane that holds an output, so that picking the output opens the lane. */
export function foldKeyOf(path: ServicePath, id: string | undefined): string | undefined {
  if (id === undefined) return undefined
  for (const stage of path.stages) {
    for (const hop of stage.hops) {
      const lane = hop.lanes?.find((l) => l.outputs.includes(id))
      if (lane) return laneKey(hopKey(stage, hop), lane.id)
    }
  }
  return undefined
}

/**
 * What lights up when the pointer, the focus or the selection is on a node: an input lights everything downstream, an
 * output everything upstream, a block both. Within one device.
 */
export function traceOf(hop: FlowHop, id: string): { nodes: Set<string>; edges: Set<string> } | undefined {
  const node = hop.nodes.find((n) => n.id === id)
  if (!node) return undefined
  const succ = new Map<string, FlowEdge[]>()
  const pred = new Map<string, FlowEdge[]>()
  for (const e of hop.edges) {
    succ.set(e.from, [...(succ.get(e.from) ?? []), e])
    pred.set(e.to, [...(pred.get(e.to) ?? []), e])
  }
  const nodes = new Set<string>([id])
  const edges = new Set<string>()
  const walk = (map: Map<string, FlowEdge[]>, next: (e: FlowEdge) => string) => {
    const queue = [id]
    while (queue.length > 0) {
      for (const e of map.get(queue.shift() ?? '') ?? []) {
        edges.add(e.id)
        const n = next(e)
        if (!nodes.has(n)) {
          nodes.add(n)
          queue.push(n)
        }
      }
    }
  }
  if (node.kind !== 'input') walk(pred, (e) => e.from)
  if (node.kind !== 'output') walk(succ, (e) => e.to)
  return { nodes, edges }
}

export interface Trace {
  nodes: Set<string>
  /** Wires inside a card (`d:...`) and links between cards (`x:...`). */
  edges: Set<string>
}

/**
 * What lights up when the pointer, the focus or the selection is on a node or on a link, across the cards: everything
 * upstream of it and everything downstream of it (not its siblings), through the stored wires and links. A link lights
 * itself, the path behind its source and the path ahead of its target.
 */
export function traceAcross(graph: FlowGraph, id: string): Trace | undefined {
  type Next = Map<string, { edge: string; other: string }[]>
  const succ: Next = new Map()
  const pred: Next = new Map()
  const known = new Set<string>()
  const add = (edge: string, from: string, to: string) => {
    succ.set(from, [...(succ.get(from) ?? []), { edge, other: to }])
    pred.set(to, [...(pred.get(to) ?? []), { edge, other: from }])
  }
  for (const h of graph.hops) {
    for (const n of h.nodes) known.add(n.id)
    for (const e of h.edges) add(e.id, e.from, e.to)
  }
  for (const w of graph.wires) add(w.id, w.fromId, w.toId)
  const wire = graph.wires.find((w) => w.id === id)
  if (!wire && !known.has(id)) return undefined
  const nodes = new Set<string>()
  const edges = new Set<string>()
  const walk = (start: string, map: Next) => {
    const queue = [start]
    nodes.add(start)
    while (queue.length > 0) {
      for (const e of map.get(queue.shift() ?? '') ?? []) {
        edges.add(e.edge)
        if (!nodes.has(e.other)) {
          nodes.add(e.other)
          queue.push(e.other)
        }
      }
    }
  }
  if (wire) {
    edges.add(wire.id)
    walk(wire.fromId, pred)
    walk(wire.toId, succ)
  } else {
    walk(id, pred)
    walk(id, succ)
  }
  return { nodes, edges }
}

/** "IN SRT :25004 → Protocol conversion → OUT 224.223.222.2:2000": the accessible sentence for a wire. */
export function edgeSentence(hop: FlowHop, e: FlowEdge): string {
  const title = (id: string) => hop.nodes.find((n) => n.id === id)?.title ?? id
  const bits = [`${title(e.from)} to ${title(e.to)}`]
  if (e.via.length > 0) bits.push(`through ${e.via.join(', ')}`)
  if (e.state === 'standby') bits.push('standby')
  if (e.state === 'broken') bits.push('broken: no signal')
  if (e.state === 'dead') bits.push('downstream of a failure')
  if (e.pairing === 'unknown') bits.push('which input feeds which output is not stored')
  if (e.lock === 'scrambled') bits.push('expected scrambled stream (inferred)')
  if (e.lock === 'clear') bits.push('clear stream (inferred)')
  return bits.join(', ')
}

/** The tooltip of a node: its title and parameter, and for an SRT or RIST end the sentence that says what the endpoint is. */
export function nodeTooltip(n: FlowNode): string {
  const head = `${n.title}${n.param ? ` · ${n.param}` : ''}`
  return n.net ? `${head}\n${netTitle(n.net.endpoint)}` : head
}

/** The sentence a screen reader hears for a node: what it is, its state, who owns it, what feeds and follows it. */
export function nodeSentence(hop: FlowHop, n: FlowNode): string {
  const title = (id: string) => hop.nodes.find((x) => x.id === id)?.title ?? id
  const bits = [`${n.title}${n.param ? ` ${n.param}` : ''}`, KIND_WORD[n.kind], `status ${n.health}`]
  if (n.net) bits.push(netTitle(n.net.endpoint))
  if (n.standby) bits.push('standby')
  if (n.rootCause) bits.push('root cause')
  if (n.affected) bits.push(`affected by ${n.affected.byLabel}${n.affected.basis === 'inferred' ? ' (inferred)' : ''}`)
  if (n.pairing === 'unknown') bits.push('which input feeds which output is not stored')
  for (const p of n.pills) if (p.inferred && p.id !== 'affected') bits.push(`${p.text} (inferred)`)
  for (const p of n.pills) if (!p.inferred && p.id === 'origin') bits.push(`origin ${p.text}`)
  if (n.owners.length > 0) bits.push(`owner ${n.owners.map((o) => `${o.name} (${o.functions})`).join(' and ')}`)
  for (const b of n.backups) bits.push(`backup service ${b.name}, ${b.active ? 'on air' : 'standby'}`)
  for (const r of n.redundancy) bits.push(r)
  for (const r of n.splice) bits.push(r)
  for (const r of n.loopback) bits.push(r)
  if (n.fedBy.length > 0) bits.push(`fed by ${n.fedBy.map(title).join('; ')}`)
  if (n.feeds.length > 0) bits.push(`feeds ${n.feeds.map(title).join('; ')}`)
  if (n.inLinks.length > 0) bits.push(`receives ${n.inLinks.join('; ')}`)
  if (n.outLinks.length > 0) bits.push(`sends ${n.outLinks.join('; ')}`)
  return bits.join(', ')
}
