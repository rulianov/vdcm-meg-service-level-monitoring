import type { LegFeedNode } from '@/api/path'
import type { FlowGraph, FlowHop, FlowNode, FlowWire } from './flowModel'
import { standbyDeviceTitle, standbyDeviceWord, stateKnown, type GroupLegView, type GroupTone, type GroupView } from './groups'

/*
 * The scene the redundancy layouts draw (docs/DESIGN_REDUNDANCY_VIEW.md, design C, the signal lanes): the groups of one hop nested into a tree
 * (the input groups under the service alternate that has them as a main, the service alternate in front of the processing blocks, the
 * output alternate in front of the output), the lanes of every group with their sender and the chain behind it, the rows the lanes
 * sit on, and the numbers of the selectors in signal order. Pure functions of the flow graph and the view model of the groups
 * (groups.ts `buildGroups`); no DOM, no variant logic: the three designs draw the same scene.
 *
 * `buildScene` returns undefined for a hop the lanes cannot draw without losing something (a group of the device level, two
 * unrelated groups on one side, an input that is not a leg, several outputs, a folded lane): the flow then draws that hop as the
 * classic card, so nothing is hidden.
 */

/** A block of the chain behind a sender: the feed of a backup, or the nodes of the device upstream of the main. */
export interface ChainNode {
  kind: 'input' | 'block' | 'output'
  label: string
  sub: string
  health: string
  /** The device the block is on. */
  device: string
  /** The flow node it is, when it is a node of the drawn path (it can then be picked); a feed block is not one. */
  flow?: FlowNode
}

export interface SceneSender {
  device: string
  output: string
  programme: string
  /** The blocks in signal order, ending at the output that feeds the leg; absent when the server sent no feed (older server). */
  chain?: ChainNode[]
}

export interface SceneLane {
  leg: GroupLegView
  title: string
  sub: string
  health: string
  /** The input node of the hop this leg is, so that it can be picked and wired. */
  node?: FlowNode
  sender?: SceneSender
  nested?: SceneGroup
  /** The main lane of an output group: it is the processing chain itself, there is no tile. */
  processed?: boolean
  /** A link from another card ends on this leg. */
  cross?: FlowWire
  /** The row of the layout: 0 is the spine (the main). */
  row: number
  /** The lane is carried by its selector AND by every selector on its route to the output: only then is it on air (see `markAir`). */
  air: boolean
  /** What the lane looks like: from its leg, and from `air`: a carried lane that is not on air is `running`. */
  kind: LegKind
}

export interface SceneGroup {
  g: GroupView
  lanes: SceneLane[]
  /** 1 for a group with no nested group, else one more than its deepest. */
  depth: number
  /** The number of the selector, in signal order, from 1. */
  no: number
  /** Every selector between this group and the output selects the branch it is on: what leaves this group reaches the output. */
  reach: boolean
  /** The kind of the wire that leaves the group. */
  outKind: LegKind
}

/** The device upstream of the main leg, drawn compact inside the redundancy card instead of as a card of its own. */
export interface SceneUp {
  hop: FlowHop
  nodes: ChainNode[]
  wire: FlowWire
}

export interface Scene {
  hop: FlowHop
  up?: SceneUp
  input?: SceneGroup
  /** The only input, when the hop has no input-side group. */
  plainInput?: FlowNode
  /** The processing blocks of the lane of the groups, in signal order. */
  blocks: FlowNode[]
  out?: SceneGroup
  /** The output the output group protects (the only one when the lane has one): on the spine. */
  output: FlowNode
  /** The other outputs of the lane of the groups, hanging off the spine after the last selector. */
  extraOutputs: FlowNode[]
  /** The other lanes of the device, drawn as bands under the lanes. */
  bands: SceneBand[]
  /** The groups in signal order (the number of a group is its place + 1). */
  all: SceneGroup[]
  /** Rows of the lanes of the groups (and of the extra outputs); the bands come after. */
  laneRows: number
  /** Rows of the whole layout: the lanes, then the bands. */
  rows: number
  /** Every selector of the scene has a known state: only then do the wires of the lanes that are on air pulse (an unknown state animates nothing). */
  animate: boolean
}

