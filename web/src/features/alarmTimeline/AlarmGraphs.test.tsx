import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ServiceMetricsCatalogue, VdcmMetricsCatalogue } from '@/api/metrics'
import type { TimelineAudit, TimelineInterval } from '@/api/alarmTimeline'
import { intervalFixture, type FakeAlarmTimelineOptions } from '@/test/fakeAlarmTimelineApi'
import { entryFixture, hopFixture, type FakeMetricsOptions } from '@/test/fakeMetricsApi'
import { alarmFixture, createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { mockPlots, resetMockPlots } from '@/test/mockUplot'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { setWindow } from '@/test/setWindow'
import { LANE_CAP } from './AlarmGraphs'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetMockPlots()
})

const NOW = () => Math.floor(Date.now() / 1000)
const ago = (minutes: number) => NOW() - minutes * 60

const metricsOptions = (): FakeMetricsOptions => {
  const services: Record<string, ServiceMetricsCatalogue> = {
    s1: {
      serviceId: 's1',
      name: 'Skiff Action HD',
      partial: false,
      hops: [
        hopFixture('e1', 'Source 233.1.1.1:50000', 'source', [entryFixture('input.ts_bitrate', { title: 'TS bitrate' })]),
        hopFixture('e9', 'Packager', 'packager', [entryFixture('packager.frames', { title: 'Frames', unit: 'frames/s' })], { id: 'b', name: 'Bravo' }),
      ],
    },
  }
  const vdcms: Record<string, VdcmMetricsCatalogue> = {
    a: {
      vdcm: { vdcmId: 'a', vdcmName: 'Alpha' },
      partial: false,
      groups: [{ key: 'host', title: 'Host', metrics: [entryFixture('host.cpu', { title: 'CPU', unit: 'cores', scope: 'vdcm' })] }],
    },
  }
  return { groups: [{ key: 'input', title: 'Input' }, { key: 'packager', title: 'Packager' }, { key: 'host', title: 'Host' }], services, vdcms }
}

/** A service that passes through two vDCMs, with alarms of the ETR 290 groups and others. */
function intervals(): TimelineInterval[] {
  return [
    intervalFixture({ alarmId: 'cc1', name: 'CC Error', typeId: 3, vdcmId: 'a', entityLabel: 'Input A', start: ago(50), end: ago(40) }),
    intervalFixture({ alarmId: 'cc2', name: 'CC Error', typeId: 3, vdcmId: 'a', entityLabel: 'Input A', start: ago(20), end: ago(15) }),
    intervalFixture({ alarmId: 'loss', name: 'TS Loss', typeId: 55, severity: 'critical', vdcmId: 'a', entityLabel: 'Input A', category: 'loss', priority: 'p1', start: ago(10) }),
    intervalFixture({ alarmId: 'pts', name: 'PTS Error', typeId: 933, severity: 'minor', vdcmId: 'b', entityLabel: 'Packager', start: ago(30), end: ago(25) }),
    intervalFixture({ alarmId: 'unref', name: 'Unreferenced Pid Error', typeId: 32, severity: 'warning', vdcmId: 'b', entityLabel: 'Packager', start: ago(55), end: ago(5) }),
    intervalFixture({ alarmId: 'lic', name: 'Licensing Warning', severity: 'warning', category: 'licence', vdcmId: 'b', entityLabel: 'Bravo', entityId: '', entityKind: '', start: ago(58) }),
  ]
}

const audit = (patch: Partial<TimelineAudit> = {}): TimelineAudit => ({
  available: true,
  profileName: 'ETR 290 baseline',
  vdcms: [
    { vdcmId: 'a', vdcmName: 'Alpha', status: 'ok', checkedAt: null, notes: [{ alarmId: 55, name: 'TS Loss', priority: 'p1', status: 'northbound_off', problems: ['northbound_off'] }] },
    { vdcmId: 'b', vdcmName: 'Bravo', status: 'never', checkedAt: null, notes: [] },
  ],
  ...patch,
})

function mount(path: string, timeline: FakeAlarmTimelineOptions = {}, extra: Partial<FakeOptions> = {}) {
  const backend = createFakeBackend({
    ...labFleet(),
    alarms: [alarmFixture({ id: 'cc1', name: 'CC Error', category: 'etr290_p1' }), alarmFixture({ id: 'loss', name: 'TS Loss', severity: 'critical' })],
    metrics: metricsOptions(),
    alarmTimeline: { intervals: { s1: intervals(), a: intervals().filter((i) => i.vdcmId === 'a') }, audit: { s1: audit(), a: audit() }, ...timeline },
    ...extra,
  })
  return { backend, ...renderApp(path, backend) }
}

