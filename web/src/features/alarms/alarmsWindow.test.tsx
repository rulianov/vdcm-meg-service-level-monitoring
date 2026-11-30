import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alarmFixture, createFakeBackend } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { validateServiceDetailSearch } from '@/features/services/search'
import { validateDetailSearch } from '@/features/vdcms/search'

/*
 * The shared time window as the time filter of the Alarms page, its Incidents view and the Alarms tabs of a service and a
 * vDCM; the "jump to this alarm's time" links. The Incidents view has its own cases in IncidentsView.test.tsx.
 */

const originalTz = process.env.TZ
beforeEach(() => {
  localStorage.clear()
  sessionStorage.clear()
  process.env.TZ = 'Europe/Berlin' // winter: UTC+1 on the fixtures' dates
})
afterEach(() => {
  vi.unstubAllGlobals()
  if (originalTz === undefined) delete process.env.TZ
  else process.env.TZ = originalTz
})

const FROZEN = 'from=2026-11-05T19:05:00Z&to=2026-11-05T19:30:00Z'
// Operators get a checkbox column first, so the name is in the third cell.
const names = () => screen.getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('gridcell')[2]?.querySelector('button')?.textContent)
const rowOf = (name: string) => screen.getByRole('row', { name: new RegExp(name) })
const alarmRequests = (backend: ReturnType<typeof createFakeBackend>) => backend.requests.filter((r) => r.path === '/alarms')

