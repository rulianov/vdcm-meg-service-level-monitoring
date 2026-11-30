/*
 * Layout of the flow view (docs/UI_DESIGN.md §4.3, "Flow view"): a pure function from a small graph (nodes in model
 * order, edges) to ranked boxes and routed edges. No DOM, no library, no randomness: the same graph always gives the
 * same picture.
 *
 *  - rank: the longest path from an input, so every edge runs from a lower rank to a higher one (inputs 0, outputs last);
 *  - order: depth first over the model order, so one branch (a lane) stays together;
 *  - `h` (wide): ranks are columns, left to right; the order inside a column is settled by four barycentre passes with a
 *    minimum spacing; edges are curves from the right side of a box to the left side of the next;
 *  - `v` (narrow, a side panel or a phone): an outline. One box per row in depth-first order, indented by rank; a trunk
 *    runs down the left of a parent and each child peels off it; an edge from a parent that is not the nearest one runs
 *    in a gutter on the far left.
 *
 * `layoutFlow` lays out the blocks of ONE device. `layoutPath` (below) lays out the whole path: the device cards in
 * columns by stage, and the links between devices as curves from the output block of one card to the input block of the
 * next, with the pill of each link on its curve.
 */

export type Orientation = 'h' | 'v'

export interface LayoutNodeIn {
  id: string
  /** `output` and `fold` sit in the last column of a wide card, so that a link to another device leaves from its right side. */
  kind?: string
}

export interface LayoutEdgeIn {
  id: string
  from: string
  to: string
}

export interface Box {
  x: number
  y: number
  w: number
  h: number
  rank: number
  /** Position in the depth-first order. */
  index: number
}

export interface RoutedEdge {
  id: string
  from: string
  to: string
  /** SVG path data, from the source box to the target box. */
  d: string
  /** Where a mark on the wire (lock, cross) sits. */
  mid: { x: number; y: number }
}

export interface FlowLayout {
  orientation: Orientation
  width: number
  height: number
  boxes: Map<string, Box>
  edges: RoutedEdge[]
  /** The depth-first order of the nodes: also the reading and tab order. */
  order: string[]
}

/** Geometry in px of the wide layout. */
export const WIDE = { w: 236, h: 100, gapX: 56, pitchY: 116, pad: 24 } as const
/** Geometry of the outline. */
export const OUTLINE = { h: 100, pitch: 112, indent: 26, padL: 40, padT: 16, padR: 12, minW: 160, defaultW: 420 } as const

/** Below this container width the flow is the outline, above it the columns. */
export const NARROW_BELOW = 720

export function orientationFor(containerWidth: number): Orientation {
  return containerWidth < NARROW_BELOW ? 'v' : 'h'
}

interface Adjacency {
  preds: Map<string, string[]>
  succs: Map<string, string[]>
}

function adjacency(nodes: readonly LayoutNodeIn[], edges: readonly LayoutEdgeIn[]): Adjacency {
  const ids = new Set(nodes.map((n) => n.id))
  const preds = new Map<string, string[]>(nodes.map((n) => [n.id, []]))
  const succs = new Map<string, string[]>(nodes.map((n) => [n.id, []]))
  for (const e of edges) {
    if (!ids.has(e.from) || !ids.has(e.to) || e.from === e.to) continue
    preds.get(e.to)?.push(e.from)
    succs.get(e.from)?.push(e.to)
  }
  return { preds, succs }
}

/** Longest path from a node without a feeder; a cycle (not expected in a stored path) is cut where it closes. */
export function rankNodes(nodes: readonly LayoutNodeIn[], edges: readonly LayoutEdgeIn[]): Map<string, number> {
  const { preds } = adjacency(nodes, edges)
  const rank = new Map<string, number>()
  const open = new Set<string>()
  const rankOf = (id: string): number => {
    const known = rank.get(id)
    if (known !== undefined) return known
    if (open.has(id)) return -1
    open.add(id)
    let r = 0
    for (const p of preds.get(id) ?? []) r = Math.max(r, rankOf(p) + 1)
    open.delete(id)
    rank.set(id, r)
    return r
  }
  for (const n of nodes) rankOf(n.id)
  return rank
}

/**
 * Depth-first order over the model order: roots in the order given, then each node's followers in the order given. A
 * node with several feeders is placed once all of them are, so a fan-in sits after its last feeder.
 */
export function orderNodes(nodes: readonly LayoutNodeIn[], edges: readonly LayoutEdgeIn[]): string[] {
  const { preds, succs } = adjacency(nodes, edges)
  const index = new Map(nodes.map((n, i) => [n.id, i]))
  const placed = new Set<string>()
  const order: string[] = []
  const visit = (id: string) => {
    if (placed.has(id) || (preds.get(id) ?? []).some((p) => !placed.has(p))) return
    placed.add(id)
    order.push(id)
    for (const s of [...(succs.get(id) ?? [])].sort((a, b) => (index.get(a) ?? 0) - (index.get(b) ?? 0))) visit(s)
  }
  for (const n of nodes) if ((preds.get(n.id) ?? []).length === 0) visit(n.id)
  for (const n of nodes) {
    if (!placed.has(n.id)) {
      placed.add(n.id)
      order.push(n.id)
    }
  }
  return order
}

