import {
  CARDS,
  OUTLINE,
  STACK,
  LANES_C,
  WIDE,
  layoutFlow,
  layoutLanes,
  layoutPath,
  orderNodes,
  orientationFor,
  pillWidth,
  rankNodes,
  senderSlots,
  type Box,
  type CardSpec,
  type FlowLayout,
  type LaneGroupIn,
  type LanesIn,
  type LayoutEdgeIn,
  type PathLayout,
  type WireSpec,
} from './flowLayout'

const nodes = (...ids: string[]) => ids.map((id) => ({ id }))
const wire = (from: string, to: string): LayoutEdgeIn => ({ id: `${from}>${to}`, from, to })

/** The MEG Gridcast case: one input, four branches (pass-through, descrambled with two outputs, two decoders). */
const MEG_NODES = nodes('in', 'pc', 'o1', 'ds', 'o2', 'o3', 'd1', 'o4', 'd2', 'o5')
const MEG_EDGES = [wire('in', 'pc'), wire('pc', 'o1'), wire('in', 'ds'), wire('ds', 'o2'), wire('ds', 'o3'), wire('in', 'd1'), wire('d1', 'o4'), wire('in', 'd2'), wire('d2', 'o5')]

/** Three inputs into one multiplexer into one output. */
const MUX_NODES = nodes('a', 'b', 'c', 'x', 'o')
const MUX_EDGES = [wire('a', 'x'), wire('b', 'x'), wire('c', 'x'), wire('x', 'o')]

/** The Source device as stored: two files into one shared pass-through and conversion, out to two outputs (pairing not stored). */
const HUB_NODES = [{ id: 'f1', kind: 'input' }, { id: 'f2', kind: 'input' }, { id: 'pt' }, { id: 'cv' }, { id: 'o1', kind: 'output' }, { id: 'o2', kind: 'output' }]
const HUB_EDGES = [wire('f1', 'pt'), wire('f2', 'pt'), wire('pt', 'cv'), wire('cv', 'o1'), wire('cv', 'o2')]
/** The same device with one chain per file: two parallel branches. */
const TWIN_NODES = [{ id: 'f1', kind: 'input' }, { id: 'c1' }, { id: 'o1', kind: 'output' }, { id: 'f2', kind: 'input' }, { id: 'c2' }, { id: 'o2', kind: 'output' }]
const TWIN_EDGES = [wire('f1', 'c1'), wire('c1', 'o1'), wire('f2', 'c2'), wire('c2', 'o2')]

function overlaps(a: Box, b: Box): boolean {
  return a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h
}

function expectNoOverlap(layout: FlowLayout) {
  const boxes = [...layout.boxes.entries()]
  for (const [i, [ida, a]] of boxes.entries()) {
    for (const [idb, b] of boxes.slice(i + 1)) expect(overlaps(a, b), `${ida} overlaps ${idb}`).toBe(false)
  }
}

describe('rankNodes', () => {
  it('ranks by the longest path from an input', () => {
    const r = rankNodes(MEG_NODES, MEG_EDGES)
    expect([r.get('in'), r.get('pc'), r.get('ds'), r.get('d1'), r.get('o1'), r.get('o2'), r.get('o4'), r.get('o5')]).toEqual([0, 1, 1, 1, 2, 2, 2, 2])
  })

  it('puts an output after the longest of its feeders', () => {
    // in -> a -> b -> out and in -> out: out is rank 3, not 1.
    const r = rankNodes(nodes('in', 'a', 'b', 'out'), [wire('in', 'a'), wire('a', 'b'), wire('b', 'out'), wire('in', 'out')])
    expect(r.get('out')).toBe(3)
  })

  it('terminates on a cycle, which a stored path does not have', () => {
    const r = rankNodes(nodes('a', 'b'), [wire('a', 'b'), wire('b', 'a')])
    expect(r.size).toBe(2)
  })
})

describe('orderNodes', () => {
  it('keeps each branch together, in the order of the model', () => {
    expect(orderNodes(MEG_NODES, MEG_EDGES)).toEqual(['in', 'pc', 'o1', 'ds', 'o2', 'o3', 'd1', 'o4', 'd2', 'o5'])
  })

  it('places a fan-in after its last feeder', () => {
    expect(orderNodes(MUX_NODES, MUX_EDGES)).toEqual(['a', 'b', 'c', 'x', 'o'])
  })

  it('lists every node once, also ones that no edge reaches', () => {
    const order = orderNodes(nodes('a', 'b', 'lonely'), [wire('a', 'b')])
    expect([...order].sort()).toEqual(['a', 'b', 'lonely'])
  })
})

