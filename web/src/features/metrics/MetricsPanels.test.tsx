import '@/test/xyflow'
import { act, cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { MetricsSeries, ServiceMetricsCatalogue, VdcmMetricsCatalogue } from '@/api/metrics'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { entryFixture, hopFixture, type FakeMetricsOptions } from '@/test/fakeMetricsApi'
import { intervalFixture } from '@/test/fakeAlarmTimelineApi'
import { OVERVIEW_SERVICE, crowdedOverview, overviewCatalogue, overviewMetricsOptions, overviewPath } from '@/test/overviewFixtures'
import { mockPlots, resetMockPlots, lastPlot } from '@/test/mockUplot'
import { labFleet } from '@/test/readFixtures'
import { preferPathView } from '@/test/pathView'
import { renderApp } from '@/test/renderApp'
import { setWindow } from '@/test/setWindow'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
  resetMockPlots()
})

const GROUPS = [
  { key: 'input', title: 'Input' },
  { key: 'fec', title: 'FEC' },
  { key: 'srt', title: 'SRT' },
  { key: 'processing', title: 'Processing' },
  { key: 'packager', title: 'Packager' },
  { key: 'host', title: 'Host' },
  { key: 'process', title: 'Processes' },
]

const serviceCatalogue = (): ServiceMetricsCatalogue => ({
  serviceId: 's1',
  name: 'Skiff Action HD',
  partial: false,
  hops: [
    hopFixture('e1', 'Source 233.1.1.1:50000', 'source', [
      entryFixture('input.ts_bitrate', { title: 'TS bitrate' }),
      entryFixture('input.cc_errors', { title: 'Continuity counter errors', unit: 'CC errors', kind: 'events' }),
      entryFixture('srt.rtt', { title: 'Round-trip time', unit: 'ms' }),
      entryFixture('fec.fixed', { title: 'Packets recovered', unit: 'packets/s', kind: 'rate', available: false }),
    ]),
    hopFixture('e2', 'Transcode HEVC to AVC', 'processing_service', [entryFixture('processing.throttle', { title: 'Throttle', unit: '%' })]),
    hopFixture('e3', 'Packager', 'packager', [entryFixture('packager.frames', { title: 'Frames', unit: 'frames/s', kind: 'rate' })], { id: 'b', name: 'Bravo' }),
    hopFixture('e4', 'Idle source', 'source', [entryFixture('input.ts_bitrate', { title: 'TS bitrate', available: false })]),
  ],
})

const vdcmCatalogue = (): VdcmMetricsCatalogue => ({
  vdcm: { vdcmId: 'a', vdcmName: 'Alpha' },
  partial: false,
  groups: [
    {
      key: 'host',
      title: 'Host',
      metrics: [
        entryFixture('host.cpu', { title: 'CPU time by mode', unit: 'cores', kind: 'rate', scope: 'vdcm' }),
        entryFixture('host.mem_available', { title: 'Memory available', unit: 'bytes', scope: 'vdcm' }),
        entryFixture('host.temperature', { title: 'Temperature', unit: 'C', scope: 'vdcm', available: false }),
      ],
    },
    { key: 'process', title: 'Processes', metrics: [entryFixture('process.rss', { title: 'Resident memory', unit: 'bytes', scope: 'vdcm' })] },
    { key: 'app', title: 'Application', metrics: [entryFixture('app.heartbeat', { title: 'Heartbeat', unit: '', scope: 'vdcm', available: false })] },
  ],
})

const withLabels = (s: MetricsSeries, labels: Record<string, string>): MetricsSeries => ({ ...s, labels })

function metricsOptions(patch: Partial<FakeMetricsOptions> = {}): FakeMetricsOptions {
  return {
    groups: GROUPS,
    services: { s1: serviceCatalogue() },
    vdcms: { a: vdcmCatalogue() },
    series: (_q, fallback) =>
      fallback().flatMap((s) =>
        s.metric === 'input.cc_errors'
          ? [withLabels({ ...s, points: s.points.map(([t], i) => [t, i === 2 ? 3 : 0]) }, { pid: '256' }), withLabels({ ...s, points: s.points.map(([t], i) => [t, i === 4 ? 1 : 0]) }, { pid: '481' })]
          : s.metric === 'packager.frames' ? [withLabels(s, { profile_id: '720p' }), withLabels(s, { profile_id: '360p' })] : s.metric === 'host.cpu' ? [withLabels(s, { mode: 'user' }), withLabels(s, { mode: 'idle' })] : [s],
      ),
    ...patch,
  }
}

const mount = (path: string, metrics: FakeMetricsOptions = metricsOptions(), extra: Partial<FakeOptions> = {}) => {
  const backend = createFakeBackend({ ...labFleet(), ...extra, metrics })
  return { backend, ...renderApp(path, backend) }
}

// The alarm graphs of the tab draw three step charts (P1, P2, P3) with uPlot too; these are the metric charts.
const metricPlots = () => mockPlots().filter((p) => p.opts.series[1]?.paths === undefined)
const ALARM_HEADINGS = ['Alarm timeline', 'No alarms in this range', 'ETR 290 alarms: P1, P2, P3']

const queries = (backend: ReturnType<typeof mount>['backend']) => backend.metrics.queries
/** Length in seconds of the window of the n-th metrics request. */
const spanOf = (backend: ReturnType<typeof mount>['backend'], n: number) => {
  const q = queries(backend)[n]
  return q ? q.to - q.from : 0
}
const section = (name: string) => screen.getByRole('region', { name })
/** Opens a folded section of the explorer by its header. */
const openSection = async (name: string) => {
  await userEvent.click(await screen.findByRole('button', { name, expanded: false }))
}