export const RANK: Record<string, number> = { input_ts: 0, input_url: 0, input_merge: 0, svc_alternate: 1, out_alternate: 2, out_merge: 2, device: 3 }

export const SHORT_LEVEL: Record<string, string> = {
  input_ts: 'INPUT TS',
  input_url: 'INPUT URL',
  input_merge: 'HITLESS',
  svc_alternate: 'SERVICE',
  out_alternate: 'OUTPUT',
  out_merge: 'OUTPUT MERGE',
  device: 'DEVICE HA',
}

const chainOf = (n: LegFeedNode): ChainNode => ({ kind: n.kind, label: n.label, sub: n.sub ?? '', health: n.health.toUpperCase(), device: n.vdcmName })

/** The blocks of a leg's feed in signal order; `undefined` when the server sent none. */
export function feedChain(leg: GroupLegView): ChainNode[] | undefined {
  return leg.feed && leg.feed.nodes.length > 0 ? leg.feed.nodes.map(chainOf) : undefined
}

/** Where a group sits: as a tree of lanes. A leg whose entity owns a group of a lower level has that group as its child. */
function groupTree(views: readonly GroupView[], hop: FlowHop, graph: FlowGraph): Map<string, SceneGroup> {
  const built = new Map<string, SceneGroup>()
  const byId = new Map(hop.nodes.map((n) => [n.id, n]))
  const build = (g: GroupView): SceneGroup => {
    const hit = built.get(g.id)
    if (hit) return hit
    const lanes: SceneLane[] = g.legs.map((l) => {
      const node = l.nodeId !== undefined ? byId.get(l.nodeId) : undefined
      const nestedView = views.find((v) => v.id !== g.id && v.owner === l.entity && (RANK[v.level] ?? 9) < (RANK[g.level] ?? 9))
      const chain = feedChain(l)
      const cross = node ? graph.wires.find((w) => w.toId === node.id && w.toHop === hop.key) : undefined
      const lane: SceneLane = {
        leg: l,
        title: node?.title ?? l.label,
        sub: node?.param ?? '',
        health: node?.health ?? 'OK',
        row: 0,
        air: false,
        kind: 'standby',
        ...(node && { node }),
        ...(l.external && l.sender && { sender: { device: l.sender.device, output: l.sender.output, programme: l.programme ?? l.label, ...(chain && { chain }) } }),
        ...(cross && { cross }),
      }
      if (nestedView) lane.nested = build(nestedView)
      // The main lane of an output group is the processing chain itself (no tile) unless its leg is an input of this device: a pass-through device
      // (a MUX) has an output group whose legs are plain inputs, and the main is a tile like the backup.
      if (g.level === 'out_alternate' && l.role === 'main' && !node) lane.processed = true
      return lane
    })
    const group: SceneGroup = { g, lanes, depth: 1 + Math.max(0, ...lanes.map((l) => l.nested?.depth ?? 0)), no: 0, reach: true, outKind: 'standby' }
    built.set(g.id, group)
    return group
  }
  for (const v of views) build(v)
  return built
}

/** Leaf rows of an input tree in drawing order; the spine (the main) is row 0. Returns the next free row. */
function assignRows(p: SceneGroup, from: number): number {
  let next = from
  p.lanes.forEach((l, i) => {
    if (l.nested) {
      next = assignRows(l.nested, next)
      l.row = l.nested.lanes[0]?.row ?? next
    } else if (l.processed) {
      l.row = 0
    } else {
      l.row = i === 0 && from === 0 ? 0 : next
      next += 1
    }
  })
  return next
}

/** Every lane of a group and of the groups nested in it, the lane that holds a nested group before the lanes inside it. */
export function allLanes(p: SceneGroup): SceneLane[] {
  return p.lanes.flatMap((l) => (l.nested ? [l, ...allLanes(l.nested)] : [l]))
}