describe('Alarms page: the shared window is the time filter', () => {
  it('a live window sends `from` = now minus its length, no `to`, state All, and says so in words', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/alarms?from=now-1h', backend)
    await screen.findByText('TS Loss')
    const req = alarmRequests(backend).filter((r) => r.query.has('from')).at(-1)
    const from = Date.parse(req?.query.get('from') ?? '')
    expect(from).toBeGreaterThan(Date.now() - 3_600_000 - 10_000)
    expect(from).toBeLessThan(Date.now() - 3_600_000 + 10_000)
    expect(req?.query.has('to')).toBe(false)
    expect(req?.query.get('state')).toBe('all')
    // The open ones count; the one that cleared on 2026-11-05 is out of the last hour.
    expect(names()).toEqual(['TS Loss', 'PTS Error', 'Licensing Warning'])
    expect(screen.getByTestId('time-window-note')).toHaveTextContent('Alarms active in the last 1 h (live)')
    expect(router.state.location.search).toEqual({ from: 'now-1h' }) // the page did not write its own keys
    // No preset row or custom form of its own any more: one control, the pill in the header.
    expect(screen.queryByRole('group', { name: 'Time range' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Custom' })).not.toBeInTheDocument()
  })

  it('a frozen window sends both ends (overlap semantics) and is described in the zone of the top bar', async () => {
    const backend = createFakeBackend(labFleet())
    renderApp(`/alarms?${FROZEN}`, backend)
    await screen.findByText('Input bitrate low')
    const req = alarmRequests(backend).at(-1)
    expect(req?.query.get('from')).toBe('2026-11-05T19:05:00Z')
    expect(req?.query.get('to')).toBe('2026-11-05T19:30:00Z')
    expect(req?.query.get('state')).toBe('all')
    // Open at any time in the window: the one open 19:00 to 19:10 and the one open since 18:00; the ones raised at 20:50 are not.
    expect(names()).toEqual(['Input bitrate low', 'Licensing Warning'])
    // The default zone is local (Berlin, UTC+1): 20:05 to 20:30. The toggle changes the words and not the URL.
    const note = screen.getByTestId('time-window-note')
    expect(note).toHaveTextContent(/Alarms active between 05 Nov 20:05 and 20:30 Local, \d+ (h|d) ago, frozen/)
    await userEvent.click(screen.getByRole('button', { name: /Time zone: local/ }))
    await waitFor(() => { expect(screen.getByTestId('time-window-note')).toHaveTextContent(/between 05 Nov 19:05 and 19:30 UTC, /) })
    expect(note.textContent).not.toContain('Local')
  })

  it('keeps the state the user chose, and "Open" stays in the URL while a window is set', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp(`/alarms?state=cleared&${FROZEN}`, backend)
    await screen.findByText('Input bitrate low')
    expect(alarmRequests(backend).at(-1)?.query.get('state')).toBe('cleared')
    expect(names()).toEqual(['Input bitrate low'])

    await userEvent.selectOptions(screen.getByLabelText('State'), 'Open')
    await waitFor(() => { expect(names()).toEqual(['Licensing Warning']) })
    expect(router.state.location.search).toMatchObject({ state: 'open', from: '2026-11-05T19:05:00Z' })
    expect(screen.getByLabelText('State')).toHaveDisplayValue('Open')
    expect(alarmRequests(backend).at(-1)?.query.has('state')).toBe(false) // the server's default is open
  })

  it('shows the State as All when a window is carried in without one, and clears back to Open without it', async () => {
    renderApp(`/alarms?${FROZEN}`, createFakeBackend(labFleet()))
    await screen.findByText('Input bitrate low')
    expect(screen.getByLabelText('State')).toHaveDisplayValue('All')
  })

  it('says that no window is set and the list is what is open now', async () => {
    renderApp('/alarms', createFakeBackend(labFleet()))
    await screen.findByText('TS Loss')
    expect(screen.getByTestId('time-window-note')).toHaveTextContent('No time window: showing what is open now')
    expect(screen.queryByRole('button', { name: 'Show open now' })).not.toBeInTheDocument()
  })

  it('"Show open now" releases the window and the state in one step, and keeps the other filters', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp(`/alarms?${FROZEN}&severity=%5B%22warning%22%5D`, backend)
    await screen.findByText('Input bitrate low')
    await userEvent.click(screen.getByRole('button', { name: 'Show open now' }))
    await waitFor(() => { expect(names()).toEqual(['Licensing Warning']) })
    expect(router.state.location.search).toEqual({ severity: ['warning'] })
    const req = alarmRequests(backend).at(-1)
    expect(req?.query.has('from')).toBe(false)
    expect(req?.query.has('state')).toBe(false)
    expect(screen.getByTestId('time-window-note')).toHaveTextContent('No time window')
    expect(screen.getByLabelText('State')).toHaveDisplayValue('Open')
  })

  it('reads an old `range=` link as the shared window and rewrites the address (history replace)', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/alarms?range=24h&severity=%5B%22minor%22%5D', backend)
    await screen.findByText('PTS Error')
    expect(router.state.location.search).toEqual({ severity: ['minor'], from: 'now-24h' })
    expect(screen.getByTestId('time-window-note')).toHaveTextContent('Alarms active in the last 24 h (live)')
    expect(alarmRequests(backend).every((r) => !r.query.has('range'))).toBe(true)
  })

  it('a live window from the Metrics tab carries into Alarms through the sidebar; a frozen one too', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/services/s1?tab=metrics&from=now-6h', backend)
    const user = userEvent.setup()
    await user.click(await screen.findByRole('link', { name: 'Alarms' }))
    await screen.findByRole('grid', { name: 'Alarms' })
    expect(router.state.location.search).toMatchObject({ from: 'now-6h' })
    expect(screen.getByTestId('time-window-note')).toHaveTextContent('in the last 6 h (live)')
    expect(alarmRequests(backend).at(-1)?.query.get('state')).toBe('all')
  })

  it('a frozen window from a service Metrics tab carries into Alarms', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp(`/services/s1?tab=metrics&${FROZEN}`, backend)
    await userEvent.click(await screen.findByRole('link', { name: 'Alarms' }))
    await screen.findByRole('grid', { name: 'Alarms' })
    expect(router.state.location.search).toMatchObject({ from: '2026-11-05T19:05:00Z', to: '2026-11-05T19:30:00Z' })
    expect(screen.getByTestId('time-window-note')).toHaveTextContent('frozen')
    await waitFor(() => { expect(alarmRequests(backend).at(-1)?.query.get('to')).toBe('2026-11-05T19:30:00Z') })
  })

  it('limits the list to a service from the link ("Alarms in this window") and a chip removes it', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp(`/alarms?serviceId=s1&${FROZEN}`, backend)
    await screen.findByText('Input bitrate low')
    expect(alarmRequests(backend).at(-1)?.query.get('serviceId')).toBe('s1')
    expect(names()).toEqual(['Input bitrate low']) // al1 is not in the window; al4 belongs to s1
    expect(await screen.findByTestId('service-filter-chip')).toHaveTextContent('Skiff Action HD')
    await userEvent.click(screen.getByRole('button', { name: /Remove the service filter/ }))
    await waitFor(() => { expect(router.state.location.search).not.toHaveProperty('serviceId') })
    await waitFor(() => { expect(names()).toEqual(['Input bitrate low', 'Licensing Warning']) })
  })

  it('the acknowledge-all dialog names the window it will use', async () => {
    renderApp(`/alarms?${FROZEN}&state=all`, createFakeBackend(labFleet()))
    await screen.findByText('Input bitrate low')
    await userEvent.click(screen.getByRole('button', { name: /Acknowledge all matching/ }))
    expect(await screen.findByRole('dialog')).toHaveTextContent('active in window: 05 Nov 20:05–20:30 Local')
  })
})

