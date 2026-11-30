import type { TimelineInterval } from '@/api/alarmTimeline'
import type { Hop, MetricsSeries } from '@/api/metrics'
import type { MetricsQuery } from '@/test/fakeMetricsApi'
import { overviewCatalogue, overviewPath, overviewSeries } from '@/test/overviewFixtures'
import {
  MAX_CANDIDATES,
  OVERVIEW_FAMILIES,
  blocksWithOpenAlarm,
  buildLines,
  describeChain,
  lineWidth,
  needsSplit,
  offeredKeys,
  plannedFamilies,
  selectLines,
  splitRows,
  standbyHasOpenAlarm,
  styleLines,
  sumPoints,
  topPidNotes,
  type OverviewLine,
} from './overview'

const catalogue = overviewCatalogue()
const firstHop = catalogue.hops[0] as Hop
const chain = describeChain(catalogue.hops, overviewPath())
const family = (id: string) => {
  const f = OVERVIEW_FAMILIES.find((x) => x.id === id)
  if (!f) throw new Error(id)
  return f
}
const query = (metrics: string[]): MetricsQuery => ({ subject: { serviceId: 's1' }, metrics, from: 0, to: 600, step: 60 })
const answer = (metrics: string[]): MetricsSeries[] => overviewSeries(query(metrics), catalogue)

describe('describeChain', () => {
  it('puts the blocks in the hops of the path stages; a pair shares one hop, and only the carrying legs carry', () => {
    expect(chain.hasPath).toBe(true)
    expect(chain.hops.map((h) => [h.order, h.key, h.label])).toEqual([
      [0, 'stage:0', 'Source-01'],
      [1, 'stage:1', 'xCoder-03 / xCoder-04'],
      [2, 'stage:2', 'MUX-01'],
    ])
    const carrying = Object.fromEntries([...chain.blocks.values()].map((b) => [b.entityId, b.carrying]))
    expect(carrying).toEqual({ i1: true, o1: true, i2: true, p2: true, o2: true, o3: false, k4: true })
    expect(chain.blocks.get('o3')).toMatchObject({ role: 'backup', hop: { key: 'stage:1' } })
  })

  it('orders the hops by the stage index of the path, not by vDCM id', () => {
    const path = overviewPath()
    path.stages = [...path.stages].reverse() // the order in the response does not matter, the index does
    const c = describeChain(catalogue.hops, path)
    expect(c.hops.map((h) => h.label)).toEqual(['Source-01', 'xCoder-03 / xCoder-04', 'MUX-01'])
  })

  it('without a path, a hop is a vDCM in catalogue order and every block counts as carrying', () => {
    const c = describeChain(catalogue.hops, undefined)
    expect(c.hasPath).toBe(false)
    expect(c.hops.map((h) => h.label)).toEqual(['Source-01', 'xCoder-03', 'xCoder-04', 'MUX-01'])
    expect([...c.blocks.values()].every((b) => b.carrying)).toBe(true)
  })

  it('places a block the path does not name in the stage of its vDCM', () => {
    const extra = [...catalogue.hops, { ...firstHop, entity: { ...firstHop.entity, entityId: 'x9', label: 'Extra' } }]
    expect(describeChain(extra, overviewPath()).blocks.get('x9')?.hop.key).toBe('stage:0')
  })
})

describe('what the catalogue asks for', () => {
  it('plans only the families that two blocks can fill', () => {
    expect(plannedFamilies(catalogue.hops).map((f) => f.id)).toEqual(['ts-bitrate', 'cc-errors', 'fec-missing', 'out-dropped'])
    expect(plannedFamilies(catalogue.hops.slice(0, 1))).toEqual([]) // one block: nothing to compare
  })

  it('also knows the families only one block has, which the signal-chain strip reads but no chart draws', () => {
    expect(plannedFamilies(catalogue.hops, 1).map((f) => f.id)).toEqual(['ts-bitrate', 'cc-errors', 'fec-missing', 'link-rtt', 'out-dropped'])
  })

  it('does not ask for a block whose metric has no data', () => {
    const quiet = catalogue.hops.map((h) => ({ ...h, metrics: h.metrics.map((m) => ({ ...m, available: m.key === 'input.ts_bitrate' ? false : m.available })) }))
    expect(offeredKeys(quiet)).not.toContain('input.ts_bitrate')
    expect(offeredKeys(quiet)).toContain('output.ts_bitrate')
  })
})