describe('service Metrics tab', () => {
  it('shows one fold-out section per group the catalogue offers, the first open, and only the metrics that have data', async () => {
    const { backend } = mount('/services/s1?tab=metrics')
    await screen.findByRole('heading', { level: 2, name: 'Input' })
    expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)).toEqual(['Summary', ...ALARM_HEADINGS, 'Input', 'SRT', 'Processing', 'Packager'])
    const input = screen.getByRole('region', { name: 'Input' })
    expect(await within(input).findByRole('region', { name: 'TS bitrate' })).toBeInTheDocument()
    expect(within(input).getByRole('button', { name: 'Input', expanded: true })).toBeInTheDocument()
    // The other sections are folded: their charts are not drawn and the store is not asked about them.
    expect(screen.getByRole('button', { name: 'SRT', expanded: false })).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'Round-trip time' })).not.toBeInTheDocument()
    // FEC has no data in the last hour; the idle source has none at all.
    expect(screen.queryByRole('button', { name: 'FEC' })).not.toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'Packets recovered' })).not.toBeInTheDocument()
    expect(screen.getByText(/No metric history yet for: Idle source/)).toBeInTheDocument()
    expect(within(input).getByText(/1 block/)).toBeInTheDocument()

    await waitFor(() => { expect(queries(backend)).toHaveLength(1) })
    // One request for the section, for the whole service: the answer carries every block and the section keeps its own lines.
    expect(queries(backend)[0]?.subject).toEqual({ serviceId: 's1' })
    expect(queries(backend)[0]?.metrics).toEqual(['input.ts_bitrate', 'input.cc_errors'])
    await openSection('SRT')
    expect(await screen.findByRole('region', { name: 'Round-trip time' })).toBeInTheDocument()
    await waitFor(() => { expect(queries(backend)).toHaveLength(2) })
    expect(queries(backend)[1]?.metrics).toEqual(['srt.rtt'])
  })

  it('draws counts of events as dots by PID, with the step in the subtitle', async () => {
    mount('/services/s1?tab=metrics')
    const errors = await screen.findByRole('region', { name: 'Continuity counter errors' })
    await waitFor(() => { expect(within(errors).getByRole('button', { name: 'PID 256' })).toBeInTheDocument() })
    expect(within(errors).getByRole('button', { name: 'PID 481' })).toBeInTheDocument()
    expect(within(errors).getByText(/^CC errors per \d+ (s|min)$/)).toBeInTheDocument()
    expect(within(errors).getByRole('img', { name: /dot chart/ })).toBeInTheDocument()
    expect(within(errors).getByRole('button', { name: 'PID 256' })).toHaveTextContent('3 in range')
    // The chart is a points-only chart.
    expect(mockPlots().some((p) => p.opts.series[1]?.points?.show === true && p.opts.series[1].width === 0)).toBe(true)
  })

  it('draws a line per ABR profile', async () => {
    mount('/services/s1?tab=metrics')
    await openSection('Packager')
    const frames = await screen.findByRole('region', { name: 'Frames' })
    await waitFor(() => { expect(within(frames).getByRole('button', { name: 'Profile 360p' })).toBeInTheDocument() })
    expect(within(frames).getByRole('button', { name: 'Profile 720p' })).toBeInTheDocument()
    // The legend: the chart's header has the Expand button besides.
    expect(within(within(frames).getByRole('list', { name: 'Frames series' })).getAllByRole('button')).toHaveLength(2)
  })

  it('requests the last hour with a step the backend accepts, and draws what comes back with its gaps', async () => {
    const { backend } = mount('/services/s1?tab=metrics')
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(metricPlots().length).toBeGreaterThan(0) })
    const q = queries(backend)[0]
    expect(q).toBeDefined()
    if (!q) return
    expect(q.to - q.from).toBe(3600)
    expect(q.step).toBeGreaterThanOrEqual(15)
    expect(screen.getByTestId('page-range')).toHaveTextContent(/^Last 1 h \(default\): .* to now (Local|UTC)\. Pick a window in the top bar\.$/)
    const plot = metricPlots()[0]
    const ys = plot?.data[1] ?? []
    expect(ys.some((v) => v === null)).toBe(true) // the hole in the fake data stays a gap
    expect(ys.at(-1)).toBeNull() // the newest 30 s are not served: an empty tail, no error
    expect(screen.queryByText('History unavailable')).not.toBeInTheDocument()
  })

  it('shares one cursor between all charts on the page', async () => {
    mount('/services/s1?tab=metrics')
    await waitFor(() => { expect(mockPlots().length).toBeGreaterThanOrEqual(2) })
    const keys = new Set(mockPlots().map((p) => p.opts.cursor?.sync?.key))
    expect(keys.size).toBe(1)
    expect([...keys][0]).toMatch(/^metrics-/)
  })

  it('asks again for the new range when the time window is set to a preset', async () => {
    const { backend, router } = mount('/services/s1?tab=metrics')
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(queries(backend)).toHaveLength(1) })
    await setWindow(router, 'now-6h')
    await waitFor(() => { expect(queries(backend)).toHaveLength(2) })
    const q = queries(backend)[1]
    expect(q?.to && q.from ? q.to - q.from : 0).toBe(6 * 3600)
    expect(q?.step).toBe(60)
    expect(screen.getByTestId('page-range')).toHaveTextContent('Last 6 h')
    await setWindow(router, 'now-7d')
    await waitFor(() => { expect(queries(backend)).toHaveLength(3) })
    expect(queries(backend)[2]?.step).toBe(1800)
  })

  it('has no range selector of its own: the header pill is the one control, and the toolbar says the window in words and zone', async () => {
    mount('/services/s1?tab=metrics&from=now-3h')
    await screen.findByRole('region', { name: 'TS bitrate' })
    expect(screen.queryByRole('button', { name: 'Custom' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '24 h' })).not.toBeInTheDocument()
    expect(screen.getByTestId('page-range')).toHaveTextContent(/^Last 3 h: .* to now (Local|UTC)\.$/)
  })

  it('draws the charts of the next window once it has loaded, from a window set in the top bar', async () => {
    const { backend, router } = mount('/services/s1?tab=metrics')
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(screen.queryByText(/^Loading TS bitrate/)).not.toBeInTheDocument() }) // the first answer is in
    await setWindow(router, 'now-24h')
    await waitFor(() => { expect(queries(backend)).toHaveLength(2) })
    await waitFor(() => { expect(screen.queryByText(/^Loading TS bitrate/)).not.toBeInTheDocument() })
    expect(mockPlots().filter((p) => !p.destroyed).length).toBeGreaterThanOrEqual(2)
    expect(spanOf(backend, 1)).toBe(86_400)
  })

  it('refetches every 30 s while the range ends now, and not for a fixed window', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { backend } = mount('/services/s1?tab=metrics')
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(queries(backend)).toHaveLength(1) })
    await act(async () => { await vi.advanceTimersByTimeAsync(31_000) })
    await waitFor(() => { expect(queries(backend)).toHaveLength(2) })
    const later = queries(backend)[1]
    const earlier = queries(backend)[0]
    expect(later && earlier ? later.to - earlier.to : 0).toBeGreaterThanOrEqual(30)
  })

  it('polls a live window of the URL every 30 s too', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { backend } = mount('/services/s1?tab=metrics&from=now-3h')
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(queries(backend)).toHaveLength(1) })
    expect(spanOf(backend, 0)).toBe(3 * 3600)
    await act(async () => { await vi.advanceTimersByTimeAsync(31_000) })
    await waitFor(() => { expect(queries(backend).length).toBeGreaterThanOrEqual(2) })
    expect(spanOf(backend, 1)).toBe(3 * 3600)
  })

  it('shows a frozen window from the URL exactly, and does not poll it', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { backend } = mount('/services/s1?tab=metrics&from=2026-11-01T10:00:00Z&to=2026-11-01T12:00:00Z')
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(queries(backend).length).toBeGreaterThan(0) })
    const q = queries(backend)[0]
    expect(q?.from).toBe(Date.parse('2026-11-01T10:00:00Z') / 1000)
    expect(q?.to).toBe(Date.parse('2026-11-01T12:00:00Z') / 1000)
    expect(screen.getByTestId('page-range')).toHaveTextContent(/^Frozen window: 01 Nov 10:00–12:00 UTC\.$|^Frozen window: 01 Nov .*Local\.$/)
    const count = queries(backend).length
    const timelineCount = backend.alarmTimeline.requests.length
    await act(async () => { await vi.advanceTimersByTimeAsync(95_000) })
    expect(queries(backend)).toHaveLength(count)
    expect(backend.alarmTimeline.requests).toHaveLength(timelineCount)
  })

  it('cuts a window longer than 31 days from the start, keeping the end, and the notice under the top bar says so', async () => {
    const { backend } = mount('/services/s1?tab=metrics&from=2026-08-01T00:00:00Z&to=2026-11-01T00:00:00Z')
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(queries(backend).length).toBeGreaterThan(0) })
    const q = queries(backend)[0]
    expect(q?.to).toBe(Date.parse('2026-11-01T00:00:00Z') / 1000)
    expect(q ? q.to - q.from : 0).toBe(31 * 86_400)
    expect(screen.getByRole('region', { name: 'Time window notice' })).toHaveTextContent('This page shows at most 31 d')
    expect(screen.getByTestId('page-range')).toHaveTextContent('Cut to the longest range this tab shows (31 d)')
    // The same for a live window: the start moves up, the end stays at now.
    cleanup()
    const live = mount('/services/s1?tab=metrics&from=now-90d')
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(queries(live.backend).length).toBeGreaterThan(0) })
    const l = queries(live.backend)[0]
    expect(l ? l.to - l.from : 0).toBe(31 * 86_400)
    expect(screen.getByTestId('page-range')).toHaveTextContent('Window cut to the longest range this page shows')
  })

  it('turns a drag-zoom on one chart into a frozen window of the URL for all charts, and Back undoes it', async () => {
    const { backend, router } = mount('/services/s1?tab=metrics&from=now-1h')
    await waitFor(() => { expect(mockPlots().length).toBeGreaterThanOrEqual(2) })
    const before = queries(backend).length
    const entries = router.history.length
    const plot = lastPlot()
    plot.select = { left: 250, top: 0, width: 250, height: 100 }
    act(() => { plot.fire('setSelect') })
    await waitFor(() => { expect(queries(backend).length).toBe(before + 1) })
    const q = queries(backend).at(-1)
    expect(q ? q.to - q.from : 0).toBeCloseTo(900, -1) // a quarter of the hour
    const search = router.state.location.search as { from?: string; to?: string; tab?: string }
    expect(search.tab).toBe('metrics')
    expect(search.from).toMatch(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/)
    expect(search.to).toMatch(/Z$/)
    expect(router.history.length).toBe(entries + 1)
    expect(screen.getByTestId('page-range')).toHaveTextContent(/^Frozen window/)
    // Back restores the live hour.
    act(() => { router.history.back() })
    await waitFor(() => { expect((router.state.location.search as { from?: string }).from).toBe('now-1h') })
    await waitFor(() => { expect(screen.getByTestId('page-range')).toHaveTextContent(/^Last 1 h/) })
  })

  it('says "History unavailable" on every chart when the metrics query fails, and the page still works', async () => {
    const backend = createFakeBackend({ ...labFleet(), metrics: metricsOptions() })
    backend.metrics.state.queryStatus = 400
    renderApp('/services/s1?tab=metrics', backend)
    await screen.findByRole('heading', { level: 2, name: 'Input' })
    await waitFor(() => { expect(screen.getAllByText('History unavailable')).toHaveLength(2) })
    expect(screen.getByRole('tab', { name: 'Metrics', selected: true })).toBeInTheDocument()
    expect(metricPlots()).toHaveLength(0)
  })

  it('marks only the chart whose metric the store failed on', async () => {
    const backend = createFakeBackend({ ...labFleet(), metrics: metricsOptions() })
    backend.metrics.state.failing.add('input.cc_errors')
    renderApp('/services/s1?tab=metrics', backend)
    const errors = await screen.findByRole('region', { name: 'Continuity counter errors' })
    await waitFor(() => { expect(within(errors).getByText('History unavailable')).toBeInTheDocument() })
    expect(within(errors).getByText(/input.cc_errors on Alpha/)).toBeInTheDocument()
    expect(within(section('TS bitrate')).queryByText('History unavailable')).not.toBeInTheDocument()
    await waitFor(() => { expect(within(section('TS bitrate')).getByRole('img')).toBeInTheDocument() })
  })

  it('shows "History unavailable" for a metric the store returned nothing for', async () => {
    mount('/services/s1?tab=metrics', metricsOptions({ series: (_q, fallback) => fallback().filter((s) => s.metric !== 'srt.rtt') }))
    await openSection('SRT')
    const rtt = await screen.findByRole('region', { name: 'Round-trip time' })
    await waitFor(() => { expect(within(rtt).getByText('History unavailable')).toBeInTheDocument() })
    expect(within(rtt).getByText(/no samples/)).toBeInTheDocument()
  })

  it('shows loading, then the empty state when no block has data', async () => {
    const empty = serviceCatalogue()
    empty.hops = empty.hops.map((h) => ({ ...h, metrics: h.metrics.map((m) => ({ ...m, available: false })) }))
    mount('/services/s1?tab=metrics', metricsOptions({ services: { s1: empty } }))
    expect(await screen.findByRole('heading', { name: 'No metric history yet' })).toBeInTheDocument()
    expect(metricPlots()).toHaveLength(0)
  })

  it('reports a catalogue that could not be loaded, with a retry', async () => {
    const { backend } = mount('/services/s1?tab=metrics', metricsOptions({ services: {} }))
    expect(await screen.findByRole('heading', { name: 'History unavailable' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
    expect(backend.find('GET', /^\/services\/s1\/metrics$/).length).toBeGreaterThan(0)
  })

  it('warns when the catalogue could not check the store, and still draws charts', async () => {
    const partial = { ...serviceCatalogue(), partial: true, warnings: ['the metrics store did not answer: availability is unknown'] }
    partial.hops = partial.hops.slice(0, 3).map((h) => ({ ...h, metrics: h.metrics.map((m) => ({ ...m, available: undefined })) }))
    mount('/services/s1?tab=metrics', metricsOptions({ services: { s1: partial } }))
    expect(await screen.findByText(/could not be fully checked/)).toBeInTheDocument()
    expect(screen.getByText(/availability is unknown/)).toBeInTheDocument()
    await openSection('FEC')
    expect(await screen.findByRole('region', { name: 'Packets recovered' })).toBeInTheDocument() // unknown availability: ask anyway
  })

  it('splits a hop with more than 40 metrics into requests of at most 40', async () => {
    const many = serviceCatalogue()
    many.hops = [hopFixture('e1', 'Big block', 'source', Array.from({ length: 45 }, (_, i) => entryFixture(`input.m${String(i)}`, { title: `Metric ${String(i)}` })))]
    const { backend } = mount('/services/s1?tab=metrics', metricsOptions({ services: { s1: many } }))
    await waitFor(() => { expect(queries(backend)).toHaveLength(2) })
    expect(queries(backend).map((q) => q.metrics.length).sort((a, b) => b - a)).toEqual([40, 5])
    expect(await screen.findByRole('region', { name: 'Metric 44' })).toBeInTheDocument()
  })

  it('keeps the Issues, Alarms and Members tabs working', async () => {
    mount('/services/s1?tab=metrics')
    await userEvent.click(await screen.findByRole('tab', { name: /^Members$/ }))
    expect(await screen.findByRole('tabpanel')).toHaveTextContent('Source 233.1.1.1:50000')
  })
})

describe('service Metrics tab: overview of all blocks', () => {
  const mountOverview = (extra: Partial<FakeOptions> = {}, metrics: FakeMetricsOptions = overviewMetricsOptions()) => {
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { [OVERVIEW_SERVICE]: overviewPath() } }, metrics, ...extra })
    return { backend, ...renderApp(`/services/${OVERVIEW_SERVICE}?tab=metrics`, backend) }
  }
  const overviewSection = () => screen.getByRole('region', { name: 'Service overview' })
  const chart = (name: string) => within(overviewSection()).getByRole('region', { name })
  /** The mock plot whose first line has this legend label. */
  const plotOf = (firstLabel: string, lines = true) => {
    // Line charts have uPlot paths of their own; the dot charts switch them off.
    const plot = mockPlots().filter((p) => !p.destroyed).find((p) => p.opts.series[1]?.label === firstLabel && (p.opts.series[1].paths === undefined) === lines)
    if (!plot) throw new Error(`no chart starts with ${firstLabel}`)
    return plot
  }
  const legendOf = (name: string) => within(chart(name)).getByRole('list', { name: `${name} series` })
  const entries = (name: string) => within(legendOf(name)).getAllByRole('button').filter((b) => b.getAttribute('aria-label')?.includes(':')).map((b) => b.getAttribute('aria-label'))

  it('puts one chart for each comparable metric above the blocks, each with the lines of all blocks, and asks the store once', async () => {
    const { backend } = mountOverview()
    await screen.findByRole('heading', { level: 2, name: 'Service overview' })
    await screen.findByRole('region', { name: 'TS bitrate, in and out' })
    expect(within(overviewSection()).getAllByRole('heading', { level: 4 }).map((h) => h.textContent)).toEqual([
      'TS bitrate, in and out',
      'Continuity counter errors',
      'Packets missing before and after FEC',
      'Dropped packets',
    ])
    // The sections follow, folded but the first. Round-trip time has one block only: no overview chart for it.
    expect(screen.queryByRole('region', { name: 'Link round-trip time' })).not.toBeInTheDocument()
    const headings = screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)
    // The signal-chain strip is right under the window line, above the alarm graphs.
    expect(headings.slice(0, 5)).toEqual(['Summary', 'Signal chain', 'Alarm timeline', 'No alarms in this range', 'ETR 290 alarms: P1, P2, P3'])
    expect(headings.slice(5)).toEqual(['Service overview', 'Input', 'SRT', 'Output', 'FEC', 'Processing', 'Packager'])
    // The overview's request, and the one of the first (open) section; the other sections ask for nothing.
    await waitFor(() => { expect(queries(backend)).toHaveLength(2) })
    const q = queries(backend).find((x) => x.metrics.includes('output.ts_bitrate'))
    expect(q?.subject).toEqual({ serviceId: OVERVIEW_SERVICE })
    // srt.rtt is only on one block, so no chart is drawn for it, but the signal-chain strip shows it: it rides on this same request.
    expect(q?.metrics.sort()).toEqual(['fec.missing_post', 'fec.missing_pre', 'input.cc_errors', 'input.ts_bitrate', 'output.dropped_packets', 'output.ts_bitrate', 'srt.rtt'])
    // The path is the one the Path tab uses: one request for it.
    expect(backend.find('GET', /^\/services\/s1\/path$/)).toHaveLength(1)
  })

  it('starts with the carrying path: the standby leg is behind a chip that says how many blocks it hides', async () => {
    mountOverview()
    await waitFor(() => { expect(entries('TS bitrate, in and out')).toHaveLength(4) })
    expect(entries('TS bitrate, in and out')).toEqual(['In: SRT :25004', 'Out: UDP 233.31.1.11:50000', 'In: UDP 233.31.1.11:50000', 'Out: UDP 235.1.1.1:50000'])
    const chip = screen.getByRole('button', { name: 'Show standby (1)' })
    expect(chip).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(chip)
    expect(chip).toHaveAttribute('aria-pressed', 'true')
    expect(entries('TS bitrate, in and out')).toContain('Out: UDP 235.2.1.1:50000')
    expect(Object.keys(localStorage).filter((k) => k.startsWith('vdcm.metricsOverview.v1.'))).toHaveLength(1) // remembered
  })

  it('remembers the standby choice for the next visit', async () => {
    const { unmount } = (() => {
      const r = mountOverview()
      return { unmount: () => { r.queryClient.clear() } }
    })()
    await userEvent.click(await screen.findByRole('button', { name: 'Show standby (1)' }))
    unmount()
    document.body.replaceChildren()
    resetMockPlots()
    mountOverview()
    expect(await screen.findByRole('button', { name: 'Show standby (1)' })).toHaveAttribute('aria-pressed', 'true')
  })

  it('shows the standby legs by itself when one of them has an open alarm, and says why', async () => {
    const now = Math.floor(Date.now() / 1000)
    mountOverview({
      alarmTimeline: { intervals: { s1: [intervalFixture({ start: now - 600, end: null, state: 'open', vdcmId: 'v3', vdcmName: 'xCoder-04', entityId: 'o3', entityLabel: 'UDP 235.2.1.1:50000' })] }, names: { s1: 'AP-Bot' } },
    })
    const chip = await screen.findByRole('button', { name: 'Show standby (1)' })
    await waitFor(() => { expect(chip).toHaveAttribute('aria-pressed', 'true') })
    expect(chip).toBeDisabled()
    expect(screen.getByText('A standby leg has an open alarm, so its lines are drawn.')).toBeInTheDocument()
    expect(entries('TS bitrate, in and out')).toContain('Out: UDP 235.2.1.1:50000')
  })

  it('does not show standby for an alarm that is cleared', async () => {
    const now = Math.floor(Date.now() / 1000)
    mountOverview({
      alarmTimeline: { intervals: { s1: [intervalFixture({ start: now - 900, end: now - 300, vdcmId: 'v3', entityId: 'o3' })] }, names: { s1: 'AP-Bot' } },
    })
    const chip = await screen.findByRole('button', { name: 'Show standby (1)' })
    await waitFor(() => { expect(screen.getByRole('region', { name: 'Alarm timeline' })).toBeInTheDocument() })
    expect(chip).toHaveAttribute('aria-pressed', 'false')
    expect(chip).toBeEnabled()
  })

  it('colours a line by its hop and styles it by its role: carrying solid, standby dashed and thinner, in a legend that says both', async () => {
    mountOverview()
    await userEvent.click(await screen.findByRole('button', { name: 'Show standby (1)' }))
    const swatches = () => Array.from(legendOf('TS bitrate, in and out').querySelectorAll('svg[data-dash]')).map((el) => [el.getAttribute('data-colour'), el.getAttribute('data-dash'), Number(el.getAttribute('data-width'))] as const)
    await waitFor(() => { expect(swatches()).toHaveLength(5) })
    const s = swatches()
    expect(s.map((x) => x[0])).toEqual(['var(--hop-1)', 'var(--hop-1)', 'var(--hop-2)', 'var(--hop-2)', 'var(--hop-2)'])
    expect(s.map((x) => x[1])).toEqual(['solid', 'solid', 'solid', 'solid', '6 4'])
    expect(s[4]?.[2] ?? 9).toBeLessThan(s[3]?.[2] ?? 0)
    expect(s[0]?.[2] ?? 0).toBeGreaterThan(s[2]?.[2] ?? 9) // the first hop is thicker
    // The standby line says so in words too, and every swatch carries a marker shape.
    expect(within(legendOf('TS bitrate, in and out')).getByText('standby')).toBeInTheDocument()
    expect(new Set(Array.from(legendOf('TS bitrate, in and out').querySelectorAll('svg[data-swatch]')).map((el) => el.getAttribute('data-swatch'))).size).toBe(5)
    // The chart itself gets the same style, drawn first hop first so that it lies underneath.
    const plot = plotOf('In: SRT :25004')
    expect(plot.opts.series.slice(1).map((x) => x.dash ?? null)).toEqual([null, null, null, null, [6, 4]])
    expect(plot.opts.series[1]?.width ?? 0).toBeGreaterThan(plot.opts.series[4]?.width ?? 9)
  })

  it('groups the legend by hop in path order, with a toggle for the whole hop', async () => {
    mountOverview()
    const legend = await waitFor(() => legendOf('TS bitrate, in and out'))
    await waitFor(() => { expect(within(legend).getAllByRole('button', { name: /^Hop / })).toHaveLength(2) })
    const hopButtons = within(legend).getAllByRole('button', { name: /^Hop / })
    expect(hopButtons.map((b) => b.getAttribute('aria-label'))).toEqual(['Hop Source-01', 'Hop xCoder-03 / xCoder-04'])
    const plot = plotOf('In: SRT :25004')
    expect(plot.series.map((x) => x.show)).toEqual([true, true, true, true, true])
    await userEvent.click(hopButtons[0] as HTMLElement)
    expect(hopButtons[0]).toHaveAttribute('aria-pressed', 'false')
    expect(plot.series.map((x) => x.show)).toEqual([true, false, false, true, true])
    expect(within(legend).getByRole('button', { name: 'In: SRT :25004' })).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(hopButtons[0] as HTMLElement)
    expect(plot.series.map((x) => x.show)).toEqual([true, true, true, true, true])
  })

  it('lists the hop in the table for screen readers', async () => {
    mountOverview()
    const table = await waitFor(() => within(chart('TS bitrate, in and out')).getByRole('table', { hidden: true }))
    expect(within(table).getAllByRole('columnheader', { hidden: true }).map((h) => h.textContent)).toEqual(['Hop', 'Series', 'Source', 'Latest', 'Minimum', 'Maximum', 'Samples'])
    const rows = within(table).getAllByRole('row', { hidden: true }).slice(1)
    expect(rows.map((r) => within(r).getAllByRole('cell', { hidden: true })[0]?.textContent)).toEqual(['Source-01', 'Source-01', 'xCoder-03 / xCoder-04', 'xCoder-03 / xCoder-04'])
  })

  it('draws the CC errors of the sources in a lane each, a dot shape for each, with the worst PID in the tooltip', async () => {
    mountOverview()
    await screen.findByRole('heading', { level: 2, name: 'Service overview' })
    const errors = await within(overviewSection()).findByRole('region', { name: 'Continuity counter errors' })
    await waitFor(() => { expect(within(errors).getByRole('img', { name: /one lane for each source/ })).toBeInTheDocument() })
    expect(within(errors).getByText(/One lane for each source/)).toBeInTheDocument()
    expect(within(within(errors).getByRole('list', { name: 'Continuity counter errors series' })).getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual(['Hop Source-01', 'In: SRT :25004', 'Hop xCoder-03 / xCoder-04', 'In: UDP 233.31.1.11:50000'])
    const plot = plotOf('In: SRT :25004', false)
    expect(plot.yRange(0, 40)).toEqual([0, 1]) // a dot's height is its lane
    // Counts are the sum over the PIDs (1 + 4), not a line per PID.
    expect(plot.data[1]?.[3]).toBe(5)
    plot.cursor.idx = 3
    plot.cursor.left = 120
    plot.fire('setCursor')
    const tip = within(errors).getByTestId('chart-tooltip')
    expect(tip).toHaveTextContent('5 CC errors, In: SRT :25004')
    expect(tip).toHaveTextContent('Most on PID 481 and 1 more')
    expect(tip).toHaveTextContent('Source-01')
  })

  it('keeps the full PID detail in the sections', async () => {
    mountOverview()
    const input = await screen.findByRole('region', { name: 'Input' })
    const errors = await within(input).findByRole('region', { name: 'Continuity counter errors' })
    await waitFor(() => { expect(within(errors).getAllByRole('button', { name: /PID 481/ })).toHaveLength(2) }) // one per block, named with its device and block
    expect(within(errors).getAllByRole('button', { name: /PID 256/ })).toHaveLength(2)
  })

  it('folds the sections but the first and asks for one only when it is opened', async () => {
    const { backend, router } = mountOverview()
    await screen.findByRole('region', { name: 'TS bitrate, in and out' })
    expect(screen.getByRole('button', { name: 'Input', expanded: true })).toBeInTheDocument()
    expect(document.querySelectorAll('section[data-section] [aria-expanded="true"]')).toHaveLength(1)
    await waitFor(() => { expect(queries(backend)).toHaveLength(2) })
    await openSection('FEC')
    expect(await screen.findByRole('region', { name: 'Missing packets before FEC' })).toBeInTheDocument()
    await waitFor(() => { expect(queries(backend)).toHaveLength(3) })
    expect(queries(backend).at(-1)?.metrics).toEqual(['fec.missing_pre', 'fec.missing_post'])
    // Folded again, it stops polling: no further request for it, while the others follow the range.
    await userEvent.click(screen.getByRole('button', { name: 'FEC', expanded: true }))
    const count = queries(backend).length
    await setWindow(router, 'now-6h')
    await waitFor(() => { expect(queries(backend).length).toBeGreaterThan(count) })
    expect(queries(backend).slice(count).some((q) => q.metrics.length === 2 && q.metrics[0] === 'fec.missing_pre')).toBe(false) // the FEC section's own request; the overview's has more keys
  })

  it('raises and opens the sections of blocks that have an open alarm, and says so', async () => {
    const now = Math.floor(Date.now() / 1000)
    const { backend } = mountOverview({
      alarmTimeline: { intervals: { s1: [intervalFixture({ start: now - 600, end: null, state: 'flapping', vdcmId: 'v2', vdcmName: 'xCoder-03', entityId: 'o2', entityLabel: 'UDP 235.1.1.1:50000' })] }, names: { s1: 'AP-Bot' } },
    })
    await waitFor(() => { expect(screen.getByRole('button', { name: 'Output', expanded: true })).toBeInTheDocument() })
    // The section with the alarm comes first, and its dot says so in words.
    const order = Array.from(document.querySelectorAll('section[data-section]')).map((el) => el.getAttribute('data-section'))
    expect(order[0]).toBe('group:output')
    expect(within(screen.getByRole('region', { name: 'Output' })).getByText('open alarm')).toBeInTheDocument()
    await waitFor(() => { expect(queries(backend).some((q) => q.metrics.includes('output.dropped_packets') && q.metrics.length === 2)).toBe(true) })
  })

  it('opens the block that was picked in the Path tab and offers to clear the pick', async () => {
    preferPathView('table')
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { s1: overviewPath() } }, metrics: overviewMetricsOptions() })
    renderApp('/services/s1?tab=path', backend)
    const diagram = await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() }, { timeout: 5000 })
    await userEvent.click(within(diagram).getByRole('button', { name: /235\.1\.1\.1:50000/ }))
    await userEvent.click(screen.getByRole('tab', { name: 'Metrics' }))
    await waitFor(() => { expect(screen.getByRole('button', { name: 'Output', expanded: true })).toBeInTheDocument() })
    expect(screen.getByText('The sections of the block picked in Path are open.')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Clear the block picked in Path' }))
    await waitFor(() => { expect(screen.getByRole('button', { name: 'Output', expanded: false })).toBeInTheDocument() })
  })

  it('folds a crowded chart to the strongest line of each hop, expands one hop on request, and offers the rows when sizes differ by more than 20 times', async () => {
    const crowd = crowdedOverview()
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { s1: crowd.path } }, metrics: crowd.options })
    renderApp('/services/s1?tab=metrics', backend)
    const title = 'TS bitrate, in and out'
    await screen.findByRole('region', { name: title })
    expect(screen.getByText('More than 12 lines: each hop shows its strongest.')).toBeInTheDocument()
    const hopButtons = () => within(legendOf(title)).getAllByRole('button', { name: /^Hop / })
    await waitFor(() => { expect(hopButtons()).toHaveLength(4) })
    expect(entries(title)).toHaveLength(4)
    const expand = screen.getByRole('button', { name: 'Expand Node-1 (+4)' })
    await userEvent.click(expand)
    await waitFor(() => { expect(entries(title)).toHaveLength(8) })
    expect(entries(title).filter((l) => l?.includes('OUT 1.'))).toHaveLength(5)
    expect(screen.queryByRole('button', { name: 'Expand Node-1 (+4)' })).not.toBeInTheDocument()

    // No log scale, one unit: the rows are separate charts of the same metric on the same time axis.
    const split = screen.getByRole('button', { name: 'Split rows' })
    expect(split).toHaveAttribute('aria-pressed', 'false')
    expect(screen.queryByRole('region', { name: `${title}, row 1 of 2` })).not.toBeInTheDocument()
    await userEvent.click(split)
    expect(split).toHaveAttribute('aria-pressed', 'true')
    await screen.findByRole('region', { name: `${title}, row 1 of 2` })
    expect(screen.getByRole('region', { name: `${title}, row 2 of 2` })).toBeInTheDocument()
    expect(new Set(mockPlots().filter((p) => !p.destroyed).map((p) => p.opts.cursor?.sync?.key)).size).toBe(1) // one cursor
    await userEvent.click(screen.getByRole('button', { name: 'Fold hops' }))
    await waitFor(() => { expect(screen.getByText('More than 12 lines: each hop shows its strongest.')).toBeInTheDocument() })
  }, 20000)

  it('does not offer the rows for lines of one size', async () => {
    mountOverview()
    await screen.findByRole('region', { name: 'TS bitrate, in and out' })
    await userEvent.click(await screen.findByRole('button', { name: 'Show standby (1)' }))
    expect(screen.queryByRole('button', { name: 'Split rows' })).not.toBeInTheDocument() // 8, 8, 8, 4 and 4 Mb/s
  })

  it('keeps the shared cursor: the overview charts and the block charts move together', async () => {
    mountOverview()
    await waitFor(() => { expect(mockPlots().length).toBeGreaterThanOrEqual(4) })
    const keys = new Set(mockPlots().map((p) => p.opts.cursor?.sync?.key))
    expect(keys.size).toBe(1)
    expect([...keys][0]).toMatch(/^metrics-/)
  })

  it('falls back to a section per block, all open, when the path is missing and the blocks have no pair to compare', async () => {
    const single = overviewCatalogue()
    single.hops = single.hops.slice(0, 1)
    const { backend } = mountOverview({}, overviewMetricsOptions(() => undefined, single))
    await screen.findByRole('heading', { level: 2, name: 'Input' })
    expect(screen.queryByRole('heading', { name: 'Service overview' })).not.toBeInTheDocument()
    await waitFor(() => { expect(screen.getByRole('button', { name: 'Input', expanded: true })).toBeInTheDocument() })
    await waitFor(() => { expect(queries(backend).map((q) => q.subject)).toEqual([{ serviceId: OVERVIEW_SERVICE }]) })
  })

  it('still compares the blocks when the path cannot be read, with a hop for each vDCM and every block carrying', async () => {
    const backend = createFakeBackend({ ...labFleet(), path: { failWith: 500 }, metrics: overviewMetricsOptions() })
    renderApp('/services/s1?tab=metrics', backend)
    await screen.findByRole('region', { name: 'TS bitrate, in and out' }, { timeout: 8000 })
    expect(screen.queryByRole('button', { name: /Show standby/ })).not.toBeInTheDocument()
    const legend = legendOf('TS bitrate, in and out')
    await waitFor(() => { expect(within(legend).getAllByRole('button', { name: /^Hop / })).toHaveLength(3) })
    expect(entries('TS bitrate, in and out')).toHaveLength(5)
  }, 15000)

  it('offers a retry when the overview itself fails, and leaves the first section open', async () => {
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { s1: overviewPath() } }, metrics: overviewMetricsOptions() })
    backend.metrics.state.queryStatus = 400
    renderApp('/services/s1?tab=metrics', backend)
    expect(await screen.findByText(/The overview could not be loaded/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
    await waitFor(() => { expect(screen.getByRole('button', { name: 'Input', expanded: true })).toBeInTheDocument() })
  })
})

