import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, serviceFixture, urlOf } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const rowOf = (name: string) => screen.getByRole('row', { name: new RegExp(name) })
const names = () => screen.getAllByRole('row').slice(1).map((r) => within(r).getByRole('link').textContent)

describe('Services list', () => {
  it('shows every service worst first with health, functions, devices, alarm count, worst issue and where', async () => {
    renderApp('/services', createFakeBackend(labFleet()))
    await screen.findByRole('grid', { name: 'Services' })
    await screen.findByText('Skiff Action HD')
    expect(names()).toEqual(['Skiff Action HD', 'ULTRA Champions League', 'RTX2', 'Halcyon Channel'])

    const skiff = rowOf('Skiff Action HD')
    expect(within(skiff).getByText('ALARM')).toBeInTheDocument()
    expect(within(skiff).getByRole('link', { name: 'Skiff Action HD' })).toHaveAttribute('href', '/services/s1')
    expect(within(skiff).getByText('skiff-action')).toBeInTheDocument()
    expect(within(skiff).getByTitle('Gateway / pass-through')).toHaveTextContent('GW')
    expect(within(skiff).getByText('Alpha')).toBeInTheDocument()
    expect(within(skiff).getByText('TS Loss')).toBeInTheDocument()
    expect(skiff).toHaveTextContent('Alpha › Source 233.1.1.1:50000')
    // Shape + word, not colour: the severity word is available to assistive technology.
    expect(within(skiff).getByText(/Critical/)).toBeInTheDocument()

    const ultra = rowOf('ULTRA')
    expect(within(ultra).getByText('PROTECTED')).toBeInTheDocument()
    expect(within(ultra).getByTitle('Transcode')).toHaveTextContent('XC')
    expect(within(ultra).getByTitle('Protocol conversion')).toHaveTextContent('PC')
    expect(within(ultra).getByText('Alpha, Bravo')).toBeInTheDocument()

    expect(within(rowOf('Halcyon')).getAllByText('–').length).toBeGreaterThan(0) // no issue
    expect(screen.getByLabelText('4 channels')).toBeInTheDocument()
  })

  describe('a channel carried on several paths', () => {
    const twice = () =>
      createFakeBackend({
        services: [
          serviceFixture({ id: 'x1', name: 'AP Bot', channelId: 'AP-Bot', health: 'ALARM', alarmCount: 2, vdcms: [{ id: 'a', name: 'Source' }, { id: 'b', name: 'xCoder 01' }],
            worstIssue: { alarmId: 'al1', title: 'TS Loss', severity: 'critical', since: '2026-11-05T20:55:00.000Z', where: { entityId: 'e1', vdcmId: 'a', vdcmName: 'Source', kind: 'source', label: 'Source 1' } } }),
          serviceFixture({ id: 'x2', name: 'AP Bot', channelId: 'AP Bot', vdcms: [{ id: 'c', name: 'vDCM-Source-01' }] }),
          serviceFixture({ id: 'x3', name: 'Dolly' }),
        ],
      })

    it('is one row with the worst health and the number of instances', async () => {
      const backend = twice()
      renderApp('/services', backend)
      await screen.findByText('Dolly')
      expect(backend.requests.some((r) => r.path === '/services' && r.query.get('group') === 'channel')).toBe(true)
      expect(screen.getAllByRole('row')).toHaveLength(3) // header, the group, Dolly
      const group = rowOf('AP Bot')
      expect(within(group).getByText('×2')).toBeInTheDocument()
      expect(within(group).getByText('ALARM')).toBeInTheDocument()
      expect(within(group).getByText('TS Loss')).toBeInTheDocument()
      expect(within(group).getByText('Source, xCoder 01, vDCM-Source-01')).toBeInTheDocument()
      expect(within(group).queryByRole('link')).not.toBeInTheDocument() // a group has no page of its own
      expect(screen.getByLabelText('2 channels')).toBeInTheDocument()
    })

    it('opens into its instances and closes again', async () => {
      const user = userEvent.setup()
      renderApp('/services', twice())
      await screen.findByText('Dolly')
      await user.click(rowOf('AP Bot'))
      await waitFor(() => { expect(screen.getAllByRole('row')).toHaveLength(5) })
      expect(screen.getAllByRole('row')[1]).toHaveTextContent('×2')
      const links = within(screen.getByRole('grid', { name: 'Services' })).getAllByRole('link').map((l) => l.getAttribute('href'))
      expect(links).toEqual(['/services/x1', '/services/x2', '/services/x3'])
      await user.click(screen.getAllByRole('row')[1] as HTMLElement)
      await waitFor(() => { expect(screen.getAllByRole('row')).toHaveLength(3) })
    })

    it('opens an instance on a click and a single-instance channel straight away', async () => {
      const user = userEvent.setup()
      const { router } = renderApp('/services', twice())
      await screen.findByText('Dolly')
      await user.click(rowOf('AP Bot'))
      await waitFor(() => { expect(screen.getAllByRole('row')).toHaveLength(5) })
      await user.click(within(screen.getAllByRole('row')[3] as HTMLElement).getAllByText('–')[0] as HTMLElement)
      await waitFor(() => { expect(router.state.location.pathname).toBe('/services/x2') })
    })

    it('expands from the keyboard', async () => {
      const user = userEvent.setup()
      renderApp('/services', twice())
      await screen.findByText('Dolly')
      screen.getByRole('grid', { name: 'Services' }).focus()
      await user.keyboard('{Enter}')
      await waitFor(() => { expect(screen.getAllByRole('row')).toHaveLength(5) })
    })
  })

  describe('a merged service (services that read the same input)', () => {
    const member = (id: string, fns: string[], health: string, alarmCount = 0) => ({ id, name: 'Halcyon Channel', functions: fns, health, alarmCount, devices: ['MEG Gridcast'] })
    const merged = () =>
      createFakeBackend({
        servicesSetting: { groupBy: 'none', nameFrom: 'service' },
        services: [
          serviceFixture({
            id: 'h1', name: 'Halcyon Channel', health: 'WARNING', functions: ['passthrough', 'protocol_conversion', 'decode'], alarmCount: 1,
            memberCount: 2, healthCounts: { WARNING: 1, OK: 1 },
            members: [member('h1', ['decode', 'protocol_conversion'], 'WARNING', 1), member('h2', ['passthrough', 'protocol_conversion'], 'OK')],
          }),
          serviceFixture({ id: 'mid', name: 'Middle', health: 'WARNING' }),
          serviceFixture({
            id: 'srt', name: 'Halcyon Channel SRT', memberCount: 3, names: ['Halcyon SRT backup'], healthCounts: { OK: 3 },
            members: [member('srt', ['passthrough'], 'OK'), member('s2', ['decode'], 'OK'), member('s3', ['decode'], 'OK')],
          }),
        ],
      })

    it('is one row with the union of the functions, the worst health and a breakdown in words', async () => {
      renderApp('/services', merged())
      await screen.findByText('Middle')
      // One row per merged service: the two Halcyon Channel services are one entry, the SRT one stays separate.
      expect(screen.getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('link')[0]?.getAttribute('href'))).toEqual(['/services/h1', '/services/mid', '/services/srt'])
      const row = screen.getAllByRole('row')[1] as HTMLElement
      expect(within(row).getByText('WARNING')).toBeInTheDocument()
      expect(within(row).getByTitle('Decode to baseband')).toHaveTextContent('DEC')
      expect(within(row).getByTitle('Gateway / pass-through')).toHaveTextContent('GW')
      expect(within(row).getByTitle('Protocol conversion')).toHaveTextContent('PC')
      const chip = within(row).getByTestId('merged-chip')
      expect(chip).toHaveTextContent('2 services · 1 WARNING · 1 OK')
      // Not by colour alone: the tooltip and the screen-reader text name every member and its health.
      expect(chip).toHaveAttribute('title', expect.stringContaining('Halcyon Channel (DEC PC): WARNING, 1 open alarm'))
      expect(chip).toHaveTextContent('Halcyon Channel (GW PC): OK')
      // There is no sibling chip and no "Same input" link any more.
      expect(screen.queryByText(/Same input/)).not.toBeInTheDocument()
      expect(within(row).queryByRole('link', { name: /input/i })).not.toBeInTheDocument()
    })

    it('says in a tooltip when the services carry different names', async () => {
      renderApp('/services', merged())
      await screen.findByText('Middle')
      const row = screen.getAllByRole('row')[3] as HTMLElement
      expect(within(row).getByRole('link', { name: 'Halcyon Channel SRT' })).toHaveAttribute('title', 'Halcyon Channel SRT. Also named: Halcyon SRT backup')
      expect(within(row).getByTestId('merged-chip')).toHaveAttribute('title', expect.stringContaining('Also named: Halcyon SRT backup'))
    })

    it('finds the merged service by the name of any of its services', async () => {
      const b = merged()
      renderApp('/services?q=h2', b)
      await screen.findByText('Halcyon Channel')
      expect(names()).toEqual(['Halcyon Channel'])
      expect(b.requests.some((r) => r.path === '/services' && r.query.get('q') === 'h2')).toBe(true)
    })
  })

  it('opens the detail page when a row is clicked', async () => {
    const { router } = renderApp('/services', createFakeBackend(labFleet()))
    await screen.findByText('Skiff Action HD')
    await userEvent.click(within(rowOf('RTX2')).getAllByText('–')[0] as HTMLElement)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s4') })
  })

  it('filters by state through the URL and the server', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/services', backend)
    await screen.findByText('Halcyon Channel')
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /State/ }))
    await user.click(await screen.findByRole('menuitemcheckbox', { name: 'ALARM' }))
    await user.click(screen.getByRole('menuitemcheckbox', { name: 'WARNING' }))
    await waitFor(() => { expect(screen.queryByText('Halcyon Channel')).not.toBeInTheDocument() })
    await user.keyboard('{Escape}') // close the menu: while it is open the page is hidden from assistive technology
    expect(names()).toEqual(['Skiff Action HD', 'ULTRA Champions League'])
    expect(router.state.location.search).toEqual({ state: ['ALARM', 'WARNING'] })
    expect(backend.requests.some((r) => r.path === '/services' && r.query.getAll('state').join() === 'ALARM,WARNING')).toBe(true)
  })

  it('filters by function and by device', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/services', backend)
    await screen.findByText('Halcyon Channel')
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /Function/ }))
    await user.click(await screen.findByRole('menuitemcheckbox', { name: 'HLS packaging' }))
    await waitFor(() => { expect(screen.queryByText('Skiff Action HD')).not.toBeInTheDocument() })
    await user.keyboard('{Escape}')
    expect(names()).toEqual(['Halcyon Channel'])
    expect(router.state.location.search).toEqual({ function: ['hls'] })
    await user.click(screen.getByRole('button', { name: 'Clear all' }))

    await waitFor(() => { expect(names()).toHaveLength(4) })
    await user.selectOptions(screen.getByLabelText('Device'), 'Bravo')
    await waitFor(() => { expect(names()).toEqual(['ULTRA Champions League', 'RTX2']) })
    expect(router.state.location.search).toEqual({ vdcmId: 'b' })
    expect(backend.requests.some((r) => r.path === '/services' && r.query.get('vdcmId') === 'b')).toBe(true)
  })

  it('searches by text after typing stops', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/services', backend)
    await screen.findByText('Halcyon Channel')
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search services' }), 'skiff')
    await waitFor(() => { expect(names()).toEqual(['Skiff Action HD']) })
    expect(router.state.location.search).toEqual({ q: 'skiff' })
    expect(backend.requests.filter((r) => r.path === '/services' && r.query.has('q')).map((r) => r.query.get('q'))).toEqual(['skiff'])
  })

  it('starts from the filters in the URL', async () => {
    const backend = createFakeBackend(labFleet())
    renderApp(`/services?state=${encodeURIComponent('["UNKNOWN"]')}&q=rtx`, backend)
    await screen.findByText('RTX2')
    expect(names()).toEqual(['RTX2'])
    expect(screen.getByRole('searchbox', { name: 'Search services' })).toHaveValue('rtx')
    expect(screen.getByRole('button', { name: 'Remove filter State: UNKNOWN' })).toBeInTheDocument()
  })

  it('says so when nothing matches and clears the filters', async () => {
    renderApp('/services?q=zzz', createFakeBackend(labFleet()))
    expect(await screen.findByRole('heading', { name: 'No services match these filters' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(await screen.findByText('Halcyon Channel')).toBeInTheDocument()
  })

  it('loads more with the cursor', async () => {
    const many = Array.from({ length: 120 }, (_, i) => serviceFixture({ id: `m${String(i).padStart(3, '0')}`, name: `Svc ${String(i).padStart(3, '0')}` }))
    const backend = createFakeBackend({ services: many })
    renderApp('/services', backend)
    expect(await screen.findByText('Showing 100 of 120')).toBeInTheDocument()
    expect(backend.requests.filter((r) => r.path === '/services').every((r) => !r.query.has('cursor'))).toBe(true)
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => { expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument() })
    expect(backend.requests.some((r) => r.path === '/services' && r.query.get('cursor') === '100')).toBe(true)
    expect(screen.getByLabelText('120 channels')).toBeInTheDocument()
  })

  it('shows the reason when the server rejects the filters (400)', async () => {
    const backend = createFakeBackend(labFleet())
    const real = backend.fetch.getMockImplementation()
    backend.fetch.mockImplementation((input, init) =>
      urlOf(input).startsWith('/api/v1/services')
        ? Promise.resolve(new Response(JSON.stringify({ status: 400, title: 'Bad Request', detail: 'unknown function "x"' }), { status: 400, headers: { 'Content-Type': 'application/problem+json' } }))
        : (real?.(input, init) ?? Promise.reject(new Error('no impl'))),
    )
    renderApp('/services?function=x', backend)
    expect(await screen.findByRole('heading', { name: 'The server rejected these filters' })).toBeInTheDocument()
    expect(screen.getByText(/unknown function "x"/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
  })

  it('sends an expired session to the sign-in flow', async () => {
    const backend = createFakeBackend(labFleet())
    backend.state.readUnauthorized = true
    const onUnauthorized = vi.fn()
    renderApp('/services', backend, onUnauthorized)
    await waitFor(() => { expect(onUnauthorized).toHaveBeenCalled() })
  })
})

describe('Services list in a window of other widths', () => {
  const headers = () => within(screen.getByRole('grid', { name: 'Services' })).getAllByRole('columnheader').map((h) => h.textContent)
  /** The grid is `width` px wide: jsdom has no layout, so the measurements are stubbed. */
  function gridWidth(width: number) {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ width, height: 400, top: 0, left: 0, right: width, bottom: 400, x: 0, y: 0, toJSON: () => ({}) })
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(width)
  }
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('shows every column in a wide window', async () => {
    gridWidth(2200)
    renderApp('/services', createFakeBackend(labFleet()))
    await screen.findByText('Skiff Action HD')
    expect(headers()).toEqual(['Health', 'Channel', 'Protection', 'Functions', 'Identity', 'Devices', 'Alarms', 'Worst issue', 'Where', 'Since'])
  })

  it('drops Functions, Devices, Where and Since, in that order, and keeps the columns that say what is wrong', async () => {
    gridWidth(900)
    renderApp('/services', createFakeBackend(labFleet()))
    await screen.findByText('Skiff Action HD')
    expect(headers()).toEqual(['Health', 'Channel', 'Protection', 'Identity', 'Alarms', 'Worst issue'])
    // The cells of the dropped columns are gone with them, not just their headers.
    expect(within(rowOf('Skiff Action HD')).queryByTitle('Gateway / pass-through')).not.toBeInTheDocument()
    expect(within(rowOf('Skiff Action HD')).getByText('TS Loss')).toBeInTheDocument()
  })

  it('keeps Health, Channel and Worst issue in a window too narrow for them: the table scrolls sideways', async () => {
    gridWidth(500)
    renderApp('/services', createFakeBackend(labFleet()))
    await screen.findByText('Skiff Action HD')
    expect(headers()).toEqual(['Health', 'Channel', 'Protection', 'Identity', 'Alarms', 'Worst issue'])
  })
})
