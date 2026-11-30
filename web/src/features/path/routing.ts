import { HEALTH_META } from '@/domain/health'
import type { Layout } from './layout'
import { STUB_H, STUB_W, rowCenter, stubKey, type EdgeModel, type FlowModel, type HopModel } from './model'

/*
 * Where the lines between hop cards run, and where the tag of each one sits (docs/UI_DESIGN.md §4.3,
 * "Lines, buses and tags"). Everything here is pure and deterministic: the same model and layout give the
 * same routes, which is what the tests pin.
 *
 * Between two columns of cards lies a gap. Every line that ends in a column is drawn in the gap in front of
 * it: it leaves its output, runs to a vertical stretch (the trunk) at its own x, and turns to its input.
 * Lines that leave the same output share one trunk (a bus). Buses whose vertical spans overlap get different
 * tracks, 12 px apart; buses whose spans do not overlap may share a track. The order of the tracks is the
 * one with the fewest crossings. The tag of a line sits on its last horizontal run, just before the input,
 * to the right of every trunk, so tags cannot meet a trunk.
 */

/** Handles are 2 px squares centred on the card edge; the lines end at their outer side. */
export const HANDLE = 2
export const TAG_H = 22
export const TRACK_PITCH = 12
export const MIN_GAP = 200
export const MAX_GAP = 640
/** Card edge to the first track: the 20 px stub React Flow draws before a turn, plus the corner radius. */
const SRC_CLEAR = 28
/** Last track to the tag. */
const TAG_CLEAR = 8
/** Tag to the input: room for the ✕ of a broken link, or just a margin. */
const BROKEN_CLEAR = 28
const IN_CLEAR = 8
/** Between two tags on the same input, and the least vertical air around a tag. */
const TAG_GAP = 4
/** Two buses closer than this (vertical distance of their spans) do not share a track. */
const SPAN_MARGIN = 12
/** Mono 12 px glyphs are 7.2 px wide; a little extra keeps the text inside the tag. */
const CHAR_W = 7.4
const TAG_PAD = 16
const ICON_W = 18
/** Tags drop their words at this zoom and show the icon only. */
export const COMPACT_ZOOM = 0.5
export const COMPACT_W = 28
/** More buses than this entering one column open the links table by themselves. */
export const MANY_BUSES = 14
/** This many links, or more, open the links table by themselves. */
export const TABLE_AT = 16

export interface TagRect {
  id: string
  x: number
  y: number
  w: number
  h: number
}

export interface LinkRoute {
  edgeId: string
  /** Stage index of the column the line ends in: the gap in front of it holds the trunk. */
  gap: number
  /** The output the line leaves from (`hop key|row id`): lines with the same value share a trunk. */
  bus: string
  track: number
  trackX: number
  sourceX: number
  sourceY: number
  targetX: number
  targetY: number
  tag: TagRect
  /** Edges that light together with this one: all the lines of its bus. */
  group: string[]
}

export interface StubRoute {
  track: number
  trackX: number
}

export interface GapInfo {
  stage: number
  left: number
  right: number
  buses: number
  tracks: number
  /** Width the gap needs for its tracks and its widest row of tags. */
  need: number
}

export interface Routing {
  routes: Map<string, LinkRoute>
  /** Unresolved-stub lines, by edge ID (`edge:stub:…`). */
  stubs: Map<string, StubRoute>
  gaps: GapInfo[]
  /** Most tracks any gap uses. */
  maxTracks: number
  /** Places where a line of one bus crosses a line of another. */
  crossings: number
}

/** The words on a tag: protocol, then the health word when it is not OK, then "ambiguous". */
export function tagWords(e: Pick<EdgeModel, 'protocol' | 'health' | 'ambiguous'>): string {
  const parts = [e.protocol || 'LINK']
  if (e.health !== 'OK') parts.push(HEALTH_META[e.health].label)
  if (e.ambiguous) parts.push('ambiguous')
  return parts.join(' ')
}

/** Width of the tag: icon, words, padding. Fixed from the text, so layout never waits for the browser. */
export function tagWidth(e: Pick<EdgeModel, 'protocol' | 'health' | 'ambiguous'>): number {
  return Math.ceil(TAG_PAD + ICON_W + tagWords(e).length * CHAR_W)
}

function overlapsTag(a: TagRect, b: TagRect): boolean {
  return a.x < b.x + b.w + TAG_GAP && b.x < a.x + a.w + TAG_GAP && a.y < b.y + b.h + TAG_GAP && b.y < a.y + a.h + TAG_GAP
}

