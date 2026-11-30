import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { haGroupFixture } from '@/test/fakeHaGroupsApi'
import { renderApp } from '@/test/renderApp'
import type { Vdcm } from '@/api/vdcms'

afterEach(() => {
  vi.unstubAllGlobals()
})

const member = (vdcmId: string, name: string, role: 'main' | 'backup' | 'member' | 'spare') => ({
  vdcmId, name, role, active: null, reachable: true, state: 'unknown' as const,
})

async function openEdit(ha: Vdcm['ha'] | undefined, options: FakeOptions = {}) {
  const alpha = vdcmFixture({ id: 'a', name: 'Alpha', ...(ha && { ha }) })
  const backend = createFakeBackend({
    vdcms: [alpha, vdcmFixture({ id: 'b', name: 'Bravo' }), vdcmFixture({ id: 'c', name: 'Charlie' })],
    ...options,
  })
  renderApp('/devices/a', backend)
  await screen.findByRole('heading', { level: 1, name: 'Alpha' })
  await userEvent.click(screen.getByRole('button', { name: 'Edit' }))
  const dialog = await screen.findByRole('dialog', { name: 'Edit Alpha' })
  return { backend, dialog }
}

describe('Edit device: High availability', () => {
  it('has no HA role select, and shows the membership read-only: group, role and mode', async () => {
    const { dialog } = await openEdit(
      { groupId: 'g1', role: 'main', groupName: 'DGW pair', groupType: 'pair', state: 'member' },
      { haGroups: [haGroupFixture({ id: 'g1', name: 'DGW pair', mode: 'active_active' })] },
    )
    expect(within(dialog).queryByLabelText('HA role')).not.toBeInTheDocument()
    const block = within(dialog).getByRole('region', { name: 'High availability' })
    await waitFor(() => { expect(block).toHaveTextContent('Member of group DGW pair as main · Active / Active') })
    expect(within(block).queryByRole('combobox')).not.toBeInTheDocument()
    expect(within(block).queryByRole('textbox')).not.toBeInTheDocument()
    expect(within(block).queryByRole('button', { name: /Make a/ })).not.toBeInTheDocument()
  })

  it('says Active / Standby for a standby pair', async () => {
    const first = await openEdit(
      { groupId: 'g1', role: 'backup', groupName: 'DGW pair', groupType: 'pair', state: 'member' },
      { haGroups: [haGroupFixture({ id: 'g1', name: 'DGW pair' })] },
    )
    await waitFor(() => { expect(within(first.dialog).getByRole('region', { name: 'High availability' })).toHaveTextContent('as backup · Active / Standby') })
  })

  it('names a pool member without a mode', async () => {
    const { dialog } = await openEdit(
      { groupId: 'p1', role: 'spare', groupName: 'Encoder pool', groupType: 'pool', state: 'member' },
      { haGroups: [haGroupFixture({ id: 'p1', name: 'Encoder pool', type: 'pool' })] },
    )
    const block = within(dialog).getByRole('region', { name: 'High availability' })
    expect(block).toHaveTextContent('Member of group Encoder pool as spare · pool')
    expect(block).not.toHaveTextContent('Active /')
  })

  it('opens the group on top of the device dialog; Escape closes the group dialog only, and the form keeps its edits', async () => {
    const user = userEvent.setup()
    const { dialog } = await openEdit(
      { groupId: 'g1', role: 'main', groupName: 'DGW pair', groupType: 'pair', state: 'member' },
      { haGroups: [haGroupFixture({ id: 'g1', name: 'DGW pair', members: [member('a', 'Alpha', 'main'), member('b', 'Bravo', 'backup')] })] },
    )
    await user.type(within(dialog).getByLabelText('Display name'), ' 2')
    await user.click(within(dialog).getByRole('button', { name: 'Open group DGW pair' }))
    const group = await screen.findByRole('dialog', { name: 'Edit DGW pair' })
    expect(within(group).getByRole('list', { name: 'Members' })).toHaveTextContent('Alpha')
    await user.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: 'Edit DGW pair' })).not.toBeInTheDocument() })
    const again = screen.getByRole('dialog', { name: 'Edit Alpha' })
    expect(within(again).getByLabelText('Display name')).toHaveValue('Alpha 2')
  })

  it('offers "Make a pair with…" for a device that is alone, which opens the group form with this device as Main', async () => {
    const user = userEvent.setup()
    const { backend, dialog } = await openEdit(undefined, { haGroups: [] })
    const block = within(dialog).getByRole('region', { name: 'High availability' })
    expect(block).toHaveTextContent('Not in a group.')
    await user.click(within(block).getByRole('button', { name: 'Make a pair with…' }))
    const form = await screen.findByRole('dialog', { name: 'New HA pair' })
    expect(within(within(form).getByRole('list', { name: 'Members' })).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['MainAlphaRemove', 'Backupempty'])
    // The partner is chosen here; this device is not offered again.
    expect(within(within(form).getByLabelText('Add a device')).getAllByRole('option').map((o) => o.textContent)).toEqual(['Choose a device', 'Bravo', 'Charlie'])
    await user.selectOptions(within(form).getByLabelText('Add a device'), 'Bravo')
    await user.click(within(form).getByRole('button', { name: 'Add' }))
    await user.click(within(form).getByRole('button', { name: 'Create pair' }))
    await waitFor(() => { expect(backend.find('POST', /^\/ha-groups$/)).toHaveLength(1) })
    expect(backend.find('POST', /^\/ha-groups$/)[0]?.body).toEqual({
      name: 'Alpha + Bravo', type: 'pair', mode: 'active_standby',
      members: [{ vdcmId: 'a', role: 'main' }, { vdcmId: 'b', role: 'backup' }],
    })
    // Back in the device dialog, the block follows the new membership without leaving it.
    await user.click(within(await screen.findByRole('dialog', { name: 'HA groups' })).getByRole('button', { name: 'Close' }))
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: 'HA groups' })).not.toBeInTheDocument() })
    const block2 = within(screen.getByRole('dialog', { name: 'Edit Alpha' })).getByRole('region', { name: 'High availability' })
    await waitFor(() => { expect(block2).toHaveTextContent('Member of group Alpha + Bravo as main') })
  })

  it('shows a declared role as not confirmed, with a shortcut that keeps the declared role', async () => {
    const user = userEvent.setup()
    const { dialog } = await openEdit({ groupId: null, role: 'backup', state: 'declared' })
    const block = within(dialog).getByRole('region', { name: 'High availability' })
    expect(within(block).getByRole('note')).toHaveTextContent('Declared as backup, but not in an HA group.')
    expect(within(block).getByRole('note')).toHaveTextContent('only work for a group')
    await user.click(within(block).getByRole('button', { name: 'Make a group…' }))
    const form = await screen.findByRole('dialog', { name: 'New HA pair' })
    expect(within(within(form).getByRole('list', { name: 'Members' })).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['Mainempty', 'BackupAlphaRemove'])
    expect(within(form).queryByText(/declared role is replaced/)).not.toBeInTheDocument()
  })

  it('does not send HA with the device: a saved change carries the name only', async () => {
    const user = userEvent.setup()
    const { backend, dialog } = await openEdit({ groupId: 'g1', role: 'main', groupName: 'DGW pair', groupType: 'pair', state: 'member' }, { haGroups: [haGroupFixture({ id: 'g1', name: 'DGW pair' })] })
    await user.type(within(dialog).getByLabelText('Display name'), ' 2')
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(backend.find('PATCH', /^\/vdcms\/a$/)).toHaveLength(1) })
    expect(backend.find('PATCH', /^\/vdcms\/a$/)[0]?.body).toEqual({ name: 'Alpha 2' })
  })
})