describe('layoutFlow, wide', () => {
  it('runs every edge from a lower column to a higher one, and no boxes meet', () => {
    const l = layoutFlow(MEG_NODES, MEG_EDGES, { orientation: 'h' })
    for (const e of MEG_EDGES) {
      const a = l.boxes.get(e.from)
      const b = l.boxes.get(e.to)
      expect(a && b && a.x < b.x).toBe(true)
    }
    expectNoOverlap(l)
    expect(l.orientation).toBe('h')
  })

  it('draws a curve from the right side of the source to the left side of the target', () => {
    const l = layoutFlow(MEG_NODES, MEG_EDGES, { orientation: 'h' })
    const e = l.edges.find((x) => x.id === 'in>pc')
    const a = l.boxes.get('in')
    const b = l.boxes.get('pc')
    if (!e || !a || !b) throw new Error('missing')
    expect(e.d.startsWith(`M${String(a.x + a.w)} ${String(a.y + a.h / 2)} C`)).toBe(true)
    expect(e.d.endsWith(` ${String(b.x)} ${String(b.y + b.h / 2)}`)).toBe(true)
    expect(e.mid.x).toBeGreaterThan(a.x + a.w)
    expect(e.mid.x).toBeLessThan(b.x)
  })

  it('centres a fan-in between its feeders and a fan-out around its source', () => {
    const l = layoutFlow(MUX_NODES, MUX_EDGES, { orientation: 'h' })
    const mid = (id: string) => (l.boxes.get(id)?.y ?? 0) + WIDE.h / 2
    expect(mid('x')).toBeCloseTo((mid('a') + mid('c')) / 2, 5)
    expect(mid('o')).toBeCloseTo(mid('x'), 5)
    const meg = layoutFlow(MEG_NODES, MEG_EDGES, { orientation: 'h' })
    const ys = ['pc', 'ds', 'd1', 'd2'].map((id) => (meg.boxes.get(id)?.y ?? 0) + WIDE.h / 2)
    const inMid = (meg.boxes.get('in')?.y ?? 0) + WIDE.h / 2
    expect(Math.min(...ys)).toBeLessThan(inMid)
    expect(Math.max(...ys)).toBeGreaterThan(inMid)
  })

  it('lays the group of a lane without pairing as inputs, shared steps, outputs, and two chains as two rows', () => {
    const hub = layoutFlow(HUB_NODES, HUB_EDGES, { orientation: 'h' })
    expect(['f1', 'f2', 'pt', 'cv', 'o1', 'o2'].map((id) => hub.boxes.get(id)?.rank)).toEqual([0, 0, 1, 2, 3, 3])
    expectNoOverlap(hub)
    const twin = layoutFlow(TWIN_NODES, TWIN_EDGES, { orientation: 'h' })
    expect(['f1', 'c1', 'o1', 'f2', 'c2', 'o2'].map((id) => twin.boxes.get(id)?.rank)).toEqual([0, 1, 2, 0, 1, 2])
    expectNoOverlap(twin)
    // One chain stays on one row: the file, its conversion and its output are level, the second chain is below.
    const y = (id: string) => twin.boxes.get(id)?.y ?? 0
    expect([y('c1'), y('o1')]).toEqual([y('f1'), y('f1')])
    expect([y('c2'), y('o2')]).toEqual([y('f2'), y('f2')])
    expect(y('f2')).toBeGreaterThan(y('f1'))
    // Nothing joins the chains.
    expect(twin.edges.map((e) => `${e.from}>${e.to}`).sort()).toEqual(['c1>o1', 'c2>o2', 'f1>c1', 'f2>c2'])
  })

  it('is deterministic and contains every box', () => {
    const a = layoutFlow(MEG_NODES, MEG_EDGES, { orientation: 'h' })
    const b = layoutFlow(MEG_NODES, MEG_EDGES, { orientation: 'h' })
    expect([...a.boxes.entries()]).toEqual([...b.boxes.entries()])
    expect(a.edges).toEqual(b.edges)
    for (const box of a.boxes.values()) {
      expect(box.x + box.w).toBeLessThanOrEqual(a.width)
      expect(box.y + box.h).toBeLessThanOrEqual(a.height)
      expect(box.x).toBeGreaterThanOrEqual(0)
      expect(box.y).toBeGreaterThanOrEqual(0)
    }
  })

  it('keeps the width of three columns for the MEG case and grows with the rank', () => {
    expect(layoutFlow(MEG_NODES, MEG_EDGES, { orientation: 'h' }).width).toBe(WIDE.pad * 2 + 3 * WIDE.w + 2 * WIDE.gapX)
    expect(layoutFlow(nodes('a', 'b', 'c', 'd'), [wire('a', 'b'), wire('b', 'c'), wire('c', 'd')], { orientation: 'h' }).width).toBe(
      WIDE.pad * 2 + 4 * WIDE.w + 3 * WIDE.gapX,
    )
  })

  it('lays out an empty graph and a lone node', () => {
    expect(layoutFlow([], [], { orientation: 'h' }).boxes.size).toBe(0)
    expect(layoutFlow(nodes('a'), [], { orientation: 'h' }).boxes.size).toBe(1)
  })

  it('skips an edge to a node that is not there', () => {
    expect(layoutFlow(nodes('a'), [wire('a', 'ghost')], { orientation: 'h' }).edges).toHaveLength(0)
  })

  it('lays out a wide fan-out without overlap (a lane folded into 8 outputs)', () => {
    const outs = Array.from({ length: 8 }, (_, i) => `o${String(i)}`)
    const l = layoutFlow(nodes('in', ...outs), outs.map((o) => wire('in', o)), { orientation: 'h' })
    expectNoOverlap(l)
    expect(l.height).toBeGreaterThanOrEqual(8 * WIDE.h)
  })
})

