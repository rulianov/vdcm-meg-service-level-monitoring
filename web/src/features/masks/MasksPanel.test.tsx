import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { dryRunFixture, maskFixture } from '@/test/fakeMaskApi'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

function fleetWithMasks(extra: Partial<FakeOptions> = {}): FakeOptions {
  return {
    ...labFleet(),
    role: 'engineer',
    masks: {
      masks: [
        maskFixture({
          id: 'm1',
          selector: { alarmId: 9, name: 'PID Error', pid: 4001 },
          scope: { kind: 'source', entityId: 'e1' },
          scopeRefs: { entityName: 'Source 233.1.1.1:50000', entityKind: 'source', entityVdcmName: 'Alpha' },
          reason: 'Test feed with a bad PID',
          hits: 1234,
          lastHitAt: '2026-11-06T09:59:00.000Z',
        }),
        maskFixture({
          id: 'm2',
          selector: { name: 'TS Loss' },
          scope: { kind: 'service', serviceId: 's1' },
          scopeRefs: { serviceName: 'Skiff Action HD' },
          reason: 'Maintenance on the encoder',
          enabled: false,
          status: 'disabled',
          expiresAt: '2026-11-20T00:00:00.000Z',
        }),
        maskFixture({ id: 'm3', status: 'expired', reason: 'Old', scopeRefs: { vdcmName: 'Bravo' }, expiresAt: '2026-11-01T00:00:00.000Z' }),
      ],
    },
    ...extra,
  }
}

const rowOf = (text: RegExp | string) => {
  const th = screen.getByRole('rowheader', { name: text })
  const tr = th.closest('tr')
  if (!tr) throw new Error('no row')
  return tr
}

async function openPanel(options: FakeOptions = fleetWithMasks()) {
  const backend = createFakeBackend(options)
  renderApp('/admin?tab=masks', backend)
  // With no mask the page shows an empty state instead of the table.
  await screen.findByRole('button', { name: /New mask/ })
  if ((options.masks?.masks ?? []).length > 0) await screen.findByRole('table', { name: 'Alarm masks' })
  return backend
}

