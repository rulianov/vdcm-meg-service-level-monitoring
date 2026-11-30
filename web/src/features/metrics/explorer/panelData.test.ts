import type { MetricsQuery } from '@/test/fakeMetricsApi'
import { explorerSeries, explorerServiceCatalogue } from '@/test/explorerFixtures'
import { buildServiceSections, vdcmSlotsOf, type ExplorerSection } from './model'
import type { MetricsSeries } from '@/api/metrics'
import { EXPLORER_PANELS } from '@/test/explorerCatalogue'
import { arrangeLines, barKindFor, CPU_MODE_ORDER, deriveSection, descriptorProps, mergeShare, NO_FILTERS, panelLines, REFERENCE_STYLE, statesFor } from './panelData'

const sections = buildServiceSections(explorerServiceCatalogue())
const slots = vdcmSlotsOf(sections)
const section = (id: string): ExplorerSection => {
  const s = sections.find((x) => x.id === id)
  if (!s) throw new Error(`no section ${id}`)
  return s
}
const query = (s: ExplorerSection): MetricsQuery => ({ subject: { serviceId: 's1' }, metrics: s.keys, from: 1_000_000, to: 1_000_000 + 3600, step: 60 })
const seriesOf = (s: ExplorerSection) => explorerSeries(query(s)).filter((x) => x.entity && s.blockIds.has(x.entity.entityId))
const derive = (id: string, filters = NO_FILTERS) => deriveSection(section(id), seriesOf(section(id)), filters, { vdcmSlots: slots, step: 60 })
const unit = (d: ReturnType<typeof derive>, panel: string) => {
  const u = d.units.find((x) => x.main.panel.id === panel)
  if (!u) throw new Error(`no panel ${panel}`)
  return u
}

