import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { historyFleet } from '@/test/historyFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const heading = (name: string) => screen.findByRole('heading', { level: 1, name })

describe('Service detail', () => {
  it('shows health, functions, vDCMs and the open-alarm count in the header', async () => {
    renderApp('/services/s2', createFakeBackend(labFleet()))
    await heading('ULTRA Champions League')
    const header = screen.getByRole('heading', { level: 1 }).closest('header') as HTMLElement
    expect(within(header).getByText('WARNING')).toBeInTheDocument()
    expect(within(header).getByText('PROTECTED')).toBeInTheDocument()
    expect(within(header).getByTitle('Transcode')).toBeInTheDocument()
    expect(within(header).getByText('1 open alarm')).toBeInTheDocument()
    expect(within(header).getByRole('link', { name: 'Bravo' })).toHaveAttribute('href', '/devices/b')
  })

  describe('a service the server forwards, and one that is new', () => {
    const survivor = serviceFixture({ id: 'fiesta', name: 'FIESTA', health: 'OK' })

    it('follows a retired service to the one it was merged into: its URL, its page and a note that says so', async () => {
      const { router } = renderApp('/services/jackpot-old', createFakeBackend({ services: [survivor], forwards: { 'jackpot-old': { to: 'fiesta', name: 'Jackpot' } } }))
      await heading('FIESTA')
      await waitFor(() => { expect(router.state.location.pathname).toBe('/services/fiesta') })
      expect(document.querySelector('[data-forwarded-from="jackpot-old"]')).toHaveTextContent(/“Jackpot” was merged into this service/)
      expect(document.querySelector('[data-new-service]')).toBeNull()
    })

    it('says that a service the monitor has just built has no state yet, instead of a bare UNKNOWN', async () => {
      const fresh = serviceFixture({ id: 'new1', name: 'FIESTA', health: 'UNKNOWN', healthSince: new Date(Date.now() - 26_000).toISOString() })
      renderApp('/services/new1', createFakeBackend({ services: [fresh] }))
      await heading('FIESTA')
      expect(document.querySelector('[data-new-service]')).toHaveTextContent(/This service is new: the monitor has just built it and has no state for it yet/)
    })

    it('says that a retired service is retired, not new and not a lost contact', async () => {
      const gone = serviceFixture({ id: 'gone1', name: 'FIESTA', health: 'UNKNOWN', healthSince: new Date(Date.now() - 26_000).toISOString() })
      renderApp('/services/gone1', createFakeBackend({ services: [gone], retired: { gone1: new Date(Date.now() - 20_000).toISOString() } }))
      await heading('FIESTA')
      expect(document.querySelector('[data-retired]')).toHaveTextContent(/This service was retired/)
      expect(document.querySelector('[data-new-service]')).toBeNull()
    })

    it('offers the live service that replaced a retired one', async () => {
      const gone = serviceFixture({ id: 'gone2', name: 'FIESTA', health: 'UNKNOWN', healthSince: new Date(Date.now() - 26_000).toISOString() })
      renderApp('/services/gone2', createFakeBackend({ services: [gone], retired: { gone2: new Date(Date.now() - 20_000).toISOString() }, successors: { gone2: { id: 'fiesta-live', name: 'FIESTA' } } }))
      await heading('FIESTA')
      const link = await within(document.querySelector('[data-retired]') as HTMLElement).findByRole('link', { name: 'FIESTA' })
      expect(link).toHaveAttribute('href', '/services/fiesta-live')
    })

    it('does not call an old UNKNOWN service new', async () => {
      const old = serviceFixture({ id: 'old1', name: 'FIESTA', health: 'UNKNOWN', healthSince: new Date(Date.now() - 3 * 3_600_000).toISOString() })
      renderApp('/services/old1', createFakeBackend({ services: [old] }))
      await heading('FIESTA')
      expect(document.querySelector('[data-new-service]')).toBeNull()
    })
  })

  describe('a merged service', () => {
    const member = (id: string, name: string, fns: string[], health: string, alarmCount = 0) => ({ id, name, functions: fns, health, alarmCount, devices: ['MEG Gridcast'] })
    const merged = () =>
      createFakeBackend({
        services: [
          serviceFixture({
            id: 'h1', name: 'Halcyon Channel', health: 'ALARM', functions: ['passthrough', 'protocol_conversion', 'decode'], alarmCount: 1,
            memberCount: 2, names: ['Halcyon Channel HD'], healthCounts: { ALARM: 1, OK: 1 },
            members: [member('h2', 'Halcyon Channel HD', ['passthrough', 'protocol_conversion'], 'ALARM', 1), member('h1', 'Halcyon Channel', ['decode', 'protocol_conversion'], 'OK')],
          }),
        ],
        members: {
          h1: [
            { entityId: 'in', vdcmId: 'a', vdcmName: 'Alpha', kind: 'input_service', label: 'Halcyon Channel', protocol: 'HTTP', role: 'input', serviceIds: ['h1', 'h2'] },
            { entityId: 'out', vdcmId: 'a', vdcmName: 'Alpha', kind: 'output_ts', label: 'UDP 224.1.1.1:2000', protocol: 'UDP', role: 'output_ts', serviceIds: ['h2'] },
          ],
        },
      })

    it('shows one page: the worst health, a breakdown of the services in words, no "same input" notion', async () => {
      renderApp('/services/h1', merged())
      await heading('Halcyon Channel')
      const header = screen.getByRole('heading', { level: 1 }).closest('header') as HTMLElement
      expect(within(header).getAllByText('ALARM').length).toBeGreaterThan(0)
      expect(header).toHaveTextContent('2 services · 1 ALARM · 1 OK')
      const list = within(header).getByRole('list', { name: 'Services in this merged service' })
      const items = within(list).getAllByRole('listitem')
      expect(items).toHaveLength(2)
      expect(items[0]).toHaveTextContent('Halcyon Channel HD') // the problem branch first
      expect(items[0]).toHaveTextContent('ALARM')
      expect(items[0]).toHaveTextContent('1 alarm')
      expect(screen.getByRole('heading', { level: 1 })).toHaveAttribute('title', 'Also named: Halcyon Channel HD')
      expect(screen.queryByText('Same input as')).not.toBeInTheDocument()
      expect(screen.queryByRole('link', { name: 'See the whole input' })).not.toBeInTheDocument()
    })

    it('opens from the id of any of its services and moves the URL to the canonical one', async () => {
      const b = merged()
      const { router } = renderApp('/services/h2?tab=members', b)
      await heading('Halcyon Channel')
      await waitFor(() => { expect(router.state.location.pathname).toBe('/services/h1') })
      expect(router.state.location.search).toEqual({ tab: 'members' })
      expect(b.find('GET', /^\/services\/h2$/).length).toBeGreaterThan(0)
    })

    it('lists the entities of all its services once, with the service each belongs to', async () => {
      renderApp('/services/h1?tab=members', merged())
      const table = await screen.findByRole('table')
      const rows = within(table).getAllByRole('row')
      expect(within(rows[0] as HTMLElement).getByRole('columnheader', { name: 'Service' })).toBeInTheDocument()
      expect(rows[1]).toHaveTextContent('All services')
      expect(rows[2]).toHaveTextContent('Halcyon Channel HD')
    })

    it('asks for the issues of the merged service by its canonical id', async () => {
      const b = merged()
      renderApp('/services/h2', b)
      await heading('Halcyon Channel')
      await waitFor(() => { expect(b.find('GET', /^\/services\/h1\/issues$/)).toHaveLength(1) })
    })
  })

  it('opens on the Issues tab with the open alarms of the service', async () => {
    const backend = createFakeBackend(labFleet())
    renderApp('/services/s1', backend)
    await heading('Skiff Action HD')
    expect(screen.getByRole('tab', { name: 'Issues (1)', selected: true })).toBeInTheDocument()
    const issues = await screen.findByRole('list', { name: 'Open issues' })
    expect(await within(issues).findByText('TS Loss')).toBeInTheDocument()
    expect(within(issues).queryByText('Input bitrate low')).not.toBeInTheDocument() // cleared: not an issue
    expect(backend.find('GET', /^\/services\/s1\/issues$/)).toHaveLength(1)
  })

  it('says there are no issues for a healthy service', async () => {
    renderApp('/services/s3', createFakeBackend(labFleet()))
    expect(await screen.findByRole('heading', { name: 'No open issues' })).toBeInTheDocument()
  })

  it('explains a WARNING that no alarm causes: the service runs on its backup', async () => {
    const fleet = labFleet()
    fleet.services = [
      serviceFixture({
        id: 'hd2',
        name: 'HD MPEG4 02',
        health: 'WARNING',
        protected: true,
        notes: ['MUX 01 takes its backup input IN 233.33.1.2:50000'],
      }),
    ]
    renderApp('/services/hd2', createFakeBackend(fleet))
    await heading('HD MPEG4 02')
    expect(await screen.findByText(/No alarm is open, and the service is WARNING/)).toBeInTheDocument()
    expect(screen.getAllByText(/MUX 01 takes its backup input IN 233\.33\.1\.2:50000/).length).toBeGreaterThan(0)
    expect(screen.queryByRole('heading', { name: 'No open issues' })).not.toBeInTheDocument()
  })

  it('says nothing about a backup for a service on an Active / Active pair: no notes, no PROTECTED, an empty issue list', async () => {
    // The server leaves `notes` empty and `protected` false while both devices carry the service (path.ProtectionReasons).
    const fleet = labFleet()
    fleet.services = [serviceFixture({ id: 'aa', name: 'Pylon DGW', health: 'OK', protected: false, notes: [] })]
    renderApp('/services/aa', createFakeBackend(fleet))
    await heading('Pylon DGW')
    expect(await screen.findByRole('heading', { name: 'No open issues' })).toBeInTheDocument()
    expect(screen.queryByText(/It is not running on its normal path/)).not.toBeInTheDocument()
    expect(screen.queryByText(/is the backup leg and it is active/)).not.toBeInTheDocument()
    expect(screen.queryByText('PROTECTED')).not.toBeInTheDocument()
  })

  it('still explains a backup input in use on an Active / Active pair', async () => {
    const fleet = labFleet()
    fleet.services = [serviceFixture({ id: 'aa', name: 'Pylon DGW', health: 'WARNING', protected: true, notes: ['DGW 01 takes its backup input IN 233.33.1.2:50000'] })]
    renderApp('/services/aa', createFakeBackend(fleet))
    await heading('Pylon DGW')
    expect(await screen.findByText(/No alarm is open, and the service is WARNING/)).toBeInTheDocument()
    expect(screen.getAllByText(/DGW 01 takes its backup input/).length).toBeGreaterThan(0)
  })

  it('opens an alarm in the drawer with the services it affects and its timeline', async () => {
    renderApp('/services/s1', createFakeBackend(labFleet()))
    await userEvent.click(await screen.findByRole('button', { name: 'TS Loss' }))
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    expect(await within(drawer).findByRole('list', { name: 'Alarm events' })).toBeInTheDocument()
    expect(within(drawer).getByRole('link', { name: 'Skiff Action HD' })).toHaveAttribute('href', '/services/s1')
    expect(within(drawer).getByText('severity changed')).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('lists all alarms of the service, open and cleared, and filters them by state', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/services/s1?tab=alarms', backend)
    await heading('Skiff Action HD')
    const grid = await screen.findByRole('grid', { name: 'Service alarms' })
    await within(grid).findByText('TS Loss')
    expect(within(grid).getByText('Input bitrate low')).toBeInTheDocument()
    expect(within(grid).getByText('Cleared (inferred)')).toBeInTheDocument()
    expect(backend.requests.some((r) => r.path === '/alarms' && r.query.get('serviceId') === 's1' && r.query.get('state') === 'all')).toBe(true)
    await userEvent.selectOptions(screen.getByLabelText('State'), 'Open')
    await waitFor(() => { expect(within(screen.getByRole('grid', { name: 'Service alarms' })).queryByText('Input bitrate low')).not.toBeInTheDocument() })
    expect(router.state.location.search).toEqual({ tab: 'alarms' })
  })

  it('lists the members with role, kind and label', async () => {
    renderApp('/services/s1?tab=members', createFakeBackend(labFleet()))
    const table = await screen.findByRole('table')
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveTextContent('source')
    expect(rows[0]).toHaveTextContent('Source 233.1.1.1:50000')
    expect(rows[0]).toHaveTextContent('UDP')
    expect(rows[1]).toHaveTextContent('output service')
    expect(within(rows[0] as HTMLElement).getByRole('link', { name: 'Alpha' })).toHaveAttribute('href', '/devices/a')
  })

  it('tells a receive-only member from the entities the service runs on', async () => {
    const fleet = labFleet()
    const backend = createFakeBackend({
      ...fleet,
      members: {
        s1: [
          ...(fleet.members?.['s1'] ?? []),
          { entityId: 'e9', vdcmId: 'b', vdcmName: 'Bravo', kind: 'source', label: 'IN 233.31.1.1:50000', protocol: 'UDP', role: 'receiver' },
        ],
      },
    })
    renderApp('/services/s1?tab=members', backend)
    const table = await screen.findByRole('table')
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(3)
    expect(rows[0]).not.toHaveTextContent('not forwarded')
    expect(rows[2]).toHaveTextContent('receiver')
    expect(rows[2]).toHaveTextContent('not forwarded')
    expect(within(rows[2] as HTMLElement).getByText(/^receiver/)).toHaveAttribute('title', expect.stringContaining('forwards none of it'))
    expect(within(rows[2] as HTMLElement).getByRole('link', { name: 'Bravo' })).toHaveAttribute('href', '/devices/b')
  })

  it('opens the History tab from the tab strip and keeps it in the URL', async () => {
    const { router } = renderApp('/services/s1', createFakeBackend(historyFleet()))
    await heading('Skiff Action HD')
    await userEvent.click(screen.getByRole('tab', { name: 'History' }))
    const panel = await screen.findByRole('tabpanel')
    expect(await within(panel).findByRole('list', { name: 'Service history' })).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ tab: 'history' })
  })

  it('says when the service does not exist', async () => {
    renderApp('/services/nope', createFakeBackend(labFleet()))
    expect(await screen.findByRole('heading', { name: 'This service does not exist' })).toBeInTheDocument()
  })
})