/** The lanes that end in a tile, with the groups they feed (their own first, then the outer ones) and the names of the outer lanes they sit in. */
export interface SceneLeaf {
  lane: SceneLane
  groups: SceneGroup[]
  via: { lane: SceneLane; name: string }[]
}

export function leaves(p: SceneGroup, chain: SceneGroup[] = [], via: SceneLeaf['via'] = []): SceneLeaf[] {
  return p.lanes.flatMap((l, i) =>
    l.nested
      ? leaves(l.nested, [...chain, p], i > 0 ? [...via, { lane: l, name: l.leg.programme ?? l.leg.label }] : via)
      : l.processed
        ? []
        : [{ lane: l, groups: [p, ...chain], via }],
  )
}

/** A chain no longer than the slots is shown whole; a longer one shows its first block, a `+n blocks` pill, and its last block. */
export type ChainSlot = { node: ChainNode } | { hidden: ChainNode[] }

export function chainSlots(chain: readonly ChainNode[], slots: number): ChainSlot[] {
  if (chain.length <= slots) return chain.map((node) => ({ node }))
  const first = chain[0]
  const last = chain[chain.length - 1]
  if (!first || !last || slots < 3) return chain.slice(0, Math.max(1, slots)).map((node) => ({ node }))
  return [{ node: first }, { hidden: chain.slice(1, -1) }, { node: last }]
}

export const isHealthy = (health: string): boolean => health.toUpperCase() === 'OK'

/** The first block of a chain that is not OK, for the words "Transcode WARNING". */
export function chainProblem(chain: readonly ChainNode[] | undefined): ChainNode | undefined {
  return chain?.find((c) => !isHealthy(c.health))
}

const toneOfHealth = (h: string): GroupTone => (h === 'OK' ? 'ok' : h === 'WARNING' ? 'warning' : h === 'ALARM' ? 'alarm' : 'neutral')
export { toneOfHealth }

/** The device upstream of the main leg, when it can be drawn compact: a plain device that feeds this hop by one link and nothing else. */
function upstreamOf(spine: SceneLane | undefined, hop: FlowHop, graph: FlowGraph): SceneUp | undefined {
  const wire = spine?.cross
  if (!wire) return undefined
  const src = graph.hops.find((h) => h.key === wire.fromHop)
  if (!src || src.key === hop.key || src.groups.some((v) => !v.passive)) return undefined
  if (src.stubs.length > 0 || src.incoming.length > 0 || src.folds.length > 0 || src.pairingNotes.length > 0 || src.ribbons.length > 0 || src.receiveOnly) return undefined
  if (graph.wires.some((w) => w.toHop === src.key)) return undefined
  if (graph.wires.filter((w) => w.fromHop === src.key).some((w) => w.id !== wire.id)) return undefined
  // The chain that feeds the link: the output and everything upstream of it; the device must hold nothing else.
  const preds = new Map<string, string[]>()
  for (const e of src.edges) preds.set(e.to, [...(preds.get(e.to) ?? []), e.from])
  const keep = new Set<string>()
  const queue = [wire.fromId]
  while (queue.length > 0) {
    const id = queue.shift() as string
    if (keep.has(id)) continue
    keep.add(id)
    const from = preds.get(id) ?? []
    if (from.length > 1) return undefined
    queue.push(...from)
  }
  const nodes = src.nodes.filter((n) => keep.has(n.id))
  if (nodes.length !== src.nodes.length || nodes.some((n) => n.kind === 'fold')) return undefined
  return {
    hop: src,
    wire,
    nodes: nodes.map((n): ChainNode => ({ kind: n.kind === 'fold' ? 'output' : n.kind, label: n.title, sub: n.param, health: n.health, device: src.vdcmName, flow: n })),
  }
}

const laneKey = (id: string | undefined): string => id ?? ''

/**
 * A path of the device that is not the lane of the groups: the lane of another service that goes through the same device (the lab's
 * Soccer on xCoder 01: IN 233.31.1.8 > Protocol conversion > OUT :26006), drawn as a band under the lanes: input, blocks, output, no selector.
 */