describe('deriveSection', () => {
  it('builds a roster row for every connection of the section: four callers on the SRT input section', () => {
    const d = derive('srt-in')
    expect(d.rows.map((r) => `${r.device} ${r.peer}`)).toEqual([
      'MUX-01 caller 192.0.2.7:40100',
      'xCoder-03 caller 192.0.2.16:34001',
      'xCoder-03 caller 192.0.2.17:34002',
      'xCoder-04 caller 192.0.2.6:40000',
    ])
    expect(d.devices).toBe(3)
    expect(d.blocks).toBe(4)
  })

  it('names the lines of a connection alike in every chart of the section and draws them in the colour of its roster row', () => {
    const d = derive('srt-in')
    for (const row of d.rows) {
      expect(d.colours.get(row.key)).toBe(row.colour)
      for (const u of d.units) {
        for (const line of [...u.main.series, ...u.shares.flatMap((x) => x.series)]) {
          if (line.connection?.key === row.key) expect(line.colour).toBe(row.colour)
        }
      }
    }
    // Colours differ between connections.
    expect(new Set(d.rows.map((r) => r.colour)).size).toBe(4)
    const rtt = unit(d, 'srt-in-rtt').main.series.map((l) => l.label)
    expect(rtt).toContain('xCoder-03 › SRT :25005 · caller 192.0.2.16:34001')
  })

  it('keeps the colours when the section is filtered to one connection, and draws only its lines', () => {
    const all = derive('srt-in')
    const row = all.rows[1]
    if (!row) throw new Error('no row')
    const one = derive('srt-in', { connection: row.key, devices: new Set() })
    expect(one.rows).toHaveLength(4) // the roster keeps every row
    const lines = unit(one, 'srt-in-rtt').main.series
    expect(lines).toHaveLength(1)
    expect(lines[0]?.colour).toBe(row.colour)
    expect(lines[0]?.connection?.key).toBe(row.key)
    expect(one.colours.get(row.key)).toBe(all.colours.get(row.key))
    // The donuts and the events chart are narrowed too.
    expect(unit(one, 'srt-in-errors').main.series.every((l) => l.connection?.key === row.key)).toBe(true)
  })

  it('narrows to the devices chosen in the toolbar', () => {
    const d = derive('srt-in', { connection: null, devices: new Set(['v4']) })
    expect(d.rows.map((r) => r.device)).toEqual(['xCoder-04'])
    expect(d.devices).toBe(1)
  })

  it('gives every chart a context with the protocol, the direction and the device when there is one', () => {
    const d = derive('srt-in')
    const many = unit(d, 'srt-in-rtt').main.context
    expect(many).toMatchObject({ protocol: 'srt', direction: 'in', connections: 4, devices: 3 })
    const one = derive('srt-in', { connection: d.rows[1]?.key ?? null, devices: new Set() })
    expect(unit(one, 'srt-in-rtt').main.context).toMatchObject({ protocol: 'srt', direction: 'in', device: 'xCoder-03', peer: 'caller 192.0.2.16:34001' })
    expect(unit(one, 'srt-in-rtt').main.context.deviceColour).toBeDefined()
    // Output sections say OUT; the TS section (no connections) says what device and block when it is one.
    expect(unit(derive('srt-out'), 'srt-out-rtt').main.context.direction).toBe('out')
    expect(unit(derive('ts-cc'), 'ts-cc-bitrate').main.context).toMatchObject({ protocol: 'ts', direction: 'in' })
  })

  it('shows lost, belated and retransmitted as events, with the parts named in the lines, and the donuts beside them', () => {
    const d = derive('srt-in')
    const errors = unit(d, 'srt-in-errors')
    expect(errors.main.view).toBe('events')
    expect(errors.main.series.some((l) => l.label.startsWith('Lost · '))).toBe(true)
    expect(errors.main.series.some((l) => l.label.startsWith('Belated · '))).toBe(true)
    expect(errors.shares.map((s) => s.panel.id)).toEqual(['srt-in-lost-ts', 'srt-in-belated-ts'])
    // One slice per connection; the story of the fixture: lost on the first xCoder-03 caller only (76 in the range, with the 3 bursts).
    const lost = errors.shares[0]
    expect(lost?.series).toHaveLength(4)
    expect(errors.main.events).toBeGreaterThan(0)
    expect(d.eventsTotal).toBeGreaterThan(0)
  })

  it('uses the view the server asks for: a state bar for connected, a bar for the up time, a floor for rates', () => {
    const d = derive('srt-out')
    expect(unit(d, 'srt-out-connected-now').main.view).toBe('state')
    expect(unit(d, 'srt-out-connected-now').main.states?.['1']?.label).toBe('Up')
    expect(unit(d, 'srt-out-uptime').main.view).toBe('bar')
    expect(unit(d, 'srt-out-uptime').main.barKind).toBe('duration')
    expect(unit(d, 'srt-out-loss-rate').main.yMin).toBe(0)
    // The Zixi receiver numbers its sources from 1: 1 Main, 2 BU (Grafana "Main / BU").
    expect(statesFor({ parts: ['zixi.source_selection'] } as never)['1']?.label).toBe('Main')
    expect(statesFor({ parts: ['zixi.source_selection'] } as never)['2']?.label).toBe('Backup')
    // 0 and 1 are not Down and Up on these cards.
    expect(statesFor({ parts: ['packager.alarmed'] } as never)['0']).toEqual({ label: 'Clear', tone: 'ok' })
    expect(statesFor({ parts: ['packager.alarmed'] } as never)['1']?.tone).toBe('alarm')
    expect(statesFor({ parts: ['host.time_sync'] } as never)['1']?.label).toBe('Synchronised')
    expect(statesFor({ parts: ['app.heartbeat'] } as never)['1']?.label).toBe('Running')
    expect(statesFor({ parts: ['scramble.emmg_status'] } as never)['0']?.label).toBe('Waiting for connect')
    expect(statesFor({ parts: ['scramble.ecmg_status'] } as never)['3']?.label).toBe('Channel open')
    expect(statesFor({ parts: ['rtmp.up'] } as never)['0']?.label).toBe('Down')
    expect(barKindFor({ unit: '', parts: [] } as never)).toBe('state')
  })

  it('sums a counter by block for the "X / TS" donut and by block and PID for the "per PID" one', () => {
    const d = derive('ts-cc')
    const bySrc = unit(d, 'ts-cc-errors').shares.find((s) => s.panel.id === 'ts-cc-errors-src')
    const byPid = unit(d, 'ts-cc-errors').shares.find((s) => s.panel.id === 'ts-cc-errors-pid')
    expect(bySrc?.series).toHaveLength(5) // five sources
    expect(byPid?.series).toHaveLength(10) // two PIDs each
    const total = (lines: { points: readonly (readonly [number, number | null])[] }[] | undefined) => (lines ?? []).reduce((n, l) => n + l.points.reduce((m, [, v]) => m + (v ?? 0), 0), 0)
    expect(total(bySrc?.series)).toBe(total(byPid?.series))
    expect(total(bySrc?.series)).toBe(unit(d, 'ts-cc-errors').main.events)
  })

  it('has no events total for a section without an events chart, and none before the data is in', () => {
    expect(derive('ts-out').eventsTotal).not.toBeNull() // output.dropped_packets
    const d = deriveSection(section('srt-in'), undefined, NO_FILTERS, { vdcmSlots: slots, step: 60 })
    expect(d.rows).toEqual([])
    expect(d.eventsTotal).toBeNull()
    expect(d.units.length).toBeGreaterThan(0) // the charts show their loading state
  })
})