function layoutWide(nodes: readonly LayoutNodeIn[], edges: readonly LayoutEdgeIn[], rank: Map<string, number>, order: string[]): FlowLayout {
  const { preds, succs } = adjacency(nodes, edges)
  const { w, h, gapX, pitchY, pad } = WIDE
  const index = new Map(order.map((id, i) => [id, i]))
  const layers: string[][] = []
  for (const id of order) (layers[rank.get(id) ?? 0] ??= []).push(id)
  const y = new Map<string, number>()
  for (const layer of layers) layer.forEach((id, i) => y.set(id, i * pitchY))
  const want = (id: string, rel: Map<string, string[]>) => {
    const a = rel.get(id) ?? []
    return a.length > 0 ? a.reduce((sum, p) => sum + (y.get(p) ?? 0), 0) / a.length : (y.get(id) ?? 0)
  }
  const settle = (layer: string[], rel: Map<string, string[]>) => {
    const wanted = new Map(layer.map((id) => [id, want(id, rel)]))
    const sorted = [...layer].sort((a, b) => (wanted.get(a) ?? 0) - (wanted.get(b) ?? 0) || (index.get(a) ?? 0) - (index.get(b) ?? 0))
    let prev = -Infinity
    const placed = new Map<string, number>()
    for (const id of sorted) {
      const v = Math.max(wanted.get(id) ?? 0, prev + pitchY)
      placed.set(id, v)
      prev = v
    }
    const shift = sorted.reduce((t, id) => t + ((wanted.get(id) ?? 0) - (placed.get(id) ?? 0)), 0) / Math.max(sorted.length, 1)
    for (const id of sorted) y.set(id, (placed.get(id) ?? 0) + shift)
  }
  for (let pass = 0; pass < 4; pass++) {
    for (let r = 1; r < layers.length; r++) settle(layers[r] ?? [], preds)
    for (let r = layers.length - 2; r >= 0; r--) settle(layers[r] ?? [], succs)
  }
  const minY = Math.min(0, ...[...y.values()])
  const boxes = new Map<string, Box>()
  for (const n of nodes) {
    const r = rank.get(n.id) ?? 0
    boxes.set(n.id, { x: pad + r * (w + gapX), y: (y.get(n.id) ?? 0) - minY + pad, w, h, rank: r, index: index.get(n.id) ?? 0 })
  }
  const routed: RoutedEdge[] = []
  for (const e of edges) {
    const a = boxes.get(e.from)
    const b = boxes.get(e.to)
    if (!a || !b || a === b) continue
    const x1 = a.x + a.w
    const y1 = a.y + a.h / 2
    const x2 = b.x
    const y2 = b.y + b.h / 2
    const d = Math.max(36, (x2 - x1) * 0.5)
    routed.push({
      id: e.id,
      from: e.from,
      to: e.to,
      d: `M${fmt(x1)} ${fmt(y1)} C${fmt(x1 + d)} ${fmt(y1)} ${fmt(x2 - d)} ${fmt(y2)} ${fmt(x2)} ${fmt(y2)}`,
      mid: { x: (x1 + 3 * (x1 + d) + 3 * (x2 - d) + x2) / 8, y: (y1 + 3 * y1 + 3 * y2 + y2) / 8 },
    })
  }
  const ranks = Math.max(layers.length, 1)
  const height = Math.max(0, ...[...boxes.values()].map((b) => b.y + b.h)) + pad
  return { orientation: 'h', width: pad * 2 + ranks * w + (ranks - 1) * gapX, height, boxes, edges: routed, order }
}

function layoutOutline(
  nodes: readonly LayoutNodeIn[],
  edges: readonly LayoutEdgeIn[],
  rank: Map<string, number>,
  order: string[],
  available: number,
): FlowLayout {
  const { preds } = adjacency(nodes, edges)
  const { h, pitch, indent, padL, padT, padR, minW } = OUTLINE
  const index = new Map(order.map((id, i) => [id, i]))
  const boxes = new Map<string, Box>()
  order.forEach((id, i) => {
    const r = rank.get(id) ?? 0
    const x = padL + r * indent
    boxes.set(id, { x, y: padT + i * pitch, w: Math.max(minW, available - x - padR), h, rank: r, index: i })
  })
  // The nearest feeder in the order is the parent whose trunk the node hangs on.
  const parent = new Map<string, string>()
  for (const n of nodes) {
    const p = preds.get(n.id) ?? []
    if (p.length > 0) parent.set(n.id, p.reduce((a, b) => ((index.get(b) ?? 0) > (index.get(a) ?? 0) ? b : a)))
  }
  const routed: RoutedEdge[] = []
  let gutter = 0
  for (const e of edges) {
    const a = boxes.get(e.from)
    const b = boxes.get(e.to)
    if (!a || !b || a === b) continue
    const ey = b.y + b.h / 2
    if (parent.get(e.to) === e.from) {
      const sx = a.x + 18
      const sy = a.y + a.h
      const r = Math.max(4, Math.min(10, b.x - sx - 2))
      routed.push({ id: e.id, from: e.from, to: e.to, d: `M${fmt(sx)} ${fmt(sy)} V${fmt(ey - r)} Q${fmt(sx)} ${fmt(ey)} ${fmt(sx + r)} ${fmt(ey)} H${fmt(b.x)}`, mid: { x: sx, y: ey } })
    } else {
      const gx = Math.min(7 + 6 * gutter++, padL - 12)
      const sy = a.y + a.h / 2
      const r = 8
      const down = ey >= sy
      const turn = down ? r : -r
      routed.push({
        id: e.id,
        from: e.from,
        to: e.to,
        d: `M${fmt(a.x)} ${fmt(sy)} H${fmt(gx + r)} Q${fmt(gx)} ${fmt(sy)} ${fmt(gx)} ${fmt(sy + turn)} V${fmt(ey - turn)} Q${fmt(gx)} ${fmt(ey)} ${fmt(gx + r)} ${fmt(ey)} H${fmt(b.x)}`,
        mid: { x: (gx + b.x) / 2 - 6, y: ey },
      })
    }
  }
  return { orientation: 'v', width: available, height: padT * 2 + Math.max(order.length, 1) * pitch - (pitch - h), boxes, edges: routed, order }
}

