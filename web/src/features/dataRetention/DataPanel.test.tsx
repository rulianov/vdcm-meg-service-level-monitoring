import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { settingFixture } from '@/test/fakeMaskApi'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { daysError, describeDays } from './retentionText'

afterEach(() => {
  vi.unstubAllGlobals()
})

function fleet(extra: Partial<FakeOptions> = {}): FakeOptions {
  return {
    ...labFleet(),
    role: 'admin',
    masks: {
      retention: {
        items: [
          settingFixture({ key: 'alarm_history', title: 'Alarm history', group: 'alarms', days: 395, defaultDays: 395 }),
          settingFixture({ key: 'service_path_versions', title: 'Service path versions', group: 'services', days: 180, defaultDays: 180, minDays: 14 }),
          settingFixture({ key: 'kpi_daily', title: 'Daily KPIs', group: 'history', days: 0, defaultDays: 1825, minDays: 30, custom: true, updatedBy: 'bob', updatedAt: '2026-11-01T00:00:00.000Z' }),
        ],
      },
      purgeServices: [
        { id: 's1', name: 'Skiff Action HD' },
        { id: 's2', name: 'ULTRA Champions League' },
      ],
    },
    ...extra,
  }
}

async function openPanel(options = fleet()) {
  const backend = createFakeBackend(options)
  renderApp('/admin?tab=data', backend)
  await screen.findByRole('table', { name: 'Retention periods' })
  return backend
}

const input = (label: string) => screen.getByLabelText(label)