describe('layoutFlow, outline (narrow)', () => {
  const l = layoutFlow(MEG_NODES, MEG_EDGES, { orientation: 'v', width: 450 })

  it('puts one box per row in depth-first order, indented by rank', () => {
    expect(l.order).toEqual(['in', 'pc', 'o1', 'ds', 'o2', 'o3', 'd1', 'o4', 'd2', 'o5'])
    const ys = l.order.map((id) => l.boxes.get(id)?.y ?? 0)
    expect(ys).toEqual([...ys].sort((a, b) => a - b))
    expect(new Set(ys).size).toBe(ys.length)
    expect(l.boxes.get('in')?.x).toBe(OUTLINE.padL)
    expect(l.boxes.get('pc')?.x).toBe(OUTLINE.padL + OUTLINE.indent)
    expect(l.boxes.get('o1')?.x).toBe(OUTLINE.padL + 2 * OUTLINE.indent)
    expect(l.orientation).toBe('v')
  })

  it('fits the width it is given: no box leaves the container, and none meet', () => {
    expect(l.width).toBe(450)
    for (const box of l.boxes.values()) expect(box.x + box.w).toBeLessThanOrEqual(450 - OUTLINE.padR)
    expectNoOverlap(l)
    for (const box of l.boxes.values()) expect(box.y + box.h).toBeLessThanOrEqual(l.height)
  })

  it('hangs each child on the trunk of its parent, and sends the other feeders of a fan-in down the gutter', () => {
    const trunk = l.edges.find((e) => e.id === 'in>pc')
    expect(trunk?.d.startsWith('M')).toBe(true)
    expect(trunk?.d).toContain('V')
    const mux = layoutFlow(MUX_NODES, MUX_EDGES, { orientation: 'v', width: 450 })
    // The nearest feeder (c) is the trunk; a and b come in through the gutter on the left of the column.
    const viaGutter = mux.edges.filter((e) => e.d.includes(' H') && e.d.split('H').length > 2)
    expect(viaGutter.map((e) => e.id).sort()).toEqual(['a>x', 'b>x'])
    for (const e of viaGutter) expect(e.mid.x).toBeLessThan(OUTLINE.padL)
  })

  it('keeps a minimum width for a very narrow container', () => {
    const tiny = layoutFlow(MEG_NODES, MEG_EDGES, { orientation: 'v', width: 120 })
    expect(tiny.width).toBeGreaterThanOrEqual(OUTLINE.padL + OUTLINE.minW + OUTLINE.padR)
  })
})

describe('orientationFor', () => {
  it('switches to the outline below 720 px of container width', () => {
    expect(orientationFor(450)).toBe('v')
    expect(orientationFor(719)).toBe('v')
    expect(orientationFor(720)).toBe('h')
    expect(orientationFor(1100)).toBe('h')
  })
})

describe('layoutFlow: outputs flush right in a wide card', () => {
  it('puts every output in the last column, so that a link to another device leaves from the right', () => {
    const ns = [{ id: 'in', kind: 'input' }, { id: 'pc', kind: 'block' }, { id: 'o1', kind: 'output' }, { id: 'a', kind: 'block' }, { id: 'b', kind: 'block' }, { id: 'o2', kind: 'output' }]
    const l = layoutFlow(ns, [wire('in', 'pc'), wire('pc', 'o1'), wire('in', 'a'), wire('a', 'b'), wire('b', 'o2')], { orientation: 'h' })
    const x = (id: string) => l.boxes.get(id)?.x ?? NaN
    expect(x('o1')).toBe(x('o2'))
    expect(x('o1')).toBeGreaterThan(x('b'))
    expectNoOverlap(l)
  })

  it('leaves the ranks of a graph without kinds as they are', () => {
    const l = layoutFlow(nodes('in', 'pc', 'o1', 'a', 'b', 'o2'), [wire('in', 'pc'), wire('pc', 'o1'), wire('in', 'a'), wire('a', 'b'), wire('b', 'o2')], { orientation: 'h' })
    expect(l.boxes.get('o1')?.rank).toBe(2)
  })
})