describe('Alarms tabs of a service and a vDCM take the window', () => {
  it('the service Alarms tab sends from and to, notes the window and has "Show open now"', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp(`/services/s1?tab=alarms&${FROZEN}`, backend)
    const grid = await screen.findByRole('grid', { name: 'Service alarms' })
    await waitFor(() => { expect(within(grid).getByText('Input bitrate low')).toBeInTheDocument() })
    const req = alarmRequests(backend).at(-1)
    expect(req?.query.get('serviceId')).toBe('s1')
    expect(req?.query.get('from')).toBe('2026-11-05T19:05:00Z')
    expect(req?.query.get('to')).toBe('2026-11-05T19:30:00Z')
    expect(screen.getByTestId('time-window-note')).toHaveTextContent(/Alarms active between 05 Nov 20:05 and 20:30 Local/)

    await userEvent.click(screen.getByRole('button', { name: 'Show open now' }))
    await waitFor(() => { expect(router.state.location.search).toEqual({ tab: 'alarms' }) })
    await waitFor(() => { expect(alarmRequests(backend).at(-1)?.query.has('from')).toBe(false) })
    expect(alarmRequests(backend).at(-1)?.query.get('state')).toBe('open')
    expect(screen.queryByTestId('time-window-note')).not.toBeInTheDocument()
  })

  it('without a window the service tab is as before: no note, any state', async () => {
    const backend = createFakeBackend(labFleet())
    renderApp('/services/s1?tab=alarms', backend)
    await screen.findByRole('grid', { name: 'Service alarms' })
    expect(screen.queryByTestId('time-window-note')).not.toBeInTheDocument()
    expect(alarmRequests(backend).at(-1)?.query.get('state')).toBe('all')
    expect(alarmRequests(backend).at(-1)?.query.has('from')).toBe(false)
  })

  it('the vDCM Alarms tab shows All states in a window unless the user chose one, and "Show open now" resets that', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/vdcms/a?tab=alarms&from=now-6h', backend)
    await screen.findByRole('grid', { name: 'Alarms on this device' })
    await waitFor(() => { expect(alarmRequests(backend).some((r) => r.query.get('state') === 'all' && r.query.get('vdcmId') === 'a' && r.query.has('from'))).toBe(true) })
    expect(screen.getByTestId('time-window-note')).toHaveTextContent('in the last 6 h (live)')
    expect(screen.getByLabelText('State')).toHaveDisplayValue('All')

    await userEvent.click(screen.getByRole('button', { name: 'Show open now' }))
    await waitFor(() => { expect(router.state.location.search).toEqual({ tab: 'alarms' }) })
    await waitFor(() => { expect(screen.getByLabelText('State')).toHaveDisplayValue('Open') })
    expect(alarmRequests(backend).at(-1)?.query.has('from')).toBe(false)
  })

  it('the vDCM tab keeps the state the user chose', async () => {
    const backend = createFakeBackend(labFleet())
    renderApp(`/vdcms/a?tab=alarms&${FROZEN}`, backend)
    await screen.findByRole('grid', { name: 'Alarms on this device' })
    await userEvent.selectOptions(screen.getByLabelText('State'), 'Cleared')
    await waitFor(() => { expect(alarmRequests(backend).at(-1)?.query.get('state')).toBe('cleared') })
    expect(alarmRequests(backend).at(-1)?.query.get('to')).toBe('2026-11-05T19:30:00Z')
  })
})