describe('Data and retention: retention periods', () => {
  it('shows every policy with its period, default and what it means', async () => {
    await openPanel()
    expect(input('Alarm history')).toHaveValue(395)
    expect(screen.getByRole('rowheader', { name: /Alarm history/ })).toHaveTextContent('Data of alarm_history.') // the description under the title
    expect(screen.getByRole('rowheader', { name: /Alarm history/ }).closest('tr')).toHaveTextContent('395 days (about 13 months)')
    const kpi = screen.getByRole('rowheader', { name: /Daily KPIs/ }).closest('tr')
    expect(kpi).toHaveTextContent('Forever') // 0 days in force
    expect(kpi).toHaveTextContent('1 825 days (about 5 years)') // the default
    expect(kpi).toHaveTextContent('Set by bob')
    expect(input('Daily KPIs')).toHaveValue(0)
  })

  it('shows the effective metrics retention as read-only, with where it is set', async () => {
    await openPanel()
    const box = screen.getByRole('region', { name: 'Metrics retention (VictoriaMetrics)' })
    expect(box).toHaveTextContent('90d')
    expect(box).toHaveTextContent('about 90 days')
    expect(box).toHaveTextContent('-retentionPeriod')
    expect(box).toHaveTextContent('VM_RETENTION')
    expect(box).toHaveTextContent('read-only')
    expect(within(box).queryByRole('textbox')).not.toBeInTheDocument()
    expect(within(box).queryByRole('spinbutton')).not.toBeInTheDocument()
  })

  it('says so when VictoriaMetrics is not configured or cannot be reached', async () => {
    const base = fleet()
    await openPanel({ ...base, masks: { ...base.masks, retention: { ...base.masks?.retention, victoriaMetrics: { configured: false, reachable: false, flag: '-retentionPeriod', deployVariable: 'VM_RETENTION', explanation: 'x' } } } })
    expect(screen.getByText(/No metrics store is configured/)).toBeInTheDocument()
  })

  it('saves changed periods with If-Match, and only the ones that changed', async () => {
    const backend = await openPanel()
    const user = userEvent.setup()
    const save = screen.getByRole('button', { name: 'Save retention' })
    expect(save).toBeDisabled()
    await user.clear(input('Alarm history'))
    await user.type(input('Alarm history'), '200')
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument()
    await user.click(save)
    await waitFor(() => { expect(input('Alarm history')).toHaveValue(200) })
    const [put] = backend.find('PUT', /^\/admin\/retention$/)
    expect(put?.body).toEqual({ items: [{ key: 'alarm_history', days: 200 }] })
    expect(put?.csrf).toBe('csrf-1')
    expect(await screen.findByText('Retention saved. It applies at the next run.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save retention' })).toBeDisabled()
  })

  it('validates the range before sending anything', async () => {
    const backend = await openPanel()
    const user = userEvent.setup()
    await user.clear(input('Service path versions'))
    await user.type(input('Service path versions'), '3')
    expect(await screen.findByText('At least 14 days (or 0 to keep forever).')).toBeInTheDocument()
    expect(input('Service path versions')).toBeInvalid()
    expect(screen.getByRole('button', { name: 'Save retention' })).toBeDisabled()
    await user.clear(input('Service path versions'))
    expect(screen.getByText('Enter a number of days, or 0 to keep forever.')).toBeInTheDocument()
    await user.type(input('Service path versions'), '0')
    expect(screen.getByRole('button', { name: 'Save retention' })).toBeEnabled() // 0 keeps it forever
    expect(backend.writes()).toHaveLength(0)
  })

  it('discards edits, and "Use the default" restores the default value', async () => {
    await openPanel()
    const user = userEvent.setup()
    await user.click(within(screen.getByRole('rowheader', { name: /Daily KPIs/ }).closest('tr') as HTMLElement).getByRole('button', { name: 'Use the default' }))
    expect(input('Daily KPIs')).toHaveValue(1825)
    await user.click(screen.getByRole('button', { name: 'Discard changes' }))
    expect(input('Daily KPIs')).toHaveValue(0)
  })

  it('tells the user when someone else saved first, and shows the current values', async () => {
    const backend = await openPanel()
    const user = userEvent.setup()
    backend.masks.state.stale = true
    await user.clear(input('Alarm history'))
    await user.type(input('Alarm history'), '100')
    await user.click(screen.getByRole('button', { name: 'Save retention' }))
    expect(await screen.findByText(/Someone else changed the retention settings/)).toBeInTheDocument()
    // The entry is kept so it can be checked and saved again.
    expect(input('Alarm history')).toHaveValue(100)
    await user.click(screen.getByRole('button', { name: 'Save retention' }))
    await waitFor(() => { expect(backend.find('PUT', /retention/)).toHaveLength(2) })
    await waitFor(() => { expect(screen.queryByText(/Someone else changed/)).not.toBeInTheDocument() })
  })

  it('runs the retention job on request and follows it', async () => {
    const backend = await openPanel()
    const user = userEvent.setup()
    expect(screen.getByText(/No run yet/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /Run now/ }))
    expect(await screen.findByText('Retention run started.')).toBeInTheDocument()
    expect(backend.find('POST', /^\/admin\/retention\/run$/)).toHaveLength(1)
    expect(await screen.findByRole('button', { name: /Running…/ })).toBeDisabled()
  })

  it('reports the last run: rows removed, failures and what was left for the next run', async () => {
    const base = fleet()
    await openPanel({
      ...base,
      masks: {
        ...base.masks,
        retention: {
          ...base.masks?.retention,
          lastRun: {
            id: 4,
            startedAt: '2026-11-06T03:00:00.000Z',
            finishedAt: '2026-11-06T03:01:00.000Z',
            trigger: 'schedule',
            status: 'error',
            results: [
              { key: 'alarm_history', title: 'Alarm history', days: 395, deleted: 1500, batches: 3 },
              { key: 'incidents', title: 'Resolved incidents', days: 395, deleted: 0, batches: 1, error: 'lock timeout' },
              { key: 'event', title: 'Timeline events', days: 395, deleted: 20, batches: 100, unfinished: true },
              { key: 'partitions:event', title: 'Partitions of event', days: 0, deleted: 4, batches: 0 },
            ],
          },
        },
      },
    })
    const last = screen.getByLabelText('Last retention run')
    expect(last).toHaveTextContent('1 520 rows removed') // partitions created are not rows removed
    expect(last).toHaveTextContent('Resolved incidents: lock timeout')
    expect(last).toHaveTextContent('Time ran out for Timeline events')
  })

  it('shows an error with a retry when the settings cannot be read', async () => {
    const backend = createFakeBackend(fleet())
    const real = backend.fetch.getMockImplementation()
    if (!real) throw new Error('no implementation')
    let failing = true
    backend.fetch.mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      if (failing && url.endsWith('/admin/retention')) return Promise.resolve(Response.json({ title: '500', status: 500, detail: 'database is down' }, { status: 500 }))
      return real(input, init)
    })
    renderApp('/admin?tab=data', backend)
    expect(await screen.findByText('Could not load the retention settings')).toBeInTheDocument()
    failing = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('table', { name: 'Retention periods' })).toBeInTheDocument()
  })

  it('is not offered to engineers', async () => {
    renderApp('/admin', createFakeBackend({ ...fleet(), role: 'engineer' }))
    await screen.findByRole('tab', { name: 'Alarm masks' })
    expect(screen.queryByRole('tab', { name: 'Data and retention' })).not.toBeInTheDocument()
  })
})