/* ---- layoutPath: the cards of a path and the links between them ---- */

/** A card with one input at the left and one output at the right, in a body below a header of 50 px. */
const card = (key: string, stage: number, outs = 1, ins = 1, w = 400): CardSpec => {
  const ports = new Map<string, { x: number; y: number; w: number; h: number }>()
  for (let i = 0; i < ins; i++) ports.set(`${key}-in${String(i)}`, { x: 24, y: 50 + i * 116, w: 236, h: 100 })
  for (let i = 0; i < outs; i++) ports.set(`${key}-out${String(i)}`, { x: w - 24 - 236, y: 50 + i * 116, w: 236, h: 100 })
  return { key, stage, w, h: 50 + Math.max(ins, outs) * 116 + 24, ports }
}
const link = (id: string, fromCard: string, fromNode: string, toCard: string, toNode: string, pillW = 90): WireSpec => ({ id, fromCard, fromNode, toCard, toNode, pillW })

function expectRoutedToPorts(l: PathLayout, cards: readonly CardSpec[], wires: readonly WireSpec[]) {
  for (const w of wires) {
    const r = l.wires.find((x) => x.id === w.id)
    expect(r, w.id).toBeDefined()
    const a = cards.find((c) => c.key === w.fromCard)?.ports.get(w.fromNode)
    const b = cards.find((c) => c.key === w.toCard)?.ports.get(w.toNode)
    const pa = l.cards.get(w.fromCard)
    const pb = l.cards.get(w.toCard)
    if (!r || !a || !b || !pa || !pb) continue
    expect(r.start).toEqual({ x: pa.x + a.x + a.w, y: pa.y + a.y + a.h / 2 })
    expect(r.end).toEqual({ x: pb.x + b.x, y: pb.y + b.y + b.h / 2 })
    expect(r.d.startsWith(`M${String(Math.round(r.start.x * 10) / 10)} ${String(Math.round(r.start.y * 10) / 10)}`)).toBe(true)
  }
}

describe('layoutPath, wide: columns by stage', () => {
  const cards = [card('src', 1), card('m1', 2), card('m2', 2), card('gw', 3), card('dec', 4)]
  const wires = [
    link('a', 'src', 'src-out0', 'm1', 'm1-in0'),
    link('b', 'src', 'src-out0', 'm2', 'm2-in0'),
    link('c', 'm1', 'm1-out0', 'gw', 'gw-in0'),
    link('d', 'm2', 'm2-out0', 'gw', 'gw-in0'),
    link('e', 'gw', 'gw-out0', 'dec', 'dec-in0'),
  ]
  const l = layoutPath(cards, wires, { orientation: 'h' })
  const at = (k: string) => l.cards.get(k) as NonNullable<ReturnType<typeof l.cards.get>>

  it('puts a stage in a column, left to right, and a main with its backup in the same column', () => {
    expect([at('src').column, at('m1').column, at('m2').column, at('gw').column, at('dec').column]).toEqual([0, 1, 1, 2, 3])
    expect(at('m1').x).toBe(at('m2').x)
    expect(at('src').x).toBeLessThan(at('m1').x)
    expect(at('m1').x).toBeGreaterThan(at('src').x + at('src').w)
    expect(at('gw').x).toBeGreaterThan(at('m2').x + at('m2').w)
    expect(at('dec').x).toBeGreaterThan(at('gw').x + at('gw').w)
  })

  it('stacks the legs without touching, main first when the links do not say otherwise', () => {
    expect(at('m1').y).toBeLessThan(at('m2').y)
    expect(at('m1').y + at('m1').h + CARDS.gapY).toBeLessThanOrEqual(at('m2').y)
  })

  it('draws every link from the right side of the output block to the left side of the input block', () => {
    expectRoutedToPorts(l, cards, wires)
    expect(l.unrouted).toEqual([])
  })

  it('holds the whole picture, with room for the pills in the gaps, and reads column by column', () => {
    expect(l.order).toEqual(['src', 'm1', 'm2', 'gw', 'dec'])
    for (const c of l.cards.values()) {
      expect(c.x + c.w).toBeLessThanOrEqual(l.width)
      expect(c.y + c.h).toBeLessThanOrEqual(l.height)
    }
    for (const r of l.wires) {
      const w = wires.find((x) => x.id === r.id) as WireSpec
      const to = at(w.toCard)
      const from = at(w.fromCard)
      // The pill sits in the gap before the card it ends in, clear of both cards.
      expect(r.pill.x - w.pillW / 2).toBeGreaterThanOrEqual(from.x + from.w - 1)
      expect(r.pill.x + w.pillW / 2).toBeLessThanOrEqual(to.x + 1)
    }
  })

  it('is deterministic', () => {
    expect(layoutPath(cards, wires, { orientation: 'h' })).toEqual(l)
  })

  it('aligns a card with what feeds it: a single link runs level', () => {
    const r = l.wires.find((x) => x.id === 'e')
    expect(r?.start.y).toBeCloseTo(r?.end.y ?? NaN, 5)
  })
})

