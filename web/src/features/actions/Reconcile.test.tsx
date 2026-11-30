import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { RedundancyAction } from '@/api/actions'
import type { ServicePath } from '@/api/path'
import { actionFixture, type FakeActionsOptions } from '@/test/fakeActionsApi'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { twoChains } from '@/test/groupFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { noteSwitch } from './switchSync'

/*
 * The Redundancy actions panel and the Make active buttons of the diagram against the live path (the lab, 2026-11-13: after "Make active" on the
 * backup input the header and the lanes said ON BACKUP, the panel still said the main carries and offered the backup). The list of actions is from
 * the stored path and lags; the path is served with the live group states. Whatever the two say, the panel and the diagram say the same thing.
 */

const owner = { entityId: 'x-m', kind: 'source', label: 'IN UDP 233.30.1.3:50000' }
const MAIN = { role: 'main' as const, label: 'IN UDP 233.30.1.3:50000', entityId: 'x-m' }
const BACKUP = { role: 'backup' as const, label: 'IN UDP 233.30.1.4:50000', entityId: 'x-b' }
const carries = { currentlyActive: true, available: false, reasonCode: 'already_active', reason: 'This input already carries the service.' }

const toMain = (patch: Partial<RedundancyAction> = {}) =>
  actionFixture({ id: 'act_main', title: 'Use input 233.30.1.3:50000 on xCoder 01', vdcmId: 'v-xc', vdcmName: 'xCoder 01', entity: owner, from: BACKUP, to: MAIN, ...patch })
const toBackup = (patch: Partial<RedundancyAction> = {}) =>
  actionFixture({ id: 'act_backup', title: 'Use input 233.30.1.4:50000 on xCoder 01', vdcmId: 'v-xc', vdcmName: 'xCoder 01', entity: owner, from: MAIN, to: BACKUP, ...patch })

/** The list while the main carries, and the one the server computes once the inventory has seen the backup carry. */
const mainCarries = () => [toMain(carries), toBackup()]
const backupCarries = () => [toMain(), toBackup(carries)]

const onBackup = () => twoChains({ state: 'on_backup', carrying: [1] })

async function open(path: ServicePath, list: RedundancyAction[], extra: Partial<FakeActionsOptions> = {}) {
  preferPathView('flow')
  const actions: FakeActionsOptions = { actions: { gp: list }, ...extra }
  const backend = createFakeBackend({
    ...labFleet(),
    services: [serviceFixture({ id: 'gp', name: 'Jackpot', functions: ['transcode'] })],
    path: { paths: { gp: path } },
    actions,
  })
  const view = renderApp('/services/gp?tab=path', backend)
  const panel = await screen.findByRole('region', { name: 'Redundancy actions' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  return { backend, panel, list, ...view }
}

const rowButton = (id: string) => document.querySelector<HTMLElement>(`[data-switch-row="v-xc|${id}"]`)
const note = () => document.querySelector<HTMLElement>('[data-sync-note]')
/** Replaces the list the fake server answers with, in place (the device and the inventory catching up). */
const serverNow = (list: RedundancyAction[], to: RedundancyAction[]) => { list.splice(0, list.length, ...to) }

describe('the panel and the diagram agree with the live path', () => {
  it('path on the backup and a list that has caught up: the main is offered, the backup says it carries, in both', async () => {
    const { panel } = await open(onBackup(), backupCarries())
    const main = await within(panel).findByRole('button', { name: 'Use input 233.30.1.3:50000 on xCoder 01' })
    expect(main).toBeEnabled()
    const backup = within(panel).getByRole('button', { name: 'Use input 233.30.1.4:50000 on xCoder 01' })
    expect(backup).toBeDisabled()
    expect(backup).toHaveAccessibleDescription('This input already carries the service.')
    expect(within(panel).getByText('ACTIVE')).toBeInTheDocument()
    expect(note()).toBeNull()
    // the diagram offers the way back to the main on the main input, and nothing on the input that carries
    expect(rowButton('x-m')).not.toBeNull()
    expect(rowButton('x-b')).toBeNull()
  })

  it('path on the backup and a list that still says the main carries: no clickable stale button, a neutral note, in both', async () => {
    const { panel } = await open(onBackup(), mainCarries())
    expect(await within(panel).findByText('Updating after the switch…')).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /Use input/ })).not.toBeInTheDocument()
    expect(within(panel).queryByText('ACTIVE')).not.toBeInTheDocument()
    expect(within(panel).queryByText('This input already carries the service.')).not.toBeInTheDocument()
    expect(panel.querySelectorAll('[data-action-held]')).toHaveLength(2)
    expect(rowButton('x-m')).toBeNull()
    expect(rowButton('x-b')).toBeNull()
    // the diagram has the same note, once, above it (the panel has its own)
    expect(screen.getAllByText('Updating after the switch…')).toHaveLength(2)
  })

  it('a list that agrees with the path draws no note and keeps its buttons (main on air)', async () => {
    const { panel } = await open(twoChains(), mainCarries())
    expect(await within(panel).findByRole('button', { name: 'Use input 233.30.1.4:50000 on xCoder 01' })).toBeEnabled()
    expect(within(panel).getByRole('button', { name: 'Use input 233.30.1.3:50000 on xCoder 01' })).toBeDisabled()
    expect(note()).toBeNull()
    expect(rowButton('x-b')).not.toBeNull()
    expect(rowButton('x-m')).toBeNull()
  })

  it('reads the list and the path again with a back-off until they agree, and then draws the buttons', async () => {
    const { backend, panel, list } = await open(onBackup(), mainCarries())
    await within(panel).findByText('Updating after the switch…')
    const reads = { actions: backend.find('GET', /^\/services\/gp\/actions$/).length, path: backend.find('GET', /^\/services\/gp\/path$/).length }
    serverNow(list, backupCarries())
    // the first read is after about 2 s
    await waitFor(() => { expect(backend.find('GET', /^\/services\/gp\/actions$/).length).toBeGreaterThan(reads.actions) }, { timeout: 6000 })
    expect(backend.find('GET', /^\/services\/gp\/path$/).length).toBeGreaterThan(reads.path)
    await waitFor(() => { expect(note()).toBeNull() }, { timeout: 4000 })
    expect(within(panel).getByRole('button', { name: 'Use input 233.30.1.3:50000 on xCoder 01' })).toBeEnabled()
    expect(within(panel).getByRole('button', { name: 'Use input 233.30.1.4:50000 on xCoder 01' })).toBeDisabled()
    expect(rowButton('x-m')).not.toBeNull()
    expect(rowButton('x-b')).toBeNull()
  }, 20000)

  it('a list planned from a live state newer than the path is not held: the path is the one that has not followed', async () => {
    // the path we hold is from 09:00:00; the server planned the list at 09:00:05 from the live state (activeBasis rest) and says the backup carries
    const live = backupCarries().map((a) => ({ ...a, activeBasis: 'rest' as const }))
    const { panel } = await open(twoChains(), live, { liveAt: '2026-11-12T09:00:05.000Z' })
    expect(await within(panel).findByRole('button', { name: 'Use input 233.30.1.3:50000 on xCoder 01' })).toBeEnabled()
    expect(within(panel).getByRole('button', { name: 'Use input 233.30.1.4:50000 on xCoder 01' })).toBeDisabled()
    expect(note()).toBeNull()
  })

  it('after the window it says the state is still updating and when the last inventory was, and still draws no wrong button', async () => {
    // a switch confirmed two minutes ago that the list never showed
    noteSwitch(['gp'], toBackup(), Date.now() - 120_000)
    const { panel } = await open(onBackup(), mainCarries())
    await waitFor(() => { expect(note()).toHaveAttribute('data-sync-note', 'overdue') })
    expect(note()).toHaveTextContent(/State is still updating, last inventory/)
    expect(within(panel).queryByRole('button', { name: /Use input/ })).not.toBeInTheDocument()
    expect(screen.queryByText('Updating after the switch…')).not.toBeInTheDocument()
  })
})

