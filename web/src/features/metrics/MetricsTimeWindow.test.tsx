import '@/test/xyflow'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Annotation, ServiceMetricsCatalogue, VdcmMetricsCatalogue } from '@/api/metrics'
import { intervalFixture } from '@/test/fakeAlarmTimelineApi'
import { entryFixture, hopFixture, type FakeMetricsOptions } from '@/test/fakeMetricsApi'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { mockPlots, resetMockPlots, type lastPlot } from '@/test/mockUplot'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { setWindow } from '@/test/setWindow'

afterEach(() => {
  vi.unstubAllGlobals()
  resetMockPlots()
})

/*
 * The Metrics tabs and the shared time window: the links to the alarms of the same window and scope, the marker that
 * "Jump to this alarm's time" leaves (`at`, `alarm`) and its removal, and the popover of a click on an incident mark.
 */

const FROZEN = { from: '2026-11-07T08:00:00Z', to: '2026-11-07T09:00:00Z' }
const AT = '2026-11-07T08:30:00Z'

const serviceCatalogue = (): ServiceMetricsCatalogue => ({
  serviceId: 's1',
  name: 'Skiff Action HD',
  partial: false,
  hops: [hopFixture('e1', 'Source 233.1.1.1:50000', 'source', [entryFixture('input.ts_bitrate', { title: 'TS bitrate' })])],
})
const vdcmCatalogue = (): VdcmMetricsCatalogue => ({
  vdcm: { vdcmId: 'a', vdcmName: 'Alpha' },
  partial: false,
  groups: [{ key: 'host', title: 'Host', metrics: [entryFixture('host.cpu', { title: 'CPU time', unit: 'cores', kind: 'rate', scope: 'vdcm' })] }],
})
const metrics = (annotations: Annotation[] = []): FakeMetricsOptions => ({
  groups: [{ key: 'input', title: 'Input' }, { key: 'host', title: 'Host' }],
  services: { s1: serviceCatalogue() },
  vdcms: { a: vdcmCatalogue() },
  annotations,
})

/** The alarm of the marker: 08:25 to 08:35 on 7 Nov, on the service and on its vDCM. */
const markedAlarm = () => intervalFixture({ alarmId: 'al-marked', name: 'PTS Error', identity: 'pts', start: '2026-11-07T08:25:00Z', end: '2026-11-07T08:35:00Z' })
const otherAlarm = () => intervalFixture({ alarmId: 'al-other', name: 'CC Error', identity: 'cc', start: '2026-11-07T08:40:00Z', end: '2026-11-07T08:45:00Z' })

function mount(path: string, annotations: Annotation[] = []) {
  const intervals = [markedAlarm(), otherAlarm()]
  const backend = createFakeBackend({ ...labFleet(), metrics: metrics(annotations), alarmTimeline: { intervals: { s1: intervals, a: intervals } } })
  return { backend, ...renderApp(path, backend) }
}

const search = (router: ReturnType<typeof mount>['router']) => router.state.location.search as Record<string, string | undefined>
const hrefOf = (name: string) => new URL(screen.getByRole<HTMLAnchorElement>('link', { name }).href, 'http://x')
/** The line charts of the tab (the alarm graphs of the P1 to P3 groups are drawn with uPlot too, as steps). */
const charts = () => mockPlots().filter((p) => !p.destroyed && p.opts.series[1]?.paths === undefined)
const alarmWords = (plot: ReturnType<typeof lastPlot>) => {
  plot.ctx.fillText.mockClear()
  plot.fire('draw')
  return plot.ctx.fillText.mock.calls.map((c) => c[0] as string).filter((t) => t === 'alarm')
}

