// The scene a design draws: the redundancy groups of the hop nested into a tree (input groups under the service alternate, the
// service alternate on the processing block, the output alternate in front of the output), from the REAL view model of the product
// (groups.ts buildGroups) and the real stored path. Pure; no DOM.
import type { PathGroup, PathHop, ServicePath } from '@/api/path'
import type { ServiceRelation } from '@/api/relations'
import { buildGroups, pathIsSplicing, type GroupLegView, type GroupView } from '@/features/path/groups'

export interface Sender { device: string; output: string; programme: string; health: string; active: boolean; chain?: NodeVM[] }

/** MOCK ONLY: the chain behind a backup's sender. In the product it comes from the shared-path `backups` (up to 5 chains). */
const n = (kind: NodeVM['kind'], title: string, sub: string, health = 'OK'): NodeVM => ({ title, sub, health, kind })
export function mockChain(label: string, issue: boolean): NodeVM[] | undefined {
  switch (label) {
    case 'OUT SRT :26010': return [n('input', 'IN SDI 2', 'SDI'), n('block', 'Transcode', 'Nova Tournament', issue ? 'WARNING' : 'OK'), n('output', label, 'SRT')]
    case 'OUT UDP 233.30.1.4:50000': return [n('input', 'IN SDI 4', 'SDI'), n('block', 'Transcode', 'Jackpot'), n('output', label, 'UDP')]
    case 'OUT SRT :26020': return [n('input', 'IN SRT :7020', 'SRT'), n('output', label, 'SRT')]
    case 'OUT UDP 239.7.7.1:5000': return [n('input', 'IN SDI 1', 'SDI'), n('block', 'Transcode', 'Clean feed'), n('block', 'Overlay', 'Logo'), n('block', 'Audio', 'Loudness'), n('output', label, 'UDP')]
    case 'OUT UDP 239.7.7.9:5000': return [n('input', 'IN FILE', 'TSFILE'), n('output', label, 'UDP')]
    default: return undefined
  }
}
const WITH_ISSUE = new URLSearchParams(window.location.search).get('issue') === '1'

export interface LaneVM {
  leg: GroupLegView
  title: string
  sub: string
  health: string
  sender?: Sender
  nested?: PVM
  /** The main lane of an output group: it is the processing chain itself, there is no tile. */
  processed?: boolean
  /** Filled in by the layout. */
  row: number
}
export interface PVM { g: GroupView; lanes: LaneVM[]; depth: number; no: number; stored: PathGroup }
export interface NodeVM { title: string; sub: string; health: string; kind: 'input' | 'block' | 'output' }
export interface Scene {
  up?: { device: string; health: string; nodes: NodeVM[]; wire: string }
  device: string
  deviceHealth: string
  input?: PVM
  plainInput?: NodeVM
  blocks: NodeVM[]
  out?: PVM
  outputs: NodeVM[]
  all: PVM[]
}

const RANK: Record<string, number> = { input_ts: 0, input_url: 0, input_merge: 0, svc_alternate: 1, out_alternate: 2, out_merge: 2, device: 3 }

function nodeOf(n: { entity: { label: string; protocol?: string }; health: string }, kind: NodeVM['kind']): NodeVM {
  return { title: n.entity.label, sub: n.entity.protocol ?? '', health: n.health, kind }
}