/**
 * Moves tags that would sit on top of each other (several lines into one input) to the left, one after
 * the other, rightmost first. Tags of different inputs are a row apart and never move.
 */
export function placeTags(rects: TagRect[]): TagRect[] {
  const order = rects.map((_, i) => i).sort((a, b) => {
    const ra = rects[a] as TagRect
    const rb = rects[b] as TagRect
    return ra.y - rb.y || rb.x + rb.w - (ra.x + ra.w) || a - b
  })
  const placed: TagRect[] = []
  const out = rects.map((r) => r)
  for (const i of order) {
    const r = { ...(rects[i] as TagRect) }
    for (let hit = placed.find((p) => overlapsTag(p, r)); hit; hit = placed.find((p) => overlapsTag(p, r))) {
      r.x = hit.x - TAG_GAP - r.w
    }
    placed.push(r)
    out[i] = r
  }
  return out
}

/** Distinct outputs (buses) that feed each column, and the widest row of tags on one input. */
function demand(model: FlowModel): { buses: Map<number, Set<string>>; tagRow: number } {
  const stageOf = new Map(model.hops.map((h) => [h.key, h.stageIndex]))
  const buses = new Map<number, Set<string>>()
  const rows = new Map<string, number>()
  const add = (stage: number, bus: string) => {
    const set = buses.get(stage) ?? new Set<string>()
    set.add(bus)
    buses.set(stage, set)
  }
  for (const e of model.edges) {
    const stage = stageOf.get(e.target)
    if (stage === undefined) continue
    add(stage, `${e.source}|${e.sourceHandle}`)
    const key = `${e.target}|${e.targetHandle}`
    const w = tagWidth(e)
    rows.set(key, (rows.get(key) ?? -TAG_GAP) + w + TAG_GAP)
  }
  for (const s of model.stubs) {
    const stage = stageOf.get(s.target)
    if (stage !== undefined) add(stage, stubKey(s.id))
  }
  return { buses, tagRow: Math.max(0, ...rows.values()) }
}

/** The most outputs that feed one column: an upper bound of the tracks any gap needs. */
export function maxBuses(model: FlowModel): number {
  return Math.max(0, ...[...demand(model).buses.values()].map((s) => s.size))
}

/**
 * The gap between two columns of cards. It holds the tracks (12 px each, more outputs, more tracks) and the
 * widest row of tags, so a dense service gets a wide gap and a simple one a tight one. The layout uses it
 * before it knows where anything is, hence the upper bound for the tracks.
 */
export function gapWidth(model: FlowModel): number {
  const { tagRow } = demand(model)
  return Math.min(MAX_GAP, Math.max(MIN_GAP, 56 + tagRow + TRACK_PITCH * maxBuses(model)))
}

/* ---- tracks ---- */

interface Item {
  id: string
  edge?: EdgeModel
  stub?: string
  bus: string
  gap: number
  sx: number
  sy: number
  tx: number
  ty: number
}

interface Bus {
  key: string
  source: string
  items: Item[]
  lo: number
  hi: number
  srcY: number
  tgtYs: number[]
}

const within = (b: Bus, y: number) => y >= b.lo && y <= b.hi

/** Crossings if bus `a` runs left of bus `b`: b's way out meets a's trunk, a's ways in meet b's trunk. */
function pairCost(a: Bus, b: Bus): number {
  return (within(a, b.srcY) ? 1 : 0) + a.tgtYs.filter((y) => within(b, y)).length
}

const overlap = (a: Bus, b: Bus) => !(a.hi + SPAN_MARGIN <= b.lo || b.hi + SPAN_MARGIN <= a.lo)

interface Plan {
  order: number[]
  track: number[]
  cost: number
  tracks: number
}

/**
 * Buses left to right, and the track of each. Two buses that overlap never share a track; the one that is
 * to the left in the chosen order gets the lower track when the order matters (the pair crosses differently
 * the other way round). Buses whose spans do not overlap are free to share.
 */