describe('layoutPath, wide: order by the median of the neighbours', () => {
  it('puts the card that is fed from the upper output above the one fed from the lower output', () => {
    // C1 is listed first but is fed from the lower output of A: the layout swaps them, and nothing crosses.
    const cards = [card('a', 1, 2, 1), card('c1', 2), card('c2', 2)]
    const wires = [link('w1', 'a', 'a-out1', 'c1', 'c1-in0'), link('w2', 'a', 'a-out0', 'c2', 'c2-in0')]
    const l = layoutPath(cards, wires, { orientation: 'h' })
    expect((l.cards.get('c2')?.y ?? 0)).toBeLessThan(l.cards.get('c1')?.y ?? 0)
    expect(l.crossings).toBe(0)
    expect(l.order.indexOf('c2')).toBeLessThan(l.order.indexOf('c1'))
    expectRoutedToPorts(l, cards, wires)
  })

  it('keeps the model order when the links do not decide (main before backup, spares in order)', () => {
    const cards = [card('s', 1), card('p1', 2), card('p2', 2), card('p3', 2)]
    const wires = ['p1', 'p2', 'p3'].map((k) => link(`w-${k}`, 's', 's-out0', k, `${k}-in0`))
    const l = layoutPath(cards, wires, { orientation: 'h' })
    const ys = ['p1', 'p2', 'p3'].map((k) => l.cards.get(k)?.y ?? NaN)
    expect(ys).toEqual([...ys].sort((a, b) => a - b))
  })

  it('does not leave crossings that a better order removes', () => {
    // Two upstream cards, two downstream cards, linked straight across but given in a crossed order.
    const cards = [card('u1', 1), card('u2', 1), card('d2', 2), card('d1', 2)]
    const wires = [link('x1', 'u1', 'u1-out0', 'd1', 'd1-in0'), link('x2', 'u2', 'u2-out0', 'd2', 'd2-in0')]
    expect(layoutPath(cards, wires, { orientation: 'h' }).crossings).toBe(0)
  })

  it('counts the crossings a graph cannot avoid', () => {
    const cards = [card('u1', 1, 2, 1), card('u2', 1, 2, 1), card('d1', 2, 1, 2), card('d2', 2, 1, 2)]
    const wires = [
      link('a', 'u1', 'u1-out0', 'd1', 'd1-in0'),
      link('b', 'u1', 'u1-out1', 'd2', 'd2-in0'),
      link('c', 'u2', 'u2-out0', 'd1', 'd1-in1'),
      link('d', 'u2', 'u2-out1', 'd2', 'd2-in1'),
    ]
    const l = layoutPath(cards, wires, { orientation: 'h' })
    expect(l.crossings).toBeGreaterThan(0)
    expectRoutedToPorts(l, cards, wires)
  })
})