describe("Jump to this alarm's time", () => {
  const hrefOf = (el: HTMLElement) => new URL(el.getAttribute('href') ?? '', 'http://x')

  it('a table row links to the metrics of the vDCM for an alarm with no service, with a frozen window around a cleared alarm', async () => {
    const options = labFleet()
    options.alarms = [alarmFixture({ id: 'c1', name: 'Input bitrate low', state: 'cleared', openedAt: '2026-11-05T19:00:00Z', clearedAt: '2026-11-05T19:10:00Z' })]
    const { router } = renderApp('/alarms?state=all', createFakeBackend(options))
    await screen.findByText('Input bitrate low')
    const link = within(rowOf('Input bitrate low')).getByRole('link', { name: /Jump to this alarm's time/ })
    const url = hrefOf(link)
    expect(url.pathname).toBe('/devices/a')
    // 10 minutes long: the padding is the 5 minute minimum on each side.
    expect(Object.fromEntries(url.searchParams)).toEqual({ tab: 'metrics', from: '2026-11-05T18:55:00Z', to: '2026-11-05T19:15:00Z', at: '2026-11-05T19:00:00Z', alarm: 'c1' })

    await userEvent.click(link)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/devices/a') })
    expect(router.state.location.search).toEqual({ tab: 'metrics', from: '2026-11-05T18:55:00Z', to: '2026-11-05T19:15:00Z', at: '2026-11-05T19:00:00Z', alarm: 'c1' })
    expect(await screen.findByRole('button', { name: /Time window: Frozen/ })).toBeInTheDocument() // the header pill shows it
  })

  it('opens the service of the alarm, not the drawer, and an open alarm ends its window now', async () => {
    const { router } = renderApp('/alarms', createFakeBackend(labFleet()))
    await screen.findByText('TS Loss')
    const before = Date.now()
    const link = within(rowOf('TS Loss')).getByRole('link', { name: /Jump to this alarm's time/ })
    const url = hrefOf(link)
    expect(url.pathname).toBe('/services/s1')
    expect(url.searchParams.get('at')).toBe('2026-11-05T20:55:00Z')
    expect(url.searchParams.get('alarm')).toBe('al1')
    expect(Date.parse(url.searchParams.get('to') ?? '')).toBeGreaterThan(before - 5_000)
    expect(Date.parse(url.searchParams.get('to') ?? '')).toBeLessThan(Date.now() + 5_000)
    await userEvent.click(link)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s1') })
    expect(router.state.location.search).toMatchObject({ tab: 'metrics', alarm: 'al1' })
    expect(screen.queryByRole('dialog', { name: 'TS Loss' })).not.toBeInTheDocument() // the click did not open the drawer on the way
  })

  it('an alarm that affects several services offers a small menu to pick the service', async () => {
    const options = labFleet()
    options.alarmServices = {
      al3: [
        { id: 's2', name: 'ULTRA Champions League', health: 'WARNING' },
        { id: 's3', name: 'Halcyon Channel', health: 'OK' },
      ],
    }
    const { router } = renderApp('/alarms', createFakeBackend(options))
    await screen.findByText('PTS Error')
    const trigger = within(rowOf('PTS Error')).getByRole('button', { name: /Jump to this alarm's time: choose a service/ })
    await userEvent.click(trigger)
    const menu = await screen.findByRole('menu')
    const items = within(menu).getAllByRole('menuitem')
    expect(items.map((i) => i.textContent)).toEqual(['ULTRA Champions League', 'Halcyon Channel'])
    expect(hrefOf(items[1] as HTMLElement).pathname).toBe('/services/s3')
    await userEvent.click(items[1] as HTMLElement)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s3') })
    expect(router.state.location.search).toMatchObject({ tab: 'metrics', alarm: 'al3', at: '2026-11-05T20:50:00Z' })
  })

  it('the alarm drawer has the same link and closes itself when it is followed', async () => {
    const { router } = renderApp('/alarms?alarm=al1', createFakeBackend(labFleet()))
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    const link = await within(drawer).findByRole('link', { name: /Jump to this alarm's time/ })
    expect(hrefOf(link).pathname).toBe('/services/s1')
    await userEvent.click(link)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s1') })
    expect(router.state.location.search).toMatchObject({ tab: 'metrics', alarm: 'al1' })
  })

  it('the detail pages keep `at` and `alarm` on the Metrics tab only, and drop a junk `at`', () => {
    const search = { tab: 'metrics', at: '2026-11-05T20:55:00Z', alarm: 'al1' }
    expect(validateServiceDetailSearch(search)).toEqual(search)
    expect(validateDetailSearch(search)).toEqual(search)
    expect(validateServiceDetailSearch({ ...search, at: 'nonsense' })).toEqual({ tab: 'metrics', alarm: 'al1' })
    expect(validateDetailSearch({ ...search, at: 'nonsense' })).toEqual({ tab: 'metrics', alarm: 'al1' })
    expect(validateServiceDetailSearch({ ...search, tab: 'path' })).toEqual({ tab: 'path' })
    expect(validateDetailSearch({ ...search, tab: 'alarms' })).toEqual({ tab: 'alarms' })
  })
})