export interface SceneBand {
  id: string
  /** `Soccer, own path through this device`. */
  label: string
  /** The inputs it starts at: an input that is also a leg tile of the group lane is drawn once, there, and a wire continues from it. */
  inputs: { node: FlowNode; shared?: SceneLane }[]
  blocks: FlowNode[]
  outputs: FlowNode[]
  /** What the wires of the band look like, from the state of its stored wires. */
  kind: LegKind
  /** Groups of a second lane of the hop with groups: said as chips on the band, their legs are the inputs of the band. */
  groups: GroupView[]
  /** First row of the band in the layout and the rows it takes (the larger of its own inputs and its outputs, at least one). */
  row: number
  subRows: number
}

function bandKind(edges: readonly FlowHop['edges'][number][], nodes: readonly FlowNode[]): LegKind {
  if (edges.some((e) => e.state === 'broken')) return 'lostlive'
  if (edges.some((e) => e.state === 'dead')) return 'lost'
  if (edges.length > 0 && edges.every((e) => e.state === 'standby')) return 'standby'
  if (edges.length === 0 && nodes.length > 0 && nodes.every((n) => n.standby)) return 'standby'
  return 'live'
}

/**
 * The scene of a hop with groups, or the reason the lanes cannot draw it whole (the caller draws the classic card). The scene covers the lane
 * that holds the groups (several outputs are fine: the one the output group protects is on the spine, the others hang off it); every other
 * lane of the hop is a band below. Only a shape the lanes cannot show without losing something is refused.
 * `absorb`: draw the device that feeds the main leg inside the scene (the designs do), so its card is left out of the flow.
 */
