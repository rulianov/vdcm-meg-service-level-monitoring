import { screen, waitFor, within } from '@testing-library/react'
import { adminKeys, type HealthIssue } from '@/api/admin'
import { systemFixture } from '@/test/fakeAdminApi'
import { createFakeBackend, urlOf, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const stale: HealthIssue = { code: 'loop_stale:correlation', severity: 'critical', message: 'The correlation loop has not run for 2 min (expected every 15 s).' }
const dbDown: HealthIssue = { code: 'database_down', severity: 'critical', message: 'The database is not reachable: alarms and states cannot be stored or read.' }
const dropping: HealthIssue = { code: 'tsdb_dropping', severity: 'warning', message: 'Samples were dropped in the last 10 minutes.' }

const diskLow: HealthIssue = { code: 'disk_space_low', severity: 'warning', message: 'Disk space is running low. Disk 18 % free (15 GiB of 87 GiB): PostgreSQL 0.6 GiB.' }
const diskCritical: HealthIssue = { code: 'disk_space_critical', severity: 'critical', message: 'The disk is almost full. Disk 6 % free (5.2 GiB of 87 GiB).' }
const diskUnknown: HealthIssue = { code: 'disk_unknown', severity: 'warning', message: 'Disk space of [postgres] cannot be measured.' }
const pgUnmeasured: HealthIssue = { code: 'disk_postgres_unmeasured', severity: 'warning', message: 'The disk of PostgreSQL is not monitored.' }

const unhealthy = (...issues: HealthIssue[]) => systemFixture({ status: 'critical', issues })

const banner = () => screen.queryByRole('alert', { name: 'The monitor is unhealthy' })

function options(role: FakeOptions['role'], system = systemFixture()): FakeOptions {
  return { role, admin: { system } }
}

describe('Health banner', () => {
  it('shows nothing while the monitor is healthy', async () => {
    renderApp('/', createFakeBackend(options('viewer')))
    await screen.findByRole('heading', { name: 'Overview' })
    expect(banner()).not.toBeInTheDocument()
  })

  it('shows nothing for a warning: only an untrustworthy monitor interrupts every page', async () => {
    renderApp('/', createFakeBackend(options('viewer', systemFixture({ status: 'degraded', issues: [dropping] }))))
    await screen.findByRole('heading', { name: 'Overview' })
    expect(banner()).not.toBeInTheDocument()
  })

  it('tells every signed-in user, on any page, that the absence of alarms cannot be trusted, and why', async () => {
    renderApp('/alarms', createFakeBackend(options('viewer', unhealthy(stale, dbDown))))
    const alert = await screen.findByRole('alert', { name: 'The monitor is unhealthy' })
    expect(alert).toHaveTextContent('The absence of alarms cannot be trusted')
    expect(within(alert).getByText(stale.message)).toBeInTheDocument()
    expect(within(alert).getByText(dbDown.message)).toBeInTheDocument()
    // A viewer cannot open the page that has the detail, so there is no link to it.
    expect(within(alert).queryByRole('link')).not.toBeInTheDocument()
  })

  it('links an engineer to the System health page', async () => {
    renderApp('/devices', createFakeBackend(options('engineer', unhealthy(stale))))
    const alert = await screen.findByRole('alert', { name: 'The monitor is unhealthy' })
    expect(within(alert).getByRole('link', { name: 'System health' })).toHaveAttribute('href', '/admin?tab=system')
  })

  it('names the first three problems and counts the rest; warnings stay out of it', async () => {
    const many = ['a', 'b', 'c', 'd', 'e'].map((x): HealthIssue => ({ code: `loop_stale:${x}`, severity: 'critical', message: `Loop ${x} is stale.` }))
    renderApp('/', createFakeBackend(options('viewer', unhealthy(...many, dropping))))
    const alert = await screen.findByRole('alert', { name: 'The monitor is unhealthy' })
    expect(within(alert).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['Loop a is stale.', 'Loop b is stale.', 'Loop c is stale.', 'And 2 more.'])
    expect(alert).not.toHaveTextContent('Samples were dropped')
  })

  it('appears when the monitor turns unhealthy and goes when it recovers, without a reload', async () => {
    const backend = createFakeBackend(options('viewer'))
    const { queryClient } = renderApp('/', backend)
    await screen.findByRole('heading', { name: 'Overview' })
    await waitFor(() => { expect(backend.requests.some((r) => r.path === '/health-summary')).toBe(true) })
    expect(banner()).not.toBeInTheDocument()

    backend.admin.state.system = unhealthy(stale)
    await queryClient.invalidateQueries({ queryKey: adminKeys.summary })
    expect(await screen.findByRole('alert', { name: 'The monitor is unhealthy' })).toBeInTheDocument()

    backend.admin.state.system = systemFixture()
    await queryClient.invalidateQueries({ queryKey: adminKeys.summary })
    await waitFor(() => { expect(banner()).not.toBeInTheDocument() })
  })

  it('stays silent when the check itself fails: the live indicator reports an unreachable monitor', async () => {
    const backend = createFakeBackend(options('viewer', unhealthy(stale)))
    const real = backend.fetch.getMockImplementation()
    if (!real) throw new Error('no implementation')
    backend.fetch.mockImplementation((input, init) => {
      if (urlOf(input).endsWith('/health-summary')) return Promise.reject(new TypeError('network down'))
      return real(input, init)
    })
    renderApp('/', backend)
    await screen.findByRole('heading', { name: 'Overview' })
    await waitFor(() => { expect(backend.fetch.mock.calls.some(([u]) => urlOf(u).endsWith('/health-summary'))).toBe(true) })
    expect(banner()).not.toBeInTheDocument()
  })

  describe('disk space', () => {
    it('shows a quiet warning bar for a disk that is running low, on every page, for everybody', async () => {
      renderApp('/alarms', createFakeBackend(options('viewer', systemFixture({ status: 'degraded', issues: [diskLow] }))))
      const bar = await screen.findByRole('status', { name: 'Disk space is running low' })
      expect(bar).toHaveTextContent('Disk space is running low.')
      expect(within(bar).getByText(diskLow.message)).toBeInTheDocument()
      expect(banner()).not.toBeInTheDocument() // the monitor itself is still trustworthy
      expect(within(bar).queryByRole('link')).not.toBeInTheDocument() // a viewer cannot open the page
    })

    it('links an engineer from the warning to the page', async () => {
      renderApp('/devices', createFakeBackend(options('engineer', systemFixture({ status: 'degraded', issues: [diskLow] }))))
      const bar = await screen.findByRole('status', { name: 'Disk space is running low' })
      expect(within(bar).getByRole('link', { name: 'System health' })).toHaveAttribute('href', '/admin?tab=system')
    })

    it('uses its own words when the disk is the only critical problem', async () => {
      renderApp('/', createFakeBackend(options('viewer', unhealthy(diskCritical))))
      const alert = await screen.findByRole('alert', { name: 'The disk is almost full' })
      expect(alert).toHaveTextContent('The monitor may soon be unable to store alarms and metrics.')
      expect(alert).not.toHaveTextContent('The absence of alarms cannot be trusted')
    })

    it('keeps the general words when something else is critical too', async () => {
      renderApp('/', createFakeBackend(options('viewer', unhealthy(diskCritical, dbDown))))
      const alert = await screen.findByRole('alert', { name: 'The monitor is unhealthy' })
      expect(alert).toHaveTextContent(diskCritical.message)
      expect(alert).toHaveTextContent(dbDown.message)
    })

    it('warns when the disk cannot be measured, but stays silent about a disk that is simply not monitored', async () => {
      renderApp('/', createFakeBackend(options('viewer', systemFixture({ status: 'degraded', issues: [diskUnknown] }))))
      const bar = await screen.findByRole('status', { name: 'Disk space is running low' })
      expect(bar).toHaveTextContent('The disk space cannot be measured.')
    })

    it('does not interrupt every page for a PostgreSQL disk that was never set up', async () => {
      renderApp('/', createFakeBackend(options('viewer', systemFixture({ status: 'degraded', issues: [pgUnmeasured] }))))
      await screen.findByRole('heading', { name: 'Overview' })
      expect(screen.queryByRole('status', { name: 'Disk space is running low' })).not.toBeInTheDocument()
      expect(banner()).not.toBeInTheDocument()
    })
  })
})