const fmt = (n: number) => String(Math.round(n * 10) / 10)

/** Lays a graph out. `width` is the width of the container; it only matters for the outline. */
export function layoutFlow(
  nodes: readonly LayoutNodeIn[],
  edges: readonly LayoutEdgeIn[],
  options: { orientation: Orientation; width?: number },
): FlowLayout {
  const rank = rankNodes(nodes, edges)
  const order = orderNodes(nodes, edges)
  if (options.orientation === 'h') {
    // Outputs flush right: nothing of the card is to the right of a block that a link to another device leaves.
    const last = Math.max(0, ...rank.values())
    for (const n of nodes) if (n.kind === 'output' || n.kind === 'fold') rank.set(n.id, last)
    return layoutWide(nodes, edges, rank, order)
  }
  return layoutOutline(nodes, edges, rank, order, Math.max(options.width ?? OUTLINE.defaultW, OUTLINE.padL + OUTLINE.minW + OUTLINE.padR))
}

/* ------------------------------------------------------------------------------------------------------------------ */
/* The whole path: cards in columns, wired across                                                                     */
/* ------------------------------------------------------------------------------------------------------------------ */

export interface Pt {
  x: number
  y: number
}

/** A block of a card, in the coordinates of the card. */
export interface PortBox {
  x: number
  y: number
  w: number
  h: number
}

/** A device card: its size, and where each of its blocks is inside it. */
export interface CardSpec {
  key: string
  /** Stage index of the path: cards of one stage (a main and its backup or pool legs) share a column. */
  stage: number
  w: number
  h: number
  ports: ReadonlyMap<string, PortBox>
}

/** A link between two cards, from a block (an output) to a block (an input), and how wide its pill is. */
export interface WireSpec {
  id: string
  fromCard: string
  fromNode: string
  toCard: string
  toNode: string
  pillW: number
}

export interface CardPlace {
  x: number
  y: number
  w: number
  h: number
  /** Column (wide) or position in the stack (narrow). */
  column: number
}

export interface RoutedWire {
  id: string
  /** SVG path data in the coordinates of the whole picture. */
  d: string
  start: Pt
  end: Pt
  /** The centre of the pill. */
  pill: Pt
  /** Its width: the one asked for, or less when the container is too narrow for it. */
  pillW: number
}

export interface PathLayout {
  orientation: Orientation
  width: number
  height: number
  cards: Map<string, CardPlace>
  wires: RoutedWire[]
  /** The cards in reading order (column by column, top to bottom; or the stack): also the tab order. */
  order: string[]
  /** Pairs of links that cross between two columns. */
  crossings: number
  /** Links that could not be routed (an unknown card or block, or not from an earlier stage to a later one). */
  unrouted: string[]
}

/** Geometry of the cards and the links between them. */
export const CARDS = {
  pad: 24,
  gapX: 88,
  gapY: 28,
  pillH: 22,
  /** Header, note, and the rows above the blocks of a card, in px (fixed, so the blocks are where the layout says). */
  head: 44,
  headNarrow: 68,
  note: 24,
  chip: 30,
  stub: 140,
  /** The box that stands for a backup service whose chain is not drawn, and the ribbon of one that is. */
  backupBox: 104,
  ribbon: 24,
  fold: 38,
  /** A note that a lane does not say which input feeds which output (three lines of the card's width). */
  pairNote: 62,
  extrasPad: 16,
  minW: 280,
} as const

/** The outline of narrow containers: cards in a stack, with room on the left for the lanes of links that skip a card. */
export const STACK = { padX: 28, padR: 8, padT: 8, padB: 12, gapPlain: 12, row: 26, turn: 10, lane: 6, lanePad: 6 } as const

/** Pill: icon, words (mono, 7.3 px a character at 12 px), padding, room for the ✕; fixed from the text so that the layout never waits for the browser. */
export function pillWidth(text: string): number {
  return Math.min(260, Math.ceil(46 + text.length * 7.3))
}

const median = (values: number[]): number => {
  const v = [...values].sort((a, b) => a - b)
  const m = v.length >> 1
  return v.length % 2 === 1 ? (v[m] ?? 0) : ((v[m - 1] ?? 0) + (v[m] ?? 0)) / 2
}

/** A cubic from `a` to `b` with horizontal tangents at both ends. */
function curve(a: Pt, b: Pt): string {
  const d = (b.x - a.x) / 2
  return `C${fmt(a.x + d)} ${fmt(a.y)} ${fmt(b.x - d)} ${fmt(b.y)} ${fmt(b.x)} ${fmt(b.y)}`
}