function sceneOrReason(hop: FlowHop, graph: FlowGraph, options: { absorb?: boolean }): Scene | string {
  // A passive group (the URLs of a source) is no selector: it has no lane, no strip entry and no number. Its source is a plain input here.
  const views = hop.groups.filter((v) => !v.passive)
  if (views.length === 0) return 'no redundancy groups'
  if (views.some((v) => v.level === 'device')) return 'it has a device-level (HA pair) group'
  if (hop.folds.length > 0 || hop.nodes.some((n) => n.kind === 'fold')) return 'it has folded lanes'

  const nodeById = new Map(hop.nodes.map((n) => [n.id, n]))
  const nodeLanes = new Set(hop.nodes.filter((n) => n.kind !== 'input').map((n) => laneKey(n.row?.laneId)))
  // the lane an input is in: the lanes of its stored wires
  const inputLanes = new Map<string, Set<string>>()
  for (const e of hop.edges) {
    const from = nodeById.get(e.from)
    if (from?.kind !== 'input') continue
    const set = inputLanes.get(from.id) ?? new Set<string>()
    set.add(laneKey(e.lane ?? nodeById.get(e.to)?.row?.laneId))
    inputLanes.set(from.id, set)
  }
  // the lane of the groups: the one with most of them (a group whose lane is not a lane of the device's blocks joins it)
  const count = new Map<string, number>()
  for (const v of views) count.set(laneKey(v.lane), (count.get(laneKey(v.lane)) ?? 0) + 1)
  let gl = [...count.entries()].filter(([k]) => nodeLanes.has(k)).sort((a, b) => b[1] - a[1])[0]?.[0]
  if (gl === undefined) gl = laneKey(nodeById.get(views[0]?.owner ?? '')?.row?.laneId)
  if (!nodeLanes.has(gl)) gl = [...nodeLanes][0] ?? ''
  const inLane = (v: GroupView) => laneKey(v.lane) === gl || !nodeLanes.has(laneKey(v.lane))
  const sceneViews = views.filter(inLane)
  const otherViews = views.filter((v) => !inLane(v))

  const blocks = hop.nodes.filter((n) => n.kind === 'block' && laneKey(n.row?.laneId) === gl)
  const outputs = hop.nodes.filter((n) => n.kind === 'output' && laneKey(n.row?.laneId) === gl)
  const firstOut = outputs[0]
  if (!firstOut) return 'it has no output in the lane of its groups'
  // the output the output group protects is on the spine; the others hang off it
  const outView = sceneViews.find((v) => (RANK[v.level] ?? 9) === 2)
  const output = outputs.find((n) => n.id === outView?.owner) ?? firstOut
  const extraOutputs = outputs.filter((n) => n !== output)

  const built = groupTree(sceneViews, hop, graph)
  const nestedIds = new Set([...built.values()].flatMap((p) => p.lanes.flatMap((l) => (l.nested ? [l.nested.g.id] : []))))
  const top = sceneViews.map((v) => built.get(v.id) as SceneGroup).filter((p) => !nestedIds.has(p.g.id))
  // The real hops (the lab's The Gold Plaza): the output group's main leg is the processing service, which is also the owner of the
  // service group, so the whole input tree is nested in the output group's main lane. The scene keeps the input tree and the output
  // group side by side, as the designs draw them: the processed lane has no tile and nothing nested.
  for (const og of top.filter((p) => (RANK[p.g.level] ?? 9) === 2)) {
    for (const l of og.lanes) {
      if (!l.processed || !l.nested) continue
      top.push(l.nested)
      delete l.nested
    }
    og.depth = 1
  }
  const outs = top.filter((p) => (RANK[p.g.level] ?? 9) === 2)
  const ins = top.filter((p) => (RANK[p.g.level] ?? 9) < 2)
  if (outs.length > 1 || ins.length > 1) return 'it has several unrelated groups on one side of its lane'
  const out = outs[0]
  const input = ins[0]

  // Every input that feeds the lane of the groups is a leg of the tree, or the one plain input of a lane with no input-side group.
  const legNodes = new Set([...built.values()].flatMap((p) => p.lanes.flatMap((l) => (l.node ? [l.node.id] : []))))
  const inputs = hop.nodes.filter((n) => n.kind === 'input')
  const feedsLane = (n: FlowNode) => inputLanes.get(n.id)?.has(gl) === true || (inputLanes.get(n.id) === undefined && nodeLanes.size <= 1)
  const plain = inputs.filter((n) => feedsLane(n) && !legNodes.has(n.id))
  // With no input-side group the output group is the whole device: its legs are the inputs (a pass-through device), or its main is the processing
  // chain fed by the one plain input.
  const processedMain = out?.lanes.some((l) => l.processed) === true
  if (input && plain.length > 0) return 'it has an input that feeds the lane of its groups and is not a leg of a group'
  if (!input && plain.length !== (processedMain ? 1 : 0)) return 'it has several inputs and no redundancy group on the input side'
  const plainInput = input ? undefined : plain[0]

  // Number the selectors in signal order: the deepest input groups first, then the service level, then the output.
  const all: SceneGroup[] = []
  const walk = (p: SceneGroup) => {
    for (const l of p.lanes) if (l.nested) walk(l.nested)
    if (!all.includes(p)) all.push(p)
  }
  if (input) walk(input)
  if (out) walk(out)
  all.forEach((p, i) => { p.no = i + 1 })

  let next = input ? assignRows(input, 0) : processedMain ? 1 : 0
  if (out) next = assignRows(out, next)
  applyOnAir(input, out)
  const laneRows = Math.max(next, 1 + extraOutputs.length)

  // The other lanes of the device: a band each, below the lanes.
  const legTiles = [...(input ? allLanes(input) : []), ...(out ? allLanes(out) : [])].filter((l) => l.node && !l.nested && !l.processed)
  const owned = (id: string): FlowNode[] => hop.nodes.filter((n) => n.kind !== 'input' && laneKey(n.row?.laneId) === id)
  const bandIds = [...new Set([...hop.nodes.filter((n) => n.kind !== 'input').map((n) => laneKey(n.row?.laneId)), ...[...inputLanes.values()].flatMap((s) => [...s])])].filter((id) => id !== gl)
  const placedInputs = new Set<string>()
  const bands: SceneBand[] = []
  let row = laneRows
  for (const id of bandIds) {
    const mine = owned(id)
    const bin = inputs.filter((n) => inputLanes.get(n.id)?.has(id) === true)
    if (mine.length === 0 && bin.length === 0) continue
    for (const n of bin) placedInputs.add(n.id)
    const bblocks = mine.filter((n) => n.kind === 'block')
    const bouts = mine.filter((n) => n.kind === 'output')
    const edges = hop.edges.filter((e) => laneKey(e.lane ?? nodeById.get(e.to)?.row?.laneId) === id)
    const names = [...new Set([...bblocks, ...bouts].flatMap((n) => n.owners.map((o) => o.name)))]
    const subRows = Math.max(1, bin.filter((n) => !legNodes.has(n.id)).length, bouts.length)
    bands.push({
      id,
      label: names.length > 0 ? `${names.join(' · ')}, own path through this device` : 'Another path through this device',
      inputs: bin.map((n) => ({ node: n, ...(legNodes.has(n.id) && legTiles.find((l) => l.node?.id === n.id) && { shared: legTiles.find((l) => l.node?.id === n.id) }) })),
      blocks: bblocks,
      outputs: bouts,
      kind: bandKind(edges, [...bin, ...mine]),
      groups: otherViews.filter((v) => laneKey(v.lane) === id),
      row,
      subRows,
    })
    row += subRows
  }
  // inputs that no wire starts at and no group has as a leg: one band of their own, so that nothing disappears
  const loose = inputs.filter((n) => !legNodes.has(n.id) && !placedInputs.has(n.id) && !feedsLane(n) && inputLanes.get(n.id) === undefined)
  if (loose.length > 0) {
    bands.push({ id: '', label: 'Inputs with no wire in this device', inputs: loose.map((n) => ({ node: n })), blocks: [], outputs: [], kind: 'standby', groups: [], row, subRows: loose.length })
    row += loose.length
  }

  const spine = input ? spineLane(input) : processedMain ? undefined : out?.lanes[0]
  const up = options.absorb === true && bands.length === 0 && extraOutputs.length === 0 ? upstreamOf(spine, hop, graph) : undefined
  return {
    hop,
    ...(up && { up }),
    ...(input && { input }),
    ...(plainInput && { plainInput }),
    blocks,
    ...(out && { out }),
    output,
    extraOutputs,
    bands,
    all,
    laneRows,
    rows: Math.max(row, 1),
    animate: all.every((p) => stateKnown(p.g)),
  }
}

