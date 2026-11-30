import type { ServicePath } from '@/api/path'
import { fourteenLinks, hdMpeg402, sixLinks, syntheticPath, twentyFourLinks } from '@/test/pathLinkFixtures'
import { goldenPath } from '@/test/pathFixtures'
import { layoutFlow, type Layout } from './layout'
import { buildModel, type FlowModel } from './model'
import {
  MANY_BUSES,
  MAX_GAP,
  MIN_GAP,
  TAG_H,
  TRACK_PITCH,
  gapWidth,
  maxBuses,
  placeTags,
  routeLinks,
  tagWidth,
  tagWords,
  type LinkRoute,
  type Routing,
  type TagRect,
} from './routing'

async function pipeline(path: ServicePath, showStandby = true) {
  const model = buildModel(path, showStandby)
  const layout = await layoutFlow(model)
  return { model, layout, routing: routeLinks(model, layout) }
}

interface Trunk {
  gap: number
  bus: string
  x: number
  lo: number
  hi: number
}

function trunksOf(routing: Routing): Trunk[] {
  const out = new Map<string, Trunk>()
  for (const r of routing.routes.values()) {
    const key = `${String(r.gap)}|${r.bus}`
    const t = out.get(key) ?? { gap: r.gap, bus: r.bus, x: r.trackX, lo: r.sourceY, hi: r.sourceY }
    t.lo = Math.min(t.lo, r.sourceY, r.targetY)
    t.hi = Math.max(t.hi, r.sourceY, r.targetY)
    out.set(key, t)
  }
  return [...out.values()]
}

const hit = (a: TagRect, b: TagRect) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h

/** Everything the layout of tags and trunks promises, checked from the geometry alone. */
function expectClean({ model, layout, routing }: { model: FlowModel; layout: Layout; routing: Routing }) {
  const routes = [...routing.routes.values()]
  expect(routes).toHaveLength(model.edges.length)

  // No two tags overlap.
  for (let i = 0; i < routes.length; i++) {
    for (let j = i + 1; j < routes.length; j++) {
      const a = routes[i] as LinkRoute
      const b = routes[j] as LinkRoute
      expect(hit(a.tag, b.tag), `${a.edgeId} / ${b.edgeId}`).toBe(false)
    }
  }
  // A tag is not on a card, and not on the trunk of any bus.
  const trunks = trunksOf(routing)
  for (const r of routes) {
    expect(r.tag.h).toBe(TAG_H)
    for (const hop of model.hops) {
      const at = layout.get(hop.key)
      if (!at) throw new Error('hop not laid out')
      expect(hit(r.tag, { id: hop.key, x: at.x, y: at.y, w: hop.width, h: hop.height }), `${r.edgeId} on ${hop.key}`).toBe(false)
    }
    for (const t of trunks) {
      const crosses = t.x >= r.tag.x && t.x <= r.tag.x + r.tag.w && t.hi >= r.tag.y && t.lo <= r.tag.y + r.tag.h
      expect(crosses, `${r.edgeId} meets the trunk of ${t.bus}`).toBe(false)
    }
  }
  // Trunks of buses whose spans overlap are on different tracks, inside their gap, and tracks are 12 px apart.
  for (let i = 0; i < trunks.length; i++) {
    for (let j = i + 1; j < trunks.length; j++) {
      const a = trunks[i] as Trunk
      const b = trunks[j] as Trunk
      if (a.gap !== b.gap || (a.hi + 12 <= b.lo || b.hi + 12 <= a.lo)) continue
      expect(Math.abs(a.x - b.x), `${a.bus} / ${b.bus}`).toBeGreaterThanOrEqual(TRACK_PITCH)
    }
  }
  for (const g of routing.gaps) {
    expect(g.right - g.left, `gap before stage ${String(g.stage)}`).toBeGreaterThanOrEqual(g.need)
    expect(g.tracks).toBeLessThanOrEqual(g.buses)
    expect(g.buses).toBeLessThanOrEqual(maxBuses(model))
  }
  for (const r of routes) {
    const g = routing.gaps.find((x) => x.stage === r.gap)
    expect(r.trackX).toBeGreaterThan(g?.left ?? Infinity)
    expect(r.trackX).toBeLessThan(g?.right ?? -Infinity)
  }
}

describe('tag text', () => {
  it('is the protocol, plus the health word when it is not OK, plus "ambiguous"', () => {
    expect(tagWords({ protocol: 'UDP', health: 'OK', ambiguous: false })).toBe('UDP')
    expect(tagWords({ protocol: 'SRT', health: 'WARNING', ambiguous: false })).toBe('SRT WARNING')
    expect(tagWords({ protocol: '', health: 'MAINTENANCE', ambiguous: true })).toBe('LINK MAINT ambiguous')
    expect(tagWidth({ protocol: 'UDP', health: 'OK', ambiguous: false })).toBeLessThan(tagWidth({ protocol: 'UDP', health: 'WARNING', ambiguous: false }))
  })
})