describe('service Metrics tab: signal-chain strip', () => {
  const mountStrip = (extra: Partial<FakeOptions> = {}, metrics: FakeMetricsOptions = overviewMetricsOptions()) => {
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { [OVERVIEW_SERVICE]: overviewPath() } }, metrics, ...extra })
    return { backend, ...renderApp(`/services/${OVERVIEW_SERVICE}?tab=metrics`, backend) }
  }
  const scrolled = vi.fn()
  beforeEach(() => {
    scrolled.mockReset()
    Element.prototype.scrollIntoView = function (this: Element, ...args: unknown[]) {
      scrolled(this, ...args)
    }
  })
  const strip = () => screen.findByRole('region', { name: 'Signal chain' })
  const rowOf = (id: string) => {
    const el = document.querySelector(`[data-strip-row="${id}"]`)
    if (!el) throw new Error(`no row ${id}`)
    return el as HTMLElement
  }
  const cellOf = (id: string, kind: string) => within(rowOf(id)).getByRole('button', { name: (_n, el) => el.getAttribute('data-strip-cell') === kind })
  const zeroBitrate = overviewMetricsOptions((metric, _id, q) => (metric.endsWith('ts_bitrate') ? Array.from({ length: 10 }, (_, i) => [q.from + i * q.step, 0] as [number, number]) : undefined))

  it('sits right under the window line, above the alarm graphs, with one row per block in path order', async () => {
    mountStrip()
    const region = await strip()
    await waitFor(() => { expect(within(region).getAllByRole('listitem').length).toBeGreaterThanOrEqual(5) })
    const rows = Array.from(region.querySelectorAll('[data-strip-row]')).map((r) => r.getAttribute('data-strip-row'))
    expect(rows).toEqual(['i1', 'o1', 'i2', 'o2', 'o3']) // the transcode and packager blocks have nothing to show
    const names = rows.map((id) => rowOf(id ?? '').textContent)
    expect(names[0]).toContain('Source-01')
    expect(names[0]).toContain('SRT :25004')
    expect(names[2]).toContain('xCoder-03')
    // DOM order: the window line, the strip, then the alarm timeline.
    const order = [screen.getByTestId('metrics-window') as HTMLElement | null, region, screen.getByRole('region', { name: 'Alarm timeline' })]
    expect(order[0] && (order[0].compareDocumentPosition(region) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0).toBe(true)
    expect(region.compareDocumentPosition(order[2] as HTMLElement) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  })

  it('shows the numbers of the block from the overview request, and asks for nothing more', async () => {
    const { backend } = mountStrip()
    await strip()
    await waitFor(() => { expect(cellOf('i1', 'bitrate')).toHaveTextContent('8 Mb/s') })
    expect(cellOf('i1', 'link')).toHaveTextContent('RTT 42 ms') // srt.rtt: one block only, so no chart, but the strip has it
    expect(cellOf('i2', 'cc')).toHaveTextContent('6')
    expect(cellOf('i2', 'cc')).toHaveTextContent('PID 481')
    expect(cellOf('i2', 'fec')).toHaveTextContent('≈')
    // Cells that do not apply are not there: no FEC cell on the first input, no link cell on the second.
    expect(within(rowOf('i1')).queryByRole('button', { name: (_n, el) => el.getAttribute('data-strip-cell') === 'fec' })).toBeNull()
    expect(rowOf('i1').querySelector('[data-sparkline]')).not.toBeNull()
    await waitFor(() => { expect(queries(backend)).toHaveLength(2) }) // the overview (which the strip reads) and the first section
    expect(backend.find('GET', /^\/services\/s1\/path$/)).toHaveLength(1)
    // Clicking cells that an overview chart answers adds no metrics request.
    await userEvent.click(cellOf('i1', 'bitrate'))
    await userEvent.click(cellOf('i2', 'cc'))
    expect(queries(backend)).toHaveLength(2)
  })

  it('tints a bad value and says why in words and with an icon; a value that is fine has neither', async () => {
    mountStrip()
    await strip()
    await waitFor(() => { expect(cellOf('i1', 'cc')).toHaveAttribute('data-bad', 'true') })
    const cc = cellOf('i1', 'cc')
    expect(cc).toHaveTextContent('6 CC errors in range')
    expect(cc.querySelector('svg')).not.toBeNull()
    expect(cc).toHaveAccessibleName('Source-01 input SRT :25004, CC errors 6 CC errors in range, most at PID 481 and 1 more (6 CC errors in range), click to show on chart')
    const rate = cellOf('i1', 'bitrate')
    expect(rate).not.toHaveAttribute('data-bad')
    expect(rate.querySelector('svg:not([data-sparkline])')).toBeNull()
    const link = cellOf('i1', 'link')
    expect(link).not.toHaveAttribute('data-bad')
  })

  it('marks a carrying leg at zero but shows a standby leg at zero dimmed, with its tag, and without a tint', async () => {
    mountStrip({}, zeroBitrate)
    await strip()
    await waitFor(() => { expect(cellOf('o2', 'bitrate')).toHaveAttribute('data-bad', 'true') })
    expect(cellOf('o2', 'bitrate')).toHaveTextContent('no bit rate on a leg that carries the service')
    const standby = rowOf('o3')
    expect(standby).toHaveAttribute('data-standby', 'true')
    expect(within(standby).getByText('standby')).toBeInTheDocument()
    expect(cellOf('o3', 'bitrate')).not.toHaveAttribute('data-bad')
    expect(standby.querySelector('svg[data-dash="6 4"]')).not.toBeNull() // the dashed look of its line on the charts
    expect(rowOf('o2').querySelector('svg[data-dash="solid"]')).not.toBeNull()
    expect(rowOf('o2').querySelector('svg[data-colour="var(--hop-2)"]')).not.toBeNull()
  })

  it('shows the worst open alarm of a block, and a block with only an alarm gets a row', async () => {
    const now = Math.floor(Date.now() / 1000)
    mountStrip({
      alarmTimeline: {
        intervals: { s1: [intervalFixture({ start: now - 600, end: null, state: 'open', severity: 'critical', name: 'Encoder stalled', vdcmId: 'v2', vdcmName: 'xCoder-03', entityId: 'p2', entityLabel: 'Transcode HEVC to AVC' })] },
        names: { s1: 'AP-Bot' },
      },
    })
    await strip()
    await waitFor(() => { expect(cellOf('p2', 'status')).toHaveAttribute('data-bad', 'true') })
    expect(cellOf('p2', 'status')).toHaveTextContent('Critical')
    expect(cellOf('p2', 'status')).toHaveTextContent('Encoder stalled')
    expect(cellOf('i1', 'status')).toHaveTextContent('OK')
  })

  it('takes a click on a value to its overview chart, outlines it and the block lines, scrolls, and lets go after a moment', async () => {
    mountStrip()
    await strip()
    await waitFor(() => { expect(cellOf('i2', 'bitrate')).toHaveTextContent('8 Mb/s') })
    await userEvent.click(cellOf('i2', 'bitrate'))
    const chart = document.querySelector('[data-overview="ts-bitrate"]')
    expect(scrolled).toHaveBeenCalledWith(chart, expect.objectContaining({ block: 'start' }))
    const region = screen.getByRole('region', { name: 'TS bitrate, in and out' })
    await waitFor(() => { expect(region).toHaveAttribute('data-emphasis', 'on') })
    // Only this block's line is pointed out in the legend, and the lines of the plot are drawn wider.
    const legend = within(region).getByRole('list', { name: 'TS bitrate, in and out series' })
    const pointed = within(legend).getAllByRole('button').filter((b) => b.getAttribute('data-emphasis') === 'on').map((b) => b.getAttribute('aria-label'))
    expect(pointed).toEqual(['In: UDP 233.31.1.11:50000'])
    // The other overview charts are not touched.
    expect(document.querySelector('[data-overview="cc-errors"] section[data-emphasis]')).toBeNull()
    await waitFor(() => { expect(region).not.toHaveAttribute('data-emphasis') }, { timeout: 4000 })
  })

  it('answers the keyboard: the values are buttons, reached with Tab and pressed with Enter or Space', async () => {
    mountStrip()
    await strip()
    await waitFor(() => { expect(cellOf('i1', 'cc')).toHaveTextContent('6') })
    const cell = cellOf('i1', 'cc')
    expect(cell.tagName).toBe('BUTTON')
    cell.focus()
    expect(cell).toHaveFocus()
    await userEvent.keyboard('{Enter}')
    expect(scrolled).toHaveBeenCalledTimes(1)
    expect(scrolled.mock.calls[0]?.[0]).toBe(document.querySelector('[data-overview="cc-errors"]'))
    await userEvent.keyboard(' ')
    expect(scrolled).toHaveBeenCalledTimes(2)
  })

  it('opens the section and shows its chart when no overview chart covers the value (a link)', async () => {
    const { backend } = mountStrip()
    await strip()
    await waitFor(() => { expect(cellOf('i1', 'link')).toHaveTextContent('RTT') })
    expect(screen.getByRole('button', { name: 'SRT', expanded: false })).toBeInTheDocument()
    expect(queries(backend)).toHaveLength(2)
    expect(cellOf('i1', 'link')).toHaveAccessibleName(/click to open the block section$/)
    await userEvent.click(cellOf('i1', 'link'))
    await waitFor(() => { expect(screen.getByRole('button', { name: 'SRT', expanded: true })).toBeInTheDocument() })
    // The section asks for its own charts only now that it is open, and the chart of the metric is scrolled to.
    await waitFor(() => { expect(queries(backend).some((q) => q.metrics.length === 1 && q.metrics[0] === 'srt.rtt')).toBe(true) })
    await waitFor(() => { expect(scrolled).toHaveBeenCalledWith(document.querySelector('[data-panel="srt.rtt"]'), expect.objectContaining({ block: 'start' })) })
  })

  it('sends a click on a standby leg to its section while the chart does not draw it, and to the chart once it does', async () => {
    mountStrip()
    await strip()
    await waitFor(() => { expect(cellOf('o3', 'bitrate')).toHaveTextContent('Mb/s') })
    expect(cellOf('o3', 'bitrate')).toHaveAccessibleName(/\(standby\).*click to open the block section$/)
    await userEvent.click(screen.getByRole('button', { name: 'Show standby (1)' }))
    expect(cellOf('o3', 'bitrate')).toHaveAccessibleName(/click to show on chart$/)
  })

  it('keeps showing the alarms of the blocks when the overview request fails, and says what is missing', async () => {
    const now = Math.floor(Date.now() / 1000)
    const backend = createFakeBackend({
      ...labFleet(),
      path: { paths: { s1: overviewPath() } },
      metrics: overviewMetricsOptions(),
      alarmTimeline: { intervals: { s1: [intervalFixture({ start: now - 60, end: null, state: 'open', severity: 'major', name: 'Output down', vdcmId: 'v1', vdcmName: 'Source-01', entityId: 'o1' })] }, names: { s1: 'AP-Bot' } },
    })
    backend.metrics.state.queryStatus = 400
    renderApp('/services/s1?tab=metrics', backend)
    expect(await screen.findByText(/bit rates and counts could not be loaded/)).toBeInTheDocument()
    await waitFor(() => { expect(cellOf('o1', 'status')).toHaveTextContent('Major') })
    expect(rowOf('o1').querySelectorAll('[data-strip-cell]')).toHaveLength(1)
  })

  it('still shows the chain when the path cannot be read, every block carrying and no standby tag', async () => {
    const backend = createFakeBackend({ ...labFleet(), path: { failWith: 500 }, metrics: overviewMetricsOptions() })
    renderApp('/services/s1?tab=metrics', backend)
    const region = await screen.findByRole('region', { name: 'Signal chain' }, { timeout: 8000 })
    await waitFor(() => { expect(within(region).getAllByRole('listitem').length).toBeGreaterThanOrEqual(5) })
    expect(within(region).queryByText('standby')).not.toBeInTheDocument()
    expect(cellOf('o3', 'bitrate')).not.toHaveAttribute('data-bad')
  }, 15000)

  it('is not shown for a service with a single block: it would only repeat the block section', async () => {
    const single = overviewCatalogue()
    single.hops = single.hops.slice(0, 1)
    mountStrip({}, overviewMetricsOptions(() => undefined, single))
    await screen.findByRole('heading', { level: 2, name: 'Input' })
    expect(screen.queryByRole('region', { name: 'Signal chain' })).not.toBeInTheDocument()
  })

  it('is not shown when the blocks have nothing in common to compare either', async () => {
    mount('/services/s1?tab=metrics')
    await screen.findByRole('heading', { level: 2, name: 'Input' })
    expect(screen.queryByRole('region', { name: 'Signal chain' })).not.toBeInTheDocument()
  })
})

