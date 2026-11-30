import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, vdcmFixture } from '@/test/fakeVdcmApi'
import { haGroupFixture } from '@/test/fakeHaGroupsApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const minutesAgo = (n: number) => new Date(Date.now() - n * 60_000).toISOString()

const fleet = () => [
  vdcmFixture({ id: 'b', name: 'Bravo', mgmtHost: '10.0.0.2', tags: ['site-b'], health: 'OK', swVersion: '26.1.2-93' }),
  vdcmFixture({
    id: 'a',
    name: 'Alpha',
    deviceName: 'xcoder-01',
    mgmtHost: '10.0.0.1',
    health: 'ALARM',
    swVersion: '26.1.1-80',
    reachability: { rest: 'down', serviceMetrics: 'up', hostMetrics: 'tls_error' },
    lastDiscoveryAt: minutesAgo(2),
    tags: ['site-a', 'prod'],
    ha: { groupId: 'g1', role: 'main', groupName: 'DGW pair', groupType: 'pair', state: 'member' },
  }),
  vdcmFixture({
    id: 'c',
    name: 'Charlie',
    mgmtHost: '10.0.0.3',
    health: 'WARNING',
    enabled: false,
    reachability: { rest: 'auth_failed', serviceMetrics: 'unknown', hostMetrics: 'unknown' },
    tags: ['site-a'],
  }),
]

const rowByName = (name: string) => screen.getByRole('row', { name: new RegExp(name) })