describe('after a confirmed switch', () => {
  it('holds the buttons of the switch and says "Updating after the switch…" until the list and the path both show it, then offers the way back', async () => {
    const list = mainCarries()
    const path = twoChains()
    const { panel } = await open(path, list)
    // Make active on the backup input of the diagram, confirm
    await userEvent.click(rowButton('x-b') as HTMLElement)
    const dialog = await screen.findByRole('dialog')
    const sw = await within(dialog).findByRole('button', { name: /^Switch to/ })
    await waitFor(() => { expect(sw).toBeEnabled() })
    await userEvent.click(sw)
    await within(dialog).findByText(/Confirmed on the device/)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    // neither the list nor the path has followed: nothing is offered for this switch, in the panel or in the diagram, and the note says why
    expect(await within(panel).findByText('Updating after the switch…')).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /Use input/ })).not.toBeInTheDocument()
    expect(rowButton('x-m')).toBeNull()
    // the device is read again, the inventory and the path follow
    Object.assign(path, onBackup())
    serverNow(list, backupCarries())
    await waitFor(() => { expect(note()).toBeNull() }, { timeout: 8000 })
    expect(await within(panel).findByRole('button', { name: 'Use input 233.30.1.3:50000 on xCoder 01' })).toBeEnabled()
    expect(within(panel).getByRole('button', { name: 'Use input 233.30.1.4:50000 on xCoder 01' })).toBeDisabled()
    expect(rowButton('x-m')).not.toBeNull()
    // the carrying input offers nothing: only the chip of the switch just made (Done) may be on it
    expect(rowButton('x-b')?.textContent ?? '').not.toBe('Make active')
  }, 30000)

  it('a switch from the panel dialog reads the actions and the path of the page again when it is done', async () => {
    const { backend, panel } = await open(twoChains(), mainCarries())
    const reads = () => ({ actions: backend.find('GET', /^\/services\/gp\/actions$/).length, path: backend.find('GET', /^\/services\/gp\/path$/).length })
    const before = reads()
    await userEvent.click(await within(panel).findByRole('button', { name: 'Use input 233.30.1.4:50000 on xCoder 01' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(await within(dialog).findByRole('button', { name: /^Switch|^Run|^Confirm|^Use/ }))
    await within(dialog).findByText(/The device now shows/)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    await waitFor(() => { expect(reads().actions).toBeGreaterThan(before.actions) })
    expect(reads().path).toBeGreaterThan(before.path)
  })
})
