import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alarmFixture, createFakeBackend } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { installIntersectionObserver } from '@/test/mockIntersectionObserver'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

// Operators get a checkbox column first, so the name is in the third cell.
const names = () => screen.getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('gridcell')[2]?.querySelector('button')?.textContent)
const rowOf = (name: string) => screen.getByRole('row', { name: new RegExp(name) })

describe('Alarms', () => {
  it('shows the open alarms, critical first, with severity, where and state', async () => {
    renderApp('/alarms', createFakeBackend(labFleet()))
    await screen.findByRole('grid', { name: 'Alarms' })
    await screen.findByText('TS Loss')
    expect(names()).toEqual(['TS Loss', 'PTS Error', 'Licensing Warning']) // al4 is cleared
    expect(screen.getByLabelText('3 alarms')).toBeInTheDocument()

    const loss = rowOf('TS Loss')
    expect(within(loss).getByText('Critical')).toBeInTheDocument()
    expect(loss).toHaveTextContent('Alpha › Source 233.1.1.1:50000')
    expect(within(loss).getByText('Open')).toBeInTheDocument()
    expect(within(loss).getByText('loss')).toBeInTheDocument()

    const pts = rowOf('PTS Error')
    expect(within(pts).getByText('Flapping')).toBeInTheDocument()
    expect(within(pts).getByText(/↯ 7×/)).toBeInTheDocument()

    // A node-level alarm belongs to the vDCM, and says so.
    expect(rowOf('Licensing Warning')).toHaveTextContent('Bravo (device)')
  })

  it('filters by severity', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/alarms', backend)
    await screen.findByText('TS Loss')
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /Severity/ }))
    await user.click(await screen.findByRole('menuitemcheckbox', { name: 'Critical' }))
    await waitFor(() => { expect(screen.queryByText('PTS Error')).not.toBeInTheDocument() })
    await user.keyboard('{Escape}') // close the menu: while it is open the page is hidden from assistive technology
    expect(names()).toEqual(['TS Loss'])
    expect(router.state.location.search).toEqual({ severity: ['critical'] })
    expect(backend.requests.some((r) => r.path === '/alarms' && r.query.getAll('severity').join() === 'critical')).toBe(true)
  })

  it('filters by state, including cleared alarms', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/alarms', backend)
    await screen.findByText('TS Loss')
    await userEvent.selectOptions(screen.getByLabelText('State'), 'Cleared')
    await waitFor(() => { expect(names()).toEqual(['Input bitrate low']) })
    expect(rowOf('Input bitrate low')).toHaveTextContent('Cleared (inferred)')
    expect(router.state.location.search).toEqual({ state: 'cleared' })
    await userEvent.selectOptions(screen.getByLabelText('State'), 'All')
    await waitFor(() => { expect(names()).toHaveLength(4) })
    await userEvent.selectOptions(screen.getByLabelText('State'), 'Open')
    await waitFor(() => { expect(names()).toHaveLength(3) })
    expect(router.state.location.search).toEqual({})
  })

  it('filters by bound: unbound (device-level) and bound', async () => {
    const backend = createFakeBackend(labFleet())
    renderApp('/alarms', backend)
    await screen.findByText('TS Loss')
    await userEvent.selectOptions(screen.getByLabelText('Bound'), 'Unbound (device-level)')
    await waitFor(() => { expect(names()).toEqual(['Licensing Warning']) })
    expect(backend.requests.some((r) => r.path === '/alarms' && r.query.get('bound') === 'false')).toBe(true)
    await userEvent.selectOptions(screen.getByLabelText('Bound'), 'Bound to an entity')
    await waitFor(() => { expect(names()).toEqual(['TS Loss', 'PTS Error']) })
  })

  it('filters by device', async () => {
    const backend = createFakeBackend(labFleet())
    renderApp('/alarms', backend)
    await screen.findByText('TS Loss')
    await userEvent.selectOptions(screen.getByLabelText('Device'), 'Bravo')
    await waitFor(() => { expect(names()).toEqual(['Licensing Warning']) })
    expect(backend.requests.some((r) => r.path === '/alarms' && r.query.get('vdcmId') === 'b')).toBe(true)
  })

  it('switching between alarms and incidents keeps the text and the time window', async () => {
    const { router } = renderApp('/alarms?q=loss&from=now-24h&state=all&severity=%5B%22major%22%5D', createFakeBackend(labFleet()))
    await screen.findByRole('grid', { name: 'Alarms' })
    await userEvent.click(screen.getByRole('button', { name: 'Incidents' }))
    await waitFor(() => { expect(router.state.location.search).toEqual({ view: 'incidents', q: 'loss', from: 'now-24h' }) })
  })

  it('shows the PID, when it was raised, when it cleared and for how long', async () => {
    const alarms = [
      alarmFixture({ id: 'p1', name: 'PTS Error', state: 'cleared', pids: ['481'], openedAt: '2026-11-05T20:00:00.000Z', clearedAt: '2026-11-05T20:00:01.000Z' }),
      alarmFixture({ id: 'p2', name: 'CC Error', pids: ['100', '101', '102'], openedAt: new Date(Date.now() - 12 * 60_000).toISOString() }),
      alarmFixture({ id: 'p3', name: 'TS Loss', openedAt: new Date(Date.now() - 3 * 3_600_000).toISOString() }),
    ]
    renderApp('/alarms?state=all', createFakeBackend({ alarms }))
    await screen.findByText('PTS Error')
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(
      expect.arrayContaining(['PID', 'Raised', 'Cleared', 'Duration']),
    )
    expect(screen.queryByRole('columnheader', { name: 'Opened' })).not.toBeInTheDocument()

    // One alarm, raised and cleared a second apart: the PID, both times and the length.
    const cleared = rowOf('PTS Error')
    expect(cleared).toHaveTextContent('481')
    expect(within(cleared).getByText('Cleared')).toBeInTheDocument()
    expect(within(cleared).getByText('1 s')).toHaveAttribute('title', 'From raised to cleared')
    expect(cleared.querySelectorAll('time')).toHaveLength(2)

    // Open: no clear time, a length that says it is still going. Several PIDs: two and a count.
    const open = rowOf('CC Error')
    expect(open.querySelectorAll('time')).toHaveLength(1)
    expect(within(open).getByText('open 12 min')).toBeInTheDocument()
    expect(open).toHaveTextContent('100, 101 +1')
    expect(within(open).getByText(/^100, 101/)).toHaveAttribute('title', 'PID 100, 101, 102')
    expect(rowOf('TS Loss')).toHaveTextContent('open 3 h')
  })

  it('filters by text in the top bar: debounced, server side, in the URL, with the count and a clear button', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/alarms', backend)
    await screen.findByText('TS Loss')
    const user = userEvent.setup()
    const box = screen.getByRole('searchbox', { name: 'Filter alarms' })
    expect(box).toHaveAttribute('placeholder', expect.stringContaining('Filter alarms'))
    expect(screen.queryByRole('combobox', { name: /Search services/ })).not.toBeInTheDocument()

    await user.type(box, 'pts')
    await waitFor(() => { expect(names()).toEqual(['PTS Error']) })
    expect(router.state.location.search).toEqual({ q: 'pts' })
    // The keystrokes were one request, not three.
    expect(backend.requests.filter((r) => r.path === '/alarms' && r.query.has('q')).map((r) => r.query.get('q'))).toEqual(['pts'])
    expect(await screen.findByText('1 alarms')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Clear filter alarms' }))
    await waitFor(() => { expect(names()).toHaveLength(3) })
    expect(router.state.location.search).toEqual({})
    expect(box).toHaveValue('')
    expect(box).toHaveFocus()
  })

  it('starts with the text of the link in the box, finds a PID and a service, and says when nothing matches', async () => {
    const options = labFleet()
    options.alarms = [alarmFixture({ id: 'x1', name: 'PTS Error', pids: ['481'] }), alarmFixture({ id: 'x2', name: 'TS Loss' })]
    options.alarmServices = { x2: [{ id: 's1', name: 'AP-Bot', health: 'ALARM' }] }
    const { router } = renderApp('/alarms?q=481', createFakeBackend(options))
    expect(await screen.findByRole('searchbox', { name: 'Filter alarms' })).toHaveValue('481')
    await waitFor(() => { expect(names()).toEqual(['PTS Error']) })

    const user = userEvent.setup()
    const box = screen.getByRole('searchbox', { name: 'Filter alarms' })
    await user.clear(box)
    await user.type(box, 'ap-bot{Enter}') // Enter does not wait for the pause
    await waitFor(() => { expect(names()).toEqual(['TS Loss']) })
    await user.clear(box)
    await user.type(box, 'zzz{Enter}')
    expect(await screen.findByText('No alarms match these filters')).toBeInTheDocument()
    await user.keyboard('{Escape}') // Escape clears the filter
    await waitFor(() => { expect(names()).toHaveLength(2) })
    expect(router.state.location.search).toEqual({})
  })

  it('"Clear filters" also clears the text', async () => {
    const { router } = renderApp('/alarms?q=pts&severity=%5B%22minor%22%5D', createFakeBackend(labFleet()))
    await screen.findByText('PTS Error')
    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => { expect(names()).toHaveLength(3) })
    expect(router.state.location.search).toEqual({})
    expect(screen.getByRole('searchbox', { name: 'Filter alarms' })).toHaveValue('')
  })

  it('starts from the URL and clears every filter at once', async () => {
    const { router } = renderApp(`/alarms?severity=${encodeURIComponent('["minor"]')}&vdcmId=a`, createFakeBackend(labFleet()))
    await screen.findByText('PTS Error')
    expect(names()).toEqual(['PTS Error'])
    expect(screen.getByLabelText('Device')).toHaveDisplayValue('Alpha')
    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => { expect(names()).toHaveLength(3) })
    expect(router.state.location.search).toEqual({})
  })

  it('links the services an alarm affects: the first one, and +N for the others', async () => {
    const options = labFleet()
    options.alarmServices = {
      al1: [{ id: 's1', name: 'Skiff Action HD', health: 'ALARM' }],
      al3: [
        { id: 's2', name: 'ULTRA Champions League', health: 'WARNING' },
        { id: 's3', name: 'Halcyon Channel', health: 'OK' },
        { id: 's4', name: 'RTX2', health: 'UNKNOWN' },
      ],
    }
    const backend = createFakeBackend(options)
    const { router } = renderApp('/alarms', backend)
    await screen.findByText('TS Loss')
    expect(screen.getByRole('columnheader', { name: 'Services' })).toBeInTheDocument()

    const loss = rowOf('TS Loss')
    expect(within(loss).getByRole('link', { name: 'Skiff Action HD' })).toHaveAttribute('href', '/services/s1')
    expect(within(loss).getByText('ALARM')).toBeInTheDocument() // health as a word next to the glyph
    expect(within(loss).queryByText(/^\+\d/)).not.toBeInTheDocument()

    const pts = rowOf('PTS Error')
    expect(within(pts).getByRole('link', { name: 'ULTRA Champions League' })).toHaveAttribute('href', '/services/s2')
    const more = within(pts).getByText(/^\+2/)
    expect(more).toHaveAttribute('title', 'Halcyon Channel, RTX2')
    expect(more).toHaveTextContent('more: Halcyon Channel, RTX2')
    expect(within(pts).queryByRole('link', { name: 'Halcyon Channel' })).not.toBeInTheDocument()

    // An alarm with no service says nothing but a dash (its only link is the jump to the vDCM's metrics).
    expect(within(rowOf('Licensing Warning')).queryByRole('link', { name: /Alpha|Bravo|Skiff|ULTRA/ })).not.toBeInTheDocument()
    expect(within(rowOf('Licensing Warning')).getAllByRole('link')).toHaveLength(1)

    // The link goes to the service and does not open the alarm drawer on the way.
    await userEvent.click(within(loss).getByRole('link', { name: 'Skiff Action HD' }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s1') })
    expect(router.state.location.search).not.toHaveProperty('alarm')
    expect(backend.find('GET', /^\/alarms\/al1$/)).toHaveLength(0)
  })

  it('opens the alarm drawer with the alarm, the services it affects and the events timeline', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/alarms', backend)
    await userEvent.click(await screen.findByRole('button', { name: 'TS Loss' }))
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await waitFor(() => { expect(router.state.location.search).toEqual({ alarm: 'al1' }) })
    expect(backend.find('GET', /^\/alarms\/al1$/)).toHaveLength(1)

    expect(await within(drawer).findByText('Critical')).toBeInTheDocument()
    expect(within(drawer).getByRole('link', { name: 'Open device' })).toHaveAttribute('href', '/devices/a')
    const services = within(drawer).getByRole('region', { hidden: true, name: 'Affected services' })
    expect(within(services).getByText('ALARM')).toBeInTheDocument()
    expect(within(services).getByRole('link', { name: 'Skiff Action HD' })).toHaveAttribute('href', '/services/s1')
    const events = within(drawer).getByRole('list', { name: 'Alarm events' })
    const items = within(events).getAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(items[0]).toHaveTextContent('raised')
    expect(items[0]).toHaveTextContent('poller')
    expect(within(drawer).getByText('Alarm data from the device')).toBeInTheDocument()
    expect(drawer).toHaveTextContent('233.1.1.1:50000')

    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(router.state.location.search).toEqual({})
  })

  it('opens the drawer from a link and says when the alarm is a device-level one with no service', async () => {
    renderApp('/alarms?alarm=al2', createFakeBackend(labFleet()))
    const drawer = await screen.findByRole('dialog', { name: 'Licensing Warning' })
    expect(await within(drawer).findByText(/It belongs to the device itself/)).toBeInTheDocument()
    expect(within(drawer).getByText('No events recorded.')).toBeInTheDocument()
  })

  it('says when the alarm in the link does not exist', async () => {
    renderApp('/alarms?alarm=nope', createFakeBackend(labFleet()))
    expect(await screen.findByText('This alarm does not exist (any more).')).toBeInTheDocument()
  })

  it('shows a clear error when the server rejects a filter (400)', async () => {
    renderApp('/alarms?state=bogus', createFakeBackend(labFleet()))
    expect(await screen.findByRole('heading', { name: 'The server rejected these filters' })).toBeInTheDocument()
    expect(screen.getByText(/state must be open, soaking, flapping, clearing, cleared or all/)).toBeInTheDocument()
    // The way out is on the page.
    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(await screen.findByText('TS Loss')).toBeInTheDocument()
  })

  it('sends an expired session to the sign-in flow', async () => {
    const backend = createFakeBackend(labFleet())
    backend.state.readUnauthorized = true
    const onUnauthorized = vi.fn()
    renderApp('/alarms', backend, onUnauthorized)
    await waitFor(() => { expect(onUnauthorized).toHaveBeenCalled() })
  })

  it('shows good news when no alarm is open, and loads more with the cursor', async () => {
    renderApp('/alarms', createFakeBackend({ alarms: [] }))
    expect(await screen.findByRole('heading', { name: 'No open alarms' })).toBeInTheDocument()
    vi.unstubAllGlobals()

    const many = Array.from({ length: 130 }, (_, i) => alarmFixture({ id: `x${String(i).padStart(3, '0')}`, name: `Alarm ${String(i).padStart(3, '0')}` }))
    const backend = createFakeBackend({ alarms: many })
    renderApp('/alarms', backend)
    expect(await screen.findByText('Showing 100 of 130')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => { expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument() })
    expect(backend.requests.some((r) => r.path === '/alarms' && r.query.get('cursor') === '100')).toBe(true)
  })

  describe('infinite scroll', () => {
    const many = (n: number) => Array.from({ length: n }, (_, i) => alarmFixture({ id: `x${String(i).padStart(4, '0')}`, name: `Alarm ${String(i).padStart(4, '0')}` }))

    it('loads the next page by itself when the end of the list comes near, once, and says so politely', async () => {
      const io = installIntersectionObserver()
      const backend = createFakeBackend({ alarms: many(130) })
      renderApp('/alarms', backend)
      expect(await screen.findByText('Showing 100 of 130')).toBeInTheDocument()
      await waitFor(() => { expect(io.live()).toHaveLength(1) })
      const sentinel = screen.getByTestId('load-more-sentinel')
      expect(io.live()[0]?.targets).toEqual([sentinel])
      expect(screen.getByRole('grid', { name: 'Alarms' })).toContainElement(sentinel) // inside the scroll container
      expect(backend.requests.filter((r) => r.path === '/alarms' && r.query.get('cursor') === '100')).toHaveLength(0)

      io.intersect(true)
      io.intersect(true) // reported twice before the answer: still one request
      expect(await screen.findByText('Showing 130 of 130')).toBeInTheDocument()
      expect(backend.requests.filter((r) => r.path === '/alarms' && r.query.get('cursor') === '100')).toHaveLength(1)
      expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument()
      expect(document.querySelector('[aria-live="polite"]')).toHaveTextContent('Loaded 30 more alarms. Showing 130 of 130.')
      expect(io.live()).toHaveLength(0) // nothing left to watch for
    })

    it('keeps the Load more button as a fallback that works without the observer', async () => {
      const io = installIntersectionObserver()
      const backend = createFakeBackend({ alarms: many(130) })
      renderApp('/alarms', backend)
      const button = await screen.findByRole('button', { name: 'Load more' })
      await waitFor(() => { expect(io.live()).toHaveLength(1) })
      await userEvent.click(button)
      expect(await screen.findByText('Showing 130 of 130')).toBeInTheDocument()
      expect(backend.requests.filter((r) => r.path === '/alarms' && r.query.get('cursor') === '100')).toHaveLength(1)
    })

    it('says when the next page could not be loaded and offers the button again', async () => {
      const io = installIntersectionObserver()
      const backend = createFakeBackend({ alarms: many(130) })
      renderApp('/alarms', backend)
      await screen.findByText('Showing 100 of 130')
      await waitFor(() => { expect(io.live()).toHaveLength(1) })
      const realFetch = backend.fetch
      vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) =>
        (input instanceof Request ? input.url : String(input)).includes('cursor=100') ? Promise.resolve(new Response('{}', { status: 500 })) : realFetch(input, init),
      )
      io.intersect(true)
      expect(await screen.findByText('Could not load more alarms.')).toBeInTheDocument()
      expect(io.live()).toHaveLength(0) // no loop of failing requests
      expect(screen.getByRole('button', { name: 'Load more' })).toBeEnabled()
    })

    it('stops polling the pages when many are loaded and offers a reload from the top', async () => {
      const io = installIntersectionObserver()
      const backend = createFakeBackend({ alarms: many(650) })
      renderApp('/alarms', backend)
      await screen.findByText('Showing 100 of 650')
      for (let page = 2; page <= 6; page++) {
        await waitFor(() => { expect(io.live()).toHaveLength(1) })
        io.intersect(true)
        await screen.findByText(`Showing ${String(page * 100)} of 650`)
      }
      await waitFor(() => { expect(io.live()).toHaveLength(1) })
      io.intersect(true)
      await screen.findByText('Showing 650 of 650')
      const reload = screen.getByRole('button', { name: 'Reload from the top' })
      await userEvent.click(reload)
      expect(await screen.findByText('Showing 100 of 650')).toBeInTheDocument()
      expect(screen.queryByRole('button', { name: 'Reload from the top' })).not.toBeInTheDocument()
    })
  })
})

describe('Alarms in a narrow window', () => {
  const headers = () => within(screen.getByRole('grid', { name: 'Alarms' })).getAllByRole('columnheader').map((h) => h.textContent)
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('drops Cleared, PID, Services and Duration, and keeps severity, the alarm, where and its state', async () => {
    // The grid is 600 px wide: jsdom has no layout, so the measurements are stubbed.
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ width: 600, height: 400, top: 0, left: 0, right: 600, bottom: 400, x: 0, y: 0, toJSON: () => ({}) })
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(600)
    renderApp('/alarms', createFakeBackend(labFleet()))
    await screen.findByText('TS Loss')
    const shown = headers()
    for (const kept of ['Severity', 'Alarm', 'Where', 'State', 'Raised']) expect(shown).toContain(kept)
    for (const dropped of ['Cleared', 'PID', 'Services', 'Duration']) expect(shown).not.toContain(dropped)
  })
})