/** The point of that cubic at `t`. */
function curveAt(a: Pt, b: Pt, t: number): Pt {
  const d = (b.x - a.x) / 2
  const u = 1 - t
  const c1 = a.x + d
  const c2 = b.x - d
  return {
    x: u * u * u * a.x + 3 * u * u * t * c1 + 3 * u * t * t * c2 + t * t * t * b.x,
    y: u * u * u * a.y + 3 * u * u * t * a.y + 3 * u * t * t * b.y + t * t * t * b.y,
  }
}

/** Where the cubic is at x (x grows with t for a curve like this one). */
function curveAtX(a: Pt, b: Pt, x: number): Pt {
  let lo = 0
  let hi = 1
  for (let i = 0; i < 24; i++) {
    const mid = (lo + hi) / 2
    if (curveAt(a, b, mid).x < x) lo = mid
    else hi = mid
  }
  return curveAt(a, b, (lo + hi) / 2)
}

interface Rect {
  x: number
  y: number
  w: number
  h: number
}

const hits = (r: Rect, p: Pt, m: number) => p.x > r.x - m && p.x < r.x + r.w + m && p.y > r.y - m && p.y < r.y + r.h + m

function layoutPathWide(cards: readonly CardSpec[], wires: readonly WireSpec[]): PathLayout {
  const byKey = new Map(cards.map((c) => [c.key, c]))
  const stages = [...new Set(cards.map((c) => c.stage))].sort((a, b) => a - b)
  const col = new Map(cards.map((c) => [c.key, stages.indexOf(c.stage)]))
  const input = new Map(cards.map((c, i) => [c.key, i]))
  const unrouted: string[] = []
  const good = wires.filter((w) => {
    const a = byKey.get(w.fromCard)
    const b = byKey.get(w.toCard)
    const ok = a?.ports.has(w.fromNode) === true && b?.ports.has(w.toNode) === true && (col.get(w.fromCard) ?? 0) < (col.get(w.toCard) ?? 0)
    if (!ok) unrouted.push(w.id)
    return ok
  })
  const columns: string[][] = stages.map(() => [])
  for (const c of cards) columns[col.get(c.key) ?? 0]?.push(c.key)
  const colW = columns.map((keys) => Math.max(0, ...keys.map((k) => byKey.get(k)?.w ?? 0)))
  const { pad, gapY } = CARDS

  const y = new Map<string, number>()
  const heightOf = (k: string) => byKey.get(k)?.h ?? 0
  for (const keys of columns) {
    let at = 0
    for (const k of keys) {
      y.set(k, at)
      at += heightOf(k) + gapY
    }
  }
  const port = (card: string, node: string): PortBox => byKey.get(card)?.ports.get(node) ?? { x: 0, y: 0, w: 0, h: 0 }
  const portY = (card: string, node: string) => (y.get(card) ?? 0) + port(card, node).y + port(card, node).h / 2

  /** Where a card wants its top, so that its linked blocks sit level with the blocks at the other end of its links. */
  const wanted = (key: string, dir: 'in' | 'out'): number | undefined => {
    const offsets: number[] = []
    for (const w of good) {
      if (dir === 'in' && w.toCard === key) offsets.push(portY(w.fromCard, w.fromNode) - port(key, w.toNode).y - port(key, w.toNode).h / 2)
      if (dir === 'out' && w.fromCard === key) offsets.push(portY(w.toCard, w.toNode) - port(key, w.fromNode).y - port(key, w.fromNode).h / 2)
    }
    return offsets.length > 0 ? median(offsets) : undefined
  }
  const settle = (c: number, dir: 'in' | 'out') => {
    const keys = columns[c] ?? []
    const want = new Map(keys.map((k) => [k, wanted(k, dir) ?? y.get(k) ?? 0]))
    const sorted = [...keys].sort((a, b) => (want.get(a) ?? 0) - (want.get(b) ?? 0) || (input.get(a) ?? 0) - (input.get(b) ?? 0))
    let cursor = -Infinity
    const placed = new Map<string, number>()
    for (const k of sorted) {
      const v = Math.max(want.get(k) ?? 0, cursor)
      placed.set(k, v)
      cursor = v + heightOf(k) + gapY
    }
    const shift = sorted.reduce((t, k) => t + ((want.get(k) ?? 0) - (placed.get(k) ?? 0)), 0) / Math.max(sorted.length, 1)
    for (const k of sorted) y.set(k, (placed.get(k) ?? 0) + shift)
    columns[c] = sorted
  }
  const crossingsNow = () => {
    let n = 0
    for (let i = 0; i < good.length; i++) {
      for (let j = i + 1; j < good.length; j++) {
        const a = good[i]
        const b = good[j]
        if (!a || !b) continue
        const lo = Math.max(col.get(a.fromCard) ?? 0, col.get(b.fromCard) ?? 0)
        const hi = Math.min(col.get(a.toCard) ?? 0, col.get(b.toCard) ?? 0)
        if (lo >= hi) continue
        const d1 = portY(a.fromCard, a.fromNode) - portY(b.fromCard, b.fromNode)
        const d2 = portY(a.toCard, a.toNode) - portY(b.toCard, b.toNode)
        if (d1 * d2 < -1e-6) n++
      }
    }
    return n
  }

  // Order inside a column by the median of the blocks it is linked to, sweeping forward and back; keep the best.
  let best = { order: columns.map((c) => [...c]), y: new Map(y), crossings: crossingsNow() }
  for (let pass = 0; pass < 4; pass++) {
    for (let c = 1; c < columns.length; c++) settle(c, 'in')
    for (let c = columns.length - 2; c >= 0; c--) settle(c, 'out')
    const crossings = crossingsNow()
    if (crossings <= best.crossings) best = { order: columns.map((cc) => [...cc]), y: new Map(y), crossings }
  }
  for (let c = 0; c < columns.length; c++) columns[c] = best.order[c] ?? []
  for (const [k, v] of best.y) y.set(k, v)
  const minY = Math.min(0, ...[...y.values()])
  for (const [k, v] of y) y.set(k, v - minY + pad)

  // Columns left to right; the gap in front of a column is as wide as the widest pill of the links that end in it.
  const gapW = columns.map((_, c) => {
    const widest = Math.max(0, ...good.filter((w) => (col.get(w.toCard) ?? 0) === c + 1).map((w) => w.pillW))
    return Math.max(CARDS.gapX, widest + 36)
  })
  const colX: number[] = []
  columns.forEach((_, c) => {
    colX[c] = c === 0 ? pad : (colX[c - 1] ?? 0) + (colW[c - 1] ?? 0) + (gapW[c - 1] ?? CARDS.gapX)
  })
  const places = new Map<string, CardPlace>()
  for (const c of cards) {
    const k = col.get(c.key) ?? 0
    places.set(c.key, { x: colX[k] ?? pad, y: y.get(c.key) ?? pad, w: c.w, h: c.h, column: k })
  }
  const rect = (k: string): Rect => {
    const p = places.get(k)
    return { x: p?.x ?? 0, y: p?.y ?? 0, w: p?.w ?? 0, h: p?.h ?? 0 }
  }

  // Routes: one cubic from the right side of the output to the left side of the input; a link that skips a column and
  // would run behind a card of it takes the free channel between the cards of that column.
  const routed: (Omit<RoutedWire, 'pillW'> & { gap: number; w: number })[] = []
  for (const w of good) {
    const pa = rect(w.fromCard)
    const pb = rect(w.toCard)
    const a = port(w.fromCard, w.fromNode)
    const b = port(w.toCard, w.toNode)
    const start = { x: pa.x + a.x + a.w, y: pa.y + a.y + a.h / 2 }
    const end = { x: pb.x + b.x, y: pb.y + b.y + b.h / 2 }
    const from = col.get(w.fromCard) ?? 0
    const to = col.get(w.toCard) ?? 0
    const pts: Pt[] = [start]
    let at = start
    for (let k = from + 1; k < to; k++) {
      const others = (columns[k] ?? []).map(rect)
      const blocked = Array.from({ length: 41 }, (_, i) => curveAt(at, end, i / 40)).some((p) => others.some((r) => hits(r, p, 6)))
      if (!blocked) continue
      const tops = [...others].sort((p, q) => p.y - q.y)
      const channels = [(tops[0]?.y ?? 0) - gapY / 2, ...tops.map((r, i) => (r.y + r.h + (tops[i + 1]?.y ?? r.y + r.h + gapY)) / 2)]
      const want = curveAtX(at, end, (colX[k] ?? 0) + (colW[k] ?? 0) / 2).y
      const ch = channels.reduce((p, q) => (Math.abs(q - want) < Math.abs(p - want) ? q : p))
      const before = { x: (colX[k] ?? 0) - (gapW[k - 1] ?? CARDS.gapX) / 2, y: ch }
      const after = { x: (colX[k] ?? 0) + (colW[k] ?? 0) + (gapW[k] ?? CARDS.gapX) / 2, y: ch }
      pts.push(before, after)
      at = after
    }
    pts.push(end)
    const d = pts.reduce((acc, p, i) => (i === 0 ? `M${fmt(p.x)} ${fmt(p.y)}` : `${acc} ${curve(pts[i - 1] ?? p, p)}`), '')
    const last = pts[pts.length - 2] ?? start
    const gx = (colX[to] ?? 0) - (gapW[to - 1] ?? CARDS.gapX) / 2
    const p = curveAtX(last, end, Math.min(Math.max(gx, last.x), end.x))
    routed.push({ id: w.id, d, start, end, pill: p, gap: to, w: w.pillW })
  }
  // Pills of one gap that would sit on each other move down, one after the other.
  for (let c = 1; c < columns.length; c++) {
    const here = routed.filter((r) => r.gap === c).sort((p, q) => p.pill.y - q.pill.y || p.pill.x - q.pill.x)
    let prev: (typeof routed)[number] | undefined
    for (const r of here) {
      if (prev && Math.abs(r.pill.x - prev.pill.x) < (r.w + prev.w) / 2 + 2 && r.pill.y - prev.pill.y < CARDS.pillH + 3) r.pill = { x: r.pill.x, y: prev.pill.y + CARDS.pillH + 3 }
      prev = r
    }
  }

  const order = columns.flat()
  const height = Math.max(0, ...[...places.values()].map((p) => p.y + p.h)) + pad
  const width = pad * 2 + colW.reduce((t, v) => t + v, 0) + gapW.slice(0, Math.max(columns.length - 1, 0)).reduce((t, v) => t + v, 0)
  return {
    orientation: 'h',
    width,
    height,
    cards: places,
    wires: routed.map(({ id, d, start, end, pill, w }) => ({ id, d, start, end, pill, pillW: w })),
    order,
    crossings: crossingsNow(),
    unrouted,
  }
}

