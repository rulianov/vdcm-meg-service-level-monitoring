import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Finding } from '@/api/alarmAudit'
import {
  auditFixture,
  defaultProfile,
  driftedFixture,
  findingFixture,
  type AuditResultFixture,
} from '@/test/fakeAuditApi'
import { createFakeBackend, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const withPriv = { read: { username: 'guest', passwordSet: true }, privileged: { username: 'admin-rw', passwordSet: true } }

const alpha = () => vdcmFixture({ id: 'a', name: 'Alpha', mgmtHost: '10.0.0.1', credentials: withPriv })
const bravo = () => vdcmFixture({ id: 'b', name: 'Bravo', mgmtHost: '10.0.0.2' }) // no privileged credential
const charlie = () => vdcmFixture({ id: 'c', name: 'Charlie', mgmtHost: '10.0.0.3', credentials: withPriv })
const delta = () => vdcmFixture({ id: 'd', name: 'Delta', mgmtHost: '10.0.0.4', credentials: withPriv })

/** Ten required alarms: seven fine, two the monitor can switch on, one it can only report. */
function baseline(): Finding[] {
  return [
    driftedFixture({ alarmId: 1, name: 'TS Loss' }),
    driftedFixture({
      alarmId: 2,
      name: 'PAT Error',
      status: 'northbound_off',
      problems: ['northbound_off'],
      actual: { enable: true, enableNorthbound: false, severity: 'Major' },
    }),
    findingFixture({
      alarmId: 3,
      scope: 'vmfp',
      name: 'PID Error',
      status: 'severity_low',
      problems: ['severity_below_min'],
      expected: { enable: true, enableNorthbound: true, severity: 'Major' },
      actual: { enable: true, enableNorthbound: true, severity: 'Warning' },
    }),
    ...['CC Error', 'PMT Error', 'Sync Loss', 'Transport Error', 'CRC Error', 'PCR Error', 'PTS Error'].map((name, i) =>
      findingFixture({ alarmId: 10 + i, name }),
    ),
  ]
}

const alphaResult = (patch: Partial<AuditResultFixture> = {}) =>
  auditFixture({
    vdcmId: 'a',
    findings: baseline(),
    facts: {
      thumbnailEnabled: true,
      generateAlarms: 'all',
      nodeSendNorthbound: true,
      missingFamilies: ['vmfp'],
      notes: ['xgress options come from the cache'],
    },
    ...patch,
  })

function fleet(options: FakeOptions = {}): FakeOptions {
  return {
    vdcms: [alpha(), bravo(), charlie(), delta()],
    audit: {
      results: {
        a: alphaResult(),
        c: auditFixture({
          vdcmId: 'c',
          status: 'error',
          error: 'the device cannot be reached',
          checkedAt: '2026-11-06T06:00:00.000Z',
          attemptedAt: '2026-11-06T09:30:00.000Z',
          findings: [findingFixture({ alarmId: 1, name: 'TS Loss' }), findingFixture({ alarmId: 2, name: 'PAT Error' })],
        }),
        // Delta has never been audited; Bravo has an attempt that failed and no result at all.
        b: auditFixture({
          vdcmId: 'b',
          status: 'error',
          error: 'the device rejected the read account',
          checkedAt: null,
          attemptedAt: '2026-11-06T09:30:00.000Z',
          findings: [],
        }),
      },
    },
    ...options,
  }
}

const mount = (path: string, options: FakeOptions = fleet()) => {
  const backend = createFakeBackend(options)
  return { backend, ...renderApp(path, backend) }
}

const summaryLine = () => screen.getByText(/required ·/, { selector: 'p' })
const dataRows = () => screen.getAllByRole('row').slice(1)
const rowOf = (name: string | RegExp) => screen.getByRole('row', { name })

describe('Alarm audit: fleet', () => {
  it('shows the totals, and per device the drift, status, check time, error and privileged credential', async () => {
    mount('/alarm-audit')
    await screen.findByRole('grid', { name: 'Alarm audit by device' })
    await screen.findByText('Alpha')

    expect(screen.getByRole('heading', { level: 1, name: 'Alarm audit' })).toBeInTheDocument()
    expect(screen.getByText(/Profile ETR 290 baseline/)).toHaveTextContent('10 required alarms')
    const totals = screen.getByRole('group', { name: 'Audit totals' })
    const tile = (label: string) => within(totals).getByText(label).closest('div') as HTMLElement
    expect(tile('Devices')).toHaveTextContent('4')
    expect(tile('Compliant')).toHaveTextContent('1') // Charlie: its old result had nothing drifted
    expect(tile('Drifted')).toHaveTextContent('1')
    expect(tile('Drifted')).toHaveTextContent('3 drifted alarms')
    expect(tile('Errors')).toHaveTextContent('2')
    expect(tile('Never audited')).toHaveTextContent('1')

    // Errors first, then drift, then the rest, never audited last.
    expect(dataRows().map((r) => within(r).getByRole('link').textContent)).toEqual(['Bravo', 'Charlie', 'Alpha', 'Delta'])

    const a = rowOf(/Alpha/)
    expect(a).toHaveTextContent('3 / 10')
    expect(within(a).getByText('OK')).toBeInTheDocument()
    expect(a).toHaveTextContent('Stored') // privileged credential
    expect(within(a).getByRole('link', { name: 'Alpha' })).toHaveAttribute('href', '/devices/a/alarm-audit')

    const b = rowOf(/Bravo/)
    expect(within(b).getByText('Error')).toBeInTheDocument()
    expect(b).toHaveTextContent('never') // no successful audit
    expect(b).toHaveTextContent('None') // no privileged credential
    expect(within(b).getAllByTitle('the device rejected the read account').length).toBeGreaterThan(0)

    const c = rowOf(/Charlie/)
    expect(c).toHaveTextContent('0 / 2')
    expect(c).toHaveTextContent('stale')
    expect(within(c).getAllByTitle('the device cannot be reached').length).toBeGreaterThan(0)

    const d = rowOf(/Delta/)
    expect(within(d).getByText('Never')).toBeInTheDocument()
  })

  it('filters by status and by drift, keeps the filters in the URL and clears them', async () => {
    const { router } = mount('/alarm-audit')
    await screen.findByText('Alpha')
    const user = userEvent.setup()

    await user.selectOptions(screen.getByLabelText('Status'), 'Error')
    await waitFor(() => { expect(dataRows()).toHaveLength(2) })
    expect(router.state.location.search).toEqual({ status: 'error' })

    await user.selectOptions(screen.getByLabelText('Status'), 'Any status')
    await user.click(screen.getByRole('checkbox', { name: 'Only devices with drift' }))
    await waitFor(() => { expect(dataRows()).toHaveLength(1) })
    expect(rowOf(/Alpha/)).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ drifted: true })

    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => { expect(dataRows()).toHaveLength(4) })
    expect(router.state.location.search).toEqual({})
  })

  it('starts from the URL and says when nothing matches', async () => {
    mount('/alarm-audit?status=never&drifted=true')
    expect(await screen.findByRole('heading', { name: 'No devices match these filters' })).toBeInTheDocument()
    expect(screen.getByLabelText('Status')).toHaveDisplayValue('Never audited')
    expect(screen.getByRole('checkbox', { name: 'Only devices with drift' })).toBeChecked()
  })

  it('opens a device from its row with Enter', async () => {
    const { router } = mount('/alarm-audit')
    await screen.findByText('Alpha')
    screen.getByRole('grid', { name: 'Alarm audit by device' }).focus()
    await userEvent.keyboard('{ArrowDown}{ArrowDown}{Enter}') // Bravo, Charlie, Alpha
    await waitFor(() => { expect(router.state.location.pathname).toBe('/devices/a/alarm-audit') })
  })

  it('offers a profile choice only when there is more than one, and asks for it', async () => {
    const options = fleet()
    options.audit = { ...options.audit, profiles: [defaultProfile(), defaultProfile({ id: 'p2', name: 'Strict', isDefault: false })] }
    const { backend, router } = mount('/alarm-audit', options)
    await screen.findByText('Alpha')
    await userEvent.selectOptions(await screen.findByLabelText('Profile'), 'Strict')
    await waitFor(() => { expect(backend.requests.some((r) => r.path === '/alarm-audit/summary' && r.query.get('profileId') === 'p2')).toBe(true) })
    expect(router.state.location.search).toEqual({ profile: 'p2' })
  })

  it('says when a session has expired', async () => {
    const backend = createFakeBackend(fleet())
    backend.state.readUnauthorized = true
    const onUnauthorized = vi.fn()
    renderApp('/alarm-audit', backend, onUnauthorized)
    await waitFor(() => { expect(onUnauthorized).toHaveBeenCalled() })
  })
})