describe('layoutPath, wide: routing', () => {
  it('routes a link that skips a column through the free channel, not behind the card in the way', () => {
    // a (col 0) -> z (col 2); b sits in column 1 right between them.
    const cards = [card('a', 1), card('b', 2), card('z', 3)]
    const wires = [link('skip', 'a', 'a-out0', 'z', 'z-in0'), link('ab', 'a', 'a-out0', 'b', 'b-in0'), link('bz', 'b', 'b-out0', 'z', 'z-in0')]
    const l = layoutPath(cards, wires, { orientation: 'h' })
    const b = l.cards.get('b')
    const r = l.wires.find((x) => x.id === 'skip')
    expect(b && r).toBeTruthy()
    if (!b || !r) return
    // The ends of the curve segments: none of the ones in front of or behind column 1 lies inside card b.
    const nums = (r.d.match(/-?\d+\.?\d*/g) ?? []).map(Number)
    const pts: { x: number; y: number }[] = [{ x: nums[0] ?? 0, y: nums[1] ?? 0 }]
    for (let i = 2; i + 5 < nums.length + 1; i += 6) pts.push({ x: nums[i + 4] ?? 0, y: nums[i + 5] ?? 0 })
    expect(pts.length).toBeGreaterThan(2)
    for (const p of pts.slice(1, -1)) expect(p.y < b.y - 1 || p.y > b.y + b.h + 1).toBe(true)
    expectRoutedToPorts(l, cards, wires)
  })

  it('takes a link that does not run from an earlier stage to a later one, or has no such block, out of the picture', () => {
    const cards = [card('a', 1), card('b', 2), card('c', 2)]
    const l = layoutPath(
      cards,
      [link('ok', 'a', 'a-out0', 'b', 'b-in0'), link('same', 'b', 'b-out0', 'c', 'c-in0'), link('back', 'b', 'b-out0', 'a', 'a-in0'), link('ghost', 'a', 'nope', 'b', 'b-in0'), link('nocard', 'a', 'a-out0', 'zz', 'zz-in0')],
      { orientation: 'h' },
    )
    expect(l.wires.map((r) => r.id)).toEqual(['ok'])
    expect(l.unrouted.sort()).toEqual(['back', 'ghost', 'nocard', 'same'])
  })

  it('moves a pill off another one on the same gap', () => {
    const cards = [card('a', 1, 2, 1), card('b', 2, 1, 2)]
    // Both links start and end at the same height, so their pills would sit on each other.
    const wires = [link('p', 'a', 'a-out0', 'b', 'b-in0', 100), link('q', 'a', 'a-out0', 'b', 'b-in0', 100)]
    const l = layoutPath(cards, wires, { orientation: 'h' })
    const [p, q] = l.wires
    expect(Math.abs((p?.pill.y ?? 0) - (q?.pill.y ?? 0))).toBeGreaterThanOrEqual(CARDS.pillH)
  })

  it('widens a gap for a wide pill', () => {
    const cards = [card('a', 1), card('b', 2)]
    const narrow = layoutPath(cards, [link('w', 'a', 'a-out0', 'b', 'b-in0', 60)], { orientation: 'h' })
    const wide = layoutPath(cards, [link('w', 'a', 'a-out0', 'b', 'b-in0', 260)], { orientation: 'h' })
    expect(wide.width).toBeGreaterThan(narrow.width)
  })

  it('lays out one card, no cards and no links', () => {
    expect(layoutPath([card('a', 1)], [], { orientation: 'h' }).cards.size).toBe(1)
    const none = layoutPath([], [], { orientation: 'h' })
    expect(none.cards.size).toBe(0)
    expect(none.wires).toEqual([])
  })

  it('keeps a lone standby leg of a stage in its column even when no link reaches it', () => {
    const cards = [card('a', 1), card('b', 2), card('spare', 2)]
    const l = layoutPath(cards, [link('w', 'a', 'a-out0', 'b', 'b-in0')], { orientation: 'h' })
    expect(l.cards.get('spare')?.column).toBe(1)
    expect(l.cards.get('spare')?.x).toBe(l.cards.get('b')?.x)
    expect(l.cards.get('spare')?.y).toBeGreaterThan(l.cards.get('b')?.y ?? 0)
  })
})