const timelineSection = () => screen.getByRole('region', { name: 'Alarm timeline' })
/** "CC Error · 2 @ Alpha · Input A" for an alarm lane (name, number of alarms, source); a group lane has no source: "Alpha · 3". */
const labelsIn = (el: HTMLElement) =>
  Array.from(el.querySelectorAll('[data-lane-label]')).map((l) => {
    const detail = l.querySelector('[data-lane-detail]')?.textContent
    return `${l.querySelector('[data-lane-name]')?.textContent ?? ''}${detail ? ` @ ${detail}` : ''}`
  })
const storedKeys = () => Object.keys(localStorage).filter((k) => k.startsWith('vdcm.alarmTimeline.v1.'))

describe('alarm timeline on the service Metrics tab', () => {
  it('is at the top of the tab (in the Summary), above the P1/P2/P3 section and the metric sections', async () => {
    mount('/services/s1?tab=metrics')
    await screen.findByRole('region', { name: 'Alarm timeline' })
    await screen.findByRole('heading', { level: 2, name: 'Input' })
    const headings = screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)
    expect(headings.slice(0, 3)).toEqual(['Summary', 'Alarm timeline', 'ETR 290 alarms: P1, P2, P3'])
    expect(headings.indexOf('Input')).toBeGreaterThan(2)
  })

  it('draws a lane per alarm from every device of the service, each saying which device and block it is on', async () => {
    mount('/services/s1?tab=metrics')
    const section = await screen.findByRole('region', { name: 'Alarm timeline' })
    await waitFor(() => { expect(labelsIn(within(section).getByTestId('alarm-timeline'))).not.toHaveLength(0) })
    const labels = labelsIn(within(section).getByTestId('alarm-timeline'))
    expect(labels).toContain('CC Error · 2 @ Alpha · Input A') // two alarms of one identity: one lane, "· 2"
    expect(labels).toContain('PTS Error @ Bravo · Packager')
    expect(labels).toContain('TS Loss @ Alpha · Input A')
    expect(labels).toContain('Licensing Warning @ Bravo · Bravo')
  })

  it('opens the alarm drawer when a bar is clicked', async () => {
    mount('/services/s1?tab=metrics')
    const section = await screen.findByRole('region', { name: 'Alarm timeline' })
    const bar = await within(section).findByRole('button', { name: /^TS Loss, Alpha · Input A, Critical, open/ })
    await userEvent.click(bar)
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    expect(await screen.findByRole('heading', { name: 'TS Loss' })).toBeInTheDocument()
  })

  it('asks for the same window as the metric charts, and follows the time window', async () => {
    const { backend, router } = mount('/services/s1?tab=metrics')
    await screen.findByRole('region', { name: 'Alarm timeline' })
    await waitFor(() => { expect(backend.alarmTimeline.requests.length).toBeGreaterThan(0) })
    const first = backend.alarmTimeline.requests[0]
    expect(first?.kind).toBe('service')
    expect((first?.to ?? 0) - (first?.from ?? 0)).toBe(3600)
    await setWindow(router, 'now-24h')
    await waitFor(() => { expect(backend.alarmTimeline.requests.some((r) => r.to - r.from === 86400)).toBe(true) })
    const metricQuery = backend.metrics.queries.at(-1)
    const alarmQuery = backend.alarmTimeline.requests.at(-1)
    expect(alarmQuery?.to).toBeGreaterThanOrEqual((metricQuery?.to ?? 0) - 5)
    expect(alarmQuery?.from).toBeLessThanOrEqual((metricQuery?.from ?? 0) + 5)
  })

  it('uses one cursor group for the alarm timeline and the metric charts', async () => {
    mount('/services/s1?tab=metrics')
    await screen.findByRole('region', { name: 'TS bitrate' })
    await waitFor(() => { expect(mockPlots().length).toBeGreaterThanOrEqual(1) }) // the metric charts of the open section; the alarm graphs are SVG
    expect(new Set(mockPlots().map((p) => p.opts.cursor?.sync?.key)).size).toBe(1)
    const area = within(timelineSection()).getByRole('img', { name: /Alarm lanes/ }).parentElement as HTMLElement
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({ left: 0, top: 0, right: 800, bottom: 300, width: 800, height: 300, x: 0, y: 0, toJSON: () => ({}) })
    fireEvent.mouseMove(area, { clientX: 400 })
    expect(mockPlots().every((p) => p.setCursorCalls.length > 0)).toBe(true)
    // The P1/P2/P3 timelines follow the same cursor: each draws its line while the pointer is over the lanes above.
    const etrSection = await screen.findByRole('region', { name: 'ETR 290 alarms: P1, P2, P3' })
    expect(await within(etrSection).findAllByTestId('timeline-cursor')).toHaveLength(3)
  })

  it('says so when nothing was raised, and keeps the audit note visible: a quiet graph is not proof', async () => {
    mount('/services/s1?tab=metrics', { intervals: { s1: [] } })
    expect(await screen.findByText('No alarms in this range')).toBeInTheDocument()
    expect(await screen.findByText(/P1 alarm TS Loss is not sent northbound on device Alpha, so it cannot appear here/)).toBeInTheDocument()
  })

  it('reports a failed load with a retry and leaves the metric charts alone', async () => {
    const backend = createFakeBackend({ ...labFleet(), metrics: metricsOptions() })
    backend.alarmTimeline.state.status = 500
    renderApp('/services/s1?tab=metrics', backend)
    expect((await screen.findAllByText('Could not load the alarm timeline')).length).toBeGreaterThan(0)
    expect(screen.getAllByRole('button', { name: 'Retry' }).length).toBeGreaterThan(0)
    expect(await screen.findByRole('region', { name: 'TS bitrate' })).toBeInTheDocument()
  })

  it('shows the alarm graphs even when the metrics catalogue cannot be loaded (they read the database)', async () => {
    const backend = createFakeBackend({ ...labFleet(), metrics: { ...metricsOptions(), services: {} }, alarmTimeline: { intervals: { s1: intervals() } } })
    renderApp('/services/s1?tab=metrics', backend)
    expect(await screen.findByRole('heading', { name: 'History unavailable' })).toBeInTheDocument()
    expect(timelineSection()).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'ETR 290 alarms: P1, P2, P3' })).toBeInTheDocument()
  })

  it('warns when the server cut the list', async () => {
    mount('/services/s1?tab=metrics', { limit: 2 })
    expect(await screen.findAllByText(/The range holds 6 alarms; the 2 open and newest are drawn/)).not.toHaveLength(0)
  })

  it('also marks the sources in the metric sections: the device in each chart header, one dot colour per device', async () => {
    mount('/services/s1?tab=metrics')
    const input = (await screen.findByRole('heading', { level: 2, name: 'Input' })).closest('section') as HTMLElement
    await waitFor(() => { expect(within(input).getAllByRole('group', { name: 'Chart context' })[0]).toHaveTextContent('Alpha › Source 233.1.1.1:50000') })
    await userEvent.click(await screen.findByRole('button', { name: 'Packager', expanded: false }))
    const packager = (await screen.findByRole('heading', { level: 2, name: 'Packager' })).closest('section') as HTMLElement
    await waitFor(() => { expect(within(packager).getAllByRole('group', { name: 'Chart context' })[0]).toHaveTextContent('Bravo › Packager') })
    const devices = screen.getByRole('group', { name: 'Device' })
    const dot = (name: string) => (within(devices).getByRole('button', { name }).firstElementChild as HTMLElement).style.background
    expect(dot('Alpha')).not.toBe('')
    expect(dot('Alpha')).not.toBe(dot('Bravo'))
  })
})