describe('Alarm audit: navigation', () => {
  it.each(['engineer', 'admin'] as const)('puts the page in the rail for an %s', async (role) => {
    mount('/', fleet({ role }))
    const link = await screen.findByRole('link', { name: 'Alarm audit' })
    expect(link).toHaveAttribute('href', '/alarm-audit')
  })

  it.each(['viewer', 'operator'] as const)('keeps it out of the rail for a %s and sends them back from the page', async (role) => {
    const { router } = mount('/alarm-audit', fleet({ role }))
    expect(await screen.findByRole('heading', { name: 'Overview' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/')
    expect(screen.queryByRole('link', { name: 'Alarm audit' })).not.toBeInTheDocument()
  })
})

describe('Alarm audit: one device', () => {
  it('shows the findings with a word and a glyph for each status, expected against actual, and the facts', async () => {
    mount('/devices/a/alarm-audit')
    const table = await screen.findByRole('table', { name: /Required alarms of the profile/ })
    expect(screen.getByRole('heading', { level: 1, name: /Alarm audit/ })).toHaveTextContent('Alpha')

    const loss = within(table).getByRole('row', { name: /TS Loss/ })
    expect(loss).toHaveTextContent('Disabled')
    expect(loss.querySelector('[data-status="disabled"] svg')).not.toBeNull() // a glyph next to the word
    expect(loss).toHaveTextContent('disabled, northbound off')
    expect(loss).toHaveTextContent('Xgress')
    expect(loss).toHaveTextContent('#1')
    const [expectedCell, actualCell, fixCell] = Array.from(loss.querySelectorAll('td')).slice(3)
    expect(expectedCell).toHaveTextContent('Enable: On')
    expect(expectedCell).toHaveTextContent('Northbound: On')
    expect(actualCell).toHaveTextContent('Enable: Off')
    expect(actualCell).toHaveTextContent('Northbound: Off')
    expect(actualCell).toHaveTextContent('(differs)') // said in words for assistive technology, next to a glyph
    expect(fixCell).toHaveTextContent('Yes')

    const pat = within(table).getByRole('row', { name: /PAT Error/ })
    expect(pat).toHaveTextContent('Northbound off')
    const patActual = pat.querySelectorAll('td')[4]
    expect(patActual?.querySelector('li:nth-child(1)')).toHaveAttribute('data-differs', 'false') // enable is fine
    expect(patActual?.querySelector('li:nth-child(2)')).toHaveAttribute('data-differs', 'true') // northbound is the problem

    const pid = within(table).getByRole('row', { name: /PID Error/ })
    expect(pid).toHaveTextContent('Severity low')
    expect(pid).toHaveTextContent('VMFP')
    expect(pid).toHaveTextContent('Severity: Major or higher')
    expect(pid).toHaveTextContent('Severity: Warning')
    expect(pid).toHaveTextContent('No, report only')

    expect(within(within(table).getByRole('row', { name: /CC Error/ })).getByText('Compliant')).toBeInTheDocument()

    expect(summaryLine()).toHaveTextContent('10 required · 7 compliant · 3 drifted')
    const facts = screen.getByRole('region', { name: 'Facts read from the device' })
    expect(facts).toHaveTextContent('Thumbnails')
    expect(facts).toHaveTextContent('all') // generateAlarms
    expect(facts).toHaveTextContent('Families not read')
    expect(facts).toHaveTextContent('vmfp')
    expect(facts).toHaveTextContent('xgress options come from the cache')
  })

  it('marks a missing alarm, an unread family and a partial run', async () => {
    mount('/devices/a/alarm-audit', {
      ...fleet(),
      audit: {
        results: {
          a: auditFixture({
            vdcmId: 'a',
            status: 'partial',
            findings: [
              findingFixture({ alarmId: 7, name: 'Gone Alarm', status: 'missing', problems: ['missing'], actual: null }),
              findingFixture({ alarmId: 8, name: 'Unread Alarm', scope: 'vmfp', status: 'unknown', problems: ['family_not_read'], actual: null }),
            ],
          }),
        },
      },
    })
    const table = await screen.findByRole('table')
    expect(within(within(table).getByRole('row', { name: /Gone Alarm/ })).getByText('Missing')).toBeInTheDocument()
    expect(within(table).getByRole('row', { name: /Gone Alarm/ })).toHaveTextContent('Not found on the device')
    expect(within(table).getByRole('row', { name: /Unread Alarm/ })).toHaveTextContent('Not checked')
    expect(within(table).getByRole('row', { name: /Unread Alarm/ })).toHaveTextContent('Not read')
    expect(screen.getByText(/Some alarm families could not be read/)).toBeInTheDocument()
    expect(screen.getByText('Partial')).toBeInTheDocument()
  })

  it('warns that the result is stale when the latest attempt failed but an earlier one succeeded', async () => {
    mount('/devices/c/alarm-audit')
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('Stale result')
    expect(banner).toHaveTextContent('the device cannot be reached')
    expect(banner).toHaveTextContent('last successful audit')
    // The old findings are still shown.
    expect(await screen.findByRole('row', { name: /TS Loss/ })).toBeInTheDocument()
  })

  it('shows an error state, not a table, when no audit has ever succeeded', async () => {
    mount('/devices/b/alarm-audit')
    expect(await screen.findByRole('heading', { name: 'The device could not be audited' })).toBeInTheDocument()
    expect(screen.getByText('the device rejected the read account')).toBeInTheDocument()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByText('Stale result')).not.toBeInTheDocument()
  })

  it('says when a device has never been audited', async () => {
    mount('/devices/d/alarm-audit')
    expect(await screen.findByRole('heading', { name: 'This device has never been audited' })).toBeInTheDocument()
  })

  it('says when the device does not exist', async () => {
    mount('/devices/nope/alarm-audit')
    expect(await screen.findByRole('heading', { name: 'Nothing to show here' })).toBeInTheDocument()
    expect(screen.getByText(/no such device/)).toBeInTheDocument()
  })

  it.each(['viewer', 'operator'] as const)('gives a %s the result and no action', async (role) => {
    mount('/devices/a/alarm-audit', fleet({ role }))
    expect(await screen.findByRole('row', { name: /TS Loss/ })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Run audit' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Fix drift/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
  })

  it('gives an engineer Run audit but not Fix drift or row selection', async () => {
    mount('/devices/a/alarm-audit', fleet({ role: 'engineer' }))
    expect(await screen.findByRole('button', { name: 'Run audit' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: /Fix drift/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
  })

  it('shows no secret anywhere', async () => {
    const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
    backend.secrets.set('a', { read: 'topsecret-read', priv: 'topsecret-priv' })
    await screen.findByRole('row', { name: /TS Loss/ })
    expect(document.body.innerHTML).not.toContain('topsecret')
  })

  describe('Run audit', () => {
    /** Delta has never been audited; running the audit reads these findings from the device. */
    const withRun = (): FakeOptions => {
      const options = fleet({ role: 'engineer' })
      options.audit = {
        ...options.audit,
        afterRun: {
          d: auditFixture({
            vdcmId: 'd',
            findings: [findingFixture({ alarmId: 1, name: 'TS Loss' }), driftedFixture({ alarmId: 2, name: 'PAT Error' })],
          }),
        },
      }
      return options
    }

    it('posts with the CSRF token and renders the response', async () => {
      const { backend } = mount('/devices/d/alarm-audit', withRun())
      await userEvent.click(await screen.findByRole('button', { name: 'Run audit' }))
      expect(await screen.findByRole('row', { name: /PAT Error/ })).toBeInTheDocument()
      expect(screen.queryByRole('heading', { name: 'This device has never been audited' })).not.toBeInTheDocument()
      expect(backend.writes()).toHaveLength(1)
      expect(backend.writes()[0]).toMatchObject({ method: 'POST', path: '/vdcms/d/alarm-audit/run', csrf: 'csrf-1' })
      expect(await screen.findByText('Audit finished.')).toBeInTheDocument()
    })

    it.each([
      [409, 'audit already running', /busy with another audit or fix/],
      [502, 'the device cannot be reached', /could not be read: the device cannot be reached/],
      [504, 'the device did not answer in time', /did not answer in time/],
    ])('explains a %i', async (status, detail, message) => {
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'engineer' }))
      backend.audit.state.failure = { status, detail }
      await userEvent.click(await screen.findByRole('button', { name: 'Run audit' }))
      expect(await screen.findByRole('alert')).toHaveTextContent(message)
      // The old result stays and the button is available again.
      expect(screen.getByRole('row', { name: /TS Loss/ })).toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Run audit' })).toBeEnabled()
    })
  })

  describe('Fix drift', () => {
    const openDialog = async () => {
      const user = userEvent.setup()
      await user.click(await screen.findByRole('button', { name: /Fix drift/ }))
      return { user, dialog: await screen.findByRole('dialog', { name: 'Fix drift' }) }
    }

    it('starts with a dry run of {} and shows the changes before and after, and what is skipped and why', async () => {
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      const { dialog } = await openDialog()
      expect(await within(dialog).findByRole('heading', { name: 'Changes (2)' })).toBeInTheDocument()
      expect(backend.writes()).toHaveLength(1)
      expect(backend.writes()[0]).toMatchObject({ method: 'POST', path: '/vdcms/a/alarm-audit/remediate', csrf: 'csrf-1' })
      expect(backend.writes()[0]?.body).toEqual({}) // a dry run

      const changes = within(dialog).getByRole('table', { name: 'Changes that will be written to the device' })
      const loss = within(changes).getByRole('row', { name: /TS Loss/ })
      expect(loss).toHaveTextContent('Enable Off, Northbound Off') // before
      expect(loss).toHaveTextContent('Enable On, Northbound On') // after
      expect(within(changes).getByRole('row', { name: /PAT Error/ })).toHaveTextContent('Northbound Off')

      const skipped = within(dialog).getByRole('region', { name: 'Not changed (1)' })
      expect(skipped).toHaveTextContent('PID Error')
      expect(skipped).toHaveTextContent('Severity low')
      expect(skipped).toHaveTextContent('severity is reported, not changed by the monitor')

      // Nothing happens before the name is typed.
      expect(within(dialog).getByRole('button', { name: 'Apply 2 changes' })).toBeDisabled()
    })

    it('applies only when the device name is typed exactly, then shows the outcome and refreshes the audit', async () => {
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      const { user, dialog } = await openDialog()
      const input = await within(dialog).findByLabelText(/Type the name of the device/)
      await waitFor(() => { expect(input).toHaveFocus() })
      const apply = within(dialog).getByRole('button', { name: 'Apply 2 changes' })

      await user.type(input, 'alpha') // wrong case
      expect(apply).toBeDisabled()
      await user.clear(input)
      await user.type(input, 'Alpha')
      expect(apply).toBeEnabled()
      await user.click(apply)

      expect(await within(dialog).findByText(/Applied: 2 of 2 changes were written/)).toBeInTheDocument()
      const writes = backend.writes()
      expect(writes).toHaveLength(2)
      expect(writes[1]).toMatchObject({ method: 'POST', path: '/vdcms/a/alarm-audit/remediate', body: { apply: true, confirm: 'Alpha' }, csrf: 'csrf-1' })
      expect(writes[1]?.body).not.toHaveProperty('items')
      expect(within(dialog).getByRole('region', { name: 'Written (2)' })).toHaveTextContent('Verified by reading it back')

      await user.click(within(dialog).getByRole('button', { name: 'Done' }))
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      // The table now comes from the audit embedded in the response.
      const table = screen.getByRole('table')
      await waitFor(() => { expect(within(within(table).getByRole('row', { name: /TS Loss/ })).getByText('Compliant')).toBeInTheDocument() })
      expect(within(table).getByRole('row', { name: /PID Error/ })).toHaveTextContent('Severity low') // report-only rows stay
      expect(summaryLine()).toHaveTextContent('9 compliant · 1 drifted')
    })

    it('applies with Enter in the field', async () => {
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      const { user, dialog } = await openDialog()
      await user.type(await within(dialog).findByLabelText(/Type the name of the device/), 'Alpha{Enter}')
      await within(dialog).findByText(/Applied: 2 of 2/)
      expect(backend.writes()).toHaveLength(2)
    })

    it('shows a wrong typed name (422 on confirm) inline and keeps the dialog open', async () => {
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      const { user, dialog } = await openDialog()
      const input = await within(dialog).findByLabelText(/Type the name of the device/)
      const stored = backend.vdcms[0]
      if (stored) stored.name = 'Alpha-renamed' // renamed after the preview was made
      await user.type(input, 'Alpha{Enter}')
      expect(await within(dialog).findByText('type the name of the device to apply: Alpha-renamed')).toBeInTheDocument()
      expect(input).toHaveAttribute('aria-invalid', 'true')
      expect(within(dialog).queryByRole('alert')).not.toBeInTheDocument() // inline, not a banner
      expect(screen.getByRole('dialog', { name: 'Fix drift' })).toBeInTheDocument()
    })

    it('limits the fix to the selected rows (items: scope and alarmId) in the preview and in the apply', async () => {
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      const user = userEvent.setup()
      await screen.findByRole('row', { name: /TS Loss/ })
      // Only the rows the monitor can fix have a checkbox.
      expect(screen.queryByRole('checkbox', { name: 'Select PID Error to fix' })).not.toBeInTheDocument()
      expect(screen.queryByRole('checkbox', { name: 'Select CC Error to fix' })).not.toBeInTheDocument()
      await user.click(screen.getByRole('checkbox', { name: 'Select PAT Error to fix' }))
      await user.click(screen.getByRole('button', { name: 'Fix drift (1 selected)' }))
      const dialog = await screen.findByRole('dialog', { name: 'Fix drift' })
      await within(dialog).findByRole('heading', { name: 'Changes (1)' })
      expect(backend.writes()[0]?.body).toEqual({ items: [{ scope: 'xgress', alarmId: 2 }] })

      await user.type(within(dialog).getByLabelText(/Type the name of the device/), 'Alpha{Enter}')
      await within(dialog).findByText(/Applied: 1 of 1/)
      expect(backend.writes()[1]?.body).toEqual({ apply: true, confirm: 'Alpha', items: [{ scope: 'xgress', alarmId: 2 }] })
    })

    it('selects every fixable row at once', async () => {
      mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      const user = userEvent.setup()
      await screen.findByRole('row', { name: /TS Loss/ })
      await user.click(screen.getByRole('checkbox', { name: 'Select every row the monitor can fix' }))
      expect(screen.getByRole('checkbox', { name: 'Select TS Loss to fix' })).toBeChecked()
      expect(screen.getByRole('checkbox', { name: 'Select PAT Error to fix' })).toBeChecked()
      expect(screen.getByRole('button', { name: 'Fix drift (2 selected)' })).toBeInTheDocument()
      await user.click(screen.getByRole('checkbox', { name: 'Select every row the monitor can fix' }))
      expect(screen.getByRole('button', { name: 'Fix drift' })).toBeInTheDocument()
    })

    it('renders a partial outcome (207): what was written, what failed and why', async () => {
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      backend.audit.state.refuseWrites.add('xgress:2')
      const { user, dialog } = await openDialog()
      await user.type(await within(dialog).findByLabelText(/Type the name of the device/), 'Alpha{Enter}')
      expect(await within(dialog).findByText(/Partly applied: 1 of 2 changes were written/)).toBeInTheDocument()
      expect(within(dialog).getByRole('region', { name: 'Written (1)' })).toHaveTextContent('TS Loss')
      const failed = within(dialog).getByRole('region', { name: 'Failed (1)' })
      expect(failed).toHaveTextContent('PAT Error')
      expect(failed).toHaveTextContent('the device refused the change')
      await user.click(within(dialog).getByRole('button', { name: 'Done' }))
      // The audit shows the truth: PAT Error is still drifted.
      const table = await screen.findByRole('table')
      await waitFor(() => { expect(within(within(table).getByRole('row', { name: /TS Loss/ })).getByText('Compliant')).toBeInTheDocument() })
      expect(within(table).getByRole('row', { name: /PAT Error/ })).toHaveTextContent('Northbound off')
    })

    it('says why nothing can be applied without a privileged credential, and offers no confirmation', async () => {
      mount('/devices/b/alarm-audit', {
        ...fleet({ role: 'admin' }),
        audit: { results: { b: alphaResult({ vdcmId: 'b' }) } },
      })
      expect(await screen.findByText(/no privileged credential, so drift cannot be fixed/)).toBeInTheDocument()
      const { dialog } = await openDialog()
      expect(await within(dialog).findByText('Cannot be applied.')).toBeInTheDocument()
      expect(dialog).toHaveTextContent('this device has no usable privileged credential')
      expect(within(dialog).queryByLabelText(/Type the name/)).not.toBeInTheDocument()
      expect(within(dialog).getByRole('button', { name: 'Apply 2 changes' })).toBeDisabled()
    })

    it('says when there is nothing to change', async () => {
      mount('/devices/c/alarm-audit', fleet({ role: 'admin' }))
      const { dialog } = await openDialog()
      expect(await within(dialog).findByText('There is nothing the monitor can change right now.')).toBeInTheDocument()
      expect(within(dialog).queryByLabelText(/Type the name/)).not.toBeInTheDocument()
    })

    it('explains a dry run that cannot read the device (502) and can be tried again', async () => {
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      backend.audit.state.failure = { status: 502, detail: 'the device cannot be reached' }
      const { user, dialog } = await openDialog()
      expect(await within(dialog).findByRole('alert')).toHaveTextContent('The device could not be read: the device cannot be reached')
      backend.audit.state.failure = null
      await user.click(within(dialog).getByRole('button', { name: 'Try again' }))
      expect(await within(dialog).findByRole('heading', { name: 'Changes (2)' })).toBeInTheDocument()
    })

    it('explains a busy device (409) at apply time and says nothing was changed', async () => {
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      const { user, dialog } = await openDialog()
      const input = await within(dialog).findByLabelText(/Type the name of the device/)
      backend.audit.state.failure = { status: 409, detail: 'another audit is running on this device' }
      await user.type(input, 'Alpha{Enter}')
      const alert = await within(dialog).findByRole('alert')
      expect(alert).toHaveTextContent('Nothing was changed')
      expect(alert).toHaveTextContent('another audit is running on this device')
      expect(within(dialog).getByRole('button', { name: 'Apply 2 changes' })).toBeEnabled() // can be retried
    })

    it('closes with Escape and starts clean the next time', async () => {
      mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      const { user, dialog } = await openDialog()
      await user.type(await within(dialog).findByLabelText(/Type the name of the device/), 'Alp')
      await user.keyboard('{Escape}')
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      await user.click(screen.getByRole('button', { name: /Fix drift/ }))
      const again = await screen.findByRole('dialog', { name: 'Fix drift' })
      expect(await within(again).findByLabelText(/Type the name of the device/)).toHaveValue('')
    })

    it('never shows or logs a secret while fixing', async () => {
      const log = vi.spyOn(console, 'log').mockImplementation(() => undefined)
      const { backend } = mount('/devices/a/alarm-audit', fleet({ role: 'admin' }))
      backend.secrets.set('a', { read: 'topsecret-read', priv: 'topsecret-priv' })
      const { user, dialog } = await openDialog()
      await user.type(await within(dialog).findByLabelText(/Type the name of the device/), 'Alpha{Enter}')
      await within(dialog).findByText(/Applied: 2 of 2/)
      expect(document.body.innerHTML).not.toContain('topsecret')
      expect(JSON.stringify(backend.requests)).not.toContain('topsecret')
      expect(log).not.toHaveBeenCalled()
      log.mockRestore()
    })
  })
})

describe('Alarm audit: compliance badge on the device page', () => {
  it('says how many of the required alarms are disabled and links to the audit', async () => {
    mount('/devices/a')
    const badge = await screen.findByRole('link', { name: '3 of 10 required alarms disabled' })
    expect(badge).toHaveAttribute('href', '/devices/a/alarm-audit')
    expect(badge.querySelector('svg')).not.toBeNull() // icon and words
    await userEvent.click(badge)
    expect(await screen.findByRole('heading', { level: 1, name: /Alarm audit/ })).toBeInTheDocument()
  })

  it('is visible to a viewer', async () => {
    mount('/devices/a', fleet({ role: 'viewer' }))
    expect(await screen.findByRole('link', { name: '3 of 10 required alarms disabled' })).toBeInTheDocument()
  })

  it('says when the device was never audited', async () => {
    mount('/devices/d')
    expect(await screen.findByRole('link', { name: 'Alarm audit: never run' })).toBeInTheDocument()
  })

  it('says when the only attempt failed', async () => {
    mount('/devices/b')
    expect(await screen.findByRole('link', { name: 'Alarm audit failed' })).toBeInTheDocument()
  })

  it('says when the count is from an earlier audit because the latest attempt failed', async () => {
    mount('/devices/c')
    expect(await screen.findByRole('link', { name: '0 of 2 required alarms disabled (stale: last attempt failed)' })).toBeInTheDocument()
  })
})
