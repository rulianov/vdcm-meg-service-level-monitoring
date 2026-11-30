import type { TimelineInterval } from '@/api/alarmTimeline'
import type { MetricsSeries } from '@/api/metrics'
import { intervalFixture } from '@/test/fakeAlarmTimelineApi'
import { entryFixture, type MetricsQuery } from '@/test/fakeMetricsApi'
import { overviewCatalogue, overviewPath, overviewSeries } from '@/test/overviewFixtures'
import {
  BADNESS,
  CELL_KINDS,
  LINK_LOSS_BAD_PPS,
  LINK_RTT_BAD_MS,
  STALE_MIN_S,
  buildStrip,
  cellLabel,
  resolveTarget,
  type StripRow,
} from './chainStrip'
import { OVERVIEW_FAMILIES, buildLines, describeChain, overviewKeys, styleLines } from './overview'

const catalogue = overviewCatalogue()
const chain = describeChain(catalogue.hops, overviewPath())
const WINDOW = { from: 0, to: 600 }
const query: MetricsQuery = { subject: { serviceId: 's1' }, metrics: overviewKeys(), from: WINDOW.from, to: WINDOW.to, step: 60 }

/** The strip of the fixture service, with `patch` replacing what a (metric, block) pair answers. */
function strip(patch: (metric: string, id: string) => MetricsSeries['points'] | undefined = () => undefined, intervals: TimelineInterval[] | 'unknown' = [], extra: MetricsSeries[] = [], windowTo = WINDOW.to): StripRow[] {
  const series = [...overviewSeries(query, catalogue, patch), ...extra]
  const lineSets = new Map(OVERVIEW_FAMILIES.map((f) => [f.id, styleLines(buildLines(f, series, chain), chain.hops.length)]))
  return buildStrip({ chain, lineSets, step: 60, windowTo, intervals: intervals === 'unknown' ? undefined : intervals })
}
const flat = (v: number): MetricsSeries['points'] => Array.from({ length: 10 }, (_, i) => [i * 60, v] as const)
const row = (rows: StripRow[], id: string) => {
  const r = rows.find((x) => x.entityId === id)
  if (!r) throw new Error(`no row for ${id}`)
  return r
}
const open = (entityId: string, severity = 'major', name = 'CC Error') => intervalFixture({ start: 100, end: null, entityId, severity, name })

describe('the badness table', () => {
  it('flags a bit rate of zero or a missing sample only on a leg that carries the service', () => {
    expect(BADNESS.bitrate({ carrying: true, latest: 8e6, stale: false })).toBeUndefined()
    expect(BADNESS.bitrate({ carrying: true, latest: 0, stale: false })).toMatch(/no bit rate/)
    expect(BADNESS.bitrate({ carrying: true, latest: 8e6, stale: true })).toMatch(/no recent sample/)
    // A standby leg that idles is normal.
    expect(BADNESS.bitrate({ carrying: false, latest: 0, stale: false })).toBeUndefined()
    expect(BADNESS.bitrate({ carrying: false, latest: 0, stale: true })).toBeUndefined()
  })

  it('flags any CC error and any packet still missing after FEC', () => {
    expect(BADNESS.cc({ total: 0 })).toBeUndefined()
    expect(BADNESS.cc({ total: 1 })).toBe('1 CC error in range')
    expect(BADNESS.cc({ total: 3 })).toBe('3 CC errors in range')
    expect(BADNESS.fec({ missing: 0 })).toBeUndefined()
    expect(BADNESS.fec({ missing: 0.4 })).toMatch(/missing after FEC/)
  })

  it('flags a link by its round-trip time and by its loss, at the named thresholds, and says which', () => {
    expect(BADNESS.link({ rttMs: LINK_RTT_BAD_MS, lossPps: 0 })).toBeUndefined() // the threshold itself is still fine
    expect(BADNESS.link({ rttMs: LINK_RTT_BAD_MS + 1, lossPps: 0 })).toMatch(/round-trip time over 250 ms/)
    expect(BADNESS.link({ rttMs: 40, lossPps: LINK_LOSS_BAD_PPS - 0.1 })).toBeUndefined()
    expect(BADNESS.link({ rttMs: 40, lossPps: LINK_LOSS_BAD_PPS })).toMatch(/loss/)
    expect(BADNESS.link({ rttMs: 900, lossPps: 5 })).toMatch(/round-trip time.*loss/)
    expect(BADNESS.link({ rttMs: null, lossPps: null })).toBeUndefined()
  })

  it('flags any open alarm', () => {
    expect(BADNESS.status({ open: [] })).toBeUndefined()
    expect(BADNESS.status({ open: [{ severity: 'major', name: 'x' }] })).toBe('1 open alarm')
    expect(BADNESS.status({ open: [{ severity: 'major', name: 'x' }, { severity: 'minor', name: 'y' }] })).toBe('2 open alarms')
  })
})

