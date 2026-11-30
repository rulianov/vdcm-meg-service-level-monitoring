import ELK, { type ElkNode } from 'elkjs/lib/elk.bundled.js'
import { STUB_H, STUB_W, stubKey, type FlowModel } from './model'
import { gapWidth } from './routing'

export interface Placed {
  x: number
  y: number
}

/** Position of every hop (by hop key) and stub (by `stub:` + ID). */
export type Layout = Map<string, Placed>

export { stubKey }

const GAP_Y = 28

/**
 * Left to right: one ELK partition per stage, so a stage is one column, with its legs stacked in the
 * order of the model (main first). Edges only steer the order inside a column.
 */
function graphOf(model: FlowModel): ElkNode {
  const gapX = gapWidth(model)
  return {
    id: 'path',
    layoutOptions: {
      'elk.algorithm': 'layered',
      'elk.direction': 'RIGHT',
      'elk.partitioning.activate': 'true',
      'elk.layered.spacing.nodeNodeBetweenLayers': String(gapX),
      'elk.spacing.nodeNode': String(GAP_Y),
      'elk.layered.considerModelOrder.strategy': 'NODES_AND_EDGES',
      'elk.layered.crossingMinimization.forceNodeModelOrder': 'true',
      'elk.randomSeed': '1',
    },
    children: [
      ...model.hops.map((h) => ({
        id: h.key,
        width: h.width,
        height: h.height,
        layoutOptions: { 'elk.partitioning.partition': String(h.stageIndex) },
      })),
      ...model.stubs.map((s) => ({
        id: stubKey(s.id),
        width: STUB_W,
        height: STUB_H,
        layoutOptions: { 'elk.partitioning.partition': String(Math.max(s.stageIndex - 1, 0)) },
      })),
    ],
    edges: [
      ...model.edges.map((e) => ({ id: e.id, sources: [e.source], targets: [e.target] })),
      ...model.stubs.map((s) => ({ id: `edge:${stubKey(s.id)}`, sources: [stubKey(s.id)], targets: [s.target] })),
    ],
  }
}

/** Columns by stage, rows in model order: used when ELK cannot lay the graph out. */
export function fallbackLayout(model: FlowModel): Layout {
  const out: Layout = new Map()
  const colTop = new Map<number, number>()
  const colX = new Map<number, number>()
  const gapX = gapWidth(model)
  let x = 0
  for (const stage of [...new Set(model.hops.map((h) => h.stageIndex))].sort((a, b) => a - b)) {
    colX.set(stage, x)
    x += Math.max(0, ...model.hops.filter((h) => h.stageIndex === stage).map((h) => h.width))
    x += gapX
  }
  for (const h of model.hops) {
    const y = colTop.get(h.stageIndex) ?? 0
    out.set(h.key, { x: colX.get(h.stageIndex) ?? 0, y })
    colTop.set(h.stageIndex, y + h.height + GAP_Y)
  }
  for (const s of model.stubs) {
    const target = out.get(s.target)
    out.set(stubKey(s.id), { x: (target?.x ?? 0) - STUB_W - 40, y: target?.y ?? 0 })
  }
  return out
}

let elk: InstanceType<typeof ELK> | undefined

export async function layoutFlow(model: FlowModel): Promise<Layout> {
  if (model.hops.length === 0) return new Map()
  try {
    elk ??= new ELK()
    const laid = await elk.layout(graphOf(model))
    const out: Layout = new Map()
    for (const c of laid.children ?? []) out.set(c.id, { x: c.x ?? 0, y: c.y ?? 0 })
    if (out.size !== model.hops.length + model.stubs.length) return fallbackLayout(model)
    return out
  } catch {
    return fallbackLayout(model)
  }
}