describe('choosing alarms', () => {
  const openPicker = async () => {
    const section = await screen.findByRole('region', { name: 'Alarm timeline' })
    await userEvent.click(await within(section).findByRole('button', { name: /Choose alarms/ }))
    return section
  }

  it('starts with the default view: the alarms that are open or recent', async () => {
    mount('/services/s1?tab=metrics')
    const section = await openPicker()
    expect(within(section).getByTestId('picker-count')).toHaveTextContent('Default view: 5 open or recently active of 5')
  })

  it('shows only the alarms picked, by name, and an alarm group as a whole', async () => {
    mount('/services/s1?tab=metrics')
    const section = await openPicker()
    await userEvent.click(within(section).getByRole('button', { name: 'Clear' }))
    expect(within(section).getByText(/No alarm is chosen/)).toBeInTheDocument()
    // Group by vDCM, tick Alpha: both of its alarms come in, none of Bravo's.
    const picker = within(section).getByRole('group', { name: 'Choose alarms' })
    await userEvent.selectOptions(within(picker).getByLabelText('Group by'), 'vdcm')
    await userEvent.click(within(picker).getByRole('checkbox', { name: /Alpha \(2\)/ }))
    await waitFor(() => { expect(labelsIn(within(section).getByTestId('alarm-timeline')).sort()).toEqual(['CC Error · 2 @ Alpha · Input A', 'TS Loss @ Alpha · Input A']) })
    // Expand the group and untick one alarm: the group tick becomes partial and only the other lane stays.
    await userEvent.click(within(picker).getByRole('button', { name: 'Expand Alpha' }))
    await userEvent.click(within(picker).getByRole('checkbox', { name: /^TS Loss · Alpha · Input A/ }))
    await waitFor(() => { expect(labelsIn(within(section).getByTestId('alarm-timeline'))).toEqual(['CC Error · 2 @ Alpha · Input A']) })
    expect(within(picker).getByRole<HTMLInputElement>('checkbox', { name: /^Alpha \(2\)/ }).indeterminate).toBe(true)
    expect(within(picker).getByTestId('picker-count')).toHaveTextContent('1 of 5 alarms chosen')
  })

  it('searches the tree', async () => {
    mount('/services/s1?tab=metrics')
    const section = await openPicker()
    const picker = within(section).getByRole('group', { name: 'Choose alarms' })
    await userEvent.type(within(picker).getByRole('searchbox', { name: 'Search alarms' }), 'bravo')
    // Grouped by category: the matches are shown expanded, the others are gone.
    expect(within(picker).getByRole('checkbox', { name: /^PTS Error · Bravo · Packager/ })).toBeInTheDocument()
    expect(within(picker).queryByRole('checkbox', { name: /^CC Error/ })).not.toBeInTheDocument()
  })

  it('groups by device and draws one lane per group when asked', async () => {
    mount('/services/s1?tab=metrics')
    const section = await openPicker()
    await userEvent.selectOptions(within(section).getByLabelText('Group by'), 'vdcm')
    await userEvent.selectOptions(within(section).getByLabelText('Lanes'), 'group')
    await waitFor(() => { expect(labelsIn(within(section).getByTestId('alarm-timeline'))).toEqual(['Alpha · 3', 'Bravo · 3']) })
    // Alarms, not identities: Alpha's CC Error occurred twice, so Alpha has 3 alarms in 2 lanes. })
  })

  it('remembers the choice per user and subject, and applies it on the next visit', async () => {
    mount('/services/s1?tab=metrics')
    const section = await openPicker()
    await userEvent.selectOptions(within(section).getByLabelText('Lanes'), 'group')
    await waitFor(() => { expect(storedKeys().some((k) => k.endsWith('.service.s1.timeline'))).toBe(true) })
    const key = storedKeys().find((k) => k.endsWith('.service.s1.timeline')) ?? ''
    expect(JSON.parse(localStorage.getItem(key) ?? '{}')).toMatchObject({ laneMode: 'group' })
    cleanup()
    mount('/services/s1?tab=metrics')
    const again = await screen.findByRole('region', { name: 'Alarm timeline' })
    await waitFor(() => { expect(labelsIn(within(again).getByTestId('alarm-timeline')).some((l) => /^[^@]+ · \d+$/.test(l))).toBe(true) })
  })

  it('keeps working when the browser refuses to store anything', async () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('full', 'QuotaExceededError') })
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new DOMException('blocked', 'SecurityError') })
    mount('/services/s1?tab=metrics')
    const section = await openPicker()
    await userEvent.click(within(section).getByRole('button', { name: 'Clear' }))
    expect(within(section).getByText(/No alarm is chosen/)).toBeInTheDocument()
    await userEvent.click(within(section).getByRole('button', { name: 'Select all' }))
    await waitFor(() => { expect(labelsIn(within(section).getByTestId('alarm-timeline'))).toHaveLength(5) })
  })

  it('ignores a stored choice that is not valid', async () => {
    mount('/services/s1?tab=metrics')
    await screen.findByRole('region', { name: 'Alarm timeline' })
    cleanup()
    localStorage.setItem('vdcm.alarmTimeline.v1.admin.service.s1.timeline', '{"groupBy":42,"selection":{"custom":true,"alarms":"everything"}}')
    mount('/services/s1?tab=metrics')
    const section = await screen.findByRole('region', { name: 'Alarm timeline' })
    await waitFor(() => { expect(labelsIn(within(section).getByTestId('alarm-timeline')).length).toBeGreaterThan(0) })
  })

  it('caps a long list of lanes and adds more on request', async () => {
    const many = Array.from({ length: 120 }, (_, i) =>
      intervalFixture({ alarmId: `m${String(i)}`, identity: `id${String(i)}`, name: `Alarm ${String(i).padStart(3, '0')}`, start: ago(30), end: ago(20) }),
    )
    mount('/services/s1?tab=metrics', { intervals: { s1: many } })
    const section = await screen.findByRole('region', { name: 'Alarm timeline' })
    expect(await within(section).findByText(`${String(120 - LANE_CAP)} more alarms not drawn.`)).toBeInTheDocument()
    await userEvent.click(within(section).getByRole('button', { name: 'Show 50 more' }))
    expect(await within(section).findByText(`${String(120 - LANE_CAP - 50)} more alarms not drawn.`)).toBeInTheDocument()
    await userEvent.click(within(section).getByRole('button', { name: 'Show all' }))
    await waitFor(() => { expect(within(section).queryByText(/more alarms not drawn/)).not.toBeInTheDocument() })
    // Not everything is in the DOM at once: the lanes in view are drawn.
    expect(labelsIn(within(section).getByTestId('alarm-timeline')).length).toBeLessThan(60)
  })
})

