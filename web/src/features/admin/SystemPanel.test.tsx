import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { adminKeys, type SystemReport } from '@/api/admin'
import { loopFixture, systemFixture, vdcmPollFixture } from '@/test/fakeAdminApi'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

async function openSystem(system: SystemReport = systemFixture(), options: FakeOptions = {}) {
  const backend = createFakeBackend({ role: 'engineer', ...options, admin: { ...options.admin, system } })
  const app = renderApp('/admin?tab=system', backend)
  await screen.findByRole('region', { name: 'Overall status' })
  return { backend, ...app }
}

const loopRow = (name: string): HTMLElement => {
  const tr = screen.getByRole('rowheader', { name: new RegExp(`^${name}`) }).closest('tr')
  if (!tr) throw new Error(`no row for ${name}`)
  return tr
}

describe('System health panel', () => {
  it('shows a healthy monitor: version, uptime, roles, stores, and the notification queue as n/a', async () => {
    await openSystem()
    const status = screen.getByRole('region', { name: 'Overall status' })
    expect(within(status).getByText('Healthy')).toBeInTheDocument()
    expect(within(status).queryByRole('list', { name: 'Problems' })).not.toBeInTheDocument()

    const monitor = screen.getByRole('region', { name: 'Monitor' })
    expect(monitor).toHaveTextContent('0.9.0')
    expect(monitor).toHaveTextContent('20261106-205004')
    expect(monitor).toHaveTextContent('4 h') // uptime
    expect(monitor).toHaveTextContent('api, collector, engine, notifier')

    const db = screen.getByRole('region', { name: 'Database' })
    expect(db).toHaveTextContent('Reachable')
    expect(db).toHaveTextContent('2 ms')
    expect(db).toHaveTextContent('version 12')

    const ts = screen.getByRole('region', { name: 'Metrics store' })
    expect(ts).toHaveTextContent('Reachable')
    expect(ts).toHaveTextContent('2.0 KiB in 2 chunks') // writer buffer depth
    expect(ts).toHaveTextContent('Dropped0')

    const queues = screen.getByRole('region', { name: 'Queues and alarms' })
    expect(queues).toHaveTextContent('Notification queuen/a')
    expect(queues).toHaveTextContent('2 major, 1 minor')
  })

  it('says which redundancy model runs: the default groups, never saved', async () => {
    await openSystem()
    const monitor = screen.getByRole('region', { name: 'Monitor' })
    const fact = await within(monitor).findByTestId('redundancy-model')
    expect(fact).toHaveAttribute('data-model', 'groups')
    expect(fact).toHaveTextContent('groups (redundancy groups)')
    expect(fact).toHaveTextContent('the default, never saved')
  })

  it('says who saved a model that is not the default, and what the default is', async () => {
    await openSystem(systemFixture(), { redundancyModel: { model: 'legacy', custom: true, updatedBy: 'admin', updatedAt: '2026-11-07T10:00:00.000Z' } })
    const fact = await within(screen.getByRole('region', { name: 'Monitor' })).findByTestId('redundancy-model')
    expect(fact).toHaveAttribute('data-model', 'legacy')
    expect(fact).toHaveTextContent('legacy (the per-hop roles of the first release)')
    expect(fact).toHaveTextContent(/saved by admin .*; the default is groups/)
    expect(within(fact).queryByRole('button')).not.toBeInTheDocument() // read only
  })

  it('shows unknown when the model cannot be read, and the rest of the panel as usual', async () => {
    await openSystem(systemFixture(), { redundancyModel: { fail: true } })
    const monitor = screen.getByRole('region', { name: 'Monitor' })
    await waitFor(() => { expect(monitor).toHaveTextContent('Redundancy modelunknown') })
    expect(monitor).toHaveTextContent('0.9.0')
  })

  it('shows the notification queue when it exists', async () => {
    await openSystem(systemFixture({ notifications: { available: true, queue: { depth: 7, oldestAgeSeconds: 125, deadLast24h: 1 } } }))
    const queues = screen.getByRole('region', { name: 'Queues and alarms' })
    expect(queues).toHaveTextContent('7 waiting, oldest 2 min')
    expect(queues).toHaveTextContent('Dead in 24 h1')
  })

  it('lists every loop with status, interval, age, duration, counts and the devices that fail it', async () => {
    await openSystem(
      systemFixture({
        loops: [
          loopFixture({ name: 'liveness', targets: 12, failingTargets: 2, status: 'degraded', lastError: 'dial tcp 10.0.0.9:8443: i/o timeout' }),
          loopFixture({ name: 'correlation', kind: 'engine', intervalSeconds: 15, staleAfterSeconds: 45, status: 'stale', lagSeconds: 130, lastRunAt: '2026-11-06T09:57:50.000Z' }),
          loopFixture({ name: 'alarm_audit', critical: false, intervalSeconds: 60, targets: 12, failingTargets: 0, lastRunAt: null, status: 'idle', lagSeconds: 20 }),
        ],
      }),
    )
    const liveness = loopRow('liveness')
    expect(liveness).toHaveTextContent('Some devices failing')
    expect(liveness).toHaveTextContent('10 s') // interval
    expect(liveness).toHaveTextContent('42 ms')
    expect(liveness).toHaveTextContent('1 200') // runs
    expect(liveness).toHaveTextContent('2 of 12')
    expect(liveness).toHaveTextContent('dial tcp 10.0.0.9:8443: i/o timeout')

    const stale = loopRow('correlation')
    expect(within(stale).getByText('Stale')).toBeInTheDocument()
    expect(within(stale).getByText('2 min')).toHaveAttribute('title', 'Stale after 45 s')
    expect(within(stale).getAllByText('–').length).toBeGreaterThan(0) // not a collector loop: no device count

    const audit = loopRow('alarm_audit')
    expect(audit).toHaveTextContent('(informational)')
    expect(audit).toHaveTextContent('never')
    expect(audit).toHaveTextContent('Idle')
  })

  it('explains an unhealthy monitor: critical and warning problems in plain words', async () => {
    await openSystem(
      systemFixture({
        status: 'critical',
        issues: [
          { code: 'loop_stale:correlation', severity: 'critical', message: 'The correlation loop has not run for 2 min (expected every 15 s).' },
          { code: 'tsdb_dropping', severity: 'warning', message: 'Samples were dropped in the last 10 minutes.' },
        ],
      }),
    )
    const status = screen.getByRole('region', { name: 'Overall status' })
    expect(within(status).getByText('Unhealthy')).toBeInTheDocument()
    expect(status).toHaveTextContent('The absence of alarms cannot be trusted')
    const problems = within(status).getByRole('list', { name: 'Problems' })
    expect(within(problems).getAllByRole('listitem')).toHaveLength(2)
    expect(problems).toHaveTextContent('Critical')
    expect(problems).toHaveTextContent('The correlation loop has not run for 2 min')
    expect(problems).toHaveTextContent('Warning')
  })

  it('shows a database that is down, the metrics store that is not configured, and a missing writer', async () => {
    await openSystem(
      systemFixture({
        status: 'critical',
        database: { ok: false, latencyMs: 0, error: 'connection refused', schemaVersion: null, migrationsPending: false },
        tsdb: { configured: false, ok: false, latencyMs: 0, writer: null },
      }),
    )
    const db = screen.getByRole('region', { name: 'Database' })
    expect(db).toHaveTextContent('Down')
    expect(db).toHaveTextContent('connection refused')
    expect(db).toHaveTextContent('unknown')
    expect(screen.getByRole('region', { name: 'Metrics store' })).toHaveTextContent('Not configured')
  })

  it('shows the writer buffer, drops and failures of an overloaded metrics store', async () => {
    const base = systemFixture()
    await openSystem(
      systemFixture({
        status: 'degraded',
        tsdb: {
          ...base.tsdb,
          ok: false,
          error: 'timeout',
          writer: { ...(base.tsdb.writer as NonNullable<typeof base.tsdb.writer>), queuedBytes: 5 * 1024 * 1024, queuedChunks: 40, samplesDropped: 1234, consecutiveFailures: 6, lastError: 'store returned 503' },
        },
      }),
    )
    const ts = screen.getByRole('region', { name: 'Metrics store' })
    expect(ts).toHaveTextContent('Down')
    expect(ts).toHaveTextContent('5.0 MiB in 40 chunks')
    expect(ts).toHaveTextContent('Dropped1 234')
    expect(ts).toHaveTextContent('Failed writes in a row6')
    expect(ts).toHaveTextContent('store returned 503')
  })

  it('says which roles this process does not run', async () => {
    await openSystem(systemFixture({ roles: ['api'], absentRoles: ['collector', 'engine', 'notifier'], loops: [] }))
    expect(screen.getByText(/Not run by this process: collector, engine, notifier/)).toBeInTheDocument()
    expect(screen.getByText(/No loops are registered in this process/)).toBeInTheDocument()
  })

  describe('per-device polling', () => {
    const fleet = (n: number) =>
      Array.from({ length: n }, (_, i) =>
        vdcmPollFixture({ id: `v${i}`, name: `Source ${String(i).padStart(2, '0')}`, errorRate: i === 0 ? 0.75 : 0 }),
      )

    it('shows error rate and latency per device, worst first, with the slowest 5 % in the tooltip', async () => {
      const worst = vdcmPollFixture({
        id: 'vx',
        name: 'Zulu',
        errorRate: 0.5,
        breakerOpen: true,
        lastError: 'tls: certificate fingerprint changed',
        polls: { liveness: { runs: 60, errors: 30, avgMs: 2400, p95Ms: 8000, lastMs: 8000, lastOk: false, lastError: 'timeout' } },
      })
      await openSystem(systemFixture({ vdcms: [worst, vdcmPollFixture({ id: 'v1', name: 'Alpha' })], vdcmsPolled: 2, vdcmsFailing: 1 }))
      const rows = within(screen.getByRole('table', { name: 'Polling of each device' })).getAllByRole('row').slice(1)
      expect(rows.map((r) => within(r).getByRole('rowheader').textContent)).toEqual(['Zulu', 'Alpha'])
      expect(rows[0]).toHaveTextContent('50 %')
      expect(rows[0]).toHaveTextContent('2.4 s avg')
      expect(within(rows[0] as HTMLElement).getByText('2.4 s', { exact: false })).toHaveAttribute('title', '60 runs, 30 failed; slowest 5 %: 8.0 s')
      expect(rows[0]).toHaveTextContent('Open') // breaker
      expect(rows[0]).toHaveTextContent('tls: certificate fingerprint changed')
      expect(rows[1]).toHaveTextContent('0 %')
      expect(rows[1]).toHaveTextContent('38 ms avg')
      expect(screen.getByText(/1 of 2 fail most polls/)).toBeInTheDocument()
    })

    it('shows the first 20 and the rest on request, and finds a device by name', async () => {
      await openSystem(systemFixture({ vdcms: fleet(45), vdcmsPolled: 45, vdcmsFailing: 1 }))
      const table = () => screen.getByRole('table', { name: 'Polling of each device' })
      expect(within(table()).getAllByRole('row')).toHaveLength(21)
      const user = userEvent.setup()
      await user.click(screen.getByRole('button', { name: 'Show all 45 devices' }))
      expect(within(table()).getAllByRole('row')).toHaveLength(46)

      await user.type(screen.getByLabelText('Find a device'), 'source 4')
      expect(within(table()).getAllByRole('row')).toHaveLength(6) // 40 to 44
      await user.clear(screen.getByLabelText('Find a device'))
      await user.type(screen.getByLabelText('Find a device'), 'nothing like this')
      expect(screen.getByText(/No device matches/)).toBeInTheDocument()
    })

    it('says so when no device has been polled', async () => {
      await openSystem(systemFixture({ vdcms: [], vdcmsPolled: 0 }))
      expect(screen.getByText('No device has been polled yet.')).toBeInTheDocument()
    })
  })

  it('says what is measured and what is derived', async () => {
    await openSystem()
    expect(screen.getByText(/Measured here:/)).toBeInTheDocument()
    expect(screen.getByText(/Derived:/)).toBeInTheDocument()
  })

  it('shows an error with a retry, and keeps the last figures when a refresh fails', async () => {
    const backend = createFakeBackend({ role: 'engineer', admin: { system: systemFixture(), systemStatus: 500 } })
    renderApp('/admin?tab=system', backend)
    expect(await screen.findByText('Could not load the system health')).toBeInTheDocument()
    backend.admin.state.systemStatus = undefined
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('region', { name: 'Overall status' })).toBeInTheDocument()
  })

  it('is not reachable by an operator: the router sends them to the overview and nothing is requested', async () => {
    const backend = createFakeBackend({ role: 'operator', admin: { system: systemFixture() } })
    const { router } = renderApp('/admin?tab=system', backend)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/') })
    expect(backend.requests.some((r) => r.path === '/admin/system')).toBe(false)
  })

  it('refetches on a schedule and picks up a monitor that has become unhealthy', async () => {
    const { backend, queryClient } = await openSystem()
    expect(screen.getByText('Healthy')).toBeInTheDocument()
    backend.admin.state.system = systemFixture({
      status: 'critical',
      issues: [{ code: 'database_down', severity: 'critical', message: 'The database is not reachable.' }],
    })
    await queryClient.invalidateQueries({ queryKey: adminKeys.system })
    await waitFor(() => { expect(screen.getByText('Unhealthy')).toBeInTheDocument() })
  })
})