describe('Data and retention: purge wizard', () => {
  async function startWizard() {
    const backend = await openPanel()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /Purge data…/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Purge data' })
    return { backend, user, dialog }
  }

  it('says what is and is not removed before anything is chosen', async () => {
    await openPanel()
    const section = screen.getByRole('region', { name: 'Clean up data' })
    expect(section).toHaveTextContent('Configuration is never removed')
    expect(section).toHaveTextContent('raised again at the next poll')
  })

  it('purges one service: scope, dry run, typed confirmation, then the result', async () => {
    const { backend, user, dialog } = await startWizard()
    const next = within(dialog).getByRole('button', { name: /Show what would be removed/ })
    expect(next).toBeDisabled() // nothing chosen yet
    await user.type(within(dialog).getByLabelText('Find a service'), 'Skiff')
    await user.click(await within(dialog).findByRole('checkbox', { name: /Skiff Action HD/ }))
    expect(within(dialog).getByText(/1 selected: Skiff Action HD/)).toBeInTheDocument()
    await user.click(next)

    // The dry run: per-table counts, and nothing has been sent as a real purge yet.
    expect(await within(dialog).findByRole('table', { name: 'Rows that would be removed' })).toBeInTheDocument()
    expect(dialog).toHaveTextContent('Service Skiff Action HD')
    const table = within(dialog).getByRole('table', { name: 'Rows that would be removed' })
    expect(within(table).getByRole('row', { name: /Alarms \(open and cleared\)\s+40/ })).toBeInTheDocument()
    expect(within(table).getByRole('row', { name: /Alarm events\s+120/ })).toBeInTheDocument()
    expect(within(table).queryByText('Daily KPIs')).not.toBeInTheDocument() // 0 rows are left out
    expect(within(table).getByRole('row', { name: /Total\s+166/ })).toBeInTheDocument()
    expect(dialog).toHaveTextContent('77 series')
    expect(dialog).toHaveTextContent('Configuration stays')
    expect(dialog).toHaveTextContent('come back at the next poll')
    expect(backend.find('POST', /^\/admin\/purge$/).every((r) => (r.body as { dryRun: boolean }).dryRun)).toBe(true)

    await user.click(within(dialog).getByRole('button', { name: 'Continue to confirmation' }))
    const confirm = within(dialog).getByLabelText('Type Skiff Action HD to confirm')
    const go = within(dialog).getByRole('button', { name: /Purge now/ })
    expect(go).toBeDisabled()
    await user.type(confirm, 'Skiff action')
    expect(within(dialog).getByText('This does not match yet.')).toBeInTheDocument()
    expect(go).toBeDisabled()
    await user.clear(confirm)
    await user.type(confirm, 'Skiff Action HD')
    expect(go).toBeEnabled()
    await user.click(go)

    expect(await within(dialog).findByText('The purge is done.', undefined, { timeout: 8000 })).toBeInTheDocument()
    const result = within(dialog).getByRole('list', { name: 'Purge result' })
    expect(result).toHaveTextContent('Alarms (open and cleared): 40 removed')
    expect(dialog).toHaveTextContent('Metrics: the series were deleted.')
    const real = backend.find('POST', /^\/admin\/purge$/).filter((r) => !(r.body as { dryRun: boolean }).dryRun)
    expect(real).toHaveLength(1)
    expect(real[0]?.body).toEqual({
      scope: { kind: 'services', serviceIds: ['s1'], expectDigest: 'digest:s1' },
      includeMetrics: true,
      dryRun: false,
      confirm: 'Skiff Action HD',
    })
    expect(real[0]?.csrf).toBe('csrf-1')
  }, 20000)

  it('purges several services chosen by a tag, and can leave the metrics alone', async () => {
    const { backend, user, dialog } = await startWizard()
    await user.click(within(dialog).getByRole('radio', { name: /A group of services/ }))
    const next = within(dialog).getByRole('button', { name: /Show what would be removed/ })
    expect(next).toBeDisabled()
    await user.type(within(dialog).getByLabelText('Tags'), 'sports, news')
    await user.type(within(dialog).getByLabelText('Name contains'), 'HD')
    await user.click(next)
    await within(dialog).findByRole('table', { name: 'Rows that would be removed' })
    const first = backend.find('POST', /^\/admin\/purge$/)[0]
    expect(first?.body).toMatchObject({ scope: { kind: 'filter', tags: ['sports', 'news'], nameContains: 'HD' }, dryRun: true })

    // Turning the metrics off asks the server again, so the plan matches what will be done.
    await user.click(within(dialog).getByRole('checkbox', { name: /Also delete the metrics/ }))
    await waitFor(() => { expect(backend.find('POST', /^\/admin\/purge$/)).toHaveLength(2) })
    expect(backend.find('POST', /^\/admin\/purge$/)[1]?.body).toMatchObject({ includeMetrics: false })
    expect(dialog).not.toHaveTextContent('77 series')
  })

  it('purging everything needs the fixed phrase', async () => {
    const { backend, user, dialog } = await startWizard()
    await user.click(within(dialog).getByRole('radio', { name: 'Everything' }))
    await user.click(within(dialog).getByRole('button', { name: /Show what would be removed/ }))
    await within(dialog).findByRole('table', { name: 'Rows that would be removed' })
    expect(dialog).toHaveTextContent('Everything: 12 services and all devices')
    await user.click(within(dialog).getByRole('button', { name: 'Continue to confirmation' }))
    await user.type(within(dialog).getByLabelText('Type purge all data to confirm'), 'purge all data')
    await user.click(within(dialog).getByRole('button', { name: /Purge now/ }))
    await within(dialog).findByText('The purge is done.', undefined, { timeout: 8000 })
    expect(backend.find('POST', /^\/admin\/purge$/).at(-1)?.body).toMatchObject({ scope: { kind: 'all' }, confirm: 'purge all data', dryRun: false })
  }, 20000)

  it('shows the warning when there is no metrics store, and the server\'s reason when the confirmation is refused', async () => {
    const base = fleet()
    const backend = createFakeBackend({
      ...base,
      masks: {
        ...base.masks,
        purgePlan: (req) => ({
          scope: { kind: req.scope.kind, services: [{ id: 's1', name: 'Skiff Action HD' }], serviceCount: 1 },
          confirmWith: 'Skiff Action HD',
          tables: [{ key: 'alarm', title: 'Alarms (open and cleared)', rows: 3 }],
          totalRows: 3,
          metrics: { enabled: false, selectors: [], series: null, warning: 'the metrics store (tsdb_url) is not configured: no series are deleted' },
        }),
      },
    })
    renderApp('/admin?tab=data', backend)
    await screen.findByRole('table', { name: 'Retention periods' })
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /Purge data…/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Purge data' })
    await user.click(await within(dialog).findByRole('checkbox', { name: /Skiff Action HD/ }))
    await user.click(within(dialog).getByRole('button', { name: /Show what would be removed/ }))
    expect(await within(dialog).findByText(/tsdb_url\) is not configured/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Continue to confirmation' }))
    // Make the server change its mind about what must be typed: the refusal is shown.
    const real = backend.fetch.getMockImplementation()
    if (!real) throw new Error('no implementation')
    backend.fetch.mockImplementation((i, init) => {
      const body = typeof init?.body === 'string' ? (JSON.parse(init.body) as { dryRun?: boolean }) : {}
      if (init?.method === 'POST' && body.dryRun === false) {
        return Promise.resolve(Response.json({ title: '422', status: 422, detail: 'confirmation does not match' }, { status: 422 }))
      }
      return real(i, init)
    })
    await user.type(within(dialog).getByLabelText('Type Skiff Action HD to confirm'), 'Skiff Action HD')
    await user.click(within(dialog).getByRole('button', { name: /Purge now/ }))
    expect(await within(dialog).findByText('confirmation does not match')).toBeInTheDocument()
  })
})

describe('retention text helpers', () => {
  it('describes periods in words', () => {
    expect(describeDays(0)).toBe('Forever')
    expect(describeDays(1)).toBe('1 day')
    expect(describeDays(30)).toBe('30 days')
    expect(describeDays(395)).toBe('395 days (about 13 months)')
    expect(describeDays(1825)).toBe('1\u00a0825 days (about 5 years)')
  })
  it('validates like the server', () => {
    expect(daysError('', 7)).toMatch(/Enter a number/)
    expect(daysError('1.5', 7)).toBe('Whole days only.')
    expect(daysError('-3', 7)).toBe('Whole days only.')
    expect(daysError('3', 7)).toMatch(/At least 7 days/)
    expect(daysError('0', 7)).toBeUndefined()
    expect(daysError('7', 7)).toBeUndefined()
    expect(daysError('36501', 7)).toMatch(/At most/)
  })
})