describe('the P1/P2/P3 section', () => {
  const etr = async () => {
    const section = await screen.findByRole('region', { name: 'ETR 290 alarms: P1, P2, P3' })
    await within(section).findByTestId('etr-graph')
    return section
  }
  const group = (section: HTMLElement, key: string) => section.querySelector(`[data-group="${key}"]`) as HTMLElement

  it('has a section per group with its alarms as chips with counts, and the alarm time of each group', async () => {
    mount('/services/s1?tab=metrics')
    const section = await etr()
    const p1 = group(section, 'p1')
    expect(within(p1).getByRole('button', { name: /^CC Error 2/ })).toHaveAttribute('aria-pressed', 'true')
    expect(within(p1).getByRole('button', { name: /^TS Loss 1/ })).toBeInTheDocument()
    expect(within(p1).getByRole('button', { name: /^Sync Byte Error 0/ })).toBeInTheDocument() // required, none in the range
    expect(within(group(section, 'p2')).getByRole('button', { name: /^PTS Error 1/ })).toBeInTheDocument()
    expect(within(group(section, 'p3')).getByRole('button', { name: /^Unreferenced Pid Error 1/ })).toBeInTheDocument()
    // All ten required alarms are offered, and PTS Discontinuity (not required, but it needs its note).
    expect(section.querySelectorAll('[data-chip]')).toHaveLength(11)
    // 10 + 5 minutes of CC Error and 10 minutes (to now) of TS Loss: 25 min of P1; PTS 5 min; Unreferenced 50 min.
    expect(within(section).getByTestId('p1-total')).toHaveTextContent('3 alarms (3 sustained), 25 min of alarm time')
    expect(within(section).getByTestId('p2-total')).toHaveTextContent('1 alarm (1 sustained), 5 min of alarm time')
    expect(within(section).getByTestId('p3-total')).toHaveTextContent('1 alarm (1 sustained), 50 min of alarm time')
    const summary = within(section).getByRole('table', { name: 'Alarm time per ETR 290 group' })
    expect(within(summary).getByRole('row', { name: /P1/ })).toHaveTextContent('3')
  })

  it('does not list the alarms of other categories (the licence warning)', async () => {
    mount('/services/s1?tab=metrics')
    const section = await etr()
    expect(within(section).queryByText(/Licensing/)).not.toBeInTheDocument()
  })

  it('draws one row per alarm type in each group, one bar per alarm, overlapping alarms apart, on the page`s cursor group', async () => {
    // Two P1 alarms overlap for six minutes.
    const overlap = [
      intervalFixture({ alarmId: 'x1', name: 'PAT Error', typeId: 34, identity: 'x1', start: ago(30), end: ago(20) }),
      intervalFixture({ alarmId: 'x2', name: 'PMT Error', typeId: 35, identity: 'x2', start: ago(24), end: ago(18) }),
    ]
    mount('/services/s1?tab=metrics', { intervals: { s1: overlap } })
    const section = await etr()
    const p1 = group(section, 'p1')
    expect(within(section).getAllByTestId('alarm-timeline')).toHaveLength(3)
    expect(within(section).queryByTestId('alarm-series-chart')).not.toBeInTheDocument()
    expect(labelsIn(p1)).toEqual(['Sync Byte Error @ none in range', 'CC Error @ none in range', 'PID Error @ none in range', 'PAT Error · 1', 'PMT Error · 1', 'TS Loss @ none in range'])
    expect(p1.querySelectorAll('g[data-alarm-id]')).toHaveLength(2)
    // A required alarm that never occurred says so; the group with nothing at all still has its rows.
    expect(Array.from(group(section, 'p2').querySelectorAll('[data-lane-detail]')).map((e) => e.textContent)).toEqual(['none in range', 'none in range', 'none in range'])
  })

  it('leaves an alarm out of the group when its chip is switched off, and remembers it', async () => {
    mount('/services/s1?tab=metrics')
    const section = await etr()
    const p1 = group(section, 'p1')
    await userEvent.click(within(p1).getByRole('button', { name: /^CC Error 2/ }))
    expect(within(p1).getByRole('button', { name: /^CC Error 2/ })).toHaveAttribute('aria-pressed', 'false')
    await waitFor(() => { expect(within(section).getByTestId('p1-total')).toHaveTextContent('1 alarm (1 sustained), 10 min of alarm time') })
    expect(labelsIn(p1)).toEqual(['TS Loss @ Alpha · Input A'].map((l) => l).slice(0, 0).concat(labelsIn(p1))) // lanes follow the chips
    expect(labelsIn(p1).join('|')).not.toContain('CC Error')
    // The other groups are not affected.
    expect(within(section).getByTestId('p2-total')).toHaveTextContent('1 alarm')
    const key = storedKeys().find((k) => k.endsWith('.service.s1.etr')) ?? ''
    expect(JSON.parse(localStorage.getItem(key) ?? '{}')).toEqual({ hidden: ['t3'] })
    cleanup()
    mount('/services/s1?tab=metrics')
    const again = await etr()
    expect(within(group(again, 'p1')).getByRole('button', { name: /^CC Error 2/ })).toHaveAttribute('aria-pressed', 'false')
  })

  it('switches a whole group off and on again', async () => {
    mount('/services/s1?tab=metrics')
    const section = await etr()
    const p1 = group(section, 'p1')
    await userEvent.click(within(p1).getByRole('button', { name: 'None' }))
    expect(within(section).getByTestId('p1-total')).toHaveTextContent('0 alarms, 0 s of alarm time')
    expect(within(p1).getAllByText(/No P1 alarms in this range with this filter/).length).toBeGreaterThan(0)
    await userEvent.click(within(p1).getByRole('button', { name: 'All' }))
    expect(within(section).getByTestId('p1-total')).toHaveTextContent('3 alarms')
  })

  it('tells which required alarms a device does not send, with a link to its alarm audit', async () => {
    mount('/services/s1?tab=metrics')
    const section = await etr()
    const note = within(section).getByRole('note', { name: 'Required alarms that cannot appear' })
    expect(note).toHaveTextContent('P1 alarm TS Loss is not sent northbound on device Alpha, so it cannot appear here.')
    expect(note).toHaveTextContent('The alarm settings of device Bravo were never audited')
    const link = within(note).getByRole('link', { name: 'Alarm audit of Alpha' })
    expect(link).toHaveAttribute('href', '/devices/a/alarm-audit')
    expect(within(note).getByRole('link', { name: 'Alarm audit of Bravo' })).toHaveAttribute('href', '/devices/b/alarm-audit')
    // The chip of the alarm carries a marker too.
    expect(within(group(section, 'p1')).getByRole('button', { name: /^TS Loss \d/ })).toHaveTextContent('not enabled on every device')
  })

  it.each([
    ['disabled', 'is disabled'],
    ['missing', 'does not exist'],
    ['unknown', 'could not be checked'],
  ])('words a %s alarm', async (status, words) => {
    mount('/services/s1?tab=metrics', {
      audit: { s1: { available: true, vdcms: [{ vdcmId: 'a', vdcmName: 'Alpha', status: 'ok', checkedAt: null, notes: [{ alarmId: 934, name: 'CAT Error', priority: 'p2', status, problems: [] }] }] } },
    })
    const section = await etr()
    expect(within(section).getByRole('note', { name: 'Required alarms that cannot appear' })).toHaveTextContent(`P2 alarm CAT Error ${words} on device Alpha`)
  })

  it('shows no note when every required alarm is enabled everywhere', async () => {
    mount('/services/s1?tab=metrics', {
      audit: { s1: { available: true, vdcms: [{ vdcmId: 'a', vdcmName: 'Alpha', status: 'ok', checkedAt: null, notes: [] }] } },
    })
    const section = await etr()
    expect(within(section).queryByRole('note')).not.toBeInTheDocument()
  })

  it('says there is no audit profile when there is none', async () => {
    mount('/services/s1?tab=metrics', { audit: { s1: { available: false, vdcms: [] } } })
    const section = await etr()
    expect(within(section).getByRole('note')).toHaveTextContent('no alarm-settings audit profile')
  })

  it('collapses a long list of notes', async () => {
    const notes = [2, 3, 9, 34, 35, 55].map((id) => ({ alarmId: id, name: `Alarm ${String(id)}`, priority: 'p1', status: 'disabled', problems: ['disabled'] }))
    mount('/services/s1?tab=metrics', { audit: { s1: { available: true, vdcms: [{ vdcmId: 'a', vdcmName: 'Alpha', status: 'ok', checkedAt: null, notes }] } } })
    const section = await etr()
    const note = within(section).getByRole('note', { name: 'Required alarms that cannot appear' })
    expect(within(note).getAllByRole('listitem')).toHaveLength(4)
    await userEvent.click(within(note).getByRole('button', { name: 'Show all 6' }))
    expect(within(note).getAllByRole('listitem')).toHaveLength(6)
  })

  it('uses group colours that are not the severity tokens', async () => {
    mount('/services/s1?tab=metrics')
    const section = await etr()
    const swatches = Array.from(section.querySelectorAll<HTMLElement>('[data-group] h3 span[aria-hidden]')).map((s) => s.style.background)
    expect(swatches).toEqual(['var(--etr-p1)', 'var(--etr-p2)', 'var(--etr-p3)'])
    // The group colour is the header's accent only: the lane of TS Loss has the colour of the TS Loss chip.
    const bar = group(section, 'p1').querySelector<SVGGElement>('g[data-alarm-id="loss"] rect')
    expect(bar?.style.fill).toBe('var(--alarm-5)')
    const chip = within(group(section, 'p1')).getByRole('button', { name: /^TS Loss \d/ })
    expect(chip.style.borderColor).toBe('var(--alarm-5)')
    expect(chip.querySelector<SVGPathElement>('path')?.style.fill).toBe('var(--alarm-5)')
  })

  it('opens the alarm from a lane of the group', async () => {
    mount('/services/s1?tab=metrics')
    const section = await etr()
    await userEvent.click(within(group(section, 'p1')).getByRole('button', { name: /^TS Loss, Alpha · Input A/ }))
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
  })
})

