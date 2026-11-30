import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { MetricsSeries, VdcmMetricsCatalogue } from '@/api/metrics'
import { EXPLORER_PANELS } from '@/test/explorerCatalogue'
import { entryFixture, type FakeMetricsOptions, type MetricsQuery } from '@/test/fakeMetricsApi'
import { createFakeBackend, vdcmFixture } from '@/test/fakeVdcmApi'
import { healthyHost } from '@/test/fakeHealthApi'
import { mockPlots, resetMockPlots } from '@/test/mockUplot'
import { renderApp } from '@/test/renderApp'
import { COMPACT_HEIGHT } from './CpuCharts'

vi.setConfig({ testTimeout: 20_000 })

afterEach(() => {
  vi.unstubAllGlobals()
  resetMockPlots()
})

/*
 * The CPU block of the device Overview and of the Health history: the load in percent of all cores, the cores in use
 * stacked by mode against the number of cores, and the latest figures with the load average read against the cores.
 * Figures marked SYNTHETIC are made up; the shape of the answers is that of GET /metrics/query (internal/metrics).
 */

const CPU_PANELS = EXPLORER_PANELS.filter((p) => p.id === 'host-cpu-load' || p.id === 'host-cpu-cores')
const KEYS: [string, string, string, string][] = [
  ['host.cpu_util', 'CPU load', '%', 'ratio'],
  ['host.cpu_busy', 'CPU cores in use', 'cores', 'rate'],
  ['host.cpu_active', 'CPU cores in use by mode', 'cores', 'rate'],
  ['host.cpu_cores', 'CPU cores', 'cores', 'gauge'],
  ['host.load1', 'Load average (1 min)', '', 'gauge'],
  ['host.load5', 'Load average (5 min)', '', 'gauge'],
  ['host.load15', 'Load average (15 min)', '', 'gauge'],
  ['host.load_cores', 'CPU cores (load reference)', '', 'gauge'],
]

const CORE_KEYS = ['host.cpu_cores', 'host.load_cores']

/** `coresKnown` false: the monitor has never stored the CPU count gauge for this device (data from before the gauge existed). */
function catalogue(available = true, coresKnown = true): VdcmMetricsCatalogue {
  return {
    vdcm: { vdcmId: 'a', vdcmName: 'Alpha' },
    partial: false,
    panels: CPU_PANELS,
    groups: [{ key: 'host', title: 'Host', metrics: KEYS.map(([key, title, unit, kind]) => entryFixture(key, { title, unit, kind, scope: 'vdcm', available: available && (coresKnown || !CORE_KEYS.includes(key)) })) }],
  }
}

/** The figures of a device: SYNTHETIC, a 72-core host at 37.4 % with a load that is not queueing. */
interface Figures {
  util: number
  busy: number
  cores: number
  load: [number, number, number]
  /** Samples from this time on are missing (the device went away). */
  gapFrom?: number
  /** The core count is stored from this time on only (the gauge was added by a later monitor); earlier samples do not exist. */
  coresFrom?: number
  /** The count gauge does not exist at all: the series are not there (older data). */
  noCores?: boolean
}
const HOST72: Figures = { util: 37.4, busy: 26.9, cores: 72, load: [48.9, 33.4, 15.2] }

