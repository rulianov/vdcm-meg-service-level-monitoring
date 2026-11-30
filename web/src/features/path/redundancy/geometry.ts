import { LANES_C, layoutLanes, senderSlots, type LaneGroupIn, type LanesIn, type LanesLayout, type LanesOptions, type PortBox } from '../flowLayout'
import { allLanes, type Scene, type SceneGroup } from '../redundancyScene'
import { stripHeight } from './stripSize'

/*
 * The size of a redundancy card and where its blocks are in it: the ports that the links between devices end in and leave from, and the reading
 * order. Pure, from the scene: the card is as big as the layout says, so the wires between cards meet the blocks (a link from another card ends
 * on the tile of the leg it feeds).
 */

/** Space between the strip and the picture, and under the picture. */
const GAP = 12
const FOOT = 4

export interface RedGeometry {
  w: number
  h: number
  stripH: number
  /** Offset of the lanes below the strip. */
  oy: number
  /** Blocks of the card, in the coordinates of the card. */
  ports: Map<string, PortBox>
  /** Reading order (the arrow keys): the device upstream, the legs top to bottom, the blocks, the outputs, the bands. */
  order: { hop: string; id: string }[]
  L: LanesLayout
  o: LanesOptions
}

function laneGroupIn(p: SceneGroup): LaneGroupIn {
  return {
    id: p.g.id,
    depth: p.depth,
    lanes: p.lanes.map((l) => ({ row: l.row, ...(l.processed && { processed: true }), ...(l.nested && { nested: laneGroupIn(l.nested) }) })),
  }
}

/** The bands of the scene as the layout needs them. */
function bandsIn(scene: Scene): NonNullable<LanesIn['bands']> {
  const outLanes = scene.out ? allLanes(scene.out) : []
  return scene.bands.map((b) => ({
    row: b.row,
    subRows: b.subRows,
    inputs: b.inputs.map((i) => (i.shared ? { share: outLanes.includes(i.shared) ? ('out' as const) : ('in' as const) } : {})),
    blocks: b.blocks.length,
    outputs: b.outputs.length,
  }))
}

/** Slots of the sender column: the longest chain of a backup (a sender with no chain is one block), or the device upstream, at most three. */
function slotsOf(scene: Scene): number {
  const lanes = [...(scene.input ? allLanes(scene.input) : []), ...(scene.out ? allLanes(scene.out) : [])]
  const chains = lanes.filter((l) => l.sender && !l.cross && !l.nested).map((l) => l.sender?.chain?.length ?? 1)
  return senderSlots(chains, scene.up?.nodes.length ?? 0)
}

export function redGeometry(scene: Scene): RedGeometry {
  const hopKey = scene.hop.key
  const ports = new Map<string, PortBox>()
  const order: RedGeometry['order'] = []
  const o = LANES_C
  const L = layoutLanes({ ...(scene.input && { input: laneGroupIn(scene.input) }), ...(scene.out && { out: laneGroupIn(scene.out) }), blocks: scene.blocks.length, extraOutputs: scene.extraOutputs.length, bands: bandsIn(scene), rows: scene.rows, slots: slotsOf(scene) }, o)
  const stripH = stripHeight(scene, L.width)
  const oy = stripH > 0 ? stripH + GAP : 0
  const Y = (r: number) => oy + (L.rowY[r] ?? 0)
  const lanes = [...(scene.input ? allLanes(scene.input) : []), ...(scene.out ? allLanes(scene.out) : [])].filter((l) => l.node && !l.nested)
  for (const n of scene.up?.nodes ?? []) if (n.flow) order.push({ hop: scene.up?.hop.key ?? hopKey, id: n.flow.id })
  for (const l of [...lanes].sort((a, b) => a.row - b.row)) {
    const node = l.node
    if (!node) continue
    const inOut = scene.out !== undefined && allLanes(scene.out).includes(l)
    // a link from another card ends on the tile of the leg
    ports.set(node.id, { x: inOut ? L.outLegX : L.legX, y: Y(l.row) - o.tileH / 2, w: o.legW, h: o.tileH })
    order.push({ hop: hopKey, id: node.id })
  }
  if (scene.plainInput) {
    ports.set(scene.plainInput.id, { x: L.legX, y: Y(0) - o.nodeH / 2, w: o.legW, h: o.nodeH })
    order.push({ hop: hopKey, id: scene.plainInput.id })
  }
  scene.blocks.forEach((b, i) => {
    ports.set(b.id, { x: L.blockX[i] ?? 0, y: Y(0) - o.nodeH / 2, w: o.nodeW, h: o.nodeH })
    order.push({ hop: hopKey, id: b.id })
  })
  ports.set(scene.output.id, { x: L.outputX, y: Y(0) - o.nodeH / 2, w: o.outW, h: o.nodeH })
  order.push({ hop: hopKey, id: scene.output.id })
  scene.extraOutputs.forEach((n, i) => {
    ports.set(n.id, { x: L.outputX, y: Y(1 + i) - o.nodeH / 2, w: o.outW, h: o.nodeH })
    order.push({ hop: hopKey, id: n.id })
  })
  scene.bands.forEach((b, bi) => {
    const p = L.bands[bi]
    if (!p) return
    const own = b.inputs.filter((i) => !i.shared)
    own.forEach((i, k) => {
      ports.set(i.node.id, { x: p.inputX, y: Y(b.row + k) - o.nodeH / 2, w: o.legW, h: o.nodeH })
      order.push({ hop: hopKey, id: i.node.id })
    })
    b.blocks.forEach((n, k) => {
      ports.set(n.id, { x: p.blockX[k] ?? 0, y: Y(b.row) - o.nodeH / 2, w: o.nodeW, h: o.nodeH })
      order.push({ hop: hopKey, id: n.id })
    })
    b.outputs.forEach((n, k) => {
      ports.set(n.id, { x: p.outputX, y: Y(b.row + k) - o.nodeH / 2, w: o.outW, h: o.nodeH })
      order.push({ hop: hopKey, id: n.id })
    })
  })
  return { w: L.width, h: oy + L.height + FOOT, stripH, oy, ports, order, L, o }
}