describe('layoutPath, narrow: a stack with short connectors', () => {
  const cards = [card('src', 1, 1, 1, 300), card('m1', 2, 1, 1, 300), card('m2', 2, 1, 1, 300), card('gw', 3, 1, 1, 300)]
  const wires = [
    link('a', 'src', 'src-out0', 'm1', 'm1-in0', 100),
    link('b', 'src', 'src-out0', 'm2', 'm2-in0', 100),
    link('c', 'm1', 'm1-out0', 'gw', 'gw-in0', 100),
    link('d', 'm2', 'm2-out0', 'gw', 'gw-in0', 100),
  ]
  const l = layoutPath(cards, wires, { orientation: 'v', width: 360 })
  const at = (k: string) => l.cards.get(k) as NonNullable<ReturnType<typeof l.cards.get>>

  it('stacks the cards in stage order, one under the other, inside the container', () => {
    expect(l.orientation).toBe('v')
    expect(l.order).toEqual(['src', 'm1', 'm2', 'gw'])
    for (const [i, k] of l.order.entries()) {
      expect(at(k).x).toBe(STACK.padX)
      expect(at(k).x + at(k).w).toBeLessThanOrEqual(360)
      if (i > 0) expect(at(k).y).toBeGreaterThanOrEqual(at(l.order[i - 1] as string).y + at(l.order[i - 1] as string).h)
    }
    expect(l.width).toBe(360)
    expect(l.height).toBeGreaterThan(at('gw').y + at('gw').h)
  })

  it('joins the foot of one card to the head of the next with a short connector and its pill', () => {
    const c = l.wires.find((r) => r.id === 'a')
    expect(c?.start.y).toBe(at('src').y + at('src').h)
    expect(c?.end.y).toBe(at('m1').y)
    // The pill is in the gap above the card the link ends in.
    expect(c && c.pill.y + CARDS.pillH / 2).toBeLessThanOrEqual(at('m1').y)
    expect(c && c.pill.y - CARDS.pillH / 2).toBeGreaterThanOrEqual(at('src').y + at('src').h)
  })

  it('sends a link that skips a card down a lane at the left, clear of the cards', () => {
    const skip = l.wires.find((r) => r.id === 'b')
    expect(skip?.end.y).toBe(at('m2').y)
    expect(skip?.start.y).toBe(at('src').y + at('src').h)
    const xs = (skip?.d.match(/-?\d+\.?\d*/g) ?? []).map(Number)
    expect(Math.min(...xs.filter((_, i) => i % 2 === 0))).toBeLessThan(STACK.padX)
  })

  it('gives every pill its own row in a gap, and keeps them off the cards', () => {
    const rects = l.wires.map((r) => ({ id: r.id, top: r.pill.y - CARDS.pillH / 2, bottom: r.pill.y + CARDS.pillH / 2 }))
    for (const [i, a] of rects.entries()) {
      for (const b of rects.slice(i + 1)) expect(a.bottom <= b.top || b.bottom <= a.top, `${a.id} ${b.id}`).toBe(true)
      for (const k of l.order) expect(a.bottom <= at(k).y || a.top >= at(k).y + at(k).h, `${a.id} on ${k}`).toBe(true)
    }
  })

  it('narrows a pill that would run out of the container', () => {
    const r = layoutPath(cards, [link('wide', 'src', 'src-out0', 'm1', 'm1-in0', 260)], { orientation: 'v', width: 268 })
    const w = r.wires[0]
    expect(w && w.pillW).toBeLessThan(260)
    expect(w && w.pill.x + w.pillW / 2).toBeLessThanOrEqual(268)
    expect(w && w.pill.x - w.pillW / 2).toBeGreaterThanOrEqual(0)
  })

  it('takes what cannot be routed out, as in the wide layout', () => {
    const r = layoutPath(cards, [link('back', 'gw', 'gw-out0', 'src', 'src-in0', 80)], { orientation: 'v', width: 360 })
    expect(r.wires).toEqual([])
    expect(r.unrouted).toEqual(['back'])
  })
})

describe('pillWidth', () => {
  it('grows with the words and stops at a maximum', () => {
    expect(pillWidth('SRT :9001')).toBeLessThan(pillWidth('UDP :6000 · 10.00 Mb/s'))
    expect(pillWidth('x'.repeat(200))).toBe(260)
  })
})

/* ------------------------------------------------------------------------------------------------------------------ */
/* layoutLanes (the signal lanes)                                                                                      */
/* ------------------------------------------------------------------------------------------------------------------ */

/** The Gold Plaza: the input TS group (rows 0 and 1) nested in the main lane of the service group (rows 0, 1 and 2), the output group (rows 0 and 3). */
const ts: LaneGroupIn = { id: 'ts', depth: 1, lanes: [{ row: 0 }, { row: 1 }] }
const svc: LaneGroupIn = { id: 'svc', depth: 2, lanes: [{ row: 0, nested: ts }, { row: 2 }] }
const out: LaneGroupIn = { id: 'out', depth: 1, lanes: [{ row: 0, processed: true }, { row: 3 }] }
const GOOD: LanesIn = { input: svc, out, blocks: 1, rows: 4, slots: 3 }

