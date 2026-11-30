import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { PolicyOverride } from '@/api/alarmPolicy'
import { defaultValues, policyEntryFixture } from '@/test/fakeAlarmPolicyApi'
import { ADMIN_SECTIONS } from '@/features/admin/sections'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const override = (patch: Partial<PolicyOverride>): PolicyOverride => ({
  severity: null,
  category: null,
  raiseSoakS: null,
  clearSoakS: null,
  flapCount: null,
  flapWindowS: null,
  flapHoldS: null,
  enabled: true,
  note: '',
  updatedAt: '2026-11-05T10:00:00.000Z',
  updatedBy: 'carol',
  ...patch,
})

function fleet(extra: Partial<FakeOptions> = {}): FakeOptions {
  return {
    ...labFleet(),
    role: 'engineer',
    alarmPolicy: {
      entries: [
        policyEntryFixture({ name: 'TS Loss', typeId: 55, default: defaultValues({ category: 'loss', severity: 'critical', raiseSoakS: 0, clearSoakS: 10 }), seen: { total: 12, open: 1 } }),
        policyEntryFixture({ name: 'PTS Error', typeId: 933, seen: { total: 40, open: 2 } }),
        policyEntryFixture({
          name: 'CAT Error',
          typeId: 934,
          override: override({ severity: 'major', raiseSoakS: 3, note: 'we watch this one' }),
          etag: '"r7"',
        }),
        policyEntryFixture({
          name: 'Fan Speed Low',
          default: defaultValues({ category: 'other', severity: 'warning' }),
          seen: { total: 3, open: 1 },
        }),
      ],
    },
    ...extra,
  }
}

const tab = () => renderApp('/admin?tab=alarm-policy', createFakeBackend(fleet()))
const rowOf = (name: string) => screen.getByRole('row', { name: new RegExp(name) })