/** A polyline with rounded corners. */
function rounded(points: Pt[], r: number): string {
  let d = `M${fmt(points[0]?.x ?? 0)} ${fmt(points[0]?.y ?? 0)}`
  for (let i = 1; i < points.length - 1; i++) {
    const p = points[i - 1] as Pt
    const c = points[i] as Pt
    const n = points[i + 1] as Pt
    const rin = Math.min(r, (Math.abs(c.x - p.x) + Math.abs(c.y - p.y)) / 2)
    const rout = Math.min(r, (Math.abs(n.x - c.x) + Math.abs(n.y - c.y)) / 2)
    const k = Math.min(rin, rout)
    const sx = Math.sign(c.x - p.x)
    const sy = Math.sign(c.y - p.y)
    const ex = Math.sign(n.x - c.x)
    const ey = Math.sign(n.y - c.y)
    d += ` L${fmt(c.x - sx * k)} ${fmt(c.y - sy * k)} Q${fmt(c.x)} ${fmt(c.y)} ${fmt(c.x + ex * k)} ${fmt(c.y + ey * k)}`
  }
  const last = points[points.length - 1]
  return `${d} L${fmt(last?.x ?? 0)} ${fmt(last?.y ?? 0)}`
}

function layoutPathStack(cards: readonly CardSpec[], wires: readonly WireSpec[], available: number): PathLayout {
  const { padX, padR, padT, padB, gapPlain, row, turn } = STACK
  const sorted = [...cards.entries()].sort(([i, a], [j, b]) => a.stage - b.stage || i - j).map(([, c]) => c)
  const idx = new Map(sorted.map((c, i) => [c.key, i]))
  const byKey = new Map(cards.map((c) => [c.key, c]))
  const unrouted: string[] = []
  const good = wires.filter((w) => {
    const ok = byKey.has(w.fromCard) && byKey.has(w.toCard) && (idx.get(w.fromCard) ?? 0) < (idx.get(w.toCard) ?? 0)
    if (!ok) unrouted.push(w.id)
    return ok
  })
  const I = (k: string) => idx.get(k) ?? 0
  const ins = sorted.map((c) => good.filter((w) => w.toCard === c.key))
  const skips = sorted.map((c) => good.filter((w) => w.fromCard === c.key && I(w.toCard) > I(c.key) + 1))
  const lanes = good.filter((w) => I(w.toCard) > I(w.fromCard) + 1)

  const top: number[] = []
  const gapTop: number[] = []
  const gapRows: number[] = []
  let cursor = padT
  sorted.forEach((c, j) => {
    const turns = j > 0 ? (skips[j - 1] ?? []).length : 0
    const pills = (ins[j] ?? []).length
    const gap = turns === 0 && pills === 0 ? (j === 0 ? 0 : gapPlain) : 6 + turns * turn + pills * row + 10
    gapTop[j] = cursor
    gapRows[j] = turns
    top[j] = cursor + gap
    cursor = (top[j] ?? 0) + c.h
  })
  const width = Math.max(available, padX + 212 + padR)
  const cw = width - padX - padR
  const places = new Map<string, CardPlace>()
  sorted.forEach((c, j) => places.set(c.key, { x: padX, y: top[j] ?? 0, w: Math.max(cw, c.w), h: c.h, column: j }))
  const laneStep = Math.min(STACK.lane, (padX - STACK.lanePad - 6) / Math.max(lanes.length - 1, 1))

  const routed: RoutedWire[] = good.map((w) => {
    const s = I(w.fromCard)
    const t = I(w.toCard)
    const k = (ins[t] ?? []).findIndex((x) => x.id === w.id)
    const xt = padX + 20 + 14 * k
    const yRow = (gapTop[t] ?? 0) + 6 + (gapRows[t] ?? 0) * turn + k * row + row / 2
    const bottom = (top[s] ?? 0) + (sorted[s]?.h ?? 0)
    const end = { x: xt, y: top[t] ?? 0 }
    const pillW = Math.max(60, Math.min(w.pillW, width - (xt - 14) - 4))
    const pill = { x: xt - 14 + pillW / 2, y: yRow }
    if (t === s + 1) return { id: w.id, d: rounded([{ x: xt, y: bottom }, end], 6), start: { x: xt, y: bottom }, end, pill, pillW }
    const m = lanes.findIndex((x) => x.id === w.id)
    const ks = (skips[s] ?? []).findIndex((x) => x.id === w.id)
    const xs = padX + 27 + 14 * ks
    const xl = STACK.lanePad + m * laneStep
    const yTurn = bottom + 6 + ks * turn
    const start = { x: xs, y: bottom }
    return {
      id: w.id,
      d: rounded([start, { x: xs, y: yTurn }, { x: xl, y: yTurn }, { x: xl, y: yRow }, { x: xt, y: yRow }, end], 6),
      start,
      end,
      pill,
      pillW,
    }
  })
  return {
    orientation: 'v',
    width,
    height: cursor + padB,
    cards: places,
    wires: routed,
    order: sorted.map((c) => c.key),
    crossings: 0,
    unrouted,
  }
}