describe('Alarm masks panel', () => {
  it('lists every mask with its alarm, scope, reason, expiry, hits and status', async () => {
    await openPanel()
    const pid = rowOf(/PID Error \(alarm 9\) · PID 4001/)
    expect(within(pid).getByText('active')).toBeInTheDocument()
    expect(pid).toHaveTextContent('Source 233.1.1.1:50000 on Alpha and everything correlated to it')
    expect(pid).toHaveTextContent('Test feed with a bad PID')
    expect(pid).toHaveTextContent('1 234') // hits, with the thousands separator of the app
    expect(pid).toHaveTextContent('Never') // expiry
    const loss = rowOf('TS Loss')
    expect(within(loss).getByText('disabled')).toBeInTheDocument()
    expect(loss).toHaveTextContent('Service Skiff Action HD')
    expect(loss).toHaveTextContent('never hit')
    expect(within(rowOf(/PID Error \(alarm 9\)$/)).getByText('expired')).toBeInTheDocument()
    expect(screen.getByText('3 masks')).toBeInTheDocument()
  })

  it('says so when there is no mask', async () => {
    const backend = createFakeBackend({ ...labFleet(), role: 'engineer' })
    renderApp('/admin?tab=masks', backend)
    expect(await screen.findByText('No alarm masks')).toBeInTheDocument()
    expect(screen.getByText('0 masks')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /New mask/ })).toBeEnabled()
  })

  it('shows the server error with a retry when the list cannot be read', async () => {
    const backend = createFakeBackend(fleetWithMasks())
    const real = backend.fetch.getMockImplementation()
    if (!real) throw new Error('no implementation')
    let failing = true
    backend.fetch.mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      if (failing && url.endsWith('/alarm-masks')) return Promise.resolve(Response.json({ title: '500', status: 500, detail: 'database is down' }, { status: 500 }))
      return real(input, init)
    })
    renderApp('/admin?tab=masks', backend)
    expect(await screen.findByText('Could not load the alarm masks')).toBeInTheDocument()
    expect(screen.getByText('database is down')).toBeInTheDocument()
    failing = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('table', { name: 'Alarm masks' })).toBeInTheDocument()
  })

  it('disables and enables a mask, sending the CSRF token', async () => {
    const backend = await openPanel()
    const user = userEvent.setup()
    await user.click(within(rowOf(/PID Error \(alarm 9\) · PID 4001/)).getByRole('button', { name: /Disable mask/ }))
    await waitFor(() => { expect(within(rowOf(/PID Error \(alarm 9\) · PID 4001/)).getByText('disabled')).toBeInTheDocument() })
    const [patch] = backend.find('PATCH', /^\/alarm-masks\/m1$/)
    expect(patch?.body).toEqual({ enabled: false })
    expect(patch?.csrf).toBe('csrf-1')
    expect(within(rowOf('TS Loss')).getByRole('button', { name: /Enable mask/ })).toBeInTheDocument()
  })

  it('edits a mask: the form starts from the mask and only the changes are sent as a PATCH', async () => {
    const backend = await openPanel()
    const user = userEvent.setup()
    await user.click(within(rowOf(/PID Error \(alarm 9\) · PID 4001/)).getByRole('button', { name: /Edit mask/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Edit alarm mask' })
    expect(within(dialog).getByLabelText('Alarm name')).toHaveValue('PID Error')
    expect(within(dialog).getByLabelText('Only PID')).toHaveValue('4001')
    expect(within(dialog).getByLabelText(/Reason/)).toHaveValue('Test feed with a bad PID')
    expect(within(dialog).getByLabelText('Expires')).toHaveValue('keep')
    // The source it applies to is offered although no service was searched for.
    expect(within(dialog).getByRole('option', { name: /Alpha · Source 233.1.1.1:50000 \(current\)/ })).toBeInTheDocument()

    await user.clear(within(dialog).getByLabelText('Only PID'))
    await user.type(within(dialog).getByLabelText('Only PID'), '4002')
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: 'Edit alarm mask' })).not.toBeInTheDocument() })
    const [patch] = backend.find('PATCH', /^\/alarm-masks\/m1$/)
    expect(patch?.body).toEqual({
      selector: { alarmId: 9, name: 'PID Error', pid: 4002 },
      scope: { kind: 'source', entityId: 'e1' },
      reason: 'Test feed with a bad PID',
    })
    expect(patch?.csrf).toBe('csrf-1')
    expect(await screen.findByRole('rowheader', { name: /PID Error \(alarm 9\) · PID 4002/ })).toBeInTheDocument()
  })

  it('asks before deleting, and deleting leaves the list without the mask', async () => {
    const backend = await openPanel()
    const user = userEvent.setup()
    await user.click(within(rowOf('TS Loss')).getByRole('button', { name: /Delete mask/ }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Delete this mask?' })
    expect(dialog).toHaveTextContent('stay closed and keep their explanation')
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(backend.find('DELETE', /alarm-masks/)).toHaveLength(0)

    await user.click(within(rowOf('TS Loss')).getByRole('button', { name: /Delete mask/ }))
    await user.click(await screen.findByRole('button', { name: 'Delete mask' }))
    await waitFor(() => { expect(screen.queryByRole('rowheader', { name: 'TS Loss' })).not.toBeInTheDocument() })
    expect(backend.find('DELETE', /^\/alarm-masks\/m2$/)).toHaveLength(1)
  })

  it('creates a mask for a source with a live preview of what it would close', async () => {
    const backend = await openPanel(
      fleetWithMasks({
        masks: {
          masks: [],
          dryRun: (b) =>
            dryRunFixture({
              scope: { kind: 'source', entityCount: 6, vdcms: [{ id: 'a', name: 'Alpha', entities: 4, alarms: 3 }, { id: 'b', name: 'Bravo', entities: 2, alarms: 1 }] },
              openAlarms: b.selector.pid === 4001 ? 1 : 4,
            }),
        },
      }),
    )
    backend.masks.state.closes = 4
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /New mask/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New alarm mask' })

    // Nothing to preview until the alarm and the source are chosen; the button stays off.
    expect(within(dialog).getByText(/Choose the alarm and where it applies/)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: /Create mask/ })).toBeDisabled()

    await user.type(within(dialog).getByLabelText('Alarm name'), 'PID Error')
    await user.type(within(dialog).getByLabelText('Find a service'), 'Skiff')
    await user.selectOptions(within(dialog).getByLabelText('Service'), 's1')
    await user.selectOptions(await within(dialog).findByLabelText('Source'), 'e1')

    const preview = within(dialog).getByRole('region', { name: 'What this mask would affect' })
    expect(await within(preview).findByText('4 open alarms')).toBeInTheDocument()
    expect(preview).toHaveTextContent('6 entities on 2 devices')
    expect(within(preview).getByRole('list', { name: 'Devices covered' })).toHaveTextContent('Alpha')

    // Narrowing the selector refreshes the preview.
    await user.type(within(dialog).getByLabelText('Only PID'), '4001')
    expect(await within(preview).findByText('1 open alarm')).toBeInTheDocument()

    // The reason is mandatory.
    expect(within(dialog).getByRole('button', { name: /Create mask/ })).toBeDisabled()
    await user.type(within(dialog).getByLabelText('Reason'), 'Known bad feed')
    await user.selectOptions(within(dialog).getByLabelText('Expires'), '7d')
    await user.click(within(dialog).getByRole('button', { name: /Create mask/ }))

    await waitFor(() => { expect(screen.queryByRole('dialog', { name: 'New alarm mask' })).not.toBeInTheDocument() })
    const [post] = backend.find('POST', /^\/alarm-masks$/)
    expect(post?.csrf).toBe('csrf-1')
    expect(post?.body).toMatchObject({
      selector: { name: 'PID Error', pid: 4001 },
      scope: { kind: 'source', entityId: 'e1' },
      reason: 'Known bad feed',
    })
    const expires = Date.parse((post?.body as { expiresAt: string }).expiresAt)
    expect(expires - Date.now()).toBeGreaterThan(6.9 * 86_400_000)
    expect(expires - Date.now()).toBeLessThan(7.1 * 86_400_000)
    expect(await screen.findByText('Mask created. 4 open alarms were closed. All masks: Admin → Alarm masks.')).toBeInTheDocument()
    // The preview calls are dry runs: they never created anything.
    expect(backend.find('POST', /dry-run$/).length).toBeGreaterThanOrEqual(2)
    expect(backend.masks.masks).toHaveLength(1)
  })

  it('creates a mask for one device and shows the server\'s reason when it is refused', async () => {
    const backend = await openPanel(fleetWithMasks({ masks: { masks: [] } }))
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /New mask/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New alarm mask' })
    await user.click(within(dialog).getByRole('radio', { name: /One device/ }))
    await user.type(within(dialog).getByLabelText('Alarm ID'), '9')
    await user.selectOptions(await within(dialog).findByLabelText('Device'), 'b')
    await user.type(within(dialog).getByLabelText('Reason'), '   ') // blanks are not a reason
    expect(within(dialog).getByRole('button', { name: /Create mask/ })).toBeDisabled()
    await user.type(within(dialog).getByLabelText('Reason'), 'Bravo is a test box')
    await user.click(within(dialog).getByRole('button', { name: /Create mask/ }))
    await waitFor(() => { expect(backend.masks.masks).toHaveLength(1) })
    expect(backend.find('POST', /^\/alarm-masks$/)[0]?.body).toMatchObject({
      selector: { alarmId: 9 },
      scope: { kind: 'vdcm', vdcmId: 'b' },
      expiresAt: null,
    })
  })

  it('cancels without creating anything', async () => {
    const backend = await openPanel(fleetWithMasks({ masks: { masks: [] } }))
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /New mask/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New alarm mask' })
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(backend.writes()).toHaveLength(0)
  })
})