function seriesFor(f: Figures): NonNullable<FakeMetricsOptions['series']> {
  return (q: MetricsQuery, fallback) => {
    const vdcm = { vdcmId: 'a', vdcmName: 'Alpha' }
    const times: number[] = []
    for (let t = q.from; t <= q.to - 30; t += q.step) times.push(t)
    const flat = (metric: string, value: number, labels: Record<string, string> = {}, unit = ''): MetricsSeries => ({
      metric,
      unit,
      kind: 'gauge',
      vdcm,
      labels,
      points: times.map((t) => [t, f.gapFrom !== undefined && t >= f.gapFrom ? null : value] as const),
    })
    return fallback().flatMap((s): MetricsSeries[] => {
      switch (s.metric) {
        case 'host.cpu_util': return [flat(s.metric, f.util, {}, '%')]
        case 'host.cpu_busy': return [flat(s.metric, f.busy, {}, 'cores')]
        case 'host.cpu_cores':
        case 'host.load_cores': {
          if (f.noCores) return []
          const line = flat(s.metric, f.cores)
          return [f.coresFrom === undefined ? line : { ...line, points: line.points.filter(([t]) => t >= (f.coresFrom ?? 0)) }]
        }
        case 'host.cpu_active':
          return [['user', 0.6], ['system', 0.25], ['iowait', 0.1], ['softirq', 0.05]].map(([m, share]) => flat(s.metric, f.busy * Number(share), { mode: String(m) }, 'cores'))
        case 'host.load1': return [flat(s.metric, f.load[0])]
        case 'host.load5': return [flat(s.metric, f.load[1])]
        case 'host.load15': return [flat(s.metric, f.load[2])]
        default: return [s]
      }
    })
  }
}

function mount(path = '/devices/a', options: { figures?: Figures; available?: boolean; coresKnown?: boolean; product?: 'vdcm' | 'meg'; hostMetrics?: 'up' | 'down'; enabled?: boolean } = {}) {
  const backend = createFakeBackend({
    vdcms: [
      vdcmFixture({
        id: 'a',
        name: 'Alpha',
        mgmtHost: '10.0.0.1',
        swVersion: '26.1.2-93',
        health: 'OK',
        ...(options.product !== undefined && { product: options.product }),
        ...(options.enabled !== undefined && { enabled: options.enabled }),
        reachability: { rest: 'up', serviceMetrics: 'up', hostMetrics: options.hostMetrics ?? 'up', since: '2026-11-05T20:00:00.000Z' },
      }),
    ],
    metrics: { groups: [{ key: 'host', title: 'Host' }], vdcms: { a: catalogue(options.available ?? true, options.coresKnown ?? true) }, series: seriesFor(options.figures ?? HOST72) },
    health: { vdcms: { a: healthyHost() } },
  })
  return { backend, ...renderApp(path, backend) }
}

const block = () => document.querySelector<HTMLElement>('[data-section="cpu"]') as HTMLElement
const figure = (name: string) => within(block()).getByTestId('cpu-headline').querySelector<HTMLElement>(`[data-figure="${name}"]`) as HTMLElement
const cpuQuery = (backend: ReturnType<typeof mount>['backend']) => backend.metrics.queries.find((q) => q.metrics.includes('host.cpu_util'))