describe('mergeShare', () => {
  const base = { metric: 'm', unit: 'u', kind: 'events', entity: { entityId: 'e', vdcmId: 'v', vdcmName: 'V', kind: 'source', label: 'L' } }
  it('adds the points of the series that share the slice key', () => {
    const merged = mergeShare(
      [
        { ...base, labels: { pid: '1' }, points: [[10, 1], [20, 2]] },
        { ...base, labels: { pid: '2' }, points: [[10, 3], [20, null]] },
      ],
      ['entity'],
    )
    expect(merged).toHaveLength(1)
    expect(merged[0]?.points).toEqual([[10, 4], [20, 2]])
    expect(mergeShare([{ ...base, labels: { pid: '1' }, points: [[10, 1]] }, { ...base, labels: { pid: '2' }, points: [[10, 3]] }], ['entity', 'pid'])).toHaveLength(2)
  })
})

describe('descriptor fields the chart understands', () => {
  const entity = { entityId: 'p1', vdcmId: 'v3', vdcmName: 'xCoder-03', kind: 'processing_service', label: 'Transcode' }
  const mk = (metric: string, v: number) => ({ metric, unit: 'x', kind: 'gauge', entity, labels: {}, points: [[10, v], [20, v]] as [number, number][] })
  const codec: ExplorerSection = {
    id: 'processing',
    title: 'Codec Statistics',
    catalogueTitle: 'Codec Statistics',
    protocol: 'processing',
    direction: 'both',
    order: 1,
    scope: 'entity',
    blocks: [entity],
    blockIds: new Set(['p1']),
    keys: ['processing.throttle', 'processing.lt_delay'],
    entries: new Map(),
    connectionType: false,
    relevant: true,
    side: 'other',
    specific: false,
    panels: [
      {
        id: 'limiter',
        section: 'processing',
        title: 'Encoding Load Limiter Non-normalized',
        parts: ['processing.throttle', 'processing.lt_delay'],
        view: 'line',
        unit: '%',
        min: 0,
        max: 100,
        thresholds: [{ value: 80, colour: 'amber' }],
        description: 'How much the encoder limits itself.',
        axisLabel: 'Load',
        draw: 'points',
        overlays: [{ part: 'processing.lt_delay', draw: 'line', axis: 'right', axisLabel: 'Delay', unit: 's' }],
        tier: 'key',
        order: 1,
      },
    ],
  }

  it('hands max, thresholds, help text, axis titles, overlays and dot drawing to the chart, and names the parts like Grafana', () => {
    const d = deriveSection(codec, [mk('processing.throttle', 50), mk('processing.lt_delay', 0.2)], NO_FILTERS, { vdcmSlots: slots, step: 60 })
    const m = d.units[0]?.main
    expect(m).toMatchObject({ yMin: 0, yMax: 100, thresholds: [{ value: 80, colour: 'amber' }], description: 'How much the encoder limits itself.', axisLabel: 'Load', draw: 'points' })
    expect(m?.overlays).toEqual([{ metric: 'processing.lt_delay', draw: 'line', unit: 's', axisLabel: 'Delay' }])
    expect(m?.series.map((l) => l.label).sort()).toEqual(['EncLimiter', 'ltdelay'])
    // The overlay lines are found by the metric the chart's series carry.
    expect(m?.series.some((l) => l.metric === 'processing.lt_delay')).toBe(true)
  })

  it('leaves the fields out for a panel that does not have them', () => {
    const d = derive('srt-in')
    expect(unit(d, 'srt-in-rtt').main.yMax).toBeUndefined()
    expect(unit(d, 'srt-in-rtt').main.overlays).toBeUndefined()
    expect(unit(d, 'srt-in-rtt').main.draw).toBeUndefined()
  })
})