describe('buildStrip: rows', () => {
  it('has a row for each block that has something to show, in path order, and none for a block with nothing', () => {
    const rows = strip()
    // Transcode p2 has no number and no alarm; the packager k4 neither.
    expect(rows.map((r) => r.entityId)).toEqual(['i1', 'o1', 'i2', 'o2', 'o3'])
    expect(rows.map((r) => r.hop.order)).toEqual([0, 0, 1, 1, 1])
    expect(row(rows, 'i2')).toMatchObject({ vdcmName: 'xCoder-03', kindLabel: 'Input', label: 'UDP 233.31.1.11:50000', carrying: true })
  })

  it('gives a row the look of its line on the overview: the hop colour, solid when it carries, dashed and thinner on standby', () => {
    const rows = strip()
    expect(row(rows, 'o2').colour).toBe('var(--hop-2)')
    expect(row(rows, 'o2').style.dash).toBeUndefined()
    expect(row(rows, 'o3').colour).toBe('var(--hop-2)')
    expect(row(rows, 'o3').style.dash).toEqual([6, 4])
    expect(row(rows, 'o3').style.width ?? 9).toBeLessThan(row(rows, 'o2').style.width ?? 0)
    expect(row(rows, 'i1').colour).toBe('var(--hop-1)')
  })

  it('adds a row for a block that has only an open alarm (a processing block has no number)', () => {
    const rows = strip(undefined, [open('p2', 'critical', 'Encoder stalled')])
    expect(rows.map((r) => r.entityId)).toEqual(['i1', 'o1', 'i2', 'p2', 'o2', 'o3'])
    expect(Object.keys(row(rows, 'p2').cells)).toEqual(['status'])
    expect(row(rows, 'p2').cells.status).toMatchObject({ bad: true, severity: 'critical', text: 'Critical', extra: 'Encoder stalled' })
  })

  it('leaves a cell out where the block has no such number: blank, not zero', () => {
    const rows = strip()
    expect(Object.keys(row(rows, 'o1').cells).sort()).toEqual(['bitrate', 'status'])
    expect(Object.keys(row(rows, 'i1').cells).sort()).toEqual(['bitrate', 'cc', 'link', 'status'])
    expect(Object.keys(row(rows, 'i2').cells).sort()).toEqual(['bitrate', 'cc', 'fec', 'status'])
    expect(CELL_KINDS).toEqual(['bitrate', 'cc', 'fec', 'link', 'status'])
  })

  it('makes no status cell until the alarms are known', () => {
    const rows = strip(undefined, 'unknown')
    expect(rows.every((r) => r.cells.status === undefined)).toBe(true)
    expect(rows.length).toBeGreaterThan(0)
  })
})

