import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { actionFixture, labActions } from '@/test/fakeActionsApi'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { goldenPath } from '@/test/pathFixtures'
import { labFleet } from '@/test/readFixtures'
import { preferPathView } from '@/test/pathView'
import { renderApp } from '@/test/renderApp'
import type { FakeActionsOptions } from '@/test/fakeActionsApi'
import type { Role } from '@/domain/roles'
import '@/test/xyflow'

beforeEach(() => {
  preferPathView('table')
})

afterEach(() => {
  vi.unstubAllGlobals()
})

function backendWith(actions: FakeActionsOptions, role: Role = 'engineer') {
  return createFakeBackend({ ...labFleet(), role, path: { paths: { s1: goldenPath('pair', 's1') } }, actions })
}

async function openPanel(actions: FakeActionsOptions, role: Role = 'engineer') {
  const backend = backendWith(actions, role)
  renderApp('/services/s1?tab=path', backend)
  const panel = await screen.findByRole('region', { name: 'Redundancy actions' }, { timeout: 5000 })
  return { backend, panel }
}

const lab = (): FakeActionsOptions => ({ actions: { s1: labActions() } })

describe('Redundancy actions panel', () => {
  it('lists the actions by device with their state, and says why a disabled one is disabled', async () => {
    const { backend, panel } = await openPanel(lab())
    expect(backend.find('GET', /^\/services\/s1\/actions$/)).toHaveLength(1)

    const mux1 = await within(panel).findByRole('region', { name: 'MUX 01' })
    expect(within(mux1).getByText(/main leg, carrying the service/)).toBeInTheDocument()
    const useMain = within(mux1).getByRole('button', { name: 'Use input 233.32.1.8:50000 on MUX 01' })
    expect(useMain).toBeEnabled()

    // The input that already carries the service is marked and disabled, with the reason in text.
    const useBackup = within(mux1).getByRole('button', { name: 'Use input 233.33.1.2:50000 on MUX 01' })
    expect(useBackup).toBeDisabled()
    expect(within(mux1).getByText('ACTIVE')).toBeInTheDocument()
    expect(useBackup).toHaveAccessibleDescription('This input already carries the service.')

    const mux2 = within(panel).getByRole('region', { name: 'MUX 02' })
    expect(within(mux2).getByText(/backup leg, standby/)).toBeInTheDocument()
    expect(within(mux2).getByRole('button', { name: /Switch output 235\.10\.1\.1:50000 to backup input/ })).toBeEnabled()
    const device = within(mux2).getByRole('button', { name: 'Switch output to backup (MUX 02)' })
    expect(device).toBeDisabled()
    expect(device).toHaveAccessibleDescription(/does not describe it/)
  })

  it('shows the list read-only to an operator', async () => {
    const { panel } = await openPanel(lab(), 'operator')
    expect(await within(panel).findByText(/needs the engineer role/)).toBeInTheDocument()
    const useMain = within(panel).getByRole('button', { name: 'Use input 233.32.1.8:50000 on MUX 01' })
    expect(useMain).toBeDisabled()
    expect(useMain).toHaveAccessibleDescription('Engineers and admins can run this action.')
  })

  it('does not show the panel to a viewer and does not ask for the list', async () => {
    const backend = backendWith(lab(), 'viewer')
    renderApp('/services/s1?tab=path', backend)
    await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
    expect(screen.queryByRole('region', { name: 'Redundancy actions' })).not.toBeInTheDocument()
    expect(backend.find('GET', /\/actions$/)).toHaveLength(0)
  })

  it('says so when the service has no redundancy to switch', async () => {
    const { panel } = await openPanel({ actions: { s1: [] } })
    expect(await within(panel).findByText('No redundancy to switch')).toBeInTheDocument()
  })

  it('shows an error with a retry when the list cannot be computed', async () => {
    const { backend, panel } = await openPanel({ actions: { s1: labActions() }, failListWith: 500 })
    expect(await within(panel).findByText('Could not load the redundancy actions')).toBeInTheDocument()
    await userEvent.click(within(panel).getByRole('button', { name: 'Retry' }))
    await waitFor(() => { expect(backend.find('GET', /\/actions$/).length).toBeGreaterThan(1) })
  })
})