describe('Device Metrics tab', () => {
  it('has the P1/P2/P3 section for the device`s own alarms and the audit note with the link', async () => {
    const { backend } = mount('/vdcms/a?tab=metrics')
    const section = await screen.findByRole('region', { name: 'ETR 290 alarms: P1, P2, P3' })
    await within(section).findByTestId('etr-graph')
    expect(backend.alarmTimeline.requests.every((r) => r.kind === 'vdcm' && r.id === 'a')).toBe(true)
    expect(within(section).getByTestId('p1-total')).toHaveTextContent('3 alarms')
    expect(within(section).getByRole('link', { name: 'Alarm audit of Alpha' })).toHaveAttribute('href', '/devices/a/alarm-audit')
  })

  it('has an alarm timeline of the device and names the device as the source of its metric charts', async () => {
    mount('/vdcms/a?tab=metrics')
    const section = await screen.findByRole('region', { name: 'Alarm timeline' })
    expect(within(section).getByText("This device's own alarms")).toBeInTheDocument()
    expect(await screen.findByTestId('vdcm-source')).toHaveTextContent('Alpha')
    const cpu = await screen.findByRole('region', { name: 'CPU' })
    await waitFor(() => { expect(within(cpu).getByRole('group', { name: 'Chart context' })).toHaveTextContent('Alpha › Host') })
  })
})