/** The scene of a hop with groups, or undefined when the lanes cannot draw it whole (the caller draws the classic card). */
export function buildScene(hop: FlowHop, graph: FlowGraph, options: { absorb?: boolean } = {}): Scene | undefined {
  const r = sceneOrReason(hop, graph, options)
  return typeof r === 'string' ? undefined : r
}

/** Why a hop with groups is drawn as the classic card (undefined when it is drawn, or has no groups). */
export function sceneReason(hop: FlowHop, graph: FlowGraph, options: { absorb?: boolean } = {}): string | undefined {
  if (hop.groups.every((v) => v.passive)) return undefined
  const r = sceneOrReason(hop, graph, options)
  return typeof r === 'string' ? r : undefined
}

/** The main lane on row 0 of an input tree: the first lane, down to the first lane of the deepest first nested group. */
export function spineLane(p: SceneGroup): SceneLane | undefined {
  const first = p.lanes[0]
  return first?.nested ? spineLane(first.nested) : first
}

// ---- the words of a lane and a selector ----

/**
 * The look of a lane: what its wire, tile and chip show. Never colour alone: the word and the line style say the same.
 * `running` is a lane whose leg is carried by its own selector but that is not on air: a selector after it (the output selector) carries
 * another lane. Its signal exists up to there, and it does not leave the device.
 */
export type LegKind = 'live' | 'running' | 'standby' | 'idle' | 'lost' | 'lostlive' | 'degraded' | 'off' | 'virtual'

export function legKind(l: GroupLegView): LegKind {
  if (l.virtual) return 'virtual'
  if (l.notInUse) return 'off'
  const lost = l.health === 'lost'
  if (lost) return l.status.tone === 'alarm' ? 'lostlive' : 'lost'
  if (l.carrying) return 'live'
  if (l.health === 'degraded') return 'degraded'
  if (l.idle) return 'idle'
  return 'standby'
}