describe('Admin: alarm policy', () => {
  it('lists the catalogue with the effective values and where each comes from', async () => {
    tab()
    const grid = await screen.findByRole('grid', { name: 'Alarm policy' })
    expect(within(grid).getAllByRole('row')).toHaveLength(5)
    const ts = rowOf('TS Loss')
    expect(ts).toHaveTextContent('#55')
    expect(ts).toHaveTextContent('loss')
    expect(ts).toHaveTextContent('Critical')
    expect(ts).toHaveTextContent('Yes')
    expect(ts).toHaveTextContent('0 s / 10 s')
    expect(ts).toHaveTextContent('Default')
    const cat = rowOf('CAT Error')
    expect(cat).toHaveTextContent('Override')
    expect(cat).toHaveTextContent('Major')
    expect(within(cat).getAllByText('(overridden)').length).toBe(2) // severity and raise soak
    expect(cat.querySelector('[title^="Overridden. Default: minor"]')).not.toBeNull()
    expect(rowOf('Fan Speed Low')).toHaveTextContent('Default (unmapped)')
    expect(screen.getByText(/4 of 4 alarms · 1 overridden · 1 unmapped/)).toBeInTheDocument()
  })

  it('searches by name or ID and filters by source, unmapped and category', async () => {
    tab()
    await screen.findByRole('grid', { name: 'Alarm policy' })
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search alarms by name or ID' }), '933')
    expect(screen.getAllByRole('row')).toHaveLength(2)
    expect(rowOf('PTS Error')).toBeInTheDocument()
    await userEvent.clear(screen.getByRole('searchbox'))
    await userEvent.type(screen.getByRole('searchbox'), 'fan')
    expect(rowOf('Fan Speed Low')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))

    await userEvent.selectOptions(screen.getByLabelText('Show'), 'Overridden')
    expect(screen.getAllByRole('row')).toHaveLength(2)
    expect(rowOf('CAT Error')).toBeInTheDocument()
    await userEvent.selectOptions(screen.getByLabelText('Show'), 'Unmapped')
    expect(rowOf('Fan Speed Low')).toBeInTheDocument()
    await userEvent.selectOptions(screen.getByLabelText('Show'), 'All alarms')
    await userEvent.selectOptions(screen.getByLabelText('Category'), 'loss')
    expect(screen.getAllByRole('row')).toHaveLength(2)
    await userEvent.selectOptions(screen.getByLabelText('Category'), 'redundancy')
    expect(await screen.findByText('No alarms match these filters')).toBeInTheDocument()
  })

  it('edits an override: shows the diff, warns, sends the ETag, and updates the table', async () => {
    const backend = createFakeBackend(fleet())
    renderApp('/admin?tab=alarm-policy', backend)
    await screen.findByRole('grid', { name: 'Alarm policy' })
    await userEvent.click(screen.getByRole('button', { name: 'Edit PTS Error' }))
    const dialog = await screen.findByRole('dialog', { name: 'PTS Error (#933)' })
    expect(within(dialog).getByLabelText('Raise soak (s)')).toHaveAttribute('placeholder', 'Default 15')
    expect(within(dialog).getByRole('button', { name: 'Save override' })).toBeDisabled()
    expect(within(dialog).queryByRole('button', { name: 'Reset to default' })).not.toBeInTheDocument()

    await userEvent.selectOptions(within(dialog).getByLabelText('Severity'), 'Critical')
    await userEvent.selectOptions(within(dialog).getByLabelText('Category'), 'loss')
    await userEvent.type(within(dialog).getByLabelText('Raise soak (s)'), '0')
    await userEvent.type(within(dialog).getByLabelText('Note (why)'), 'contribution feed matters')

    const diff = within(dialog).getByRole('region', { name: 'Compared with the default' })
    const severityRow = within(diff).getByRole('row', { name: /Severity/ })
    expect(severityRow).toHaveTextContent('minor')
    expect(severityRow).toHaveTextContent('critical')
    expect(severityRow).toHaveAttribute('data-changed', 'true')
    expect(within(diff).getByRole('row', { name: /Can put a service in ALARM/ })).toHaveTextContent('no')
    expect(within(dialog).getByRole('status', { name: 'What this changes' })).toHaveTextContent('will go to ALARM')

    await userEvent.click(within(dialog).getByRole('button', { name: 'Save override' }))
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: /PTS Error/ })).not.toBeInTheDocument() })
    const put = backend.find('PUT', /^\/alarm-policy\/alarms\/id%3A933$|^\/alarm-policy\/alarms\/id:933$/)[0]
    expect(put?.body).toEqual({
      severity: 'critical',
      category: 'loss',
      raiseSoakS: 0,
      clearSoakS: null,
      flapCount: null,
      flapWindowS: null,
      flapHoldS: null,
      enabled: true,
      note: 'contribution feed matters',
    })
    expect(put?.csrf).toBe('csrf-1')
    expect(await screen.findByText(/Override saved\. 2 open alarms were reclassified\./)).toBeInTheDocument()
    const row = rowOf('PTS Error')
    expect(row).toHaveTextContent('Override')
    expect(row).toHaveTextContent('Critical')
    expect(row).toHaveTextContent('Yes')
    expect(row).toHaveTextContent(/0 s \(overridden\) \/ 15 s/)
  })

  it('refuses values outside the bounds before sending them', async () => {
    const backend = createFakeBackend(fleet())
    renderApp('/admin?tab=alarm-policy', backend)
    await screen.findByRole('grid', { name: 'Alarm policy' })
    await userEvent.click(screen.getByRole('button', { name: 'Edit PTS Error' }))
    const dialog = await screen.findByRole('dialog', { name: 'PTS Error (#933)' })
    await userEvent.type(within(dialog).getByLabelText('Raise soak (s)'), '601')
    expect(within(dialog).getByText('A whole number from 0 to 600.')).toBeInTheDocument()
    expect(within(dialog).getByLabelText('Raise soak (s)')).toHaveAttribute('aria-invalid', 'true')
    expect(within(dialog).getByRole('button', { name: 'Save override' })).toBeDisabled()
    expect(backend.find('PUT', /alarm-policy/)).toHaveLength(0)
    await userEvent.clear(within(dialog).getByLabelText('Raise soak (s)'))
    await userEvent.type(within(dialog).getByLabelText('Flap threshold (changes)'), '1')
    expect(within(dialog).getByText('A whole number from 2 to 100.')).toBeInTheDocument()
  })

  it('resets an override to the default after a confirmation', async () => {
    const backend = createFakeBackend(fleet())
    renderApp('/admin?tab=alarm-policy', backend)
    await screen.findByRole('grid', { name: 'Alarm policy' })
    await userEvent.click(screen.getByRole('button', { name: 'Edit CAT Error' }))
    const dialog = await screen.findByRole('dialog', { name: 'CAT Error (#934)' })
    expect(within(dialog).getByLabelText('Severity')).toHaveValue('major')
    expect(within(dialog).getByLabelText('Note (why)')).toHaveValue('we watch this one')
    expect(within(dialog).getByText(/Last changed by carol/)).toBeInTheDocument()

    await userEvent.click(within(dialog).getByRole('button', { name: 'Reset to default' }))
    const confirm = await screen.findByRole('alertdialog', { name: 'Reset to the default?' })
    await userEvent.click(within(confirm).getByRole('button', { name: 'Reset' }))
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: /CAT Error/ })).not.toBeInTheDocument() })
    const del = backend.find('DELETE', /alarm-policy\/alarms/)[0]
    expect(decodeURIComponent(del?.path ?? '')).toBe('/alarm-policy/alarms/id:934')
    expect(await screen.findByText('Back to the default.')).toBeInTheDocument()
    const row = rowOf('CAT Error')
    expect(row).toHaveTextContent('Default')
    expect(row).toHaveTextContent('Minor')
  })

  it('does not overwrite somebody else’s change: reports it and offers the current values', async () => {
    const backend = createFakeBackend(fleet({ alarmPolicy: { ...fleet().alarmPolicy, conflictOnce: true } }))
    renderApp('/admin?tab=alarm-policy', backend)
    await screen.findByRole('grid', { name: 'Alarm policy' })
    await userEvent.click(screen.getByRole('button', { name: 'Edit PTS Error' }))
    const dialog = await screen.findByRole('dialog', { name: 'PTS Error (#933)' })
    await userEvent.selectOptions(within(dialog).getByLabelText('Severity'), 'Major')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Save override' }))

    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveTextContent('Somebody else changed this override')
    expect(within(dialog).getByLabelText('Severity')).toHaveValue('major') // the editor's own text is still there
    await userEvent.click(within(dialog).getByRole('button', { name: 'Load the current values' }))
    await waitFor(() => { expect(within(dialog).getByLabelText('Severity')).toHaveValue('warning') })
    expect(within(dialog).getByLabelText('Note (why)')).toHaveValue('set by bob')
    expect(within(dialog).queryByText(/Somebody else changed/)).not.toBeInTheDocument()

    await userEvent.selectOptions(within(dialog).getByLabelText('Severity'), 'Minor')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Save override' }))
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: /PTS Error/ })).not.toBeInTheDocument() })
    expect(backend.find('PUT', /alarm-policy/)).toHaveLength(2)
  })

  it('warns that an info severity is recorded but counts nowhere in health', async () => {
    const backend = createFakeBackend(fleet())
    renderApp('/admin?tab=alarm-policy', backend)
    await screen.findByRole('grid', { name: 'Alarm policy' })
    await userEvent.click(screen.getByRole('button', { name: 'Edit PTS Error' }))
    const dialog = await screen.findByRole('dialog', { name: 'PTS Error (#933)' })
    await userEvent.selectOptions(within(dialog).getByLabelText('Severity'), 'Info')
    expect(within(dialog).getByRole('status', { name: 'What this changes' })).toHaveTextContent('recorded and listed, but count nowhere in service health')
    expect(backend.find('PUT', /alarm-policy/)).toHaveLength(0)
  })

  it('is for engineers: the tab needs the engineer role, and the API refuses operators', async () => {
    expect(ADMIN_SECTIONS.find((s) => s.id === 'alarm-policy')?.minRole).toBe('engineer')
    renderApp('/admin?tab=alarm-policy', createFakeBackend(fleet({ role: 'engineer' })))
    expect(await screen.findByRole('tab', { name: 'Alarm policy' })).toBeInTheDocument()
    vi.unstubAllGlobals()
    const operator = createFakeBackend(fleet({ role: 'operator' }))
    const res = await operator.fetch('/api/v1/alarm-policy/alarms')
    expect(res.status).toBe(403)
  })

  it('reports a failed load and retries', async () => {
    const backend = createFakeBackend(fleet())
    const real = backend.fetch.getMockImplementation()
    let fail = true
    backend.fetch.mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      if (fail && url.includes('/alarm-policy/alarms')) return Promise.resolve(Response.json({ title: 'x', status: 500, detail: 'boom' }, { status: 500 }))
      return real ? real(input, init) : Promise.reject(new Error('no fake'))
    })
    renderApp('/admin?tab=alarm-policy', backend)
    expect(await screen.findByRole('alert')).toHaveTextContent(/alarm policy/i)
    fail = false
    await userEvent.click(screen.getByRole('button', { name: /retry|try again/i }))
    await screen.findByRole('grid', { name: 'Alarm policy' })
  })
})
