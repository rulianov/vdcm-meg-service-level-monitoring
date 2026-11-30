import '@/test/xyflow'
import { act, cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { intervalFixture } from '@/test/fakeAlarmTimelineApi'
import { EXPLORER_SERVICE, explorerMetricsOptions } from '@/test/explorerFixtures'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { mockPlots, resetMockPlots } from '@/test/mockUplot'
import { OVERVIEW_SERVICE, overviewMetricsOptions, overviewPath } from '@/test/overviewFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { CHART_HEIGHT } from '../MetricChart'

// Each test mounts the whole application with its charts; give them room when the suite runs in parallel.
vi.setConfig({ testTimeout: 20_000 })

afterEach(() => {
  vi.unstubAllGlobals()
  resetMockPlots()
})

/*
 * The focus view of every chart of the service and device Metrics tabs, and the page of a chart (`/chart/...`). The charts are
 * the real ones, from the fake monitor of test/explorerFixtures.ts (the sections and panels the server sends) and
 * test/overviewFixtures.ts (the overview of a service whose blocks can be compared).
 */

const NOW = () => Math.floor(Date.now() / 1000)
const ago = (minutes: number) => NOW() - minutes * 60

const timeline = () => ({
  intervals: {
    [EXPLORER_SERVICE]: [
      intervalFixture({ alarmId: 'cc1', name: 'CC Error', typeId: 3, vdcmId: 'a', entityLabel: 'Input A', start: ago(50), end: ago(40) }),
      intervalFixture({ alarmId: 'loss', name: 'TS Loss', typeId: 55, severity: 'critical', vdcmId: 'a', entityLabel: 'Input A', start: ago(10) }),
    ],
    a: [intervalFixture({ alarmId: 'dev1', name: 'CC Error', typeId: 3, vdcmId: 'a', entityLabel: 'Input A', start: ago(30), end: ago(20) })],
  },
  names: { [EXPLORER_SERVICE]: 'AP-Bot', a: 'Alpha' },
})

const mount = (path: string, extra: Partial<FakeOptions> = {}) => {
  const backend = createFakeBackend({ ...labFleet(), metrics: explorerMetricsOptions(), alarmTimeline: timeline(), ...extra })
  return { backend, ...renderApp(path, backend) }
}
type Mounted = ReturnType<typeof mount>

const SERVICE = `/services/${EXPLORER_SERVICE}?tab=metrics`
const FOCUS_HEIGHT = () => window.innerHeight - 250
const live = () => mockPlots().filter((p) => !p.destroyed)
const search = (m: Mounted) => m.router.state.location.search as Record<string, unknown>
const timelineRequests = (m: Mounted) => m.backend.find('GET', /alarm-timeline/).length

describe('service Metrics tab: the alarm timeline', () => {
  it('has an Expand button; the focus view shows only the timeline with its picker, from the data already loaded', async () => {
    const m = mount(SERVICE)
    const expand = await screen.findByRole('button', { name: 'Expand Alarm timeline' })
    await screen.findAllByRole('region', { name: 'Alarm lanes' })
    const before = timelineRequests(m)
    expect(before).toBeGreaterThan(0)
    await userEvent.click(expand)
    const dialog = await screen.findByRole('dialog', { name: 'Alarm timeline' })
    expect(within(dialog).getByRole('region', { name: 'Alarm timeline' })).toBeInTheDocument()
    expect(within(dialog).getByRole('region', { name: 'Alarm lanes' })).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Choose alarms' })).toBeInTheDocument()
    // The overlay holds only this graph: not the ETR groups, not a metric chart.
    expect(within(dialog).queryByRole('region', { name: 'Input TS Bitrates' })).not.toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
    // No second request, and no second drawer.
    expect(timelineRequests(m)).toBe(before)
    expect(search(m).focus).toBe('alarm-timeline')
  })

  it('keeps the picker choices of the focus view in the page, and closes with Esc to the Expand button', async () => {
    mount(SERVICE)
    const expand = await screen.findByRole('button', { name: 'Expand Alarm timeline' })
    await userEvent.click(expand)
    const dialog = await screen.findByRole('dialog', { name: 'Alarm timeline' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Choose alarms' }))
    expect(within(dialog).getByRole('button', { name: 'Choose alarms', expanded: true })).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    await waitFor(() => { expect(expand).toHaveFocus() })
    // The one picker button is the page's: the section state is held above the copy in the overlay.
    expect(screen.getByRole('button', { name: 'Choose alarms', expanded: true })).toBeInTheDocument()
  })

  it('opens the alarm drawer from a bar in the focus view, above it; Esc closes the drawer first and the focus view after', async () => {
    const m = mount(`${SERVICE}&focus=alarm-timeline`)
    const dialog = await screen.findByRole('dialog', { name: 'Alarm timeline' })
    const bar = await waitFor(() => {
      const el = dialog.querySelector<SVGGElement>('[data-alarm-id="cc1"]')
      if (!el) throw new Error('no bar yet')
      return el
    })
    await userEvent.click(bar)
    // Two dialogs; the first is hidden from assistive technology while the drawer, the newer, is open.
    await waitFor(() => { expect(screen.getAllByRole('dialog', { hidden: true })).toHaveLength(2) })
    expect(screen.queryByRole('dialog', { name: 'Alarm timeline' })).not.toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.getAllByRole('dialog', { hidden: true })).toHaveLength(1) })
    expect(await screen.findByRole('dialog', { name: 'Alarm timeline' })).toBeInTheDocument()
    expect(search(m).focus).toBe('alarm-timeline')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('links to its own page for this service, with the window of the tab and where it came from', async () => {
    mount(`${SERVICE}&from=now-6h`)
    await userEvent.click(await screen.findByRole('button', { name: 'Expand Alarm timeline' }))
    const link = within(await screen.findByRole('dialog')).getByRole('link', { name: 'Open in new tab' })
    const href = new URL(link.getAttribute('href') ?? '', 'http://x')
    expect(href.pathname).toBe(`/chart/service/${EXPLORER_SERVICE}/alarm-timeline`)
    expect(Object.fromEntries(href.searchParams)).toEqual({ from: 'now-6h', tab: 'metrics' })
    expect(link).toHaveAttribute('target', '_blank')
  })

  it('opens at once for a reload with the chart in the address, and the browser Back button closes it', async () => {
    const m = mount(`${SERVICE}&focus=alarm-timeline`)
    expect(await screen.findByRole('dialog', { name: 'Alarm timeline' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(search(m).focus).toBeUndefined()
    // Opened from the page this time: Back is what closes it.
    await userEvent.click(screen.getByRole('button', { name: 'Expand Alarm timeline' }))
    await screen.findByRole('dialog')
    act(() => {
      m.router.history.back()
    })
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(search(m).focus).toBeUndefined()
  })
})

describe('service Metrics tab: ETR 290 groups', () => {
  it.each(['P1', 'P2', 'P3'])('has an Expand button on the %s graph, and the focus view shows that group alone with its chips', async (group) => {
    mount(SERVICE)
    await userEvent.click(await screen.findByRole('button', { name: `Expand ETR 290 ${group}` }))
    const dialog = await screen.findByRole('dialog', { name: `ETR 290 ${group}` })
    expect(within(dialog).getByRole('region', { name: group })).toBeInTheDocument()
    expect(within(dialog).getByRole('region', { name: `${group} alarms` })).toBeInTheDocument()
    expect(within(dialog).getByRole('group', { name: `${group} alarms to include` })).toBeInTheDocument()
    // One group only: the other two are not in the overlay.
    for (const other of ['P1', 'P2', 'P3'].filter((g) => g !== group)) expect(within(dialog).queryByRole('region', { name: other })).not.toBeInTheDocument()
  })

  it('keeps the chips of the focus view in the page: hiding an alarm in the overlay hides it behind it too', async () => {
    mount(SERVICE)
    await userEvent.click(await screen.findByRole('button', { name: 'Expand ETR 290 P1' }))
    const dialog = await screen.findByRole('dialog', { name: 'ETR 290 P1' })
    const chips = (el: HTMLElement) => within(within(el).getByRole('group', { name: 'P1 alarms to include', hidden: true })).getByRole('button', { name: /^CC Error/, hidden: true })
    const chip = chips(dialog)
    expect(chip).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(chip)
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(chips(screen.getByRole('region', { name: 'P1' }))).toHaveAttribute('aria-pressed', 'false')
  })
})

describe('service Metrics tab: the charts of the sections', () => {
  it('has an Expand button on a line chart; the focus view is the same chart, as high as the window, from the data already loaded', async () => {
    const m = mount(SERVICE)
    const chart = await screen.findByRole('region', { name: 'Input TS Bitrates' })
    await waitFor(() => { expect(live().some((p) => p.opts.series[1]?.paths === undefined && p.size.height === CHART_HEIGHT)).toBe(true) })
    const requests = m.backend.metrics.queries.length
    const legend = (el: HTMLElement) => within(within(el).getByRole('list', { name: 'Input TS Bitrates series', hidden: true })).getAllByRole('button', { hidden: true }).map((b) => b.getAttribute('aria-label'))
    const pageLegend = legend(chart)
    expect(pageLegend.length).toBeGreaterThan(1)
    await userEvent.click(within(chart).getByRole('button', { name: 'Expand Input TS Bitrates' }))
    const dialog = await screen.findByRole('dialog', { name: 'Input TS Bitrates' })
    expect(legend(within(dialog).getByRole('region', { name: 'Input TS Bitrates' }))).toEqual(pageLegend)
    await waitFor(() => { expect(live().some((p) => p.opts.height === FOCUS_HEIGHT())).toBe(true) })
    expect(m.backend.metrics.queries).toHaveLength(requests)
    expect(search(m).focus).toBe('panel:ts-cc-bitrate')
  })

  it('has one on a dot chart and on the donuts beside it, each opening its own chart', async () => {
    mount(SERVICE)
    const errors = await screen.findByRole('region', { name: 'CC Errors' })
    await userEvent.click(within(errors).getByRole('button', { name: 'Expand CC Errors' }))
    const dialog = await screen.findByRole('dialog', { name: 'CC Errors' })
    expect(within(dialog).getByRole('img', { name: /dot chart/ })).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    const donut = screen.getByRole('region', { name: 'CC Err / Src' })
    await userEvent.click(within(donut).getByRole('button', { name: 'Expand CC Err / Src' }))
    const big = await screen.findByRole('dialog', { name: 'CC Err / Src' })
    expect(within(big).getByRole('list', { name: 'CC Err / Src, ranked' })).toBeInTheDocument()
    const ring = within(big).getByRole('img', { name: /CC Err \/ Src: .* in the range/ })
    expect(Number(ring.getAttribute('width'))).toBeGreaterThanOrEqual(260)
  })

  it('opens the section and the chart for an address with a chart of a folded section, behind "More charts"', async () => {
    mount(`${SERVICE}&focus=panel%3Asrt-in-connected`)
    // The state timeline "Connection Up" is a more-tier chart of the folded "SRT · Input" section.
    const dialog = await screen.findByRole('dialog', { name: 'Connection Up' })
    expect(within(dialog).getByRole('region', { name: 'Connection Up' })).toBeInTheDocument()
    await waitFor(() => { expect(within(dialog).getAllByRole('img').length).toBeGreaterThan(0) })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(screen.getByRole('button', { name: 'SRT · Input', expanded: true })).toBeInTheDocument()
    // The button the dialog was opened from is on the page, behind it.
    expect(await screen.findByRole('button', { name: 'Expand Connection Up' })).toBeInTheDocument()
  })

  it('draws the bars and the state timelines of the sections with a button too', async () => {
    mount(SERVICE)
    await userEvent.click(await screen.findByRole('button', { name: 'SRT · Output', expanded: false }))
    const bars = await screen.findByRole('region', { name: 'Up Time' })
    await userEvent.click(within(bars).getByRole('button', { name: 'Expand Up Time' }))
    const dialog = await screen.findByRole('dialog', { name: 'Up Time' })
    await waitFor(() => { expect(dialog.querySelector('[data-bar]')).not.toBeNull() })
    expect(dialog.querySelector('[data-bar]')?.parentElement).toHaveClass('h-6')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    const state = await screen.findByRole('region', { name: 'Connection Up (Current state)' })
    expect(within(state).getByRole('button', { name: 'Expand Connection Up (Current state)' })).toBeInTheDocument()
  })
})

describe('service Metrics tab: the overview', () => {
  const mountOverview = (path = `/services/${OVERVIEW_SERVICE}?tab=metrics`) => {
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { [OVERVIEW_SERVICE]: overviewPath() } }, metrics: overviewMetricsOptions() })
    return { backend, ...renderApp(path, backend) }
  }

  it('has an Expand button on an overview chart; the focus view holds the chart with its chips, and only the page keeps data-overview', async () => {
    const m = mountOverview()
    const overview = await screen.findByRole('region', { name: 'Service overview' })
    const chart = await within(overview).findByRole('region', { name: 'TS bitrate, in and out' })
    const requests = m.backend.metrics.queries.length
    await userEvent.click(within(chart).getByRole('button', { name: 'Expand TS bitrate, in and out' }))
    const dialog = await screen.findByRole('dialog', { name: 'TS bitrate, in and out' })
    const big = within(dialog).getByRole('region', { name: 'TS bitrate, in and out' })
    expect(within(within(big).getByRole('list', { name: 'TS bitrate, in and out series' })).getAllByRole('button').length).toBeGreaterThan(2)
    expect(document.querySelectorAll('[data-overview="ts-bitrate"]')).toHaveLength(1)
    expect(dialog.querySelector('[data-overview]')).toBeNull()
    expect(search(m).focus).toBe('overview:ts-bitrate')
    expect(m.backend.metrics.queries).toHaveLength(requests)
    await waitFor(() => { expect(live().some((p) => p.opts.height === FOCUS_HEIGHT())).toBe(true) })
  })
})

describe('device Metrics tab', () => {
  it('has the Expand button on the alarm timeline, the ETR groups and the host charts, linking to the device', async () => {
    mount('/devices/a?tab=metrics&sec=host-cpu')
    await userEvent.click(await screen.findByRole('button', { name: 'Expand Alarm timeline' }))
    const dialog = await screen.findByRole('dialog', { name: 'Alarm timeline' })
    expect(within(dialog).getByRole('link', { name: 'Open in new tab' }).getAttribute('href')).toMatch(/^\/chart\/device\/a\/alarm-timeline\?/)
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    const load = await screen.findByRole('region', { name: 'CPU Load' })
    await userEvent.click(within(load).getByRole('button', { name: 'Expand CPU Load' }))
    const big = await screen.findByRole('dialog', { name: 'CPU Load' })
    expect(within(big).getByRole('link', { name: 'Open in new tab' }).getAttribute('href')).toMatch(/^\/chart\/device\/a\/panel%3Ahost-cpu-load\?/)
  })
})

describe('the page of a chart', () => {
  const page = (kind: string, id: string, chart: string, query = '?from=now-6h') => `/chart/${kind}/${id}/${encodeURIComponent(chart)}${query}`

  it('shows one chart of a service large, with the window of the address, a Back link to the tab and no Expand button', async () => {
    const m = mount(page('service', EXPLORER_SERVICE, 'panel:ts-cc-bitrate'))
    expect(await screen.findByRole('heading', { level: 1, name: 'Input TS Bitrates' })).toBeInTheDocument()
    const chart = await screen.findByRole('region', { name: 'Input TS Bitrates' })
    expect(within(within(chart).getByRole('list', { name: 'Input TS Bitrates series' })).getAllByRole('button').length).toBeGreaterThan(1)
    expect(screen.queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
    await waitFor(() => { expect(live().some((p) => p.opts.height === FOCUS_HEIGHT())).toBe(true) })
    // The window of the address: six hours, live.
    const q = m.backend.metrics.queries.find((x) => x.metrics.includes('input.ts_bitrate'))
    expect(q).toBeDefined()
    expect((q?.to ?? 0) - (q?.from ?? 0)).toBe(6 * 3600)
    expect(screen.getByTestId('metrics-window')).toHaveTextContent(/6 h/)
    const back = screen.getByRole('link', { name: 'Back to Metrics' })
    expect(back.getAttribute('href')).toBe(`/services/${EXPLORER_SERVICE}?tab=metrics&from=now-6h`)
    // Only this chart is on the page: no sections, no other chart.
    expect(screen.queryByRole('region', { name: 'CC Errors' })).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Summary' })).not.toBeInTheDocument()
  })

  it('comes back after a reload: the same address draws the same chart', async () => {
    mount(page('service', EXPLORER_SERVICE, 'panel:ts-cc-bitrate'))
    await screen.findByRole('region', { name: 'Input TS Bitrates' })
    cleanup()
    resetMockPlots()
    mount(page('service', EXPLORER_SERVICE, 'panel:ts-cc-bitrate'))
    expect(await screen.findByRole('heading', { level: 1, name: 'Input TS Bitrates' })).toBeInTheDocument()
    expect(await screen.findByRole('region', { name: 'Input TS Bitrates' })).toBeInTheDocument()
  })

  it('goes back to the tab the chart was opened from', async () => {
    mount(page('device', 'a', 'panel:host-cpu-load', '?tab=health&from=now-1h'))
    expect(await screen.findByRole('heading', { level: 1, name: 'CPU Load' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Back to Health' }).getAttribute('href')).toBe('/devices/a?tab=health&from=now-1h')
  })

  it('shows a frozen window of the address as it is', async () => {
    const m = mount(page('service', EXPLORER_SERVICE, 'panel:ts-cc-bitrate', '?from=2026-11-07T08:00:00Z&to=2026-11-07T10:00:00Z'))
    await screen.findByRole('region', { name: 'Input TS Bitrates' })
    await waitFor(() => { expect(m.backend.metrics.queries.some((q) => q.metrics.includes('input.ts_bitrate'))).toBe(true) })
    const q = m.backend.metrics.queries.find((x) => x.metrics.includes('input.ts_bitrate'))
    expect(q?.from).toBe(Date.parse('2026-11-07T08:00:00Z') / 1000)
    expect(q?.to).toBe(Date.parse('2026-11-07T10:00:00Z') / 1000)
  })

  it('shows a donut, a dot chart and a state timeline of a section, each from its panel id', async () => {
    mount(page('service', EXPLORER_SERVICE, 'panel:ts-cc-errors-src'))
    expect(await screen.findByRole('heading', { level: 1, name: 'CC Err / Src' })).toBeInTheDocument()
    expect(await screen.findByRole('list', { name: 'CC Err / Src, ranked' })).toBeInTheDocument()
    cleanup()
    mount(page('service', EXPLORER_SERVICE, 'panel:ts-cc-errors'))
    expect(await screen.findByRole('img', { name: /dot chart/ })).toBeInTheDocument()
    cleanup()
    mount(page('service', EXPLORER_SERVICE, 'panel:srt-in-connected'))
    expect(await screen.findByRole('heading', { level: 1, name: 'Connection Up' })).toBeInTheDocument()
    await waitFor(() => { expect(document.querySelector('[data-state]')).not.toBeNull() })
  })

  it('shows the alarm timeline and one ETR group of a service, and of a device', async () => {
    mount(page('service', EXPLORER_SERVICE, 'alarm-timeline'))
    expect(await screen.findByRole('heading', { level: 1, name: 'Alarm timeline' })).toBeInTheDocument()
    expect(await screen.findByRole('region', { name: 'Alarm lanes' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
    cleanup()
    mount(page('device', 'a', 'etr:p1'))
    expect(await screen.findByRole('heading', { level: 1, name: 'ETR 290 P1' })).toBeInTheDocument()
    expect(await screen.findByRole('region', { name: 'P1' })).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'P2' })).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Back to Metrics' }).getAttribute('href')).toMatch(/^\/devices\/a\?tab=metrics/)
  })

  it('shows a chart of the service overview', async () => {
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { [OVERVIEW_SERVICE]: overviewPath() } }, metrics: overviewMetricsOptions() })
    renderApp(page('service', OVERVIEW_SERVICE, 'overview:ts-bitrate'), backend)
    expect(await screen.findByRole('heading', { level: 1, name: 'TS bitrate, in and out' })).toBeInTheDocument()
    const chart = await screen.findByRole('region', { name: 'TS bitrate, in and out' })
    expect(within(within(chart).getByRole('list', { name: 'TS bitrate, in and out series' })).getAllByRole('button').length).toBeGreaterThan(2)
  })

  describe('says "Chart not found", with a way back', () => {
    it('for a chart the service does not have', async () => {
      mount(page('service', EXPLORER_SERVICE, 'panel:nope', '?tab=metrics&from=now-1h'))
      expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
      expect(screen.getByText(/There is no chart “panel:nope” for this service/)).toBeInTheDocument()
      expect(screen.getByRole('link', { name: 'Back to Metrics' }).getAttribute('href')).toBe(`/services/${EXPLORER_SERVICE}?tab=metrics&from=now-1h`)
    })

    it('for an id that is no chart at all, an ETR group that does not exist, and an overview chart the service does not have', async () => {
      mount(page('service', EXPLORER_SERVICE, 'banana'))
      expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
      expect(screen.getByRole('link', { name: 'Back to Metrics' })).toBeInTheDocument()
      cleanup()
      mount(page('service', EXPLORER_SERVICE, 'etr:p9'))
      expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
      cleanup()
      mount(page('service', EXPLORER_SERVICE, 'overview:nothing'))
      expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
    })

    it('for a chart of the wrong subject: an overview chart of a device, a catalogue metric of a service', async () => {
      mount(page('device', 'a', 'overview:ts-bitrate'))
      expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
      expect(screen.getByRole('link', { name: 'Back to Metrics' }).getAttribute('href')).toMatch(/^\/devices\/a\?tab=metrics/)
      cleanup()
      mount(page('service', EXPLORER_SERVICE, 'metric:input.ts_bitrate'))
      expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
    })

    it('for a service that does not exist, and for a subject that is neither a service nor a device (back to Overview)', async () => {
      mount(page('service', 'zzz', 'panel:ts-cc-bitrate'))
      expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
      expect(screen.getByText(/does not exist/)).toBeInTheDocument()
      cleanup()
      mount(page('thing', 'a', 'panel:ts-cc-bitrate'))
      expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
      expect(screen.getByRole('link', { name: 'Go to Overview' }).getAttribute('href')).toMatch(/^\/(\?|$)/)
      expect(screen.queryByRole('link', { name: /Back to/ })).not.toBeInTheDocument()
    })
  })
})