describe('vDCM Metrics tab', () => {
  it('lists the tab and shows host and process groups against the vDCM metrics', async () => {
    const { backend } = mount('/vdcms/a?tab=metrics')
    expect(await screen.findByRole('tab', { name: 'Metrics', selected: true })).toBeInTheDocument()
    expect(await screen.findByRole('heading', { level: 2, name: 'Host' })).toBeInTheDocument()
    expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)).toEqual(['Summary', ...ALARM_HEADINGS, 'Host', 'Processes'])
    expect(await screen.findByRole('region', { name: 'CPU time by mode' })).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Memory available' })).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'Temperature' })).not.toBeInTheDocument() // no data yet
    expect(screen.queryByRole('heading', { name: 'Application' })).not.toBeInTheDocument()
    // Host is open, Processes is folded and asks for nothing.
    await waitFor(() => { expect(queries(backend)).toHaveLength(1) })
    expect(queries(backend)[0]?.subject).toEqual({ vdcmId: 'a' })
    expect(queries(backend)[0]?.metrics).toEqual(['host.cpu', 'host.mem_available'])
    expect(screen.getByRole('button', { name: 'Processes', expanded: false })).toBeInTheDocument()
    expect(backend.find('GET', /^\/vdcms\/a\/metrics$/)).toHaveLength(1)
  })

  it('draws one line per label value and uses the unit of the metric', async () => {
    mount('/vdcms/a?tab=metrics')
    const cpu = await screen.findByRole('region', { name: 'CPU time by mode' })
    await waitFor(() => { expect(within(cpu).getByRole('button', { name: 'idle' })).toBeInTheDocument() })
    expect(within(cpu).getByRole('button', { name: 'user' })).toBeInTheDocument()
    const memory = section('Memory available')
    await waitFor(() => { expect(within(within(memory).getByRole('list', { name: 'Memory available series' })).getByRole('button')).toHaveTextContent(/\d B$/) })
  })

  it('changes the range of every group together, and polls', async () => {
    const { backend, router } = mount('/vdcms/a?tab=metrics')
    await waitFor(() => { expect(queries(backend)).toHaveLength(1) })
    await openSection('Processes')
    await waitFor(() => { expect(queries(backend)).toHaveLength(2) })
    await setWindow(router, 'now-15m')
    await waitFor(() => { expect(queries(backend)).toHaveLength(4) })
    expect(queries(backend).slice(2).map((q) => q.to - q.from)).toEqual([900, 900])
  })

  it('says "History unavailable" when the catalogue cannot be loaded', async () => {
    mount('/vdcms/a?tab=metrics', metricsOptions({ vdcms: {} }))
    expect(await screen.findByRole('heading', { name: 'History unavailable' })).toBeInTheDocument()
  })

  it('is empty, not broken, when the vDCM has no host data', async () => {
    const none = vdcmCatalogue()
    none.groups = none.groups.map((g) => ({ ...g, metrics: g.metrics.map((m) => ({ ...m, available: false })) }))
    mount('/vdcms/a?tab=metrics', metricsOptions({ vdcms: { a: none } }))
    expect(await screen.findByRole('heading', { name: 'No metric history yet' })).toBeInTheDocument()
  })
})