describe('Device list', () => {
  it('shows one row per device with health, reachability per interface, HA role, age and tags, worst first', async () => {
    renderApp('/devices', createFakeBackend({ vdcms: fleet() }))
    await screen.findByRole('grid', { name: 'Devices' })
    await screen.findByText('Alpha')

    const names = screen.getAllByRole('row').slice(1).map((r) => within(r).getByRole('link').textContent)
    expect(names).toEqual(['Alpha', 'Charlie', 'Bravo'])

    const alpha = rowByName('Alpha')
    expect(within(alpha).getByText('ALARM')).toBeInTheDocument()
    expect(within(alpha).getByRole('link', { name: 'Alpha' })).toHaveAttribute('href', '/devices/a')
    expect(within(alpha).getByText('xcoder-01')).toBeInTheDocument()
    expect(within(alpha).getByText('10.0.0.1:8443')).toBeInTheDocument()
    expect(within(alpha).getByText('26.1.1-80')).toBeInTheDocument()
    expect(within(alpha).getByText('Main · DGW pair')).toBeInTheDocument()
    expect(within(alpha).getByText('2 min ago')).toBeInTheDocument()
    expect(within(alpha).getByText('site-a')).toBeInTheDocument() // the tags are chips
    expect(within(alpha).getByText('prod')).toBeInTheDocument()

    // Three separate chips: word + icon, never colour alone.
    const rest = alpha.querySelector('[data-channel="rest"]')
    const svc = alpha.querySelector('[data-channel="serviceMetrics"]')
    const host = alpha.querySelector('[data-channel="hostMetrics"]')
    expect(rest).toHaveTextContent('REST down')
    expect(rest?.querySelector('[data-icon="x"]')).not.toBeNull()
    expect(svc).toHaveTextContent('Svc up')
    expect(svc?.querySelector('[data-icon="check"]')).not.toBeNull()
    expect(host).toHaveTextContent('Host TLS error')
    expect(host?.querySelector('[data-icon="shield"]')).not.toBeNull()

    const charlie = rowByName('Charlie')
    expect(charlie.querySelector('[data-channel="rest"]')).toHaveTextContent('REST login failed')
    expect(within(charlie).getByText('never')).toBeInTheDocument()
    expect(within(charlie).getByText('Disabled')).toBeInTheDocument()
  })

  it('has an HA column: group and role, the declared role marked as not confirmed, a dash for a device alone', async () => {
    const devices = [
      ...fleet(),
      vdcmFixture({ id: 'd', name: 'Delta', mgmtHost: '10.0.0.4', ha: { groupId: null, role: 'backup' } }),
      vdcmFixture({ id: 'e', name: 'Echo', mgmtHost: '10.0.0.5', ha: { groupId: 'g1', role: 'spare', groupName: 'Pool 1', groupType: 'pool', state: 'member' } }),
    ]
    renderApp('/devices', createFakeBackend({ vdcms: devices }))
    await screen.findByText('Alpha')
    expect(screen.getByRole('columnheader', { name: 'HA' })).toBeInTheDocument()
    expect(within(rowByName('Alpha')).getByText('Main · DGW pair')).toBeInTheDocument()
    expect(within(rowByName('Echo')).getByText('Spare · Pool 1')).toBeInTheDocument()
    expect(within(rowByName('Delta')).getByText('Declared backup (not confirmed)')).toBeInTheDocument()
    expect(within(rowByName('Bravo')).queryByText(/Main|Backup|Declared/)).not.toBeInTheDocument()
  })

  it('opens the group of a device from its HA cell, without opening the device', async () => {
    const backend = createFakeBackend({
      vdcms: [
        vdcmFixture({ id: 'a', name: 'Alpha', ha: { groupId: 'g1', role: 'main', groupName: 'DGW pair', groupType: 'pair', state: 'member' } }),
        vdcmFixture({ id: 'b', name: 'Bravo', ha: { groupId: 'g1', role: 'backup', groupName: 'DGW pair', groupType: 'pair', state: 'member' } }),
      ],
      haGroups: [haGroupFixture({ id: 'g1', name: 'DGW pair', members: [
        { vdcmId: 'a', name: 'Alpha', role: 'main', active: true, reachable: true, state: 'active' },
        { vdcmId: 'b', name: 'Bravo', role: 'backup', active: false, reachable: true, state: 'standby' },
      ] })],
    })
    const { router } = renderApp('/devices', backend)
    await screen.findByText('Alpha')
    await userEvent.click(within(rowByName('Alpha')).getByRole('button', { name: 'Main · DGW pair' }))
    expect(await screen.findByRole('dialog', { name: 'Edit DGW pair' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/devices')
  })

  it('shows the HA cell as plain text to a viewer: only engineers edit groups', async () => {
    renderApp('/devices', createFakeBackend({ role: 'viewer', vdcms: [vdcmFixture({ id: 'a', name: 'Alpha', ha: { groupId: 'g1', role: 'main', groupName: 'DGW pair', groupType: 'pair', state: 'member' } })] }))
    await screen.findByText('Alpha')
    expect(screen.getByText('Main · DGW pair')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Main · DGW pair' })).not.toBeInTheDocument()
  })

  it('opens the detail page when a row is clicked', async () => {
    const { router } = renderApp('/devices', createFakeBackend({ vdcms: fleet() }))
    await screen.findByText('Bravo')
    await userEvent.click(within(rowByName('Bravo')).getByText('26.1.2-93'))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/devices/b') })
    expect(await screen.findByRole('heading', { name: 'Bravo' })).toBeInTheDocument()
  })

  it('filters by health through the URL and the server', async () => {
    const backend = createFakeBackend({ vdcms: fleet() })
    const { router } = renderApp('/devices', backend)
    await screen.findByText('Bravo')
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /Health/ }))
    await user.click(await screen.findByRole('menuitemcheckbox', { name: 'ALARM' }))
    await waitFor(() => { expect(screen.queryByText('Bravo')).not.toBeInTheDocument() })
    expect(screen.getByText('Alpha')).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ health: ['ALARM'] })
    expect(backend.requests.some((r) => r.path === '/vdcms' && r.query.get('health') === 'ALARM')).toBe(true)
  })

  it('starts from the filters in the URL and matches several values on the client', async () => {
    const backend = createFakeBackend({ vdcms: fleet() })
    renderApp(`/devices?health=${encodeURIComponent('["ALARM","WARNING"]')}`, backend)
    await screen.findByText('Alpha')
    expect(screen.getByText('Charlie')).toBeInTheDocument()
    expect(screen.queryByText('Bravo')).not.toBeInTheDocument()
    // Two values cannot be sent as one registry parameter: the list was fetched unfiltered.
    expect(backend.requests.some((r) => r.path === '/vdcms' && r.query.has('health'))).toBe(false)
    expect(screen.getByRole('button', { name: 'Remove filter Health: ALARM' })).toBeInTheDocument()
  })

  it('filters by tag using the device tags, with counts', async () => {
    const backend = createFakeBackend({ vdcms: fleet() })
    renderApp('/devices', backend)
    await screen.findByText('Bravo')
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^Tag\s*(\(\d+\))?$/ }))
    expect((await screen.findAllByRole('menuitemcheckbox')).map((o) => o.textContent)).toEqual(['prod (1)', 'site-a (2)', 'site-b (1)'])
    await user.click(screen.getByRole('menuitemcheckbox', { name: 'site-b (1)' }))
    await waitFor(() => { expect(screen.queryByText('Alpha')).not.toBeInTheDocument() })
    expect(screen.getByText('Bravo')).toBeInTheDocument()
    expect(backend.requests.some((r) => r.query.get('tag') === 'site-b')).toBe(true)
  })

  it('searches by text after typing stops and puts q in the URL', async () => {
    const backend = createFakeBackend({ vdcms: fleet() })
    const { router } = renderApp('/devices', backend)
    await screen.findByText('Bravo')
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search devices' }), 'alp')
    await waitFor(() => { expect(screen.queryByText('Bravo')).not.toBeInTheDocument() })
    expect(screen.getByText('Alpha')).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ q: 'alp' })
    expect(backend.requests.filter((r) => r.path === '/vdcms' && r.query.get('q') !== null).map((r) => r.query.get('q'))).toEqual(['alp'])
  })

  it('says so when no device matches and clears the filters', async () => {
    renderApp('/devices?q=zzz', createFakeBackend({ vdcms: fleet() }))
    expect(await screen.findByRole('heading', { name: 'No devices match these filters' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(await screen.findByText('Alpha')).toBeInTheDocument()
    expect(screen.getByRole('searchbox', { name: 'Search devices' })).toHaveValue('')
  })

  it('shows an empty state with an Add device action for engineers', async () => {
    renderApp('/devices', createFakeBackend({ role: 'engineer' }))
    expect(await screen.findByRole('heading', { name: 'No devices registered yet' })).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Add device' })).toHaveLength(2) // header and empty state
  })

  it.each(['viewer', 'operator'] as const)('hides every registry control from a %s', async (role) => {
    renderApp('/devices', createFakeBackend({ role, vdcms: fleet() }))
    await screen.findByText('Alpha')
    expect(screen.queryByRole('button', { name: 'Add device' })).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Alpha' })).toBeInTheDocument()
  })

  it('has no Add action in the empty state for a viewer', async () => {
    renderApp('/devices', createFakeBackend({ role: 'viewer' }))
    expect(await screen.findByRole('heading', { name: 'No devices registered yet' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Add device' })).not.toBeInTheDocument()
  })

  it('counts unreachable devices on the rail item', async () => {
    renderApp('/devices', createFakeBackend({ vdcms: fleet() }))
    await screen.findByText('Alpha')
    // Alpha (REST down) and Charlie (login failed) count; Charlie is disabled, so only Alpha does.
    const link = await screen.findByRole('link', { name: /Devices/ })
    await waitFor(() => { expect(link).toHaveTextContent('1 need attention') })
  })

  it('shows the error and retries when the list cannot be loaded', async () => {
    const backend = createFakeBackend({ vdcms: fleet() })
    const real = backend.fetch.getMockImplementation()
    let fail = true
    backend.fetch.mockImplementation((input, init) =>
      fail && (typeof input === 'string' ? input : '').startsWith('/api/v1/vdcms')
        ? Promise.resolve(Response.json({ title: 'x', status: 500, detail: 'database is down' }, { status: 500 }))
        : (real?.(input, init) ?? Promise.reject(new Error('no impl'))),
    )
    renderApp('/devices', backend)
    expect(await screen.findByText('Could not load the device list', {}, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.getByText('database is down')).toBeInTheDocument()
    fail = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Alpha')).toBeInTheDocument()
  }, 10_000)
})

describe('Device list in a window of other widths', () => {
  const headers = () => within(screen.getByRole('grid', { name: 'Devices' })).getAllByRole('columnheader').map((h) => h.textContent)
  /** The grid is `width` px wide: jsdom has no layout, so the measurements are stubbed. */
  function gridWidth(width: number) {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ width, height: 400, top: 0, left: 0, right: width, bottom: 400, x: 0, y: 0, toJSON: () => ({}) })
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(width)
  }
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('shows every column in a wide window', async () => {
    gridWidth(2000)
    renderApp('/devices', createFakeBackend({ vdcms: fleet() }))
    await screen.findByText('Alpha')
    expect(headers()).toEqual(['Health', 'Name', 'Type', 'Management address', 'Version', 'REST / Svc metrics / Host metrics', 'HA', 'Last discovery', 'Tags'])
  })

  it('drops Tags, Version and Last discovery first', async () => {
    gridWidth(1000)
    renderApp('/devices', createFakeBackend({ vdcms: fleet() }))
    await screen.findByText('Alpha')
    expect(headers()).toEqual(['Health', 'Name', 'Type', 'Management address', 'REST / Svc metrics / Host metrics', 'HA'])
  })

  it('keeps what says whether the device is reachable when it must drop all it may', async () => {
    gridWidth(700)
    renderApp('/devices', createFakeBackend({ vdcms: fleet() }))
    await screen.findByText('Alpha')
    expect(headers()).toEqual(['Health', 'Name', 'Type', 'REST / Svc metrics / Host metrics'])
    expect(rowByName('Alpha')).toHaveTextContent(/REST\s*down/)
  })
})
