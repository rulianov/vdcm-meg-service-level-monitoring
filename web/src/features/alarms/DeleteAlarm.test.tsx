import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Role } from '@/domain/roles'
import { alarmFixture, createFakeBackend } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

async function openDrawer(role: Role, id = 'al1', name = 'TS Loss', extra: Parameters<typeof createFakeBackend>[0] = {}) {
  const backend = createFakeBackend({ ...labFleet(), ...extra, role })
  renderApp(`/alarms?state=all&alarm=${id}`, backend)
  const drawer = await screen.findByRole('dialog', { name })
  await within(drawer).findByText('Raised and cleared')
  return { backend, drawer }
}

async function openDialog(drawer: HTMLElement) {
  await userEvent.click(within(drawer).getByRole('button', { name: 'Delete alarm' }))
  return screen.findByRole('alertdialog', { name: 'Delete this alarm?' })
}

describe('Alarm drawer: delete', () => {
  it.each(['engineer', 'admin'] as const)('offers "Delete alarm" to an %s', async (role) => {
    const { drawer } = await openDrawer(role)
    expect(within(drawer).getByRole('button', { name: 'Delete alarm' })).toBeInTheDocument()
  })

  it.each(['operator', 'viewer'] as const)('does not offer "Delete alarm" to a %s', async (role) => {
    const { drawer } = await openDrawer(role)
    expect(within(drawer).queryByRole('button', { name: 'Delete alarm' })).not.toBeInTheDocument()
  })

  it('keeps the action away from the acknowledge control', async () => {
    const { drawer } = await openDrawer('engineer')
    const ack = within(drawer).getByRole('button', { name: 'Acknowledge' })
    const del = within(drawer).getByRole('button', { name: 'Delete alarm' })
    expect(ack.parentElement).not.toBe(del.parentElement)
    expect(del).not.toHaveClass('bg-accent')
  })

  it('states what is deleted and shows the keep-away checkbox, checked, for an open alarm', async () => {
    const { drawer } = await openDrawer('engineer')
    const dialog = await openDialog(drawer)
    expect(within(dialog).getByText('TS Loss')).toBeInTheDocument()
    expect(within(dialog).getByText('Alpha')).toBeInTheDocument()
    expect(within(dialog).getByText('Open')).toBeInTheDocument()
    expect(within(dialog).getByText(/removes the alarm with its history, comments and acknowledgement\. It cannot be undone/)).toBeInTheDocument()
    const box = within(dialog).getByRole('checkbox', { name: 'Keep it away until the device stops reporting it' })
    expect(box).toBeChecked()
    expect(box).toHaveAccessibleDescription(/comes back at the next poll as a new alarm and notifications fire again/)
    // No reason is asked for.
    expect(within(dialog).queryByRole('textbox')).not.toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Delete alarm' })).toBeInTheDocument()
  })

  it('shows no checkbox for a cleared alarm and sends no reraise', async () => {
    const { backend, drawer } = await openDrawer('engineer', 'al4', 'Input bitrate low')
    const dialog = await openDialog(drawer)
    expect(within(dialog).queryByRole('checkbox')).not.toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete alarm' }))
    await waitFor(() => { expect(backend.find('DELETE', /^\/alarms\/al4$/)).toHaveLength(1) })
    expect(backend.find('DELETE', /^\/alarms\/al4$/)[0]?.query.has('reraise')).toBe(false)
  })

  it('shows no checkbox for a clearing alarm', async () => {
    const alarms = [alarmFixture({ id: 'cl', name: 'Service Loss', severity: 'critical', state: 'clearing', raised: false })]
    const { drawer } = await openDrawer('engineer', 'cl', 'Service Loss', { alarms })
    const dialog = await openDialog(drawer)
    expect(within(dialog).queryByRole('checkbox')).not.toBeInTheDocument()
  })

  it('shows the checkbox for a flapping alarm', async () => {
    const { drawer } = await openDrawer('engineer', 'al3', 'PTS Error')
    const dialog = await openDialog(drawer)
    expect(within(dialog).getByRole('checkbox')).toBeChecked()
  })

  it('sends reraise=hold by default, closes dialog and drawer, refreshes the list and says it was held', async () => {
    const { backend, drawer } = await openDrawer('engineer')
    const dialog = await openDialog(drawer)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete alarm' }))
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: 'TS Loss' })).not.toBeInTheDocument() })
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    const sent = backend.find('DELETE', /^\/alarms\/al1$/)
    expect(sent).toHaveLength(1)
    expect(sent[0]?.query.get('reraise')).toBe('hold')
    expect(sent[0]?.csrf).toBe('csrf-1')
    expect(await screen.findByText('Alarm deleted and held until the device clears it')).toBeInTheDocument()
    await waitFor(() => { expect(screen.queryByRole('row', { name: /TS Loss/ })).not.toBeInTheDocument() })
    expect(screen.getByRole('row', { name: /PTS Error/ })).toBeInTheDocument()
  })

  it('sends reraise=allow when the box is unchecked', async () => {
    const { backend, drawer } = await openDrawer('engineer')
    const dialog = await openDialog(drawer)
    await userEvent.click(within(dialog).getByRole('checkbox'))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete alarm' }))
    await waitFor(() => { expect(backend.find('DELETE', /^\/alarms\/al1$/)).toHaveLength(1) })
    expect(backend.find('DELETE', /^\/alarms\/al1$/)[0]?.query.get('reraise')).toBe('allow')
    expect(await screen.findByText('Alarm deleted')).toBeInTheDocument()
  })

  it('treats a 404 as already deleted', async () => {
    const { drawer } = await openDrawer('engineer', 'al1', 'TS Loss', { incidents: { failDelete: { status: 404, detail: 'no such alarm' } } })
    const dialog = await openDialog(drawer)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete alarm' }))
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: 'TS Loss' })).not.toBeInTheDocument() })
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(await screen.findByText('Alarm deleted')).toBeInTheDocument()
  })

  it('shows another error in the dialog and keeps it open', async () => {
    const { drawer } = await openDrawer('engineer', 'al1', 'TS Loss', { incidents: { failDelete: { status: 500, detail: 'database is locked' } } })
    const dialog = await openDialog(drawer)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete alarm' }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('database is locked')
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
    // The drawer stays open behind the dialog (hidden from assistive technology while it is on top).
    expect(screen.getByRole('dialog', { hidden: true })).toHaveTextContent('Raised and cleared')
    // The dialog can still be cancelled, and the error is gone when it is opened again.
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => { expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument() })
    const again = await openDialog(screen.getByRole('dialog', { name: 'TS Loss' }))
    expect(within(again).queryByRole('alert')).not.toBeInTheDocument()
  })

  it('closes on Escape without deleting and returns focus to the button', async () => {
    const { backend, drawer } = await openDrawer('engineer')
    const button = within(drawer).getByRole('button', { name: 'Delete alarm' })
    await openDialog(drawer)
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument() })
    expect(screen.getByRole('dialog', { name: 'TS Loss' })).toBeInTheDocument()
    await waitFor(() => { expect(button).toHaveFocus() })
    expect(backend.find('DELETE', /^\/alarms\//)).toHaveLength(0)
  })
})