describe('Mask this alarm', () => {
  async function openDrawer(options: FakeOptions, alarmId = 'al1') {
    const backend = createFakeBackend(options)
    renderApp(`/alarms?alarm=${alarmId}`, backend)
    const drawer = await screen.findByRole('dialog', { name: /TS Loss|PTS Error|Licensing Warning/ })
    return { backend, drawer }
  }

  it('offers the action to engineers and opens the dialog filled in from the alarm', async () => {
    const { backend, drawer } = await openDrawer({ ...labFleet(), role: 'engineer', masks: { masks: [], dryRun: dryRunFixture({ openAlarms: 1 }) } })
    const user = userEvent.setup()
    await user.click(await within(drawer).findByRole('button', { name: /Mask this alarm/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Mask this alarm' })
    expect(within(dialog).getByLabelText('Alarm name')).toHaveValue('TS Loss')

    // The three scopes the alarm offers; this one is bound to a source in a service.
    expect(within(dialog).getByRole('radio', { name: /This source and everything correlated \(Source 233\.1\.1\.1:50000\)/ })).toBeChecked()
    expect(within(dialog).getByRole('radio', { name: /This device only \(Alpha\)/ })).toBeInTheDocument()
    expect(within(dialog).getByRole('radio', { name: /This service/ })).toBeInTheDocument()
    expect(await within(dialog).findByText('1 open alarm')).toBeInTheDocument()

    await user.click(within(dialog).getByRole('radio', { name: /This service/ }))
    expect(within(dialog).getByLabelText('Service')).toHaveValue('s1')
    await user.type(within(dialog).getByLabelText('Reason'), 'Encoder swap')
    await user.click(within(dialog).getByRole('button', { name: /Create mask/ }))
    await waitFor(() => { expect(backend.masks.masks).toHaveLength(1) })
    expect(backend.find('POST', /^\/alarm-masks$/)[0]?.body).toMatchObject({
      selector: { name: 'TS Loss' },
      scope: { kind: 'service', serviceId: 's1' },
      reason: 'Encoder swap',
    })
  })

  it('only offers this device for an alarm of the device itself', async () => {
    const { drawer } = await openDrawer({ ...labFleet(), role: 'engineer' }, 'al2')
    await userEvent.click(await within(drawer).findByRole('button', { name: /Mask this alarm/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Mask this alarm' })
    expect(within(dialog).getAllByRole('radio')).toHaveLength(1)
    expect(within(dialog).getByRole('radio', { name: /This device only \(Bravo\)/ })).toBeChecked()
  })

  it('takes the PID from the alarm data', async () => {
    const options = labFleet()
    const pidAlarm = options.alarms?.find((a) => a.id === 'al1')
    if (pidAlarm) pidAlarm.detail = { measureDetail: { PID: ['4001'], TS: ['233.1.1.1:50000'] } }
    const { drawer } = await openDrawer({ ...options, role: 'engineer' })
    await userEvent.click(await within(drawer).findByRole('button', { name: /Mask this alarm/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Mask this alarm' })
    expect(within(dialog).getByLabelText('Only PID')).toHaveValue('4001')
  })

  it('does not offer the action to an operator', async () => {
    const { drawer } = await openDrawer({ ...labFleet(), role: 'operator' })
    await within(drawer).findByText('Affected services')
    expect(within(drawer).queryByRole('button', { name: /Mask this alarm/ })).not.toBeInTheDocument()
  })
})