describe('"Alarms in this window" on the Metrics tab', () => {
  it('links to the alarms of the service, with the window of the URL', async () => {
    mount(`/services/s1?tab=metrics&from=${FROZEN.from}&to=${FROZEN.to}`)
    await screen.findByRole('region', { name: 'TS bitrate' })
    const url = hrefOf('Alarms in this window')
    expect(url.pathname).toBe('/alarms')
    expect(url.searchParams.get('serviceId')).toBe('s1')
    expect(url.searchParams.get('vdcmId')).toBeNull()
    expect(url.searchParams.get('from')).toBe(FROZEN.from)
    expect(url.searchParams.get('to')).toBe(FROZEN.to)
  })

  it('names the default hour when the tab has no window, so the Alarms page does not answer "open now"', async () => {
    mount('/services/s1?tab=metrics')
    await screen.findByRole('region', { name: 'TS bitrate' })
    const url = hrefOf('Alarms in this window')
    expect(url.searchParams.get('serviceId')).toBe('s1')
    expect(url.searchParams.get('from')).toBe('now-1h')
  })

  it('carries a live window and opens the Alarms page on the same scope and window', async () => {
    const { router } = mount('/services/s1?tab=metrics&from=now-6h')
    await screen.findByRole('region', { name: 'TS bitrate' })
    expect(hrefOf('Alarms in this window').searchParams.get('from')).toBe('now-6h')
    await userEvent.click(screen.getByRole('link', { name: 'Alarms in this window' }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/alarms') })
    expect(search(router)).toMatchObject({ serviceId: 's1', from: 'now-6h' })
  })

  it('links to the alarms of the vDCM on the vDCM tab', async () => {
    const { router } = mount(`/vdcms/a?tab=metrics&from=${FROZEN.from}&to=${FROZEN.to}`)
    await screen.findByRole('region', { name: 'CPU time' })
    const url = hrefOf('Alarms in this window')
    expect(url.searchParams.get('vdcmId')).toBe('a')
    expect(url.searchParams.get('serviceId')).toBeNull()
    expect(url.searchParams.get('from')).toBe(FROZEN.from)
    await userEvent.click(screen.getByRole('link', { name: 'Alarms in this window' }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/alarms') })
    expect(search(router)).toMatchObject({ vdcmId: 'a', from: FROZEN.from, to: FROZEN.to })
  })
})

describe('the alarm marker on the Metrics tab', () => {
  const jump = `/services/s1?tab=metrics&from=${FROZEN.from}&to=${FROZEN.to}&at=${AT}&alarm=al-marked`

  it('draws the line with the word "alarm" on the charts and the alarm graphs, and outlines the alarm in them', async () => {
    mount(jump)
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(charts().length).toBeGreaterThan(0) })
    for (const plot of charts()) expect(alarmWords(plot)).toEqual(['alarm'])
    // The alarm timeline and each ETR 290 group draw the dashed line and the label.
    await waitFor(() => { expect(document.querySelector('g[data-alarm-id="al-marked"]')).not.toBeNull() })
    expect(screen.getAllByTestId('alarm-marker').length).toBeGreaterThanOrEqual(1)
    const timeline = screen.getByRole('region', { name: 'Alarm timeline' })
    const bar = within(timeline).getByRole('button', { name: /^PTS Error.*the alarm you jumped here from$/ })
    expect(bar).toHaveAttribute('data-marked', 'true')
    expect(within(timeline).getByRole('button', { name: /^CC Error/ })).not.toHaveAttribute('data-marked')
    expect(within(timeline).getAllByText(/Holds the alarm you jumped here from/)).toHaveLength(1)
    expect(screen.getByTestId('marker-note')).toHaveTextContent('Marker "alarm" 2026-11-07')
  })

  it('draws the marker on the vDCM tab too', async () => {
    mount(`/vdcms/a?tab=metrics&from=${FROZEN.from}&to=${FROZEN.to}&at=${AT}&alarm=al-marked`)
    await screen.findByRole('region', { name: 'CPU time' })
    await waitFor(() => { expect(charts().length).toBeGreaterThan(0) })
    expect(alarmWords(charts()[0] as ReturnType<typeof lastPlot>)).toEqual(['alarm'])
    expect(screen.getByTestId('marker-note')).toBeInTheDocument()
  })

  it('"Clear marker" takes at and alarm out of the URL, keeps the window and the tab, and wipes the marks', async () => {
    const { router } = mount(jump)
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(charts().length).toBeGreaterThan(0) })
    await userEvent.click(screen.getByRole('button', { name: 'Clear marker' }))
    await waitFor(() => { expect(search(router).at).toBeUndefined() })
    expect(search(router)).toMatchObject({ tab: 'metrics', ...FROZEN })
    expect(search(router).alarm).toBeUndefined()
    expect(screen.queryByTestId('marker-note')).not.toBeInTheDocument()
    await waitFor(() => { expect(screen.queryByTestId('alarm-marker')).not.toBeInTheDocument() })
    for (const plot of charts()) expect(alarmWords(plot)).toEqual([])
    expect(document.querySelector('[data-marked]')).toBeNull()
  })

  it('says when the window has moved away from the marker, and still lets it be cleared', async () => {
    const { router } = mount(jump)
    await screen.findByRole('region', { name: 'TS bitrate' })
    await setWindow(router, '2026-11-06T08:00:00Z', '2026-11-06T09:00:00Z')
    await waitFor(() => { expect(screen.getByTestId('marker-note')).toHaveTextContent('outside the window shown') })
    expect(screen.queryByTestId('alarm-marker')).not.toBeInTheDocument()
    expect(search(router).at).toBe(AT)
    expect(screen.getByRole('button', { name: 'Clear marker' })).toBeInTheDocument()
  })

  it('keeps the marker when the window is changed or a chart is zoomed', async () => {
    const { router } = mount(jump)
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(charts().length).toBeGreaterThan(0) })
    const plot = charts()[0] as ReturnType<typeof lastPlot>
    plot.select = { left: 250, top: 0, width: 250, height: 100 }
    act(() => { plot.fire('setSelect') })
    await waitFor(() => { expect(search(router).from).not.toBe(FROZEN.from) })
    expect(search(router)).toMatchObject({ at: AT, alarm: 'al-marked' })
  })

  it('does not show a marker for an `at` that is not an instant', async () => {
    mount(`/services/s1?tab=metrics&from=${FROZEN.from}&to=${FROZEN.to}&at=soon&alarm=al-marked`)
    await screen.findByRole('region', { name: 'TS bitrate' })
    expect(screen.queryByTestId('marker-note')).not.toBeInTheDocument()
  })
})