/**
 * Lays out the cards of a path and the links between them. Wide: a column per stage (a main and its backup or pool legs
 * stacked in one column, ordered by the median of the blocks they are linked to), left to right, links as curves from the
 * output block to the input block. Narrow: the cards in a stack in stage order, links as short connectors from the foot of
 * one card to the head of the next (one that skips a card runs down a lane at the left), each with its pill.
 */
export function layoutPath(cards: readonly CardSpec[], wires: readonly WireSpec[], options: { orientation: Orientation; width?: number }): PathLayout {
  if (options.orientation === 'h') return layoutPathWide(cards, wires)
  return layoutPathStack(cards, wires, options.width ?? OUTLINE.defaultW)
}

/* ------------------------------------------------------------------------------------------------------------------ */
/* Lanes: the layout of a hop with redundancy groups (docs/DESIGN_REDUNDANCY_VIEW.md, design C)                  */
/* ------------------------------------------------------------------------------------------------------------------ */

/** A lane of a group, as the layout needs it: the row it sits on, and the group nested in it. */
export interface LaneIn {
  row: number
  /** The main lane of an output group: the processing chain itself, it has no tile. */
  processed?: boolean
  nested?: LaneGroupIn
}

export interface LaneGroupIn {
  id: string
  /** 1 for a group with no nested group, else one more than its deepest. */
  depth: number
  lanes: LaneIn[]
}