/** On air: the wire is the thick accent one. */
export const isLive = (k: LegKind): boolean => k === 'live' || k === 'lostlive'

/** Carried by the selector it enters (on air, or running): the selector joins it to its output. */
export const isCarried = (k: LegKind): boolean => isLive(k) || k === 'running'

export const KIND_WORD: Record<LegKind, string> = {
  live: 'ON AIR',
  running: 'NOT ON AIR',
  standby: 'STANDBY',
  idle: 'IDLE',
  lost: 'LOST',
  lostlive: 'LOST',
  degraded: 'DEGRADED',
  off: 'NOT IN USE',
  virtual: 'NO INPUT',
}

/** What `running` means, for a tooltip: said in words so that the thin wire is not the only thing that says it. */
export const RUNNING_TITLE = 'Selected by its own selectors, but a selector after it (the output selector) carries another lane: this lane runs in the device and does not go out'

/**
 * The state word of a lane: the word of its kind, except on the standby device of an HA pair, where a lane that is not in use says what the
 * device's own selector does with it (`IN USE (STANDBY DEVICE)`, `STANDBY (STANDBY DEVICE)`). The wire stays `off`: nothing leaves that device.
 */
export function laneWord(lane: Pick<SceneLane, 'leg' | 'kind'>): string {
  return lane.kind === 'off' && lane.leg.standbyDevice ? standbyDeviceWord(lane.leg.selected) : KIND_WORD[lane.kind]
}

/** The tooltip of a lane's chip, when its word needs one. */
export function laneTitle(lane: Pick<SceneLane, 'leg' | 'kind'>): string | undefined {
  if (lane.kind === 'running') return RUNNING_TITLE
  if (lane.kind === 'off' && lane.leg.standbyDevice) return standbyDeviceTitle(lane.leg.selected)
  return undefined
}

/** The role chip of a lane: `MAIN · ON AIR`, `BACKUP #2 · STANDBY`, `MAIN · NOT ON AIR`, `MAIN · IN USE (STANDBY DEVICE)`. */
export function chipText(lane: Pick<SceneLane, 'leg' | 'kind'>): string {
  const l = lane.leg
  return `${l.role === 'virtual' ? 'VIRTUAL' : l.roleLabel} · ${laneWord(lane)}`
}

/** The kind of the wire that leaves a group: the lane on air, else the lane that runs, else a lost group is red and the rest is standby. */
export function outKindOf(g: Pick<GroupView, 'stateKind'>, kinds: readonly LegKind[]): LegKind {
  const live = kinds.find(isLive)
  if (live) return live
  if (kinds.includes('running')) return 'running'
  return g.stateKind === 'both_lost' ? 'lostlive' : 'standby'
}

/**
 * The on-air rule. A lane is on air only when its leg is carried by EVERY selector on its route to the output: its own group, and each group
 * the branch enters on the way (the service group, then the output group). One source feeds the output at any time, so a lane whose own
 * selectors select it but whose output selector carries another lane is `running`, not on air. `reachable`: what leaves the group reaches the
 * output (the selectors after it select its branch).
 */
function markAir(p: SceneGroup, reachable: boolean): void {
  p.reach = reachable
  for (const l of p.lanes) {
    l.air = reachable && l.leg.carrying
    if (l.nested) markAir(l.nested, l.air)
  }
}

/** The kinds of the lanes and of the wires that leave the groups of a tree, bottom up. A processed lane is given its kind by the caller. */
function markKinds(p: SceneGroup, processed: LegKind): LegKind {
  for (const l of p.lanes) {
    if (l.nested) l.kind = markKinds(l.nested, processed)
    else if (l.processed) l.kind = processed
    else {
      const base = legKind(l.leg)
      l.kind = base === 'live' && !l.air ? 'running' : base === 'lostlive' && !l.air ? 'lost' : base
    }
  }
  p.outKind = outKindOf(p.g, p.lanes.map((l) => l.kind))
  return p.outKind
}

