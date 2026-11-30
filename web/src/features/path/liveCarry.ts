import type { PathBlock, PathEdge, PathNode, ServicePath } from '@/api/path'
import { buildGroups, stateKnown, type GroupLegView, type GroupView } from './groups'
import { RANK } from './redundancyScene'

/*
 * Which route carries the service NOW. The served path has a stored topology (`active` on inputs, outputs and edges is what the device said
 * when the version was written) and a live state (the group states, merged fresh at every read). After a switch the live state follows at
 * once and the stored flags do not, so a diagram that draws a wire from `active` shows the signal on the route that just went to standby.
 * `withLiveCarry` lays the live state over the stored flags: a leg is on air only when every selector on its route selects it (the rule of
 * redundancyScene.ts), and the flags of everything on the route of a leg (the link into the input, the output behind it, the chain of the
 * sender, down to the blocks of the device) follow it. Pure; the path it is given is not touched; what it cannot tell stays as stored.
 */

interface Lane {
  leg: GroupLegView
  nested?: Tree
  processed: boolean
  air: boolean
}

interface Tree {
  g: GroupView
  lanes: Lane[]
}

/** A group with no state, or an unknown one, is not judged: nothing in it is on air (the diagram animates nothing it does not know). */
const known = stateKnown

/** The lanes of the groups of one hop, nested as redundancyScene.ts nests them (a leg whose entity owns a group of a lower level holds it). */
function treeOf(views: readonly GroupView[]): { ins: Tree[]; outs: Tree[] } {
  const built = new Map<string, Tree>()
  const build = (g: GroupView): Tree => {
    const hit = built.get(g.id)
    if (hit) return hit
    const tree: Tree = { g, lanes: [] }
    built.set(g.id, tree)
    tree.lanes = g.legs.map((l): Lane => {
      const nested = views.find((v) => v.id !== g.id && v.owner === l.entity && (RANK[v.level] ?? 9) < (RANK[g.level] ?? 9))
      return {
        leg: l,
        processed: g.level === 'out_alternate' && l.role === 'main' && l.nodeId === undefined,
        air: false,
        ...(nested && { nested: build(nested) }),
      }
    })
    return tree
  }
  for (const v of views) build(v)
  const nestedIds = new Set([...built.values()].flatMap((t) => t.lanes.flatMap((l) => (l.nested ? [l.nested.g.id] : []))))
  const top = views.map((v) => built.get(v.id) as Tree).filter((t) => !nestedIds.has(t.g.id))
  // the real hops: the input tree sits in the processed lane of the output group; the scene keeps the two side by side
  for (const og of top.filter((t) => (RANK[t.g.level] ?? 9) === 2)) {
    for (const l of og.lanes) {
      if (!l.processed || !l.nested) continue
      top.push(l.nested)
      delete l.nested
    }
  }
  return { ins: top.filter((t) => (RANK[t.g.level] ?? 9) < 2), outs: top.filter((t) => (RANK[t.g.level] ?? 9) === 2) }
}

function markAir(t: Tree, reachable: boolean): void {
  for (const l of t.lanes) {
    l.air = reachable && known(t.g) && l.leg.carrying
    if (l.nested) markAir(l.nested, l.air)
  }
}

const leafLanes = (t: Tree): Lane[] => t.lanes.flatMap((l) => (l.nested ? leafLanes(l.nested) : [l]))

/** What the groups of one hop say: which of their input legs are on air, and whether the processed chain is selected by the output group. */
export interface HopAir {
  /** The inputs that are the leg of a group, by node id: on air or not. */
  inputs: Map<string, boolean>
  /** Owners of an output group, by node id: the chain behind them reaches the output (the main lane of the group carries). */
  gates: Map<string, boolean>
  /** Owners of an output group that has a leg carrying: the output is on air whichever leg it is. */
  outputs: Map<string, boolean>
}

export function airOfGroups(views: readonly GroupView[]): HopAir {
  const out: HopAir = { inputs: new Map(), gates: new Map(), outputs: new Map() }
  const live = views.filter((v) => !v.passive)
  if (live.length === 0) return out
  const { ins, outs } = treeOf(live)
  const holder = outs.find((t) => t.lanes.some((l) => l.processed))
  const selectsChain = holder === undefined || (known(holder.g) && holder.lanes.some((l) => l.processed && l.leg.carrying))
  for (const t of ins) markAir(t, selectsChain)
  for (const t of outs) markAir(t, true)
  for (const t of ins) {
    for (const l of leafLanes(t)) {
      if (l.leg.nodeId !== undefined) out.inputs.set(l.leg.nodeId, (out.inputs.get(l.leg.nodeId) ?? false) || l.air)
    }
  }
  for (const t of outs) {
    for (const l of leafLanes(t)) {
      if (l.processed) continue
      if (l.leg.nodeId !== undefined) out.inputs.set(l.leg.nodeId, (out.inputs.get(l.leg.nodeId) ?? false) || l.air)
    }
    out.gates.set(t.g.owner, selectsChain)
    out.outputs.set(t.g.owner, known(t.g) && t.lanes.some((l) => l.leg.carrying))
  }
  return out
}