/** A band under the lanes: another lane of the device. The inputs say which of them are drawn once, as the tile of a leg, and where. */
export interface LaneBandIn {
  /** First row of the band and the rows it takes. */
  row: number
  subRows: number
  inputs: { share?: 'in' | 'out' }[]
  blocks: number
  outputs: number
}

export interface LanesIn {
  /** The input side: the deepest tree (service alternate over input groups), or nothing for a hop with one plain input. */
  input?: LaneGroupIn
  out?: LaneGroupIn
  blocks: number
  /** Outputs of the lane of the groups besides the one on the spine: one each on the rows 1, 2... at the output column. */
  extraOutputs?: number
  /** The other lanes of the device, under the lanes. */
  bands?: LaneBandIn[]
  /** Rows of the layout (the spine is row 0), the bands included. */
  rows: number
  /** Slots of the sender column (a chain shows at most this many blocks); 0 when no lane has a sender and no device feeds the main. */
  slots: number
}

/** The sizes of the lanes (px). */
export interface LanesOptions {
  /** Width of the rail at the left (C), 0 for none. */
  rail: number
  /** Header row above the lanes (C: the names of the columns), 0 for none. */
  head: number
  /** Room above the spine for the caption of the selector that sits on it. */
  band: number
  row: number
  /** Height of a block (of a chain, of the device upstream, of the processing chain) and of a leg's tile. */
  nodeH: number
  tileH: number
  nodeW: number
  legW: number
  outW: number
  barW: number
  /** Gap between two blocks of the sender column. */
  slotGap: number
  padL: number
  padR: number
  /** Between the sender region and the device (A: the gap between two frames, C: the dashed divider). */
  deviceGap: number
  /** From the device's left edge to the legs, with a sender region and without one. */
  legPad: number
  legPadAlone: number
  legGap: number
  selGap: number
  afterSel: number
  blockGap: number
  beforeOut: number
  afterOut: number
  bottom: number
  /** Extra room under the last row when the caption of a selector sits under its bar. */
  captionBelow: number
}

/** The sizes of the lanes: one frame, a rail, columns. */
export const LANES_C: LanesOptions = {
  rail: 148, head: 28, band: 112, row: 76, nodeH: 44, tileH: 44, nodeW: 108, legW: 146, outW: 128, barW: 36, slotGap: 12, padL: 14, padR: 40,
  deviceGap: 10, legPad: 64, legPadAlone: 14, legGap: 22, selGap: 40, afterSel: 26, blockGap: 14, beforeOut: 44, afterOut: 26, bottom: 44, captionBelow: 64,
}

export interface GroupPlace {
  /** Left edge of the selector bar. */
  x: number
  /** The rows of its lanes, top to bottom. */
  rows: number[]
  /** The selector sits on the spine (its caption goes above the bar), else under it. */
  onSpine: boolean
}

export interface BandPlace {
  row: number
  subRows: number
  /** Left edge of the own inputs of the band (the column of the legs). */
  inputX: number
  /** Where the blocks start, the left edge of each, and the left edge of the outputs. */
  blockX: number[]
  outputX: number
  /** Right edge of the band. */
  right: number
}

export interface LanesLayout {
  width: number
  height: number
  /** Centre line of each row. */
  rowY: number[]
  /** Left edge of each slot of the sender column. */
  slotX: number[]
  /** The sender region (from the rail to the device); absent when there are no slots. */
  sender?: { x: number; w: number }
  /** Left edge of the device (the frame in A, the divider in C) and the middle of the gap before it, where the link into the main leg crosses. */
  deviceX: number
  gapMid: number
  legX: number
  blockX: number[]
  /** Right edge of the last block, or of the last selector when there is no block. */
  blocksEnd: number
  outputX: number
  groups: Map<string, GroupPlace>
  /** Where the band of each row ends (C tints the row up to there). */
  rowEnd: number[]
  /** Left edge of the tiles of the legs of the output group. */
  outLegX: number
  /** Left edge of the output column, where the extra outputs sit too. */
  bands: BandPlace[]
}