describe('buildLines', () => {
  it('draws the TS bitrate of every block, in and out, in path order', () => {
    const lines = buildLines(family('ts-bitrate'), answer(['input.ts_bitrate', 'output.ts_bitrate']), chain)
    expect(lines.map((l) => l.label)).toEqual([
      'In: SRT :25004',
      'Out: UDP 233.31.1.11:50000',
      'In: UDP 233.31.1.11:50000',
      'Out: UDP 235.1.1.1:50000',
      'Out: UDP 235.2.1.1:50000',
    ])
    expect(lines.map((l) => l.hop.order)).toEqual([0, 0, 1, 1, 1])
    expect(lines.map((l) => l.carrying)).toEqual([true, true, true, true, false])
    expect(lines.at(-1)?.standby).toBe(true)
    expect(lines.map((l) => l.peak)).toEqual([8e6, 8e6, 8e6, 4e6, 4e6])
  })

  it('sums the PIDs of a block into one line and keeps the PID with most errors for the tooltip', () => {
    const lines = buildLines(family('cc-errors'), answer(['input.cc_errors']), chain)
    expect(lines).toHaveLength(2) // one per input, not one per PID
    const first = lines[0]
    expect(first?.points.find(([t]) => t === 180)?.[1]).toBe(5) // 1 + 4 at the busy step
    expect(first?.notes?.get(180)).toBe('PID 481 and 1 more')
    expect(first?.notes?.get(360)).toBe('PID 481') // only one PID had errors
  })

  it('sums counters of a block (FEC) and drops blocks with no value', () => {
    const lines = buildLines(family('fec-missing'), [...answer(['fec.missing_pre', 'fec.missing_post']), { metric: 'fec.missing_pre', unit: 'packets/s', kind: 'rate', entity: catalogue.hops[0]?.entity, labels: {}, points: [[0, null]] }], chain)
    expect(lines.map((l) => l.label)).toEqual(['Before FEC: UDP 233.31.1.11:50000', 'After FEC: UDP 233.31.1.11:50000'])
  })

  it('ignores series of blocks the chain does not know', () => {
    const stranger: MetricsSeries = { metric: 'input.ts_bitrate', unit: 'bit/s', kind: 'gauge', entity: { entityId: 'zz', vdcmId: 'q', vdcmName: 'Q', kind: 'source', label: 'Q' }, labels: {}, points: [[0, 1]] }
    expect(buildLines(family('ts-bitrate'), [stranger], chain)).toEqual([])
  })

  it('keeps gauges per connection apart (RTT), adding the label to the line', () => {
    const rtt = (cfg: string): MetricsSeries => ({ metric: 'srt.rtt', unit: 'ms', kind: 'gauge', entity: catalogue.hops[0]?.entity, labels: { srt_config: cfg }, points: [[0, 40]] })
    const lines = buildLines(family('link-rtt'), [rtt('1'), rtt('2')], chain)
    expect(lines.map((l) => l.label)).toEqual(['SRT: SRT :25004 (SRT config 1)', 'SRT: SRT :25004 (SRT config 2)'])
  })
})

describe('sumPoints and topPidNotes', () => {
  it('adds on a common time axis; a step is empty only where every list is', () => {
    expect(
      sumPoints([
        [[0, 1], [60, null], [120, null]],
        [[0, 2], [60, 5]],
      ]),
    ).toEqual([[0, 3], [60, 5], [120, null]])
  })

  it('names the bucket PIDs in words', () => {
    const s = (pid: string, v: number): MetricsSeries => ({ metric: 'input.cc_errors', unit: 'CC errors', kind: 'events', labels: { pid }, points: [[0, v]] })
    expect(topPidNotes([s('other', 3)]).get(0)).toBe('other PIDs')
    expect(topPidNotes([s('unattributed', 3)]).get(0)).toBe('no PID given')
    expect(topPidNotes([s('256', 0)]).size).toBe(0)
  })
})