describe('a click on an incident mark', () => {
  // Incident 08:20 to 08:40 in a window 08:00 to 09:00: x = 333..667 of the 1000 px mock plot.
  const incident: Annotation = { from: '2026-11-07T08:20:00Z', to: '2026-11-07T08:40:00Z', incidentId: 'inc-7', severity: 'critical', title: 'Input lost on Source-01', state: 'cleared' }
  const frozen = `/services/s1?tab=metrics&from=${FROZEN.from}&to=${FROZEN.to}`

  async function clickMark() {
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(charts().length).toBeGreaterThan(0) })
    const [from, to] = (charts()[0] as ReturnType<typeof lastPlot>).xRange()
    const x = (Date.parse('2026-11-07T08:30:00Z') / 1000 - from) / (to - from) * 1000
    fireEvent.click(within(screen.getByRole('region', { name: 'TS bitrate' })).getByRole('img', { name: /TS bitrate/ }), { clientX: x, clientY: 3 })
    return screen.findByRole('dialog', { name: 'Incident Input lost on Source-01' })
  }

  it('opens a popover with the incident and two links', async () => {
    const { router } = mount(frozen, [incident])
    const popover = await clickMark()
    expect(popover).toHaveTextContent('Critical incident')
    const open = within(popover).getByRole('link', { name: 'Open incident' })
    expect(new URL((open as HTMLAnchorElement).href, 'http://x').searchParams.get('incident')).toBe('inc-7')
    expect(new URL((open as HTMLAnchorElement).href, 'http://x').searchParams.get('view')).toBe('incidents')
    expect(new URL((open as HTMLAnchorElement).href, 'http://x').searchParams.get('from')).toBe(FROZEN.from)
    const alarms = within(popover).getByRole('link', { name: 'Alarms in this window' })
    const url = new URL((alarms as HTMLAnchorElement).href, 'http://x')
    expect(url.pathname).toBe('/alarms')
    expect(url.searchParams.get('serviceId')).toBe('s1')
    expect(url.searchParams.get('to')).toBe(FROZEN.to)
    await userEvent.click(open)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/alarms') })
    expect(search(router)).toMatchObject({ view: 'incidents', incident: 'inc-7' })
    expect(screen.queryByRole('dialog', { name: 'Incident Input lost on Source-01' })).not.toBeInTheDocument()
  })

  it('closes with Escape and with the close button, and moves the focus to the first link', async () => {
    mount(frozen, [incident])
    const popover = await clickMark()
    expect(within(popover).getByRole('link', { name: 'Open incident' })).toHaveFocus()
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('dialog', { name: /^Incident/ })).not.toBeInTheDocument()
    await clickMark()
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog', { name: /^Incident/ })).not.toBeInTheDocument()
  })

  it('opens the alarms of the vDCM from a vDCM chart', async () => {
    mount(`/vdcms/a?tab=metrics&from=${FROZEN.from}&to=${FROZEN.to}`, [incident])
    await screen.findByRole('region', { name: 'CPU time' })
    await waitFor(() => { expect(charts().length).toBeGreaterThan(0) })
    const [from, to] = (charts()[0] as ReturnType<typeof lastPlot>).xRange()
    const x = (Date.parse('2026-11-07T08:30:00Z') / 1000 - from) / (to - from) * 1000
    fireEvent.click(within(screen.getByRole('region', { name: 'CPU time' })).getByRole('img', { name: /CPU time/ }), { clientX: x, clientY: 3 })
    const popover = await screen.findByRole('dialog', { name: 'Incident Input lost on Source-01' })
    expect(new URL(within(popover).getByRole<HTMLAnchorElement>('link', { name: 'Alarms in this window' }).href, 'http://x').searchParams.get('vdcmId')).toBe('a')
  })
})