function planTracks(buses: Bus[]): Plan {
  const n = buses.length
  const C = buses.map((a) => buses.map((b) => pairCost(a, b)))
  const O = buses.map((a) => buses.map((b) => overlap(a, b)))
  const assign = (order: number[]): number[] => {
    const track = new Array<number>(n).fill(0)
    order.forEach((b, k) => {
      let min = 0
      const taken = new Set<number>()
      for (const a of order.slice(0, k)) {
        if (!O[a]?.[b]) continue
        taken.add(track[a] as number)
        if (C[a]?.[b] !== C[b]?.[a]) min = Math.max(min, (track[a] as number) + 1)
      }
      let t = min
      while (taken.has(t)) t++
      track[b] = t
    })
    return track
  }
  const costOf = (order: number[]) => {
    let sum = 0
    for (let i = 0; i < n; i++) for (let j = i + 1; j < n; j++) sum += C[order[i] as number]?.[order[j] as number] ?? 0
    return sum
  }
  const planOf = (order: number[]): Plan => {
    const track = assign(order)
    return { order, track, cost: costOf(order), tracks: n === 0 ? 0 : Math.max(...track) + 1 }
  }
  const initial = buses.map((_, i) => i)
  if (n <= 7) {
    // Few buses: try every order, fewest crossings first, then fewest tracks, then the first found.
    const found: { plan?: Plan } = {}
    const used = new Array<boolean>(n).fill(false)
    const cur: number[] = []
    const walk = () => {
      if (cur.length === n) {
        const p = planOf([...cur])
        const best = found.plan
        if (!best || p.cost < best.cost || (p.cost === best.cost && p.tracks < best.tracks)) found.plan = p
        return
      }
      for (const i of initial) {
        if (used[i]) continue
        used[i] = true
        cur.push(i)
        walk()
        cur.pop()
        used[i] = false
      }
    }
    walk()
    return found.plan ?? planOf(initial)
  }
  // Many buses: swap neighbours while that removes crossings. Each swap lowers the total, so it ends.
  const order = [...initial]
  for (let improved = true; improved; ) {
    improved = false
    for (let i = 0; i + 1 < n; i++) {
      const a = order[i] as number
      const b = order[i + 1] as number
      if ((C[b]?.[a] ?? 0) < (C[a]?.[b] ?? 0)) {
        order[i] = b
        order[i + 1] = a
        improved = true
      }
    }
  }
  return planOf(order)
}

/* ---- the routes ---- */

interface Segment {
  bus: string
  source: string
  fixed: number
  from: number
  to: number
}

function countCrossings(horizontals: Segment[], verticals: Segment[]): number {
  let n = 0
  for (const h of horizontals) {
    for (const v of verticals) {
      if (h.bus === v.bus || h.source === v.source) continue
      if (v.fixed > h.from && v.fixed < h.to && h.fixed >= v.from && h.fixed <= v.to) n++
    }
  }
  return n
}