function groupsOf(t: LaneGroupIn | undefined): LaneGroupIn[] {
  return t ? [...t.lanes.flatMap((l) => (l.nested ? groupsOf(l.nested) : [])), t] : []
}

/**
 * Columns and rows of a hop's lanes: the sender column (at most `slots` blocks of a chain, right-aligned), the legs, one column
 * of selector bars for each depth of nesting, the blocks, the output selector and the output. The spine (the main) is row 0.
 * Pure: the same scene and options always give the same picture.
 */
export function layoutLanes(input: LanesIn, o: LanesOptions): LanesLayout {
  const slots = Math.max(0, input.slots)
  const inner = slots > 0 ? slots * o.nodeW + (slots - 1) * o.slotGap : 0
  const senderW = slots > 0 ? o.padL + inner + o.padR : 0
  const sender = slots > 0 ? { x: o.rail, w: senderW } : undefined
  const slotX = Array.from({ length: slots }, (_, i) => o.rail + o.padL + i * (o.nodeW + o.slotGap))
  const deviceX = o.rail + senderW + (slots > 0 ? o.deviceGap : 0)
  const legX = deviceX + (slots > 0 ? o.legPad : o.legPadAlone)
  const gapMid = o.rail + senderW + (slots > 0 ? o.deviceGap / 2 : 0)
  const depthIn = input.input?.depth ?? 0
  const step = o.barW + o.selGap
  const selX = (d: number) => legX + o.legW + o.legGap + d * step
  const afterIn = input.input ? selX(depthIn - 1) + o.barW : legX + o.legW
  const blockStart = afterIn + o.afterSel
  const blockX = Array.from({ length: input.blocks }, (_, i) => blockStart + i * (o.nodeW + o.blockGap))
  const blocksEnd = input.blocks > 0 ? blockStart + input.blocks * o.nodeW + (input.blocks - 1) * o.blockGap : afterIn
  const outSel = blocksEnd + o.beforeOut
  const outputX = (input.out ? outSel + o.barW : blocksEnd) + o.afterOut
  let width = outputX + o.outW + o.padR
  const outLegX = outSel - o.legGap - o.legW
  const bands: BandPlace[] = (input.bands ?? []).map((b) => {
    const shared = b.inputs.filter((i) => i.share !== undefined)
    const own = b.inputs.filter((i) => i.share === undefined)
    const inRight = Math.max(own.length > 0 ? legX + o.legW : legX, ...shared.map((i) => (i.share === 'out' ? outLegX : legX) + o.legW))
    const start = inRight + 36
    const bx = Array.from({ length: b.blocks }, (_, i) => start + i * (o.nodeW + o.blockGap))
    const end = b.blocks > 0 ? start + b.blocks * o.nodeW + (b.blocks - 1) * o.blockGap : start - 30
    const outX = end + 30
    const right = (b.outputs > 0 ? outX + o.outW : end) + o.padR
    width = Math.max(width, right)
    return { row: b.row, subRows: b.subRows, inputX: legX, blockX: bx, outputX: outX, right }
  })

  const Y = (r: number) => o.head + o.band + r * o.row
  const rows = Math.max(1, input.rows)
  const rowY = Array.from({ length: rows }, (_, r) => Y(r))

  const groups = new Map<string, GroupPlace>()
  const place = (t: LaneGroupIn, x: number) => {
    const rs = t.lanes.map((l) => l.row)
    groups.set(t.id, { x, rows: rs, onSpine: (rs[0] ?? 0) === 0 })
  }
  for (const t of groupsOf(input.input)) place(t, selX(t.depth - 1))
  if (input.out) place(input.out, outSel)

  // the band of a row ends at the selector its tile feeds; the spine's at the end of everything
  const rowEnd = Array.from({ length: rows }, () => legX)
  const mark = (t: LaneGroupIn) => {
    for (const l of t.lanes) {
      if (l.nested) mark(l.nested)
      else if (!l.processed) rowEnd[l.row] = (groups.get(t.id)?.x ?? legX) + o.barW
    }
  }
  if (input.input) mark(input.input)
  if (input.out) mark(input.out)
  rowEnd[0] = input.out ? outSel + o.barW : width - 24
  for (const b of bands) for (let r = b.row; r < b.row + b.subRows; r++) rowEnd[r] = b.right - o.padR + 10

  const below = [...groups.values()].some((g) => !g.onSpine)
  const height = o.head + o.band + (rows - 1) * o.row + o.bottom + (below ? o.captionBelow : 0)
  return { width, height, rowY, slotX, ...(sender && { sender }), deviceX, gapMid, legX, blockX, blocksEnd, outputX, groups, rowEnd, outLegX, bands }
}

/** Slots a sender column needs: the longest chain up to three, at least the device that feeds the main, at least one. */
export function senderSlots(chains: readonly number[], up: number): number {
  const longest = Math.max(0, ...chains)
  if (longest === 0 && up === 0) return 0
  return Math.max(Math.min(up, 3), Math.min(longest, 3), 1)
}