describe('styleLines: colour is the hop, line style is the role', () => {
  const lines = styleLines(buildLines(family('ts-bitrate'), answer(['input.ts_bitrate', 'output.ts_bitrate']), chain), chain.hops.length)

  it('gives a hop one of the four hop hues in path order, and the legs of a pair share it', () => {
    expect(lines.map((l) => l.colour)).toEqual(['var(--hop-1)', 'var(--hop-1)', 'var(--hop-2)', 'var(--hop-2)', 'var(--hop-2)'])
    const many = styleLines(
      Array.from({ length: 6 }, (_, i): OverviewLine => ({ ...(lines[0] as OverviewLine), id: `h${String(i)}`, hop: { key: `h${String(i)}`, label: `H${String(i)}`, order: i } })),
      6,
    )
    expect(many.map((l) => l.colour)).toEqual(['var(--hop-1)', 'var(--hop-2)', 'var(--hop-3)', 'var(--hop-4)', 'var(--hop-1)', 'var(--hop-2)'])
    expect(many.map((l) => l.colour).join()).not.toMatch(/alarm|sev|series/)
  })

  it('draws a carrying line solid and a standby line dashed and thinner, so it is not colour or opacity alone', () => {
    const [active, standby] = [lines[3], lines[4]]
    expect(active?.style?.dash).toBeUndefined()
    expect(standby?.style?.dash).toEqual([6, 4])
    expect(standby?.style?.width ?? 9).toBeLessThan(active?.style?.width ?? 0)
  })

  it('steps the lightness of the lines of one hop and gives each line its own marker shape', () => {
    const inHop1 = lines.filter((l) => l.hop.order === 1).map((l) => l.style?.mix)
    expect(new Set(inHop1).size).toBe(3)
    expect(inHop1.every((m) => m === 0 || Math.abs(m ?? 0) === 0.3)).toBe(true)
    expect(inHop1[0]).toBe(0)
    expect(new Set(lines.map((l) => l.shape)).size).toBe(lines.length)
  })

  it('draws earlier hops thicker, and first so they lie underneath', () => {
    expect(lineWidth(0, 4, false)).toBeGreaterThan(lineWidth(1, 4, false))
    expect(lineWidth(3, 4, false)).toBe(2)
    expect(lineWidth(3, 4, true)).toBeLessThan(2)
    expect(lines.map((l) => l.hop.order)).toEqual([...lines.map((l) => l.hop.order)].sort((a, b) => a - b)) // path order = draw order
  })
})

describe('selectLines', () => {
  const all = styleLines(buildLines(family('ts-bitrate'), answer(['input.ts_bitrate', 'output.ts_bitrate']), chain), chain.hops.length)

  it('starts with the carrying path and counts the standby legs it hides', () => {
    const s = selectLines(all, { showStandby: false, expanded: new Set() })
    expect(s.shown.map((l) => l.entityId)).toEqual(['i1', 'o1', 'i2', 'o2'])
    expect(s.standbyHidden).toBe(1)
    expect(selectLines(all, { showStandby: true, expanded: new Set() }).shown).toHaveLength(5)
  })

  const crowd = (hops: number, perHop: number): OverviewLine[] =>
    Array.from({ length: hops * perHop }, (_, i) => {
      const h = Math.floor(i / perHop)
      return { ...(all[0] as OverviewLine), id: `c${String(i)}`, entityId: `e${String(i)}`, hop: { key: `h${String(h)}`, label: `Hop ${String(h)}`, order: h }, peak: 100 - i }
    })

  it('folds each hop to its strongest line when there are more than twelve, with a way to expand it', () => {
    const lines = crowd(4, 5) // 20 candidates
    const s = selectLines(lines, { showStandby: false, expanded: new Set() })
    expect(s.shown.map((l) => l.id)).toEqual(['c0', 'c5', 'c10', 'c15'])
    expect(s.collapsed.map((c) => [c.hop.key, c.hidden])).toEqual([['h0', 4], ['h1', 4], ['h2', 4], ['h3', 4]])
    const open = selectLines(lines, { showStandby: false, expanded: new Set(['h1']) })
    expect(open.shown.filter((l) => l.hop.key === 'h1')).toHaveLength(5)
    expect(open.collapsed.map((c) => c.hop.key)).toEqual(['h0', 'h2', 'h3'])
  })

  it('keeps everything up to twelve, and falls back to the strongest twelve when the hops alone are too many', () => {
    expect(selectLines(crowd(2, MAX_CANDIDATES / 2), { showStandby: false, expanded: new Set() }).shown).toHaveLength(MAX_CANDIDATES)
    const wide = selectLines(crowd(14, 2), { showStandby: false, expanded: new Set() })
    expect(wide.shown).toHaveLength(MAX_CANDIDATES)
    expect(wide.shown.map((l) => l.peak)).toEqual([...wide.shown.map((l) => l.peak)].sort((a, b) => b - a))
  })

  it('never cuts a hop the operator expanded', () => {
    const lines = crowd(14, 2)
    const s = selectLines(lines, { showStandby: false, expanded: new Set(['h0', 'h1']) })
    expect(s.shown.length).toBeGreaterThan(MAX_CANDIDATES)
    expect(s.shown.filter((l) => l.hop.key === 'h0' || l.hop.key === 'h1')).toHaveLength(4)
  })
})

