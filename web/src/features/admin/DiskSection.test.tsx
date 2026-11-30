import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { cleanupActionFixture, diskFixture, storageFixture, storageSettingsFixture, systemFixture } from '@/test/fakeAdminApi'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { formatCount } from '@/lib/format'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const GIB = 1024 ** 3
/** The page groups digits with a no-break space; the matcher compares with plain spaces. */
const n = (v: number) => formatCount(v).replace(/\s/g, ' ')

async function openDisk(role: 'engineer' | 'admin', admin: NonNullable<FakeOptions['admin']> = {}) {
  const backend = createFakeBackend({ role, admin: { system: systemFixture(), ...admin } })
  const app = renderApp('/admin?tab=system', backend)
  const region = await screen.findByRole('region', { name: 'Disk shared by PostgreSQL and VictoriaMetrics' })
  return { backend, region, ...app }
}

describe('Disk space section', () => {
  it('shows how much is free, who uses the disk, the stores and the estimate (labelled as one)', async () => {
    const { region } = await openDisk('engineer')
    expect(within(region).getByText('22 % free')).toBeInTheDocument()
    expect(region).toHaveTextContent('19.0 GiB of 87.0 GiB')
    const meter = within(region).getByRole('meter', { name: /Used space of the disk/ })
    expect(meter).toHaveAttribute('aria-valuenow', '78')
    expect(meter).toHaveAttribute('aria-valuetext', '78 % used, 22 % free')
    expect(region).toHaveTextContent('warning: below 20 % or 10 GiB free')
    expect(region).toHaveTextContent('An alarm clears only 3 points above its mark')

    const split = within(region).getByRole('table', { name: 'Who uses the disk' })
    expect(within(split).getByRole('rowheader', { name: 'PostgreSQL' })).toBeInTheDocument()
    expect(within(split).getByRole('rowheader', { name: 'VictoriaMetrics' })).toBeInTheDocument()
    expect(within(split).getByRole('rowheader', { name: 'Everything else' })).toBeInTheDocument()
    expect(within(split).getByRole('rowheader', { name: 'Free' })).toBeInTheDocument()
    expect(within(region).getByRole('img', { name: /Who uses the disk: PostgreSQL .* Free 19\.0 GiB/ })).toBeInTheDocument()

    const forecast = within(region).getByLabelText('Growth and estimate')
    expect(forecast).toHaveTextContent('Estimated time until full (an estimate at the current rate): about 38 days')
    expect(forecast).toHaveTextContent('free space shrinks by 512.0 MiB a day')
    expect(region).toHaveTextContent('Measured with statfs on /mnt/pgdata')

    const pg = screen.getByRole('region', { name: 'PostgreSQL size' })
    expect(pg).toHaveTextContent('This database121.0 MiB')
    expect(pg).toHaveTextContent('Other databases on the server120.0 MiB') // the scratch databases on the same server
    expect(pg).toHaveTextContent('Write-ahead log80.0 MiB')
    expect(within(pg).getByRole('rowheader', { name: 'service_path' })).toBeInTheDocument()
    expect(pg).toHaveTextContent(`${n(27_670)} rows`)
    const vm = screen.getByRole('region', { name: 'VictoriaMetrics size' })
    expect(vm).toHaveTextContent('Data on disk224.0 MiB')
    expect(vm).toHaveTextContent('90d (90 days)')
    expect(vm).toHaveTextContent(n(21_322))
    expect(vm).toHaveTextContent('cannot shorten this retention')
  })

  it('says there is no estimate without history and when the free space is not shrinking', async () => {
    const d = diskFixture({ forecast: { windows: [], daysUntilFull: null, note: 'Not enough history yet to estimate a trend.' } })
    const { region } = await openDisk('engineer', { storage: storageFixture({ disks: [d] }) })
    const forecast = within(region).getByLabelText('Growth and estimate')
    expect(forecast).toHaveTextContent('no estimate')
    expect(forecast).toHaveTextContent('Not enough history yet')
  })

  it('shows a critical disk with its alarm, in words as well as colour, and the read-only store', async () => {
    const d = diskFixture({ level: 'critical', percentFree: 6, freeBytes: 5.2 * GIB, readOnly: true })
    const storage = storageFixture({
      level: 'critical',
      disks: [d],
      alarms: [{ name: 'disk_space_critical', severity: 'critical', subject: 'Disk 6 % free (5.2 GiB of 87 GiB): PostgreSQL 0.3 GiB', openedAt: '2026-11-06T09:50:00.000Z', state: 'open' }],
    })
    const { region } = await openDisk('engineer', { storage })
    expect(within(region).getByText('Almost full')).toBeInTheDocument()
    expect(region).toHaveTextContent('VictoriaMetrics has stopped accepting new data')
    const alarms = screen.getByRole('list', { name: 'Disk alarms' })
    expect(alarms).toHaveTextContent('Critical alarm')
    expect(alarms).toHaveTextContent('disk_space_critical')
    expect(alarms).toHaveTextContent('Disk 6 % free (5.2 GiB of 87 GiB)')
  })

  it('names a disk that is not monitored, calmly, and one that should be but cannot be read, as an alert', async () => {
    const quiet = storageFixture({ unmeasured: [{ volume: 'postgres', configured: false, reason: 'no data directory is mounted for it (set VDCM_MON_DISK_PATHS)' }] })
    await openDisk('engineer', { storage: quiet })
    expect(screen.getByText(/The disk of PostgreSQL is not measured: no data directory is mounted/)).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('says that a volume is placed on a disk by the setting, not measured on its own', async () => {
    const d = diskFixture({ volumes: ['postgres', 'victoriametrics'], id: 'postgres+victoriametrics', assumed: ['postgres'] })
    const { region } = await openDisk('engineer', { storage: storageFixture({ disks: [d] }) })
    expect(region).toHaveTextContent('PostgreSQL is placed on this disk by the setting VDCM_MON_DISK_SHARED')
    expect(region).toHaveTextContent('not measured on its own')
  })

  it('does not mention the setting when every volume was measured', async () => {
    const { region } = await openDisk('engineer', { storage: storageFixture({ disks: [diskFixture()] }) })
    expect(region).not.toHaveTextContent('VDCM_MON_DISK_SHARED')
  })

  it('raises an alert for a configured disk that cannot be read', async () => {
    const broken = storageFixture({ unmeasured: [{ volume: 'victoriametrics', configured: true, reason: 'cannot read /mnt/vmdata: permission denied' }] })
    await openDisk('engineer', { storage: broken })
    expect(await screen.findByRole('alert')).toHaveTextContent('The disk of VictoriaMetrics is not measured: cannot read /mnt/vmdata')
  })
})

describe('Disk space settings and cleanup', () => {
  it('lets an engineer preview a stage and read the result, but not change settings or delete', async () => {
    const user = userEvent.setup()
    const { backend } = await openDisk('engineer', { cleanupPreview: { path_versions: { service_path: 4210 } } })
    expect(await screen.findByText('An administrator can change these settings.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Save disk space settings' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Clean now:/ })).not.toBeInTheDocument()
    expect(screen.getByLabelText('Warning below')).toBeDisabled()

    await user.click(await screen.findByRole('button', { name: 'Preview: Trim superseded service path versions' }))
    const result = await screen.findByRole('region', { name: 'Result of the preview of path_versions' })
    expect(result).toHaveTextContent('Preview, nothing was deleted')
    expect(result).toHaveTextContent('this would remove')
    expect(result).toHaveTextContent(`service_path: ${n(4210)} rows`)
    const post = backend.requests.find((r) => r.method === 'POST' && r.path === '/admin/storage/cleanup')
    expect(post?.body).toEqual({ stage: 'path_versions', dryRun: true })
  })

  it('shows the stages with what they never touch', async () => {
    await openDisk('engineer')
    const stages = await screen.findByRole('list', { name: 'Cleanup stages' })
    const items = within(stages).getAllByRole('listitem')
    expect(items).toHaveLength(5)
    expect(items[0]).toHaveTextContent('Apply the retention periods now')
    expect(items[0]).toHaveTextContent('used automatically')
    expect(items[3]).toHaveTextContent('Trim old alarm and incident history')
    expect(items[3]).toHaveTextContent('not used automatically')
    expect(items[2]).toHaveTextContent('Never touched: The audit log, always.')
  })

  it('asks an administrator to confirm a real cleanup, says it cannot be undone, and starts it', async () => {
    const user = userEvent.setup()
    const { backend } = await openDisk('admin')
    await user.click(await screen.findByRole('button', { name: 'Clean now: Trim delivery logs and mask counters' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent('cannot be restored')
    expect(dialog).toHaveTextContent('Never touched: The audit log, always.')
    await user.click(within(dialog).getByRole('button', { name: 'Delete now' }))
    await waitFor(() => {
      const post = backend.requests.find((r) => r.method === 'POST' && r.path === '/admin/storage/cleanup')
      expect(post?.body).toEqual({ stage: 'logs', dryRun: false })
    })
    expect(await screen.findByText('Cleanup started. The history below shows how it goes.')).toBeInTheDocument()
  })

  it('does not delete when the confirmation is cancelled', async () => {
    const user = userEvent.setup()
    const { backend } = await openDisk('admin')
    await user.click(await screen.findByRole('button', { name: 'Clean now: Apply the retention periods now' }))
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
    expect(backend.requests.some((r) => r.method === 'POST' && r.path === '/admin/storage/cleanup')).toBe(false)
  })

  it('saves changed thresholds with the ETag the page read', async () => {
    const user = userEvent.setup()
    const { backend } = await openDisk('admin')
    const warn = await screen.findByLabelText('Warning below')
    await user.clear(warn)
    await user.type(warn, '25')
    await user.click(screen.getByRole('button', { name: 'Save disk space settings' }))
    await waitFor(() => { expect(backend.admin.disk.settings.thresholds.warnPercentFree).toBe(25) })
    const put = backend.requests.find((r) => r.method === 'PUT' && r.path === '/admin/storage/settings')
    expect((put?.body as { thresholds: { warnPercentFree: number } }).thresholds.warnPercentFree).toBe(25)
    expect(await screen.findByText(/Disk space settings saved/)).toBeInTheDocument()
    // The gauge follows the new threshold.
    await waitFor(() => { expect(screen.getByText(/below 25 % or 10 GiB free/)).toBeInTheDocument() })
  })

  it('shows the server message at the field when the thresholds are out of order', async () => {
    const user = userEvent.setup()
    await openDisk('admin')
    const crit = await screen.findByLabelText('Critical below')
    await user.clear(crit)
    await user.type(crit, '30')
    await user.click(screen.getByRole('button', { name: 'Save disk space settings' }))
    expect(await screen.findByText('must be lower than the warning percentage')).toBeInTheDocument()
    expect(crit).toHaveAttribute('aria-invalid', 'true')
  })

  it('tells the user when somebody else saved first', async () => {
    const user = userEvent.setup()
    const { backend } = await openDisk('admin')
    const warn = await screen.findByLabelText('Warning below')
    backend.admin.disk.version += 1 // another administrator saved meanwhile
    await user.clear(warn)
    await user.type(warn, '30')
    await user.click(screen.getByRole('button', { name: 'Save disk space settings' }))
    expect(await screen.findByText(/Someone else changed these settings/)).toBeInTheDocument()
  })

  it('turns the stage switches off when the master switch is off, and keeps the dry-run switch with it', async () => {
    const user = userEvent.setup()
    await openDisk('admin')
    const master = await screen.findByLabelText(/Clean up automatically/)
    expect(screen.getByLabelText(/Dry run: only report/)).toBeEnabled()
    await user.click(master)
    expect(screen.getByLabelText(/Dry run: only report/)).toBeDisabled()
    expect(screen.getByRole('checkbox', { name: /Trim old alarm and incident history/ })).toBeDisabled()
  })

  it('lists what the monitor did and why, newest first', async () => {
    const actions = [
      cleanupActionFixture({ id: 3, stage: 'path_versions', startedAt: '2026-11-06T09:40:00.000Z', rows: 4210, result: { rows: 4210, tables: { service_path: 4210 }, notes: [] } }),
      cleanupActionFixture({ id: 2, stage: 'retention_now', dryRun: true, rows: 12, result: { rows: 12, tables: { alarm_history: 12 }, notes: ['alarm_history: at least this many'] } }),
      cleanupActionFixture({ id: 1, stage: '-', status: 'skipped', rows: 0, trigger: 'auto', result: { rows: 0, tables: {}, notes: ['every enabled stage has run and the disk is still critical'] } }),
    ]
    await openDisk('engineer', { cleanupActions: actions })
    const table = await screen.findByRole('table', { name: 'Cleanup history' })
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(3)
    expect(rows[0]).toHaveTextContent('Trim superseded service path versions')
    expect(rows[0]).toHaveTextContent(`${n(4210)} removed`)
    expect(rows[0]).toHaveTextContent('the monitor')
    expect(rows[0]).toHaveTextContent('Disk 8 % free')
    expect(rows[1]).toHaveTextContent('(preview)')
    expect(rows[1]).toHaveTextContent('12 would go')
    expect(rows[2]).toHaveTextContent('All stages done')
    expect(rows[2]).toHaveTextContent('Nothing left to do')
  })

  it('warns that the automatic cleanup only reports while the dry run is on', async () => {
    const settings = storageSettingsFixture()
    settings.cleanup.dryRun = true
    await openDisk('engineer', { storageSettings: settings, storage: storageFixture({ cleanup: { enabled: true, dryRun: true, last: null } }) })
    expect(await screen.findByText(/in dry-run mode: it only reports what it would delete/)).toBeInTheDocument()
  })
})