export function buildScene(path: ServicePath, relations: ServiceRelation[]): Scene {
  const last = path.stages[path.stages.length - 1]
  const hop = last?.hops[0] as PathHop
  const views = buildGroups(hop, { relations, splicing: pathIsSplicing(path) })
  const stored = new Map((hop.groups ?? []).map((g) => [g.id, g]))
  const inputById = new Map(hop.inputs.map((n) => [n.entity.entityId, n]))
  const relByName = new Map(relations.map((r) => [r.name, r]))
  let counter = 0
  const built = new Map<string, PVM>()

  const pvmOf = (g: GroupView): PVM => {
    const hit = built.get(g.id)
    if (hit) return hit
    const st = stored.get(g.id) as PathGroup
    const lanes: LaneVM[] = g.legs.map((l) => {
      const sl = st.legs[l.pos]
      const node = l.nodeId !== undefined ? inputById.get(l.nodeId) : undefined
      const nestedView = views.find((v) => v.id !== g.id && v.owner === (sl?.entity ?? '') && RANK[v.level]! < RANK[g.level]!)
      const cand = sl?.candidates?.[0]
      const rel = sl?.name !== undefined ? relByName.get(sl.name) : undefined
      const lane: LaneVM = {
        leg: l,
        title: node?.entity.label ?? l.label,
        sub: node?.entity.protocol ?? '',
        health: node?.health ?? 'OK',
        row: 0,
        ...(cand && l.external && { sender: { device: cand.vdcmName, output: cand.label, programme: sl?.name ?? l.label, health: rel?.health ?? 'OK', active: rel?.active ?? l.carrying, ...(new URLSearchParams(window.location.search).get('chains') === '1' && mockChain(cand.label, WITH_ISSUE) && { chain: mockChain(cand.label, WITH_ISSUE) }) } }),
      }
      if (nestedView) lane.nested = pvmOf(nestedView)
      if (g.level === 'out_alternate' && l.role === 'main') lane.processed = true
      return lane
    })
    const p: PVM = { g, lanes, depth: 1 + Math.max(0, ...lanes.map((l) => l.nested?.depth ?? 0)), no: 0, stored: st }
    built.set(g.id, p)
    return p
  }
  const pvms = views.filter((v) => v.level !== 'device').map(pvmOf)
  const nested = new Set(pvms.flatMap((p) => p.lanes.flatMap((l) => (l.nested ? [l.nested.g.id] : []))))
  const top = pvms.filter((p) => !nested.has(p.g.id))
  const out = top.find((p) => RANK[p.g.level] === 2)
  const input = top.filter((p) => RANK[p.g.level]! < 2).sort((a, b) => b.depth - a.depth)[0]
  // number the selectors in signal order: deepest input groups first, then the service level, then the output
  const order: PVM[] = []
  const walk = (p: PVM) => {
    for (const l of p.lanes) if (l.nested) walk(l.nested)
    if (!order.includes(p)) order.push(p)
  }
  if (input) walk(input)
  if (out) walk(out)
  order.forEach((p, i) => { p.no = i + 1 })

  const first = path.stages.length > 1 ? path.stages[0]?.hops[0] : undefined
  const up = first
    ? {
        device: first.vdcm.name,
        health: first.health,
        nodes: [...first.inputs.slice(0, 1).map((n) => nodeOf(n, 'input')), ...first.blocks.slice(0, 1).map((b): NodeVM => ({ title: b.label, sub: String((b.detail as { name?: string }).name ?? ''), health: b.health, kind: 'block' })), ...first.outputs.slice(0, 1).map((n) => nodeOf(n, 'output'))],
        wire: path.edges.filter((e) => e.linkId !== undefined).map((e) => `${e.protocol} ${e.label}`.trim())[0] ?? '',
      }
    : undefined
  return {
    ...(up && { up }),
    device: hop.vdcm.name,
    deviceHealth: hop.health,
    ...(input && { input }),
    ...(!input && hop.inputs[0] && { plainInput: nodeOf(hop.inputs[0], 'input') }),
    blocks: hop.blocks.map((b): NodeVM => ({ title: b.label, sub: String((b.detail as { name?: string }).name ?? ''), health: b.health, kind: 'block' })),
    ...(out && { out }),
    outputs: hop.outputs.map((n) => nodeOf(n, 'output')),
    all: order,
  }
}

/** Leaf rows of an input tree in drawing order; the spine (the main) is row 0. Returns the next free row. */
export function assignRows(p: PVM, from: number): number {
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

export const SHORT_LEVEL: Record<string, string> = {
  input_ts: 'INPUT TS',
  input_url: 'INPUT URL',
  input_merge: 'HITLESS',
  svc_alternate: 'SERVICE',
  out_alternate: 'OUTPUT',
  out_merge: 'OUTPUT MERGE',
  device: 'DEVICE HA',
}