describe('buildStrip: cells', () => {
  it('shows the latest TS bit rate with its series for the sparkline', () => {
    const cell = row(strip(), 'i1').cells.bitrate
    expect(cell).toMatchObject({ text: '8 Mb/s', bad: false, reason: '' })
    expect(cell?.spark?.length).toBeGreaterThan(5)
  })

  it('tints a leg that carries the service when its bit rate is zero, but not a standby leg at zero', () => {
    const zero = (metric: string) => (metric.endsWith('ts_bitrate') ? flat(0) : undefined)
    const rows = strip(zero)
    expect(row(rows, 'o2').cells.bitrate).toMatchObject({ bad: true, text: '0 b/s' })
    expect(row(rows, 'o2').cells.bitrate?.reason).toMatch(/no bit rate/)
    expect(row(rows, 'o3').cells.bitrate).toMatchObject({ bad: false, text: '0 b/s' }) // standby idles
  })

  it('tints a carrying leg whose newest sample is old', () => {
    const rows = strip(undefined, [], [], WINDOW.to + STALE_MIN_S + 600)
    expect(row(rows, 'i1').cells.bitrate).toMatchObject({ bad: true, reason: 'no recent sample' })
    expect(row(rows, 'o3').cells.bitrate?.bad).toBe(false)
  })

  it('counts the CC errors of the range over all PIDs and names the PID with most', () => {
    const cell = row(strip(), 'i1').cells.cc
    expect(cell).toMatchObject({ text: '6', bad: true, reason: '6 CC errors in range', extra: 'PID 481 and 1 more' })
    expect(cell?.summary).toBe('CC errors 6 CC errors in range, most at PID 481 and 1 more')
  })

  it('shows 0 CC errors, untinted, when the counter did not move', () => {
    const rows = strip((metric) => (metric === 'input.cc_errors' ? flat(0) : undefined))
    expect(row(rows, 'i1').cells.cc).toMatchObject({ text: '0', bad: false, reason: '' })
    expect(row(rows, 'i1').cells.cc?.extra).toBeUndefined()
  })

  it('estimates the packets missing after FEC from the rate and the step, and leaves the block alone when it has no FEC', () => {
    const cell = row(strip(), 'i2').cells.fec
    // 1 packet/s over ten 60 s steps (the fixture has points at 0..540, step 60).
    expect(cell).toMatchObject({ bad: true, text: '≈ 600' })
    expect(row(strip((metric) => (metric === 'fec.missing_post' ? flat(0) : undefined)), 'i2').cells.fec).toMatchObject({ bad: false, text: '0' })
    expect(row(strip(), 'i1').cells.fec).toBeUndefined()
  })

  it('shows the round-trip time of a link and its loss, tinted by the thresholds', () => {
    const ok = row(strip(), 'i1').cells.link
    expect(ok).toMatchObject({ title: 'SRT link', text: 'RTT 42 ms', bad: false })
    const slow = row(strip((metric) => (metric === 'srt.rtt' ? flat(400) : undefined)), 'i1').cells.link
    expect(slow).toMatchObject({ bad: true, text: 'RTT 400 ms' })
    expect(slow?.reason).toMatch(/round-trip time over 250 ms/)
    const withLoss = { ...catalogue, hops: catalogue.hops.map((h, i) => (i === 0 ? { ...h, metrics: [...h.metrics, entryFixture('srt.lost', { title: 'Lost', unit: 'packets/s', kind: 'rate' })] } : h)) }
    const chain2 = describeChain(withLoss.hops, overviewPath())
    const series = overviewSeries(query, withLoss, (metric) => (metric === 'srt.lost' ? flat(3) : undefined))
    const lineSets = new Map(OVERVIEW_FAMILIES.map((f) => [f.id, styleLines(buildLines(f, series, chain2), chain2.hops.length)]))
    const cell = buildStrip({ chain: chain2, lineSets, step: 60, windowTo: WINDOW.to, intervals: [] }).find((r) => r.entityId === 'i1')?.cells.link
    expect(cell).toMatchObject({ bad: true, text: 'RTT 42 ms', extra: 'loss 3 packets/s' })
    expect(cell?.reason).toMatch(/loss of 1 packet\/s or more/)
  })

  it('names the worst open alarm of the block by severity, and counts the others; a cleared alarm is not a status', () => {
    const rows = strip(undefined, [
      open('i2', 'minor', 'PCR jitter'),
      open('i2', 'critical', 'Signal lost'),
      intervalFixture({ start: 10, end: 50, entityId: 'i2', severity: 'critical', name: 'Old one' }),
      open('o1', 'warning', 'x'),
    ])
    expect(row(rows, 'i2').cells.status).toMatchObject({ bad: true, severity: 'critical', text: 'Critical', extra: 'Signal lost and 1 more', reason: '2 open alarms' })
    expect(row(rows, 'o1').cells.status).toMatchObject({ bad: true, severity: 'warning', text: 'Warning' })
    expect(row(rows, 'i1').cells.status).toMatchObject({ bad: false, text: 'OK' })
  })

  it('does not mark a standby leg for an idle bit rate but does for an open alarm on it', () => {
    const rows = strip((metric) => (metric.endsWith('ts_bitrate') ? flat(0) : undefined), [open('o3', 'major', 'Output down')])
    expect(row(rows, 'o3').cells.bitrate?.bad).toBe(false)
    expect(row(rows, 'o3').cells.status).toMatchObject({ bad: true, severity: 'major' })
  })
})

describe('where a click goes', () => {
  const drawn = (family: string, id: string) => family === 'ts-bitrate' && id !== 'o3'
  it('leads to the overview chart of the metric when it draws the block, else to the block section', () => {
    expect(resolveTarget('bitrate', 'i1', drawn)).toEqual({ kind: 'chart', family: 'ts-bitrate' })
    expect(resolveTarget('bitrate', 'o3', drawn)).toEqual({ kind: 'section' }) // standby line not drawn
    expect(resolveTarget('cc', 'i1', drawn)).toEqual({ kind: 'section' }) // no chart for it
    expect(resolveTarget('status', 'i1', () => true)).toEqual({ kind: 'section' }) // alarms are not on a metric chart
  })

  it('says in the label what the block is, the value, and what a click does', () => {
    const r = row(strip(), 'i2')
    const cc = r.cells.cc
    if (!cc) throw new Error('no cell')
    expect(cellLabel(r, cc, { kind: 'chart', family: 'cc-errors' })).toBe('xCoder-03 input UDP 233.31.1.11:50000, CC errors 6 CC errors in range, most at PID 481 and 1 more (6 CC errors in range), click to show on chart')
    expect(cellLabel({ ...r, carrying: false }, cc, { kind: 'section' })).toContain('(standby), CC errors')
    expect(cellLabel(r, cc, { kind: 'section' })).toMatch(/click to open the block section$/)
  })
})