describe('placeTags', () => {
  const tag = (id: string, x: number, y: number, w = 60): TagRect => ({ id, x, y, w, h: TAG_H })

  it('leaves tags of different rows alone and steps the other tags of a row to the left, rightmost first', () => {
    const placed = placeTags([tag('a', 100, 0), tag('b', 100, 30), tag('c', 110, 0), tag('d', 100, 0)])
    expect(placed[1]).toEqual(tag('b', 100, 30))
    for (let i = 0; i < placed.length; i++) for (let j = i + 1; j < placed.length; j++) expect(hit(placed[i] as TagRect, placed[j] as TagRect)).toBe(false)
    expect(placed[2]).toEqual(tag('c', 110, 0))
    expect(placed[0]?.x).toBeLessThan(110)
    expect(placed[3]?.x).toBeLessThan(placed[0]?.x ?? 0)
    // Nothing to do: the same rectangles come back.
    expect(placeTags([tag('a', 100, 0), tag('b', 100, 30)])).toEqual([tag('a', 100, 0), tag('b', 100, 30)])
  })
})

describe('gap width', () => {
  it('is 200 px for a plain service and grows with the outputs and the widest tag, up to a cap', () => {
    const plain = buildModel(goldenPath('chain', 's1'), true)
    expect(gapWidth(plain)).toBe(MIN_GAP)
    expect(gapWidth(buildModel(hdMpeg402(), true))).toBeGreaterThanOrEqual(MIN_GAP)
    const six = gapWidth(buildModel(sixLinks(), true))
    const many = gapWidth(buildModel(twentyFourLinks(), true))
    expect(six).toBeGreaterThan(MIN_GAP)
    expect(many).toBeGreaterThan(six)
    expect(many).toBeLessThanOrEqual(MAX_GAP)
    expect(gapWidth(buildModel(syntheticPath([[]], []), true))).toBe(MIN_GAP)
  })
})

describe('tracks, on a laid out card pair', () => {
  /** Two cards with `n` ports each, the second one `dy` lower; output i feeds input `to[i]`. */
  function twoCards(to: number[], dy = 0) {
    const outs = to.map((_, i) => ({ id: `o${String(i)}`, label: `OUT 233.1.${String(i)}.1:50000` }))
    const ins = to.map((_, i) => ({ id: `i${String(i)}`, label: `IN 233.1.${String(i)}.1:50000` }))
    const path = syntheticPath(
      [[{ id: 'a', name: 'A', outputs: outs }], [{ id: 'b', name: 'B', inputs: ins }]],
      to.map((t, i) => ({ from: `o${String(i)}`, to: `i${String(t)}` })),
    )
    const model = buildModel(path, true)
    const a = model.hops[0]
    const b = model.hops[1]
    if (!a || !b) throw new Error('two cards expected')
    const layout: Layout = new Map([[a.key, { x: 0, y: 0 }], [b.key, { x: a.width + gapWidth(model), y: dy }]])
    return { model, layout, routing: routeLinks(model, layout) }
  }

  it('lets lines whose spans do not overlap share a track', () => {
    const { routing } = twoCards([0, 1, 2])
    const xs = new Set([...routing.routes.values()].map((r) => r.trackX))
    expect(xs.size).toBe(1)
    expect(routing.crossings).toBe(0)
  })

  it('gives overlapping spans different tracks, a pitch apart, and counts the crossing', () => {
    // 10 px lower, so that no output row is level with an input row.
    const { routing, model, layout } = twoCards([1, 0], 10)
    const xs = [...routing.routes.values()].map((r) => r.trackX).sort((a, b) => a - b)
    expect(xs).toHaveLength(2)
    expect((xs[1] ?? 0) - (xs[0] ?? 0)).toBe(TRACK_PITCH)
    expect(routing.crossings).toBe(1)
    expectClean({ model, layout, routing })
  })

  it('puts the bus that starts lower on the left when the buses run down, and the other one when they run up', () => {
    // Two parallel lines, output i to input i, the second card far below (or above): no crossing, if the
    // inner bus has the track nearest the output.
    const trackOf = (r: Routing, id: string) => r.routes.get(`x:o${id}>i${id}`)?.trackX ?? NaN
    const down = twoCards([0, 1], 200)
    expect(down.routing.crossings).toBe(0)
    expect(trackOf(down.routing, '1')).toBeLessThan(trackOf(down.routing, '0'))
    expectClean(down)
    const up = twoCards([0, 1], -250)
    expect(up.routing.crossings).toBe(0)
    expect(trackOf(up.routing, '0')).toBeLessThan(trackOf(up.routing, '1'))
    expectClean(up)
  })

  it('shares one trunk between the lines that leave the same output', () => {
    const outs = [{ id: 'o', label: 'OUT 233.1.1.1:50000' }]
    const ins = [0, 1, 2].map((i) => ({ id: `i${String(i)}`, label: `IN 233.1.${String(i)}.1:50000` }))
    const path = syntheticPath([[{ id: 'a', name: 'A', outputs: outs }], [{ id: 'b', name: 'B', inputs: ins }]], ins.map((i) => ({ from: 'o', to: i.id })))
    const model = buildModel(path, true)
    const a = model.hops[0]
    const b = model.hops[1]
    if (!a || !b) throw new Error('two cards expected')
    const layout: Layout = new Map([[a.key, { x: 0, y: 40 }], [b.key, { x: a.width + gapWidth(model), y: 0 }]])
    const routing = routeLinks(model, layout)
    const routes = [...routing.routes.values()]
    expect(new Set(routes.map((r) => r.trackX)).size).toBe(1)
    expect(routes.every((r) => r.group.length === 3)).toBe(true)
    expect(routing.crossings).toBe(0)
    expect(routing.maxTracks).toBe(1)
  })
})