describe('split rows', () => {
  const peaks = (...p: number[]) => p.map((peak, i) => ({ id: String(i), peak }))

  it('is offered when the highest maximum is more than 20 times the lowest', () => {
    expect(needsSplit(peaks(8e6, 4e5))).toBe(false) // exactly 20
    expect(needsSplit(peaks(8e6, 3.9e5))).toBe(true)
    expect(needsSplit(peaks(8e6))).toBe(false)
    expect(needsSplit(peaks(8e6, 0))).toBe(false) // a flat zero line is not a reason
  })

  it('puts lines of comparable size in a row, the biggest row first, and keeps path order inside a row', () => {
    const rows = splitRows(peaks(50, 9e6, 4e6, 100, 0))
    expect(rows.map((r) => r.map((l) => l.id))).toEqual([['1', '2'], ['0', '3', '4']])
  })
})

describe('alarms on legs and blocks', () => {
  const interval = (patch: Partial<TimelineInterval>): TimelineInterval => ({
    alarmId: 'a', identity: 'x', name: 'TS Loss', severity: 'major', category: 'etr', vdcmId: 'v3', vdcmName: 'xCoder-04', entityLabel: 'UDP 235.2.1.1:50000', start: '2026-11-05T20:00:00Z', end: null, state: 'open', flapCount: 0, activeSeconds: 10, ...patch,
  })

  it('finds the blocks with an open, flapping or clearing alarm and not the cleared or soaking ones', () => {
    const found = blocksWithOpenAlarm([interval({ entityId: 'o3' }), interval({ entityId: 'o2', state: 'flapping' }), interval({ entityId: 'o1', state: 'cleared' }), interval({ entityId: 'i1', state: 'soaking' })])
    expect([...found].sort()).toEqual(['o2', 'o3'])
  })

  it('says a standby leg has an alarm: on its block, or on its vDCM when that vDCM carries nothing', () => {
    expect(standbyHasOpenAlarm(chain, [interval({ entityId: 'o3' })])).toBe(true)
    expect(standbyHasOpenAlarm(chain, [interval({ entityId: 'o3', state: 'cleared' })])).toBe(false)
    expect(standbyHasOpenAlarm(chain, [interval({ entityId: 'o2', vdcmId: 'v2' })])).toBe(false) // a carrying leg
    expect(standbyHasOpenAlarm(chain, [interval({})])).toBe(true) // the whole standby vDCM
    expect(standbyHasOpenAlarm(chain, [interval({ vdcmId: 'v2' })])).toBe(false)
  })
})

describe('the service bitrate family', () => {
  it('sits right after the TS bitrate and overlays the service bitrate in and out, one unit, no merging', () => {
    const ids = OVERVIEW_FAMILIES.map((f) => f.id)
    expect(ids.indexOf('svc-bitrate')).toBe(ids.indexOf('ts-bitrate') + 1)
    const f = OVERVIEW_FAMILIES.find((x) => x.id === 'svc-bitrate')
    expect(f).toMatchObject({ unit: 'bit/s', mode: 'line', merge: 'none' })
    expect(f?.parts.map((p) => p.key)).toEqual(['input.svc_bitrate', 'output.svc_bitrate'])
  })
})