describe('layoutLanes', () => {
  it('is pure and deterministic', () => {
    const a = layoutLanes(GOOD, LANES_C)
    const b = layoutLanes(structuredClone(GOOD), LANES_C)
    expect(b.width).toBe(a.width)
    expect(b.height).toBe(a.height)
    expect(b.rowY).toEqual(a.rowY)
    expect([...b.groups]).toEqual([...a.groups])
  })

  it('puts the spine on row 0, the rows one pitch apart, and a bar over each depth of nesting, left to right', () => {
    for (const o of [LANES_C]) {
      const L = layoutLanes(GOOD, o)
      expect(L.rowY).toHaveLength(4)
      expect(L.rowY[0]).toBe(o.head + o.band)
      expect(L.rowY.map((y, i) => (L.rowY[i + 1] ?? y + o.row) - y)).toEqual([o.row, o.row, o.row, o.row])
      const x = (id: string) => L.groups.get(id)?.x ?? NaN
      expect(x('ts')).toBeGreaterThan(L.legX + o.legW)
      expect(x('svc')).toBeGreaterThan(x('ts') + o.barW)
      expect(L.blockX[0]).toBeGreaterThan(x('svc') + o.barW)
      expect(x('out')).toBeGreaterThan((L.blockX[0] ?? 0) + o.nodeW)
      expect(L.outputX).toBeGreaterThan(x('out') + o.barW)
      expect(L.width).toBeGreaterThan(L.outputX + o.outW)
    }
  })

  it('has a selector span first lane to last lane, its caption above the bar on the spine and under it elsewhere', () => {
    const L = layoutLanes(GOOD, LANES_C)
    expect(L.groups.get('ts')).toMatchObject({ rows: [0, 1], onSpine: true })
    expect(L.groups.get('svc')).toMatchObject({ rows: [0, 2], onSpine: true })
    expect(L.groups.get('out')).toMatchObject({ rows: [0, 3], onSpine: true })
    const alt: LaneGroupIn = { id: 'alt', depth: 1, lanes: [{ row: 2 }, { row: 3 }] }
    const L2 = layoutLanes({ input: { id: 'top', depth: 2, lanes: [{ row: 0 }, { row: 2, nested: alt }] }, blocks: 1, rows: 4, slots: 0 }, LANES_C)
    expect(L2.groups.get('alt')?.onSpine).toBe(false)
    expect(L2.height).toBe(layoutLanes({ input: { id: 'top', depth: 2, lanes: [{ row: 0 }, { row: 1 }] }, blocks: 1, rows: 4, slots: 0 }, LANES_C).height + LANES_C.captionBelow)
  })

  it('leaves the sender column out when no lane has a sender, and sizes it by the slots otherwise', () => {
    const none = layoutLanes({ ...GOOD, slots: 0 }, LANES_C)
    expect(none.sender).toBeUndefined()
    expect(none.slotX).toEqual([])
    const three = layoutLanes(GOOD, LANES_C)
    const two = layoutLanes({ ...GOOD, slots: 2 }, LANES_C)
    expect(three.slotX).toHaveLength(3)
    expect(three.slotX[0]).toBe(LANES_C.rail + LANES_C.padL)
    expect(three.slotX[1]).toBe((three.slotX[0] ?? 0) + LANES_C.nodeW + LANES_C.slotGap)
    expect(three.width - two.width).toBe(LANES_C.nodeW + LANES_C.slotGap)
    expect(three.legX).toBeGreaterThan(none.legX)
    expect(three.gapMid).toBeGreaterThan(three.sender?.x ?? Infinity)
    expect(three.gapMid).toBeLessThan(three.legX)
  })

  it('ends the band of a row at the selector its tile feeds, and the spine at the end of everything', () => {
    const L = layoutLanes(GOOD, LANES_C)
    expect(L.rowEnd[1]).toBe((L.groups.get('ts')?.x ?? 0) + LANES_C.barW)
    expect(L.rowEnd[2]).toBe((L.groups.get('svc')?.x ?? 0) + LANES_C.barW)
    expect(L.rowEnd[3]).toBe((L.groups.get('out')?.x ?? 0) + LANES_C.barW)
    expect(L.rowEnd[0]).toBe((L.groups.get('out')?.x ?? 0) + LANES_C.barW)
  })

  it('draws a plain hop of one input as a spine only, and eight legs on eight rows', () => {
    const plain = layoutLanes({ blocks: 2, rows: 1, slots: 0 }, LANES_C)
    expect(plain.rowY).toHaveLength(1)
    expect(plain.groups.size).toBe(0)
    expect(plain.blockX).toHaveLength(2)
    const eight: LaneGroupIn = { id: 'g', depth: 1, lanes: Array.from({ length: 8 }, (_, i) => ({ row: i })) }
    const L = layoutLanes({ input: eight, blocks: 1, rows: 8, slots: 1 }, LANES_C)
    expect(L.rowY).toHaveLength(8)
    expect(L.height).toBeGreaterThan(layoutLanes({ input: ts, blocks: 1, rows: 2, slots: 1 }, LANES_C).height)
    expect(L.groups.get('g')?.rows).toEqual([0, 1, 2, 3, 4, 5, 6, 7])
  })

  it('is about 1260 px wide for The Gold Plaza', () => {
    const c = layoutLanes(GOOD, LANES_C)
    expect(c.width).toBeGreaterThan(1150)
    expect(c.width).toBeLessThan(1450)
  })

  it('counts the slots of a sender column: the longest chain up to three, the device upstream, at least one', () => {
    expect(senderSlots([], 0)).toBe(0)
    expect(senderSlots([1], 0)).toBe(1)
    expect(senderSlots([2, 5], 0)).toBe(3)
    expect(senderSlots([], 3)).toBe(3)
    expect(senderSlots([2], 5)).toBe(3)
  })
})