export function routeLinks(model: FlowModel, layout: Layout): Routing {
  const hops = new Map(model.hops.map((h) => [h.key, h]))
  const rowAt = new Map<string, Map<string, number>>()
  for (const h of model.hops) rowAt.set(h.key, new Map(h.rows.map((r, i) => [r.id, i])))
  const anchor = (hop: HopModel, handle: string): { x: number; y: number } | undefined => {
    const at = layout.get(hop.key)
    const i = rowAt.get(hop.key)?.get(handle)
    return at && i !== undefined ? { x: at.x, y: at.y + rowCenter(hop, i) } : undefined
  }

  const items: Item[] = []
  for (const e of model.edges) {
    const sh = hops.get(e.source)
    const th = hops.get(e.target)
    const s = sh && anchor(sh, e.sourceHandle)
    const t = th && anchor(th, e.targetHandle)
    if (!sh || !th || !s || !t) continue
    items.push({ id: e.id, edge: e, bus: `${e.source}|${e.sourceHandle}`, gap: th.stageIndex, sx: s.x + sh.width + HANDLE / 2, sy: s.y, tx: t.x - HANDLE / 2, ty: t.y })
  }
  for (const s of model.stubs) {
    const th = hops.get(s.target)
    const at = layout.get(stubKey(s.id))
    const t = th && anchor(th, s.targetHandle)
    if (!th || !at || !t) continue
    items.push({ id: `edge:${stubKey(s.id)}`, stub: s.id, bus: stubKey(s.id), gap: th.stageIndex, sx: at.x + STUB_W + HANDLE / 2, sy: at.y + STUB_H / 2, tx: t.x - HANDLE / 2, ty: t.y })
  }

  // The gap in front of a column: from the right edge of the columns before it to its own left edge.
  const gapEdges = (stage: number): { left: number; right: number } => {
    let left = -Infinity
    let right = Infinity
    for (const h of model.hops) {
      const at = layout.get(h.key)
      if (!at) continue
      if (h.stageIndex < stage) left = Math.max(left, at.x + h.width)
      else if (h.stageIndex === stage) right = Math.min(right, at.x)
    }
    return { left, right }
  }

  const routes = new Map<string, LinkRoute>()
  const stubs = new Map<string, StubRoute>()
  const gaps: GapInfo[] = []
  const placedBuses: { bus: Bus; gap: number; track: number; trackX: number }[] = []
  const { tagRow } = demand(model)

  for (const stage of [...new Set(items.map((i) => i.gap))].sort((a, b) => a - b)) {
    const inGap = items.filter((i) => i.gap === stage)
    const byBus = new Map<string, Item[]>()
    for (const it of inGap) byBus.set(it.bus, [...(byBus.get(it.bus) ?? []), it])
    const buses: Bus[] = [...byBus.entries()].map(([key, list]) => {
      const srcY = (list[0] as Item).sy
      const tgtYs = list.map((i) => i.ty)
      return { key, source: key, items: list, srcY, tgtYs, lo: Math.min(srcY, ...tgtYs), hi: Math.max(srcY, ...tgtYs) }
    })
    // Start with the bus that begins lower on the left (downward buses; upward ones come out mirrored).
    buses.sort((a, b) => b.lo - a.lo || a.hi - b.hi || (a.key < b.key ? -1 : 1))
    const plan = planTracks(buses)
    const edges = gapEdges(stage)
    const left = Number.isFinite(edges.left) ? edges.left : Math.min(...inGap.map((i) => i.sx))
    const right = Number.isFinite(edges.right) ? edges.right : Math.max(...inGap.map((i) => i.tx))
    gaps.push({
      stage,
      left,
      right,
      buses: buses.length,
      tracks: plan.tracks,
      need: SRC_CLEAR + Math.max(0, plan.tracks - 1) * TRACK_PITCH + TAG_CLEAR + tagRow + BROKEN_CLEAR,
    })
    buses.forEach((bus, bi) => {
      const track = plan.track[bi] as number
      const trackX = left + SRC_CLEAR + track * TRACK_PITCH
      placedBuses.push({ bus, gap: stage, track, trackX })
      const group = bus.items.flatMap((i) => (i.edge ? [i.edge.id] : []))
      for (const it of bus.items) {
        if (it.stub !== undefined) {
          stubs.set(it.id, { track, trackX })
          continue
        }
        const edge = it.edge as EdgeModel
        const w = tagWidth(edge)
        const right = it.tx - (edge.broken ? BROKEN_CLEAR : IN_CLEAR)
        routes.set(edge.id, {
          edgeId: edge.id,
          gap: stage,
          bus: bus.key,
          track,
          trackX,
          sourceX: it.sx,
          sourceY: it.sy,
          targetX: it.tx,
          targetY: it.ty,
          tag: { id: edge.id, x: right - w, y: it.ty - TAG_H / 2, w, h: TAG_H },
          group,
        })
      }
    })
  }

  // Tags of several lines into one input must not sit on each other.
  const ids = [...routes.keys()]
  const tags = placeTags(ids.map((id) => (routes.get(id) as LinkRoute).tag))
  ids.forEach((id, i) => {
    const r = routes.get(id) as LinkRoute
    routes.set(id, { ...r, tag: tags[i] as TagRect })
  })

  const horizontals: Segment[] = []
  const verticals: Segment[] = []
  for (const p of placedBuses) {
    const first = p.bus.items[0] as Item
    horizontals.push({ bus: `${p.gap}|${p.bus.key}`, source: p.bus.source, fixed: p.bus.srcY, from: Math.min(first.sx, p.trackX), to: Math.max(first.sx, p.trackX) })
    verticals.push({ bus: `${p.gap}|${p.bus.key}`, source: p.bus.source, fixed: p.trackX, from: p.bus.lo, to: p.bus.hi })
    for (const it of p.bus.items) {
      horizontals.push({ bus: `${p.gap}|${p.bus.key}`, source: p.bus.source, fixed: it.ty, from: p.trackX, to: it.tx })
    }
  }

  return {
    routes,
    stubs,
    gaps,
    maxTracks: Math.max(0, ...gaps.map((g) => g.tracks)),
    crossings: countCrossings(horizontals, verticals),
  }
}