/**
 * The path with the stored `active` flags replaced by what the live state says, on the route of every leg of every group. A path without
 * groups, or one whose flags already agree, is returned as it is.
 */
export function withLiveCarry(path: ServicePath): ServicePath {
  const legs = new Set<string>()
  const node = new Map<string, boolean>()
  const gates = new Map<string, boolean>()
  for (const st of path.stages) {
    for (const hop of st.hops) {
      if ((hop.groups?.length ?? 0) === 0) continue
      const air = airOfGroups(buildGroups(hop, { relations: [], splicing: false }))
      for (const [id, v] of air.inputs) {
        legs.add(id)
        node.set(id, v)
      }
      for (const [id, v] of air.outputs) node.set(id, v)
      for (const [id, v] of air.gates) gates.set(id, v)
    }
  }
  if (node.size === 0) return path

  const edgesIn = new Map<string, PathEdge[]>()
  const edgesOut = new Map<string, PathEdge[]>()
  for (const e of path.edges) {
    edgesIn.set(e.toEntity, [...(edgesIn.get(e.toEntity) ?? []), e])
    edgesOut.set(e.fromEntity, [...(edgesOut.get(e.fromEntity) ?? []), e])
  }
  const edge = new Map<string, boolean>()
  const ins = (id: string) => edgesIn.get(id) ?? []
  const outs = (id: string) => edgesOut.get(id) ?? []
  /** The value of a wire seen from the node it enters: one feeder says what the node says; several keep the stored say of the ones that fed it. */
  const into = (e: PathEdge, to: boolean): boolean => (ins(e.toEntity).length <= 1 ? to : to && (e.active || !ins(e.toEntity).some((x) => x.active)))

  // forward: from the legs down the route, and out of the device
  for (let changed = true, guard = 0; changed && guard < 200; guard++) {
    changed = false
    for (const e of path.edges) {
      if (edge.has(e.id)) continue
      const from = node.get(e.fromEntity)
      const to = node.get(e.toEntity)
      let v: boolean | undefined
      if (to !== undefined && legs.has(e.toEntity) && from === undefined) v = into(e, to)
      else if (from !== undefined) v = from && gates.get(e.toEntity) !== false
      if (v === undefined) continue
      edge.set(e.id, v)
      changed = true
    }
    for (const id of new Set(path.edges.map((e) => e.toEntity))) {
      if (node.has(id)) continue
      const fed = ins(id).map((e) => edge.get(e.id))
      if (fed.some((v) => v === true)) node.set(id, true)
      else if (fed.every((v) => v !== undefined)) node.set(id, false)
      else continue
      changed = true
    }
  }
  // backward: the chain that feeds a route that is known (the sender of a leg: its link, its output, its blocks, its input)
  for (let changed = true, guard = 0; changed && guard < 200; guard++) {
    changed = false
    for (const e of path.edges) {
      if (edge.has(e.id)) continue
      const to = node.get(e.toEntity)
      if (to === undefined) continue
      edge.set(e.id, into(e, to))
      changed = true
    }
    for (const id of new Set(path.edges.map((e) => e.fromEntity))) {
      if (node.has(id)) continue
      const fed = outs(id).map((e) => edge.get(e.id))
      if (fed.some((v) => v === true)) node.set(id, true)
      else if (fed.every((v) => v !== undefined)) node.set(id, false)
      else continue
      changed = true
    }
  }

  /** A node with the flag the live state gives it; `stored` is what it was drawn with before (a block has the flag of its device). */
  const act = <T extends PathNode | PathBlock>(n: T, id: string, stored: boolean): T => {
    const v = node.get(id)
    return v === undefined || v === stored ? n : { ...n, active: v }
  }
  const changes: true[] = []
  const edges = path.edges.map((e) => {
    const v = edge.get(e.id)
    if (v === undefined || v === e.active) return e
    changes.push(true)
    return { ...e, active: v }
  })
  const stages = path.stages.map((st) => ({
    ...st,
    hops: st.hops.map((h) => {
      const inputs = h.inputs.map((n) => act(n, n.entity.entityId, n.active))
      const outputs = h.outputs.map((n) => act(n, n.entity.entityId, n.active))
      const blocks = h.blocks.map((b) => act(b, b.id, b.active ?? h.active))
      if (inputs.every((n, i) => n === h.inputs[i]) && outputs.every((n, i) => n === h.outputs[i]) && blocks.every((b, i) => b === h.blocks[i])) return h
      changes.push(true)
      return { ...h, inputs, outputs, blocks }
    }),
  }))
  return changes.length > 0 ? { ...path, stages, edges } : path
}