describe('the HD MPEG4 02 topology', () => {
  it('draws two buses of two lines, each with a tag of its own, and nothing overlaps', async () => {
    const run = await pipeline(hdMpeg402())
    const { model, routing } = run
    expect(model.hops.map((h) => h.vdcmName)).toEqual(['Source', 'MUX 01', 'MUX 02'])
    expect(model.edges).toHaveLength(4)
    expect(model.edges.filter((e) => !e.active)).toHaveLength(2)

    // Lines from one output share a trunk; the two outputs have different tracks, a pitch apart.
    const byBus = new Map<string, LinkRoute[]>()
    for (const r of routing.routes.values()) byBus.set(r.bus, [...(byBus.get(r.bus) ?? []), r])
    expect([...byBus.values()].map((l) => l.length)).toEqual([2, 2])
    for (const lines of byBus.values()) expect(new Set(lines.map((l) => l.trackX)).size).toBe(1)
    const tracks = [...byBus.values()].map((l) => (l[0] as LinkRoute).trackX).sort((a, b) => a - b)
    expect(tracks[1] ? tracks[1] - (tracks[0] ?? 0) : 0).toBe(TRACK_PITCH)
    expect(routing.maxTracks).toBe(2)

    // The two outputs feed the A/B inputs of both MUX cards in opposite order: the lines must cross, once here.
    expect(routing.crossings).toBe(2)
    expectClean(run)
  })

  it('is the same every time', async () => {
    const a = await pipeline(hdMpeg402())
    const b = await pipeline(hdMpeg402())
    expect([...a.routing.routes.entries()]).toEqual([...b.routing.routes.entries()])
    expect(a.routing.crossings).toBe(b.routing.crossings)
  })
})

describe('dense services', () => {
  it('six lines between two cards take six tracks and a wider gap, one tag per input', async () => {
    const run = await pipeline(sixLinks())
    expect(run.routing.maxTracks).toBeLessThanOrEqual(6)
    expect(run.routing.maxTracks).toBeGreaterThanOrEqual(4)
    expect(gapWidth(run.model)).toBeGreaterThanOrEqual(56 + 6 * TRACK_PITCH)
    const rows = new Set([...run.routing.routes.values()].map((r) => r.tag.y))
    expect(rows.size).toBe(6)
    expectClean(run)
  })

  it('14 lines across six devices, with a pair, a fan-out of four and lines that skip a stage', async () => {
    const path = fourteenLinks()
    expect(path.edges).toHaveLength(14)
    const run = await pipeline(path)
    expect(run.model.hops).toHaveLength(6)
    const fan = [...run.routing.routes.values()].filter((r) => r.edgeId.startsWith('x:s1>'))
    expect(fan).toHaveLength(4)
    // The lines to the first stage after the Source share a trunk; the lines that skip two stages share another.
    expect(new Set(fan.map((r) => r.gap)).size).toBe(2)
    expectClean(run)
    // Hiding the standby legs removes lines and leaves a clean picture.
    expectClean(await pipeline(path, false))
  })

  it('24 lines: the gap grows with the tracks and the tracks stay within what it holds', async () => {
    const small = gapWidth(buildModel(hdMpeg402(), true))
    const run = await pipeline(twentyFourLinks())
    expect(run.model.edges).toHaveLength(24)
    const gap = gapWidth(run.model)
    expect(gap).toBeGreaterThan(small)
    expect(gap).toBeGreaterThanOrEqual(56 + 12 * TRACK_PITCH)
    expect(gap).toBeLessThanOrEqual(MAX_GAP)
    expect(run.routing.maxTracks).toBeLessThanOrEqual(12)
    expect(maxBuses(run.model)).toBe(12)
    expectClean(run)
  })

  it('the links table opens by itself above this many outputs feeding one column', () => {
    expect(MANY_BUSES).toBe(14)
  })
})

describe('the golden paths', () => {
  it.each(['live_live', 'pair', 'mpts_mixed', 'chain', 'partial', 'ambiguous', 'pool_takeover'])('%s: tags and trunks stay clear', async (name) => {
    const run = await pipeline(goldenPath(name, 's1'))
    expectClean(run)
    if (name === 'partial') expect(run.routing.stubs.size).toBeGreaterThan(0)
  })
})