/** The kind of the wire that enters the output group's processed lane and leaves the blocks: the chain's. */
function applyOnAir(input: SceneGroup | undefined, out: SceneGroup | undefined): void {
  const processed = out?.lanes.find((l) => l.processed)
  const selectsChain = processed === undefined || processed.leg.carrying
  if (input) markAir(input, selectsChain)
  const chain = input ? markKinds(input, 'live') : selectsChain ? 'live' : 'running'
  if (out) {
    markAir(out, true)
    markKinds(out, chain)
  }
}

export interface PolicyWords {
  delayMainToBackupS?: number
  delayBackupToMainS?: number
  mode?: string
}

/** The words of a failover rule, from the policy the device reports (a field it does not report is left out, never invented). */
export function ruleLines(g: Pick<GroupView, 'selection' | 'level'>, p: PolicyWords): string[] {
  // The URLs of a source are not switched by any rule the device reports: nothing to say (a source never "switches" between them as far as we know).
  if (g.level === 'input_url') return []
  if (g.selection === 'merge') return ['every leg carries', 'no switch']
  const out: string[] = []
  const d1 = p.delayMainToBackupS
  const d2 = p.delayBackupToMainS
  const m = (p.mode ?? '').toLowerCase()
  if ((g.level === 'svc_alternate' || g.level === 'out_alternate') && m === '') return ['switched by program, no failover rule']
  out.push(d1 !== undefined ? `lost: switch after ${String(d1)} s` : 'lost: switch')
  if (m === 'revertive' || m === 'mixed') out.push(d2 !== undefined ? `back to main after ${String(d2)} s` : 'returns to main')
  else if (m === 'nonrevertive') out.push('returns by hand only')
  else if (m === 'floating') out.push('no auto return')
  return out
}

export function modeWord(g: Pick<GroupView, 'selection' | 'modeText' | 'level'>): string {
  if (g.level === 'input_url') return ''
  if (g.selection === 'merge') return 'ALL CARRY'
  // the honest fallback: a group of alternates with no failover mode (no backup service on it, or a device or a stored path that
  // does not report one) switches the program, so say that instead of leaving the selector bare. A group that has a mode shows it.
  if (g.modeText === '' && (g.level === 'svc_alternate' || g.level === 'out_alternate')) return 'PROGRAM SWITCH'
  return (g.modeText.split(' · ')[0] ?? '').toUpperCase()
}

export function activationNote(g: Pick<GroupView, 'modeText'>): string {
  return g.modeText.toLowerCase().includes('auto') ? 'activation Auto' : ''
}

/** What is on air in a group, in words: `main on air`, `main + backup on air`, `every leg carries`, `not in use`. */
export function onAirWords(p: SceneGroup): string {
  if (p.g.level === 'input_url') return ''
  const on = p.lanes.filter((l) => l.leg.carrying)
  if (p.g.selection === 'merge') return 'every leg carries'
  if (p.lanes.every((l) => l.leg.notInUse)) {
    // say why nothing is in use: the standby device of an HA pair (and what its own selector uses), else an alternate that is not on air
    if (p.lanes.some((l) => l.leg.standbyDevice)) {
      const used = p.lanes.filter((l) => l.leg.selected)
      return used.length > 0 ? `${used.map((l) => l.leg.roleLabel.toLowerCase()).join(' + ')} in use on the standby device, not on air` : 'standby device, not on air'
    }
    return p.lanes.some((l) => l.leg.role === 'alternate' || l.leg.role === 'virtual') ? 'not in use (alternate not on air)' : 'not in use'
  }
  return on.length > 0 ? `${on.map((l) => l.leg.roleLabel.toLowerCase()).join(' + ')} on air` : 'no leg on air'
}

/** Compact selector: a single group with two lanes that is the same-name case. It draws no number and no level label. */
export function isCompactSelector(scene: Pick<Scene, 'all'>, p: SceneGroup): boolean {
  return scene.all.length === 1 && p.g.simple && p.lanes.length <= 2
}