describe('Device Overview: the CPU block', () => {
  it('sits on the Overview with the latest figures: load in percent, cores in use of the cores, the load average against the cores', async () => {
    mount()
    const heading = await screen.findByRole('heading', { level: 2, name: 'CPU' })
    expect(heading.closest('section')).toBe(block())
    await waitFor(() => { expect(figure('load')).toHaveTextContent('37.4 %') })
    expect(figure('cores')).toHaveTextContent('26.9 of 72')
    expect(figure('loadavg')).toHaveTextContent('48.9 · 33.4 · 15.2')
    expect(figure('loadavg')).toHaveTextContent('0.68 per core')
    expect(figure('loadavg')).not.toHaveTextContent('above the number of cores')
    expect(within(block()).queryByText(/above 80 %/)).not.toBeInTheDocument()
  })

  it('draws the two CPU charts compactly, in the units of the catalogue', async () => {
    mount()
    const load = await screen.findByRole('region', { name: 'CPU Load' })
    const cores = screen.getByRole('region', { name: 'CPU cores in use' })
    expect(block()).toContainElement(load)
    expect(block()).toContainElement(cores)
    await waitFor(() => { expect(mockPlots().filter((p) => !p.destroyed)).toHaveLength(2) })
    const [pct, stacked] = mockPlots().filter((p) => !p.destroyed)
    expect(pct?.opts.height).toBe(COMPACT_HEIGHT)
    expect(stacked?.opts.height).toBe(COMPACT_HEIGHT)
    // Percent of all cores on a fixed 0..100 axis, the red mark from 80 (drawn by the chart behind the data).
    expect(pct?.yRange(10, 40)).toEqual([0, 100])
    expect(within(load).getAllByText('%').length).toBeGreaterThan(0)
    expect(within(cores).getAllByText(/cores/).length).toBeGreaterThan(0)
    expect(stacked?.opts.axes?.[1]?.label).toBe('Cores')
  })

  it('stacks the cores in use by mode, with the total and the number of cores as lines of their own', async () => {
    mount()
    const cores = await screen.findByRole('region', { name: 'CPU cores in use' })
    await waitFor(() => { expect(within(cores).getByRole('table', { name: /CPU cores in use: summary/ })).toBeInTheDocument() })
    const table = within(cores).getByRole('table', { name: /CPU cores in use: summary/ })
    const labels = within(table).getAllByRole('row').slice(1).map((r) => r.querySelector('th, td')?.textContent)
    // The total, the reference and the bands from the top of the stack down (softirq, iowait, system, user).
    expect(labels).toEqual(['Total in use', 'Cores of the device', 'softirq', 'iowait', 'system', 'user'])
    expect(within(table).getByRole('row', { name: /^Cores of the device .*72 cores/ })).toBeInTheDocument()
    expect(within(table).getByRole('row', { name: /^Total in use .*26.9 cores/ })).toBeInTheDocument()
    const plot = mockPlots().filter((p) => !p.destroyed)[1]
    const last = (col: number) => plot?.data[col]?.filter((v) => v !== null).at(-1)
    const own = { softirq: 26.9 * 0.05, iowait: 26.9 * 0.1, system: 26.9 * 0.25, user: 26.9 * 0.6 }
    // Columns: 1 total, 2 cores, 3 softirq (top), 4 iowait, 5 system, 6 user (bottom).
    expect(last(1)).toBeCloseTo(26.9)
    expect(last(2)).toBe(72)
    expect(last(3)).toBeCloseTo(own.softirq + own.iowait + own.system + own.user) // the top of the stack is the total in use
    expect(last(6)).toBeCloseTo(own.user)
    const dash = plot?.opts.series[2]?.dash
    expect(dash).toEqual([6, 4]) // the core count is a dashed reference
  })

  it('asks once for the shared window of the page: one request for the charts and the figures', async () => {
    const { backend } = mount('/devices/a?from=2026-11-07T08:00:00Z&to=2026-11-07T09:00:00Z')
    await screen.findByRole('region', { name: 'CPU Load' })
    const q = cpuQuery(backend)
    expect(q?.subject).toEqual({ vdcmId: 'a' })
    expect(q?.from).toBe(Date.parse('2026-11-07T08:00:00Z') / 1000)
    expect(q?.to).toBe(Date.parse('2026-11-07T09:00:00Z') / 1000)
    expect(q?.metrics.slice().sort()).toEqual(
      ['host.cpu_active', 'host.cpu_busy', 'host.cpu_cores', 'host.cpu_util', 'host.load1', 'host.load15', 'host.load5', 'host.load_cores'].sort(),
    )
    expect(backend.metrics.queries.filter((x) => x.metrics.includes('host.cpu_util'))).toHaveLength(1)
  })

  it('says in words, not only in colour, when the load is above the number of cores and the CPU above 80 %', async () => {
    mount('/devices/a', { figures: { util: 91.2, busy: 65.7, cores: 72, load: [88.4, 70.1, 61] } })
    await screen.findByRole('region', { name: 'CPU Load' })
    await waitFor(() => { expect(figure('load')).toHaveTextContent('91.2 %') })
    expect(figure('load')).toHaveTextContent('above 80 %')
    expect(figure('loadavg')).toHaveTextContent('1.23 per core, above the number of cores')
  })

  it('reads another core count as it is: 8 cores, 88 cores', async () => {
    mount('/devices/a', { figures: { util: 12, busy: 0.96, cores: 8, load: [0.5, 0.4, 0.3] } })
    await screen.findByRole('region', { name: 'CPU cores in use' })
    await waitFor(() => { expect(figure('cores')).toHaveTextContent('0.96 of 8') })
    expect(figure('load')).toHaveTextContent('12 %')
  })

  it('keeps the gap when the device went away: the newest figure is the last one measured, the lines break', async () => {
    mount('/devices/a', { figures: { ...HOST72, gapFrom: Math.floor(Date.now() / 1000) - 600 } })
    await screen.findByRole('region', { name: 'CPU Load' })
    await waitFor(() => { expect(mockPlots().filter((p) => !p.destroyed)).toHaveLength(2) })
    const pct = mockPlots().filter((p) => !p.destroyed)[0]
    const column = pct?.data[1] ?? []
    expect(column.at(-1)).toBeNull() // no value is made up for the time the device was away
    expect(column.some((v) => v === 37.4)).toBe(true)
    expect(pct?.opts.series[1]?.spanGaps).toBe(false)
    // The headline is the newest value the window has: the one before the device went away, not a made-up zero.
    await waitFor(() => { expect(figure('load')).toHaveTextContent('37.4 %') })
  })

  it('says nothing about the number of cores until the monitor has stored it: no "of N", no per-core load, no reference line, never 1', async () => {
    // Right after an upgrade, or for data written before the CPU count gauge existed, the catalogue has no such series.
    const { backend } = mount('/devices/a', { coresKnown: false, figures: { ...HOST72, noCores: true } })
    await screen.findByRole('region', { name: 'CPU cores in use' })
    await waitFor(() => { expect(figure('cores')).toHaveTextContent('26.9') })
    expect(figure('cores')).not.toHaveTextContent(' of ')
    expect(figure('cores')).not.toHaveTextContent('of 1')
    expect(figure('loadavg')).toHaveTextContent('48.9 · 33.4 · 15.2')
    expect(figure('loadavg')).not.toHaveTextContent('per core')
    expect(figure('loadavg')).not.toHaveTextContent('above the number of cores')
    const cores = screen.getByRole('region', { name: 'CPU cores in use' })
    await waitFor(() => { expect(within(cores).getByRole('table', { name: /CPU cores in use: summary/ })).toBeInTheDocument() })
    expect(within(cores).queryByText('Cores of the device')).not.toBeInTheDocument()
    expect(mockPlots().filter((p) => !p.destroyed)[1]?.opts.series.some((x) => x.dash !== undefined)).toBe(false)
    // The load and the cores in use are drawn all the same, and the query does not even ask for the count.
    expect(cpuQuery(backend)?.metrics.some((k) => CORE_KEYS.includes(k))).toBe(false)
  })

  it('degrades for a window that begins before the count was stored: the reference line starts when the data does, with no value before', async () => {
    const from = Math.floor(Date.now() / 1000) - 1800
    mount('/devices/a', { figures: { ...HOST72, coresFrom: from } })
    await screen.findByRole('region', { name: 'CPU cores in use' })
    await waitFor(() => { expect(figure('cores')).toHaveTextContent('26.9 of 72') })
    await waitFor(() => { expect(mockPlots().filter((p) => !p.destroyed)).toHaveLength(2) })
    const stacked = mockPlots().filter((p) => !p.destroyed)[1]
    const reference = stacked?.data[2] ?? []
    expect(reference[0]).toBeNull() // older than the gauge: unknown, not 1 and not 0
    expect(reference.filter((v) => v !== null).every((v) => v === 72)).toBe(true)
    expect(reference.filter((v) => v !== null).at(-1)).toBe(72)
  })

  it('says so when the host metrics are not scraped: no frame of an empty chart, the usual empty note', async () => {
    mount('/devices/a', { available: false, hostMetrics: 'down' })
    const heading = await screen.findByRole('heading', { level: 2, name: 'CPU' })
    const section = heading.closest('section') as HTMLElement
    expect(await within(section).findByText('No CPU history yet')).toBeInTheDocument()
    expect(section).toHaveTextContent('host metrics (:9103) of this device are not being read')
    expect(screen.queryByRole('region', { name: 'CPU Load' })).not.toBeInTheDocument()
    expect(mockPlots().filter((p) => !p.destroyed)).toHaveLength(0)
    expect(within(section).queryByTestId('cpu-headline')).not.toBeInTheDocument()
  })

  it('has the same empty note for a MEG that exports no CPU series, with the scrape up', async () => {
    mount('/devices/a', { available: false, product: 'meg' })
    const section = (await screen.findByRole('heading', { level: 2, name: 'CPU' })).closest('section') as HTMLElement
    expect(await within(section).findByText('No CPU history yet')).toBeInTheDocument()
    expect(section).toHaveTextContent('after the first scrape of its host metrics')
  })

  it('shows the history it has and says that the charts end at the last scrape when the host metrics are down', async () => {
    mount('/devices/a', { hostMetrics: 'down' })
    await screen.findByRole('region', { name: 'CPU Load' })
    expect(within(block()).getByTestId('cpu-unreachable')).toHaveTextContent('charts end at the last scrape')
  })

  it('treats a device whose monitoring is switched off as one whose host metrics are not read', async () => {
    mount('/devices/a', { enabled: false })
    await screen.findByRole('region', { name: 'CPU Load' })
    expect(within(block()).getByTestId('cpu-unreachable')).toBeInTheDocument()
  })

  it('offers a link to the CPU section of the Metrics tab', async () => {
    const { router } = mount()
    await screen.findByRole('region', { name: 'CPU Load' })
    await userEvent.click(within(block()).getByRole('button', { name: 'Open CPU and load in Metrics' }))
    expect(await screen.findByRole('tab', { name: 'Metrics', selected: true })).toBeInTheDocument()
    expect(router.state.location.search).toMatchObject({ tab: 'metrics', sec: 'host-cpu' })
  })

  it('reaches the legend by keyboard: every line is a button in the tab order with its name', async () => {
    mount()
    const cores = await screen.findByRole('region', { name: 'CPU cores in use' })
    const buttons = await within(cores).findAllByRole('button', { name: /^(Total in use|Cores of the device|user|system|iowait|softirq)$/ })
    expect(buttons.map((b) => b.getAttribute('aria-pressed'))).toEqual(['true', 'true', 'true', 'true', 'true', 'true'])
    await userEvent.tab()
    buttons[0]?.focus()
    expect(buttons[0]).toHaveFocus()
    await userEvent.keyboard('{Enter}')
    expect(buttons[0]).toHaveAttribute('aria-pressed', 'false')
  })
})

describe('Health tab: the CPU tile and the history', () => {
  it('reads the tile as cores in use of the cores of the device, and draws the two CPU charts in the history', async () => {
    mount('/devices/a?tab=health')
    const tile = await waitFor(() => {
      const el = document.querySelector<HTMLElement>('[data-tile="CPU"]')
      if (!el) throw new Error('no tile')
      return el
    })
    expect(tile).toHaveTextContent('61 %')
    expect(tile).toHaveTextContent('54 of 88 cores in use')
    expect(await screen.findByRole('region', { name: 'CPU Load' })).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'CPU cores in use' })).toBeInTheDocument()
    // The history has its own range selector; the block has no heading of its own there and no second set of figures.
    expect(document.querySelector('[data-section="cpu"]')).toBeNull()
  })
})