describe('Confirming an action', () => {
  async function openDialog(actions: FakeActionsOptions, title: string | RegExp) {
    const ctx = await openPanel(actions)
    await userEvent.click(await within(ctx.panel).findByRole('button', { name: title }))
    const dialog = await screen.findByRole('dialog')
    return { ...ctx, dialog }
  }

  it('states the device, what is active now and after, and switches with one click and no reason', async () => {
    const { backend, dialog } = await openDialog(lab(), 'Use input 233.32.1.8:50000 on MUX 01')
    expect(within(dialog).getByRole('heading', { name: 'Use input 233.32.1.8:50000 on MUX 01' })).toBeInTheDocument()
    expect(within(dialog).getByText('MUX 01')).toBeInTheDocument()
    expect(within(dialog).getByText('backup · IN 233.33.1.2:50000')).toBeInTheDocument()
    expect(within(dialog).getByText('main · IN 233.32.1.8:50000')).toBeInTheDocument()
    // Nothing is asked for: no reason field, the buttons are live at once.
    expect(within(dialog).queryByRole('textbox')).not.toBeInTheDocument()
    const sw = within(dialog).getByRole('button', { name: 'Switch now' })
    expect(sw).toBeEnabled()
    expect(within(dialog).getByRole('button', { name: 'Check only' })).toBeEnabled()
    await userEvent.click(sw)

    const result = await within(dialog).findByRole('region', { name: 'Result' })
    expect(within(result).getByText('Done')).toBeInTheDocument()
    expect(within(result).getByText(/now shows IN 233\.32\.1\.8:50000 as the active input/)).toBeInTheDocument()
    expect(within(result).getByText('backup · IN 233.33.1.2:50000')).toBeInTheDocument()
    expect(within(result).getByText('main · IN 233.32.1.8:50000')).toBeInTheDocument()

    const posts = backend.find('POST', /^\/services\/s1\/actions\/act_main$/)
    expect(posts).toHaveLength(1)
    expect(posts[0]?.body).toEqual({ confirm: true, dryRun: false, via: 'panel' })
    expect(posts[0]?.csrf).toBe('csrf-1')

    // The list and the path are read again after a real switch.
    await waitFor(() => { expect(backend.find('GET', /^\/services\/s1\/actions$/).length).toBeGreaterThan(1) })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('checks first without sending anything and can still switch afterwards', async () => {
    const { backend, dialog } = await openDialog(lab(), 'Use input 233.32.1.8:50000 on MUX 01')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Check only' }))
    const result = await within(dialog).findByRole('region', { name: 'Result' })
    expect(within(result).getByText('Check only: nothing was sent')).toBeInTheDocument()
    expect(within(result).getByText('Request that would be sent')).toBeInTheDocument()
    expect(backend.find('POST', /actions/)[0]?.body).toEqual({ confirm: false, dryRun: true, via: 'panel' })
    // The form is still there.
    expect(within(dialog).getByRole('button', { name: 'Switch now' })).toBeEnabled()
    expect(backend.find('GET', /^\/services\/s1\/actions$/)).toHaveLength(1)
  })

  it.each([
    ['failed', 'Failed', /validation_issue/],
    ['unverified', 'Unverified', /did not show IN 233\.32\.1\.8:50000 as active/],
  ] as const)('shows a %s switch in words, not only colour', async (status, heading, message) => {
    const { dialog } = await openDialog({ actions: { s1: labActions() }, statuses: { act_main: status } }, 'Use input 233.32.1.8:50000 on MUX 01')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Switch now' }))
    const result = await within(dialog).findByRole('region', { name: 'Result' })
    expect(within(result).getByText(heading)).toBeInTheDocument()
    expect(within(result).getByText(message)).toBeInTheDocument()
  })

  it('shows the cautions of the action and keeps the dialog open on a refusal', async () => {
    const { backend, dialog } = await openDialog(
      { actions: { s1: labActions() }, failRunWith: 409 },
      /Switch output 235\.10\.1\.1:50000 to backup input/,
    )
    expect(within(dialog).getByText(/TS backup mode is Revertive/)).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Switch now' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveTextContent(/Nothing was switched: another redundancy action of this service or device is already running/)
    expect(within(dialog).getByRole('button', { name: 'Switch now' })).toBeEnabled()
    expect(backend.find('POST', /actions/)).toHaveLength(1)
  })

  it('closes without sending when cancelled', async () => {
    const { backend, dialog } = await openDialog(lab(), 'Use input 233.32.1.8:50000 on MUX 01')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(backend.find('POST', /actions/)).toHaveLength(0)
  })

  it('does not offer a button for an action whose target is already active', async () => {
    const only = [actionFixture({ id: 'act_x', title: 'Use input A on MUX 01', currentlyActive: true, available: false, reasonCode: 'already_active', reason: 'This input already carries the service.' })]
    const { panel } = await openPanel({ actions: { s1: only } })
    expect(await within(panel).findByRole('button', { name: 'Use input A on MUX 01' })).toBeDisabled()
  })

  it('lists the actions of every service of a merged service and runs one on the service that owns it', async () => {
    const own = actionFixture({ id: 'act_own', title: 'Use input A on MUX 01', serviceId: 'm1' })
    const other = actionFixture({ id: 'act_other', title: 'Use input B on MUX 02', vdcmId: 'mux2', vdcmName: 'MUX 02', serviceId: 'm2' })
    const fleet = labFleet()
    const backend = createFakeBackend({
      ...fleet,
      services: [serviceFixture({ id: 'm1', name: 'Halcyon', memberCount: 2, healthCounts: { OK: 2 }, members: [
        { id: 'm1', name: 'Halcyon', functions: ['decode'], health: 'OK', alarmCount: 0, devices: ['MUX 01'] },
        { id: 'm2', name: 'Halcyon', functions: ['passthrough'], health: 'OK', alarmCount: 0, devices: ['MUX 02'] },
      ] })],
      role: 'engineer',
      path: { paths: { m1: goldenPath('pair', 'm1') } },
      actions: { actions: { m1: [own, other], m2: [other] } },
    })
    renderApp('/services/m1?tab=path', backend)
    const panel = await screen.findByRole('region', { name: 'Redundancy actions' }, { timeout: 5000 })
    // Grouped by device as before, the actions of both services in one panel.
    expect(await within(panel).findByRole('region', { name: 'MUX 01' })).toBeInTheDocument()
    expect(within(panel).getByRole('region', { name: 'MUX 02' })).toBeInTheDocument()
    await userEvent.click(within(panel).getByRole('button', { name: 'Use input B on MUX 02' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Check only' }))
    // The check goes to the service that owns the action, not to the page's canonical id.
    await waitFor(() => { expect(backend.find('POST', /^\/services\/m2\/actions\/act_other$/)).toHaveLength(1) })
    expect(backend.find('POST', /^\/services\/m1\//)).toHaveLength(0)
  })

  it('disables the hand-over of a pair that is Active / Active with the reason, and calls the devices by what they do', async () => {
    const aa = { haMode: 'active_active' as const, hopLeg: 'main', hopActive: true }
    const reason = 'Both devices are active in this pair: there is no active leg to switch, and handing the service over would take one of the two off the air.'
    const items = [
      actionFixture({ id: 'act_in', title: 'Use input 233.32.1.8:50000 on MUX 01', ...aa }),
      actionFixture({
        id: 'act_dev1', title: 'Switch output to main (MUX 01)', level: 'device', kind: 'switch_leg', vdcmId: 'mux1', vdcmName: 'MUX 01',
        entity: { entityId: 'mux1', kind: 'vdcm', label: 'MUX 01' }, available: false, reasonCode: 'active_active', reason, ...aa,
      }),
      actionFixture({
        id: 'act_dev2', title: 'Switch output to backup (MUX 02)', level: 'device', kind: 'switch_leg', vdcmId: 'mux2', vdcmName: 'MUX 02',
        entity: { entityId: 'mux2', kind: 'vdcm', label: 'MUX 02' }, hopLeg: 'backup', hopActive: false, haMode: 'active_active',
        available: false, reasonCode: 'active_active', reason,
      }),
    ]
    const { panel } = await openPanel({ actions: { s1: items } })
    const mux1 = await within(panel).findByRole('region', { name: 'MUX 01' })
    expect(within(mux1).getByText(/main leg, Active \/ Active, carrying the service/)).toBeInTheDocument()
    const handOver = within(mux1).getByRole('button', { name: 'Switch output to main (MUX 01)' })
    expect(handOver).toBeDisabled()
    expect(handOver).toHaveAccessibleDescription(/Both devices are active in this pair/)
    // A device of the pair that is down is not carrying; it is not a standby.
    const mux2 = within(panel).getByRole('region', { name: 'MUX 02' })
    expect(within(mux2).getByText(/backup leg, Active \/ Active, not carrying the service/)).toBeInTheDocument()
    expect(within(mux2).queryByText(/standby/)).not.toBeInTheDocument()
    expect(within(mux2).getByRole('button', { name: 'Switch output to backup (MUX 02)' })).toBeDisabled()
    // Not even an engineer can run it: the button stays off.
    await userEvent.click(handOver)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    // The input-level switch inside the device is untouched.
    expect(within(mux1).getByRole('button', { name: 'Use input 233.32.1.8:50000 on MUX 01' })).toBeEnabled()
  })
})
