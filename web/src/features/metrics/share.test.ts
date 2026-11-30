import { buildShares, donutArcs, formatPercent } from './share'
import type { ChartSeries } from './series'

const line = (id: string, label: string, values: number[]): ChartSeries => ({ id, label, points: values.map((v, i) => [i * 60, v] as const) })

describe('buildShares', () => {
  it('ranks the lines by their events over the range and gives each its share of the total', () => {
    const shares = buildShares([line('a', 'A', [0, 2, 0]), line('b', 'B', [5, 0, 3]), line('c', 'C', [0, 0, 0]), line('d', 'D', [1, 0, 0])])
    expect(shares.total).toBe(11)
    expect(shares.slices.map((s) => [s.rank, s.label, s.value])).toEqual([
      [1, 'B', 8],
      [2, 'A', 2],
      [3, 'D', 1],
    ])
    expect(shares.slices[0]?.fraction).toBeCloseTo(8 / 11)
    expect(shares.active).toBe(3)
    expect(shares.lines).toBe(4)
  })

  it('folds the tail into one "Other" slice beyond the maximum', () => {
    const many = Array.from({ length: 12 }, (_, i) => line(`s${String(i)}`, `S${String(i)}`, [12 - i]))
    const shares = buildShares(many, 5)
    expect(shares.slices).toHaveLength(5)
    const other = shares.slices[4]
    expect(other?.folded).toBe(8)
    expect(other?.label).toBe('Other (8)')
    expect(shares.slices.reduce((sum, s) => sum + s.fraction, 0)).toBeCloseTo(1)
  })

  it('is empty when nothing happened', () => {
    expect(buildShares([line('a', 'A', [0, 0])])).toMatchObject({ total: 0, slices: [], active: 0 })
  })
})

describe('formatPercent', () => {
  it('keeps a precision that tells slices apart', () => {
    expect(formatPercent(0.4286)).toBe('43 %')
    expect(formatPercent(0.035)).toBe('3.5 %')
    expect(formatPercent(0.002)).toBe('< 1 %')
    expect(formatPercent(1)).toBe('100 %')
  })
})

describe('donutArcs', () => {
  it('makes one closed path per slice, starting at 12 o\'clock', () => {
    const arcs = donutArcs([0.75, 0.25], 50, 30)
    expect(arcs).toHaveLength(2)
    expect(arcs[0]?.startsWith('M0.000 -50.000A50 50 0 1 1')).toBe(true) // the 75 % slice is a large arc
    expect(arcs[1]).toContain('0 0 1') // the 25 % slice is not
    expect(arcs.every((d) => d.endsWith('Z'))).toBe(true)
  })
  it('draws a lone slice as a nearly full ring that still renders', () => {
    expect(donutArcs([1], 50, 30)[0]).toMatch(/A50 50 0 1 1/)
  })
})
