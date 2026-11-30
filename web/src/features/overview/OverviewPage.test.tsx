import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { overviewQuery } from '@/api/overview'
import { createFakeBackend, serviceFixture, urlOf } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const tile = (name: RegExp) => screen.getByRole('link', { name })

describe('Overview', () => {
  it('shows the counters, each linking to the filtered service list', async () => {
    renderApp('/', createFakeBackend(labFleet()))
    await screen.findByRole('heading', { name: 'Overview' })
    await waitFor(() => { expect(tile(/^ALARM/)).toHaveTextContent('1') })
    const counters = screen.getByRole('group', { name: 'Health counters' })
    expect(within(counters).getByRole('link', { name: /^Services/ })).toHaveTextContent('4')
    expect(tile(/^WARNING/)).toHaveTextContent('1')
    expect(tile(/^OK/)).toHaveTextContent('1')
    expect(tile(/^UNKNOWN/)).toHaveTextContent('0 in maintenance')
    expect(tile(/^Devices down/)).toHaveTextContent('1 up · 0 degraded · 2 total')
    expect(tile(/^Open alarms/)).toHaveTextContent('3') // al1, al2, al3
    expect(tile(/^ALARM/)).toHaveAttribute('href', expect.stringContaining('/services?state='))
    expect(tile(/^Devices down/)).toHaveAttribute('href', '/devices')
    expect(tile(/^Open alarms/)).toHaveAttribute('href', '/alarms?state=open') // not the window's default of every state
    expect(screen.getByText('Last update')).toBeInTheDocument()
  })

  it('opens Services filtered by the clicked state', async () => {
    const { router } = renderApp('/', createFakeBackend(labFleet()))
    await userEvent.click(await screen.findByRole('link', { name: /^WARNING/ }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services') })
    expect(router.state.location.search).toEqual({ state: ['WARNING'] })
    expect(await screen.findByRole('link', { name: 'ULTRA Champions League' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Halcyon Channel' })).not.toBeInTheDocument()
  })

  it('lists the unhealthy services worst first with the worst issue and where', async () => {
    renderApp('/', createFakeBackend(labFleet()))
    expect(await screen.findByRole('heading', { name: 'Unhealthy services (3)' })).toBeInTheDocument()
    const grid = await screen.findByRole('grid', { name: 'Unhealthy services' })
    await within(grid).findByText('Skiff Action HD')
    const rows = within(grid).getAllByRole('row').slice(1)
    expect(rows.map((r) => within(r).getByRole('link').textContent)).toEqual(['Skiff Action HD', 'ULTRA Champions League', 'RTX2'])
    const first = rows[0] as HTMLElement
    expect(within(first).getByText('ALARM')).toBeInTheDocument()
    expect(within(first).getByText('TS Loss')).toBeInTheDocument()
    expect(first).toHaveTextContent('Alpha › Source 233.1.1.1:50000')
    expect(within(first).getByText(/Critical/)).toHaveClass('sr-only') // severity is words and a shape, not only colour
    expect(within(rows[1] as HTMLElement).getByText('PROTECTED')).toBeInTheDocument()
    // Healthy services are not listed here.
    expect(within(grid).queryByText('Halcyon Channel')).not.toBeInTheDocument()
  })

  it('opens the service of a clicked row', async () => {
    const { router } = renderApp('/', createFakeBackend(labFleet()))
    const grid = await screen.findByRole('grid', { name: 'Unhealthy services' })
    await userEvent.click(await within(grid).findByText('TS Loss'))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s1') })
  })

  it('shows the activity feed with icon, label and the device that produced each entry', async () => {
    renderApp('/', createFakeBackend(labFleet()))
    const feed = await screen.findByRole('list', { name: 'Recent activity' })
    const items = within(feed).getAllByRole('listitem')
    expect(items).toHaveLength(3)
    expect(items[0]).toHaveTextContent('Alarm raised')
    expect(items[0]).toHaveTextContent('TS Loss — Source 233.1.1.1:50000')
    expect(items[1]).toHaveTextContent('Alarm cleared')
    expect(items[2]).toHaveTextContent('Config change')
    expect(within(items[2] as HTMLElement).getByRole('link', { name: 'Bravo' })).toHaveAttribute('href', '/devices/b')
    expect(within(items[0] as HTMLElement).getByRole('link', { name: 'Alpha' })).toHaveAttribute('href', '/devices/a')
  })

  it('shows one entry when an alarm starts to flap, labelled as such', async () => {
    const options = labFleet()
    options.activity = [{ at: '2026-11-05T21:03:00.000Z', kind: 'alarm.flapping', text: 'PTS Discontinuity — Soccer (flapping, 5 changes)', vdcmId: 'a' }]
    renderApp('/', createFakeBackend(options))
    const feed = await screen.findByRole('list', { name: 'Recent activity' })
    const items = within(feed).getAllByRole('listitem')
    expect(items).toHaveLength(1)
    expect(items[0]).toHaveTextContent('Alarm flapping')
    expect(items[0]).toHaveTextContent('flapping, 5 changes')
  })

  it('says all services are OK when nothing is unhealthy', async () => {
    renderApp('/', createFakeBackend({ services: [serviceFixture({ id: 'x' }), serviceFixture({ id: 'y' })] }))
    expect(await screen.findByRole('heading', { name: 'All 2 services OK' })).toBeInTheDocument()
  })

  it('shows dashes, never zeros, until the numbers arrive', () => {
    const backend = createFakeBackend(labFleet())
    backend.fetch.mockImplementation((input) =>
      urlOf(input).includes('/overview') ? new Promise(() => undefined) : Promise.resolve(Response.json({ user: { id: 'u', username: 'alice' }, role: 'viewer', csrfToken: 'c' })),
    )
    renderApp('/', backend)
    return screen.findByRole('link', { name: /^ALARM/ }).then((alarm) => {
      expect(alarm).toHaveTextContent('–')
      expect(alarm).not.toHaveTextContent('0')
    })
  })

  it('polls every 15 seconds', async () => {
    expect(overviewQuery().refetchInterval).toBe(15_000)
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const backend = createFakeBackend(labFleet())
    renderApp('/', backend)
    await screen.findByRole('heading', { name: 'Unhealthy services (3)' })
    const calls = () => backend.find('GET', /^\/overview$/).length
    const before = calls()
    await act(async () => { await vi.advanceTimersByTimeAsync(15_500) })
    expect(calls()).toBeGreaterThan(before)
  })

  it('shows the error and retries when the overview cannot be loaded', async () => {
    const backend = createFakeBackend(labFleet())
    const real = backend.fetch.getMockImplementation()
    let fail = true
    backend.fetch.mockImplementation((input, init) =>
      fail && urlOf(input).includes('/overview')
        ? Promise.resolve(Response.json({ title: 'x', status: 500, detail: 'database is down' }, { status: 500 }))
        : (real?.(input, init) ?? Promise.reject(new Error('no impl'))),
    )
    renderApp('/', backend)
    expect(await screen.findByText('Could not load the overview', {}, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.getByText('database is down')).toBeInTheDocument()
    fail = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('heading', { name: 'Unhealthy services (3)' })).toBeInTheDocument()
  }, 10_000)

  it('sends an expired session to the sign-in flow', async () => {
    const backend = createFakeBackend(labFleet())
    backend.state.readUnauthorized = true
    const onUnauthorized = vi.fn()
    renderApp('/', backend, onUnauthorized)
    await waitFor(() => { expect(onUnauthorized).toHaveBeenCalled() })
  })

  it('puts the open-alarm and ALARM-service counts on the rail', async () => {
    renderApp('/', createFakeBackend(labFleet()))
    const nav = await screen.findByRole('navigation', { name: 'Primary' })
    await waitFor(() => { expect(within(nav).getByRole('link', { name: /Alarms/ })).toHaveTextContent('3 need attention') })
    expect(within(nav).getByRole('link', { name: /Services/ })).toHaveTextContent('1 need attention')
    expect(within(nav).getByRole('link', { name: /Devices/ })).toHaveTextContent('1 need attention')
  })
})