describe('the CPU panels of a device', () => {
  const panel = (id: string) => {
    const p = EXPLORER_PANELS.find((x) => x.id === id)
    if (!p) throw new Error(`no panel ${id}`)
    return p
  }
  const vdcm = { vdcmId: 'a', vdcmName: 'Alpha' }
  const pts = (v: number): [number, number][] => [[0, v], [60, v]]
  const metric = (key: string, v: number, labels: Record<string, string> = {}): MetricsSeries => ({ metric: key, unit: 'cores', kind: 'rate', vdcm, labels, points: pts(v) })
  const cores = [
    metric('host.cpu_cores', 72),
    metric('host.cpu_busy', 26.4),
    ...['softirq', 'user', 'iowait', 'system', 'steal', 'irq', 'nice'].map((m, i) => metric('host.cpu_active', i + 1, { mode: m })),
  ]
  const titles = (k: string) => ({ 'host.cpu_cores': 'CPU cores', 'host.cpu_busy': 'CPU cores in use', 'host.cpu_active': 'CPU cores in use by mode' })[k]

  it('lists the total and the reference first and the bands from the top of the stack down, in the order of the modes', () => {
    const lines = panelLines(panel('host-cpu-cores'), cores, titles, 'Host')
    expect(lines.map((l) => l.label)).toEqual(['Total in use', 'Cores of the device', 'steal', 'softirq', 'irq', 'iowait', 'nice', 'system', 'user'])
    // Bottom to top the modes are user, system, nice, iowait, irq, softirq, steal: the chart stacks the first line on top.
    const bands = lines.slice(2).map((l) => l.labels?.mode)
    expect(bands).toEqual([...CPU_MODE_ORDER].reverse())
  })

  it('gives each mode the colour of its place, the total a neutral strong line and the core count a thin dashed neutral one', () => {
    const lines = panelLines(panel('host-cpu-cores'), cores, titles, 'Host')
    const byLabel = Object.fromEntries(lines.map((l) => [l.label, l]))
    expect(byLabel.user?.colour).toBe('var(--series-1)')
    expect(byLabel.system?.colour).toBe('var(--series-2)')
    expect(byLabel.steal?.colour).toBe('var(--series-7)')
    expect(byLabel['Total in use']?.colour).toBe('var(--text-primary)')
    expect(byLabel['Cores of the device']?.colour).toBe(REFERENCE_STYLE.colour)
    expect(byLabel['Cores of the device']?.style).toEqual({ dash: [6, 4], width: 1.5 })
    expect(byLabel.user?.style?.dash).toBeUndefined() // a band is never dashed, whatever its index
  })

  it('keeps the colour of a mode when another is missing', () => {
    const some = cores.filter((s) => s.labels.mode !== 'system' && s.labels.mode !== 'nice')
    const lines = panelLines(panel('host-cpu-cores'), some, titles, 'Host')
    expect(lines.find((l) => l.labels?.mode === 'iowait')?.colour).toBe('var(--series-4)')
  })

  it('draws the load average against the core count as a reference, named by what it is', () => {
    const load = [metric('host.load1', 48), metric('host.load5', 33), metric('host.load15', 15), metric('host.load_cores', 72)]
    const lines = panelLines(panel('host-load'), load, (k) => ({ 'host.load1': 'Load average (1 min)', 'host.load5': 'Load average (5 min)', 'host.load15': 'Load average (15 min)', 'host.load_cores': 'CPU cores (load reference)' })[k], 'Host')
    expect(lines.map((l) => l.label)).toEqual(['Load average (1 min)', 'Load average (5 min)', 'Load average (15 min)', 'CPU cores'])
    const ref = lines.find((l) => l.label === 'CPU cores')
    expect(ref?.style?.dash).toEqual([6, 4])
    expect(lines.at(-1)?.label).toBe('CPU cores') // the references follow the data lines
    expect(lines.filter((l) => l.style?.dash).length).toBe(1)
  })

  it('names the percentage line after the panel and leaves the arrangement alone for a plain panel', () => {
    const lines = panelLines(panel('host-cpu-load'), [metric('host.cpu_util', 37)], () => 'CPU load', 'Host')
    expect(lines.map((l) => l.label)).toEqual(['CPU Load'])
    expect(lines[0]?.style).toBeUndefined()
    expect(arrangeLines(lines, { stack: undefined, reference: undefined })).toBe(lines)
  })

  it('passes the descriptor to the chart: 0 to 100 %, the red mark from 80, the stack, no overlay', () => {
    expect(descriptorProps(panel('host-cpu-load'))).toMatchObject({ yMin: 0, yMax: 100, thresholds: [{ value: 80, colour: 'red' }] })
    expect(descriptorProps(panel('host-cpu-cores'))).toMatchObject({ yMin: 0, stack: ['host.cpu_active'], axisLabel: 'Cores' })
    expect(descriptorProps(panel('host-cpu-cores')).overlays).toBeUndefined()
    expect(descriptorProps(panel('host-load')).stack).toBeUndefined()
  })
})
