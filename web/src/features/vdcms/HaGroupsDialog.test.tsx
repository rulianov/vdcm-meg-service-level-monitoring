import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { haGroupFixture } from '@/test/fakeHaGroupsApi'
import { renderApp } from '@/test/renderApp'
import type { HaGroup, HaSuggestion } from '@/api/haGroups'
import type { Vdcm } from '@/api/vdcms'
import type { Role } from '@/domain/roles'

afterEach(() => {
  vi.unstubAllGlobals()
})

const member = (vdcmId: string, name: string, role: 'main' | 'backup' | 'member' | 'spare', active: boolean) => ({
  vdcmId,
  name,
  role,
  active,
  reachable: true,
  state: active ? ('active' as const) : ('standby' as const),
})

const inGroup = (groupId: string, groupName: string, role: Vdcm['ha']['role'], groupType: 'pair' | 'pool' = 'pair'): Vdcm['ha'] => ({
  groupId,
  role,
  groupName,
  groupType,
  state: 'member',
})

const devices = () => [
  vdcmFixture({ id: 'a', name: 'DGW 01', ha: inGroup('g1', 'DGW pair', 'main') }),
  vdcmFixture({ id: 'b', name: 'DGW 02', ha: inGroup('g1', 'DGW pair', 'backup') }),
  vdcmFixture({ id: 'c', name: 'MUX 01', ha: inGroup('g2', 'MUX pair', 'main') }),
  vdcmFixture({ id: 'd', name: 'MUX 02', ha: inGroup('g2', 'MUX pair', 'backup') }),
  vdcmFixture({ id: 'e', name: 'SW 01' }),
  vdcmFixture({ id: 'f', name: 'SW 02' }),
  vdcmFixture({ id: 'g', name: 'SW 03' }),
]

const groups = (): HaGroup[] => [
  haGroupFixture({ id: 'g1', name: 'DGW pair', members: [member('a', 'DGW 01', 'main', true), member('b', 'DGW 02', 'backup', false)] }),
  haGroupFixture({
    id: 'g2',
    name: 'MUX pair',
    mode: 'active_active',
    members: [member('c', 'MUX 01', 'main', true), member('d', 'MUX 02', 'backup', true)],
  }),
  haGroupFixture({ id: 'g3', name: 'Pool 1', type: 'pool', members: [] }),
]

interface OpenOptions extends Partial<FakeOptions> {
  role?: Role
}

async function openDialog({ role = 'engineer', haGroups = groups(), vdcms = devices(), ...rest }: OpenOptions = {}) {
  const backend = createFakeBackend({ role, vdcms, haGroups, ...rest })
  renderApp('/devices', backend)
  await screen.findByText('SW 01')
  await userEvent.click(screen.getByRole('button', { name: /HA groups/ }))
  const dialog = await screen.findByRole('dialog', { name: 'HA groups' })
  await within(dialog).findByRole('list', { name: 'HA groups' })
  return { backend, dialog }
}

const item = (dialog: HTMLElement, group: string) =>
  within(within(dialog).getByRole('list', { name: 'HA groups' }))
    .getAllByRole('listitem')
    .find((li) => li.textContent.includes(group)) as HTMLElement

async function openEdit(dialog: HTMLElement, group: string) {
  await userEvent.click(within(dialog).getByRole('button', { name: `Edit ${group}` }))
  return screen.findByRole('dialog', { name: `Edit ${group}` })
}

/** Adds a device through the member editor of the form. */
async function addDevice(form: HTMLElement, device: string, role: string) {
  await userEvent.selectOptions(within(form).getByLabelText('Add a device'), device)
  await userEvent.selectOptions(within(form).getByLabelText('Role of the added device'), role)
  await userEvent.click(within(form).getByRole('button', { name: 'Add' }))
}

/** The rows of a list, without the items of lists nested in them. */
const rowsOf = (list: HTMLElement) =>
  within(list)
    .getAllByRole('listitem')
    .filter((li) => li.parentElement === list)
const members = (form: HTMLElement) => within(within(form).getByRole('list', { name: 'Members' })).getAllByRole('listitem')
const patches = (b: ReturnType<typeof createFakeBackend>, id: string) => b.find('PATCH', new RegExp(`^/ha-groups/${id}$`))

describe('HA groups dialog: list', () => {
  it('lists the groups with a small Active / Active badge on the pairs that run that way, and none on the others', async () => {
    const { dialog } = await openDialog()
    const items = within(within(dialog).getByRole('list', { name: 'HA groups' })).getAllByRole('listitem')
    expect(items).toHaveLength(3)
    expect(within(items[0] as HTMLElement).getByText('DGW pair')).toBeInTheDocument()
    expect(within(items[0] as HTMLElement).getByText('Active / Standby')).toBeInTheDocument()
    expect(within(items[0] as HTMLElement).queryByTitle('Both devices carry the service all the time')).not.toBeInTheDocument()
    expect(within(items[1] as HTMLElement).getByTitle('Both devices carry the service all the time')).toHaveTextContent('Active / Active')
    expect(items[1]).toHaveTextContent('MUX 01 (main), MUX 02 (backup)')
    // A pool has no mode.
    expect(items[2]).toHaveTextContent('Pool (N:M)')
    expect(items[2]).not.toHaveTextContent('Active /')
  })

  it('suggests Active / Active when both devices of an Active / Standby pair look active, and sets it only when asked', async () => {
    const hinted = haGroupFixture({
      id: 'g1',
      name: 'DGW pair',
      modeHint: 'active_active',
      modeHintReason: 'Both devices report themselves active.',
      members: [member('a', 'DGW 01', 'main', true), member('b', 'DGW 02', 'backup', true)],
    })
    const { backend, dialog } = await openDialog({ haGroups: [hinted] })
    const hint = await within(dialog).findByRole('status')
    expect(hint).toHaveTextContent(
      'Both devices report themselves active. Is this pair Active / Active? The monitor does not change the mode by itself.',
    )
    // Showing the hint changes nothing.
    expect(backend.writes()).toHaveLength(0)
    await userEvent.click(within(hint).getByRole('button', { name: 'Set DGW pair to Active / Active' }))
    await waitFor(() => {
      expect(patches(backend, 'g1')[0]?.body).toEqual({ mode: 'active_active' })
    })
    await waitFor(() => {
      expect(within(dialog).queryByRole('status')).not.toBeInTheDocument()
    })
  })

  it('shows what a group warns about: the monitor warning and a device that reports another peer or role', async () => {
    const warned = haGroupFixture({
      id: 'g1',
      name: 'DGW pair',
      warning: 'no member of the pair is active',
      warnings: [
        'DGW 02 reports itself as Main, but the group says Backup.',
        'DGW 01 reports another peer (10.0.0.9) than the group says.',
      ],
      members: [member('a', 'DGW 01', 'main', false), member('b', 'DGW 02', 'backup', false)],
    })
    const { dialog } = await openDialog({ haGroups: [warned, haGroupFixture({ id: 'g2', name: 'Quiet pair' })] })
    const list = within(item(dialog, 'DGW pair')).getByRole('list', { name: 'Warnings of DGW pair' })
    expect(
      within(list)
        .getAllByRole('listitem')
        .map((li) => li.textContent),
    ).toEqual([
      'DGW 02 reports itself as Main, but the group says Backup.',
      'DGW 01 reports another peer (10.0.0.9) than the group says.',
      'no member of the pair is active',
    ])
    expect(within(item(dialog, 'Quiet pair')).queryByRole('list', { name: /Warnings/ })).not.toBeInTheDocument()
    // The same warnings stay visible while editing the group.
    const form = await openEdit(dialog, 'DGW pair')
    expect(within(form).getByRole('list', { name: 'Warnings of DGW pair' })).toHaveTextContent('reports another peer')
  })

  it('lets an operator read the groups but not change them, and does not ask for the suggestions', async () => {
    const { backend, dialog } = await openDialog({ role: 'operator', haSuggestions: [suggestion()] })
    expect(within(dialog).getByText('DGW pair')).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: 'New pair' })).not.toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: 'New pool' })).not.toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /^Edit / })).not.toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /^Confirm / })).not.toBeInTheDocument()
    expect(backend.find('GET', /suggestions/)).toHaveLength(0)
    expect(within(dialog).queryByText('Detected, not confirmed')).not.toBeInTheDocument()
  })
})

describe('HA groups dialog: edit a pair', () => {
  it('edits the mode with two options, each with a line of help, and saves only what changed', async () => {
    const { backend, dialog } = await openDialog()
    const form = await openEdit(dialog, 'DGW pair')
    const standby = within(form).getByRole('radio', { name: 'Active / Standby' })
    const active = within(form).getByRole('radio', { name: 'Active / Active' })
    expect(standby).toBeChecked()
    expect(active).not.toBeChecked()
    expect(standby).toHaveAccessibleDescription(/The backup waits and takes over when the main fails/)
    expect(active).toHaveAccessibleDescription(/Both devices carry the service all the time/)
    // Nothing changed: nothing to save.
    expect(within(form).getByRole('button', { name: 'Save' })).toBeDisabled()
    await userEvent.click(active)
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() => {
      expect(patches(backend, 'g1')).toHaveLength(1)
    })
    expect(patches(backend, 'g1')[0]?.body).toEqual({ mode: 'active_active' })
    expect(patches(backend, 'g1')[0]?.csrf).toBe('csrf-1')
    // Back on the list, the pair now carries the badge.
    const list = await within(await screen.findByRole('dialog', { name: 'HA groups' })).findByRole('list', { name: 'HA groups' })
    await waitFor(() => {
      expect(
        within(within(list).getAllByRole('listitem')[0] as HTMLElement).getByTitle('Both devices carry the service all the time'),
      ).toBeInTheDocument()
    })
  })

  it('renames a group without touching its members, and without the join-or-split warning', async () => {
    const { backend, dialog } = await openDialog()
    const form = await openEdit(dialog, 'DGW pair')
    const name = within(form).getByLabelText(/^Name/)
    await userEvent.clear(name)
    await userEvent.type(name, 'Playout pair')
    expect(within(form).queryByText(/can join or split services/)).not.toBeInTheDocument()
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() => {
      expect(patches(backend, 'g1')).toHaveLength(1)
    })
    expect(patches(backend, 'g1')[0]?.body).toEqual({ name: 'Playout pair' })
  })

  it('shows the members by slot and swaps main and backup', async () => {
    const { backend, dialog } = await openDialog()
    const form = await openEdit(dialog, 'DGW pair')
    expect(members(form).map((li) => li.textContent)).toEqual(['MainDGW 01Remove', 'BackupDGW 02Remove'])
    await userEvent.click(within(form).getByRole('button', { name: 'Swap main and backup' }))
    expect(members(form).map((li) => li.textContent)).toEqual(['MainDGW 02Remove', 'BackupDGW 01Remove'])
    // Changing the devices of a group can join or split services: said before saving.
    expect(within(form).getByText(/can join or split services/)).toBeInTheDocument()
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() => {
      expect(patches(backend, 'g1')).toHaveLength(1)
    })
    expect(patches(backend, 'g1')[0]?.body).toEqual({
      members: [
        { vdcmId: 'a', role: 'backup' },
        { vdcmId: 'b', role: 'main' },
      ],
    })
    // The devices follow: the server owns the membership, the list column shows it.
    expect(backend.vdcms.find((v) => v.id === 'a')?.ha).toMatchObject({ groupId: 'g1', role: 'backup', state: 'member' })
  })

  it('removes a member and leaves a vacancy, then fills it with a free device (a replacement)', async () => {
    const { backend, dialog } = await openDialog()
    const form = await openEdit(dialog, 'DGW pair')
    await userEvent.click(within(form).getByRole('button', { name: 'Remove DGW 02' }))
    expect(members(form).map((li) => li.textContent)).toEqual(['MainDGW 01Remove', 'Backupempty'])
    // The pair is full again only with a backup; the role offered is the free slot, and only free devices are offered.
    const add = within(form).getByLabelText('Add a device')
    expect(
      within(add)
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(['Choose a device', 'SW 01', 'SW 02', 'SW 03'])
    expect(within(form).getByLabelText('Role of the added device')).toHaveValue('backup')
    await addDevice(form, 'SW 01', 'Backup')
    expect(members(form).map((li) => li.textContent)).toEqual(['MainDGW 01Remove', 'BackupSW 01Remove'])
    // With both slots filled nothing more can be added to a pair.
    expect(within(form).getByRole('button', { name: 'Add' })).toBeDisabled()
    expect(within(form).getByText(/A pair has one main and one backup. Remove one to add another device./)).toBeInTheDocument()
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() => {
      expect(patches(backend, 'g1')).toHaveLength(1)
    })
    expect(patches(backend, 'g1')[0]?.body).toEqual({
      members: [
        { vdcmId: 'a', role: 'main' },
        { vdcmId: 'e', role: 'backup' },
      ],
    })
    // The old backup is standalone now, the new one is in the group.
    expect(backend.vdcms.find((v) => v.id === 'b')?.ha).toMatchObject({ groupId: null, role: 'standalone' })
    expect(backend.vdcms.find((v) => v.id === 'e')?.ha).toMatchObject({ groupId: 'g1', role: 'backup' })
  })

  it('saves a pair with a vacancy, but not a pair with no device at all', async () => {
    const { backend, dialog } = await openDialog()
    const form = await openEdit(dialog, 'DGW pair')
    await userEvent.click(within(form).getByRole('button', { name: 'Remove DGW 02' }))
    expect(within(form).getByRole('button', { name: 'Save' })).toBeEnabled()
    await userEvent.click(within(form).getByRole('button', { name: 'Remove DGW 01' }))
    expect(within(form).getByRole('list', { name: 'Problems with the devices' })).toHaveTextContent(
      'A pair needs at least one device. To remove the pair, delete the group.',
    )
    expect(within(form).getByRole('button', { name: 'Save' })).toBeDisabled()
    expect(patches(backend, 'g1')).toHaveLength(0)
  })

  it('announces that a declared role is replaced when a device is put in another slot', async () => {
    const declared = [...devices(), vdcmFixture({ id: 'h', name: 'MUX 09', ha: { groupId: null, role: 'backup', state: 'declared' } })]
    const { dialog } = await openDialog({ vdcms: declared })
    const form = await openEdit(dialog, 'DGW pair')
    await userEvent.click(within(form).getByRole('button', { name: 'Remove DGW 01' }))
    await addDevice(form, 'MUX 09', 'Main')
    expect(
      within(form).getByText('MUX 09 is declared Backup; in this group it is Main. The declared role is replaced.'),
    ).toBeInTheDocument()
  })

  it('shows the reason of a refusal of the server in the form', async () => {
    const { dialog } = await openDialog()
    const form = await openEdit(dialog, 'DGW pair')
    const name = within(form).getByLabelText(/^Name/)
    await userEvent.clear(name)
    await userEvent.type(name, 'MUX pair') // taken
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    expect(await within(form).findByRole('alert')).toHaveTextContent('an HA group with this name exists')
  })
})

describe('HA groups dialog: edit a pool', () => {
  const pool = () =>
    haGroupFixture({
      id: 'p1',
      name: 'Spare pool',
      type: 'pool',
      members: [member('e', 'SW 01', 'member', true), member('f', 'SW 02', 'spare', false)],
    })
  const poolDevices = () => [
    vdcmFixture({ id: 'e', name: 'SW 01', ha: inGroup('p1', 'Spare pool', 'member', 'pool') }),
    vdcmFixture({ id: 'f', name: 'SW 02', ha: inGroup('p1', 'Spare pool', 'spare', 'pool') }),
    vdcmFixture({ id: 'g', name: 'SW 03' }),
  ]

  it('has no mode, says so, and changes the role of a member with member and spare', async () => {
    const { backend, dialog } = await openDialog({ haGroups: [pool()], vdcms: poolDevices() })
    const form = await openEdit(dialog, 'Spare pool')
    expect(within(form).queryByRole('radio')).not.toBeInTheDocument()
    expect(within(form).getByText(/A pool has no operating mode/)).toBeInTheDocument()
    expect(within(form).queryByRole('button', { name: 'Swap main and backup' })).not.toBeInTheDocument()
    const role = within(form).getByLabelText('Role of SW 02')
    expect(
      within(role)
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(['Member', 'Spare'])
    await userEvent.selectOptions(role, 'Member')
    // No spare left: the editor says what that means.
    expect(within(form).getByText('This pool has no spare: nothing can take over when a member fails.')).toBeInTheDocument()
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() => {
      expect(patches(backend, 'p1')).toHaveLength(1)
    })
    expect(patches(backend, 'p1')[0]?.body).toEqual({
      members: [
        { vdcmId: 'e', role: 'member' },
        { vdcmId: 'f', role: 'member' },
      ],
    })
  })

  it('adds a free device as member or spare and removes another', async () => {
    const { backend, dialog } = await openDialog({ haGroups: [pool()], vdcms: poolDevices() })
    const form = await openEdit(dialog, 'Spare pool')
    await addDevice(form, 'SW 03', 'Spare')
    await userEvent.click(within(form).getByRole('button', { name: 'Remove SW 01' }))
    expect(within(form).getByRole('list', { name: 'Problems with the devices' })).toHaveTextContent('A pool needs at least one member.')
    expect(within(form).getByRole('button', { name: 'Save' })).toBeDisabled()
    await userEvent.selectOptions(within(form).getByLabelText('Role of SW 02'), 'Member')
    expect(within(form).queryByRole('list', { name: 'Problems with the devices' })).not.toBeInTheDocument()
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() => {
      expect(patches(backend, 'p1')).toHaveLength(1)
    })
    expect(patches(backend, 'p1')[0]?.body).toEqual({
      members: [
        { vdcmId: 'f', role: 'member' },
        { vdcmId: 'g', role: 'spare' },
      ],
    })
  })
})

describe('HA groups dialog: create', () => {
  it('creates a pair from two free devices with the member editor, Active / Standby by default, and proposes the name', async () => {
    const { backend, dialog } = await openDialog()
    await userEvent.click(within(dialog).getByRole('button', { name: 'New pair' }))
    const form = await screen.findByRole('dialog', { name: 'New HA pair' })
    expect(within(form).getByRole('radio', { name: 'Active / Standby' })).toBeChecked()
    // Only devices that are in no group can be added.
    const add = within(form).getByLabelText('Add a device')
    expect(
      within(add)
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(['Choose a device', 'SW 01', 'SW 02', 'SW 03'])
    expect(within(form).getByRole('button', { name: 'Create pair' })).toBeDisabled()
    expect(within(form).getByRole('list', { name: 'Problems with the devices' })).toHaveTextContent(
      'A pair needs a main and a backup device.',
    )
    await addDevice(form, 'SW 01', 'Main')
    await addDevice(form, 'SW 02', 'Backup')
    expect(within(form).getByLabelText(/^Name/)).toHaveValue('SW 01 + SW 02')
    await userEvent.click(within(form).getByRole('radio', { name: 'Active / Active' }))
    expect(within(form).getByText(/can join or split services/)).toBeInTheDocument()
    await userEvent.click(within(form).getByRole('button', { name: 'Create pair' }))
    await waitFor(() => {
      expect(backend.find('POST', /^\/ha-groups$/)).toHaveLength(1)
    })
    expect(backend.find('POST', /^\/ha-groups$/)[0]?.body).toEqual({
      name: 'SW 01 + SW 02',
      type: 'pair',
      mode: 'active_active',
      members: [
        { vdcmId: 'e', role: 'main' },
        { vdcmId: 'f', role: 'backup' },
      ],
    })
    expect(backend.vdcms.find((v) => v.id === 'e')?.ha).toMatchObject({ groupId: 'new1', role: 'main' })
  })

  it('keeps the name the operator typed when the members change', async () => {
    const { backend, dialog } = await openDialog()
    await userEvent.click(within(dialog).getByRole('button', { name: 'New pair' }))
    const form = await screen.findByRole('dialog', { name: 'New HA pair' })
    await userEvent.type(within(form).getByLabelText(/^Name/), 'Playout pair')
    await addDevice(form, 'SW 01', 'Main')
    await addDevice(form, 'SW 02', 'Backup')
    expect(within(form).getByLabelText(/^Name/)).toHaveValue('Playout pair')
    await userEvent.type(within(form).getByLabelText(/^Name/), '{Enter}') // Enter in the name field submits
    await waitFor(() => {
      expect(backend.find('POST', /^\/ha-groups$/)[0]?.body).toMatchObject({ name: 'Playout pair' })
    })
  })

  it('creates a pool with members and spares', async () => {
    const { backend, dialog } = await openDialog()
    await userEvent.click(within(dialog).getByRole('button', { name: 'New pool' }))
    const form = await screen.findByRole('dialog', { name: 'New HA pool' })
    expect(within(form).queryByRole('radio')).not.toBeInTheDocument() // no mode
    expect(within(form).getByRole('list', { name: 'Problems with the devices' })).toHaveTextContent('A pool needs at least one member.')
    expect(within(form).getByRole('button', { name: 'Create pool' })).toBeDisabled()
    await userEvent.type(within(form).getByLabelText(/^Name/), 'Encoder pool')
    await addDevice(form, 'SW 01', 'Member')
    await addDevice(form, 'SW 02', 'Member')
    await addDevice(form, 'SW 03', 'Spare')
    expect(within(form).queryByRole('list', { name: 'Problems with the devices' })).not.toBeInTheDocument()
    expect(members(form).map((li) => li.textContent)).toEqual([
      'SW 01MemberSpareRemove',
      'SW 02MemberSpareRemove',
      'SW 03MemberSpareRemove',
    ])
    await userEvent.click(within(form).getByRole('button', { name: 'Create pool' }))
    await waitFor(() => {
      expect(backend.find('POST', /^\/ha-groups$/)).toHaveLength(1)
    })
    expect(backend.find('POST', /^\/ha-groups$/)[0]?.body).toEqual({
      name: 'Encoder pool',
      type: 'pool',
      members: [
        { vdcmId: 'e', role: 'member' },
        { vdcmId: 'f', role: 'member' },
        { vdcmId: 'g', role: 'spare' },
      ],
    })
    // Back on the list: the new pool, with the number of devices and no mode.
    const list = await within(await screen.findByRole('dialog', { name: 'HA groups' })).findByRole('list', { name: 'HA groups' })
    await waitFor(() => {
      expect(within(list).getByText('Encoder pool')).toBeInTheDocument()
    })
  })

  it('asks for a name before saving, and shows the reason of a refusal in the form', async () => {
    const { dialog } = await openDialog()
    await userEvent.click(within(dialog).getByRole('button', { name: 'New pair' }))
    const form = await screen.findByRole('dialog', { name: 'New HA pair' })
    await addDevice(form, 'SW 01', 'Main')
    await addDevice(form, 'SW 02', 'Backup')
    await userEvent.clear(within(form).getByLabelText(/^Name/))
    await userEvent.click(within(form).getByRole('button', { name: 'Create pair' }))
    expect(within(form).getByLabelText(/^Name/)).toHaveAccessibleDescription(/Give the group a name/)
    await userEvent.type(within(form).getByLabelText(/^Name/), 'DGW pair') // taken
    await userEvent.click(within(form).getByRole('button', { name: 'Create pair' }))
    expect(await within(form).findByRole('alert')).toHaveTextContent('an HA group with this name exists')
  })

  it('goes back to the list with Back and with Escape closing the dialog', async () => {
    const { dialog } = await openDialog()
    await userEvent.click(within(dialog).getByRole('button', { name: 'New pair' }))
    const form = await screen.findByRole('dialog', { name: 'New HA pair' })
    await userEvent.click(within(form).getByRole('button', { name: 'Back' }))
    expect(await screen.findByRole('dialog', { name: 'HA groups' })).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    })
  })
})

const suggestion = (patch: Partial<HaSuggestion> = {}): HaSuggestion => ({
  id: 's1',
  type: 'pair',
  reasons: ['backup_role'],
  members: [
    { vdcmId: 'e', name: 'SW 01', role: 'main' },
    { vdcmId: 'f', name: 'SW 02', role: 'backup' },
  ],
  detail: ['SW 01 reports backup.role Main and SW 02 reports Backup, each naming the other as its peer'],
  ...patch,
})

describe('HA groups dialog: detected, not confirmed', () => {
  it('lists what the devices report, with the evidence, and makes it a group only with Confirm', async () => {
    const { backend, dialog } = await openDialog({
      haSuggestions: [
        suggestion(),
        suggestion({
          id: 's2',
          reasons: ['backup_role', 'shared_outputs'],
          members: [
            { vdcmId: 'g', name: 'SW 03' },
            { vdcmId: 'a', name: 'DGW 01' },
          ],
          detail: ['SW 03 reports backup.role Main, naming DGW 01', 'SW 03 and DGW 01 have 39 of 39 output keys in common'],
        }),
      ],
    })
    const section = await screen.findByRole('region', { name: 'Detected, not confirmed' })
    expect(within(section).getByText(/Nothing is a group until you confirm it/)).toBeInTheDocument()
    const rows = rowsOf(within(section).getByRole('list', { name: 'Detected groups' }))
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveTextContent('SW 01 + SW 02')
    expect(rows[0]).toHaveTextContent('SW 01 (main), SW 02 (backup)')
    expect(within(rows[0] as HTMLElement).getByRole('list', { name: 'Evidence for SW 01 + SW 02' })).toHaveTextContent(
      'each naming the other as its peer',
    )
    expect(rows[1]).toHaveTextContent('39 of 39 output keys in common')
    // Looking at it creates nothing.
    expect(backend.writes()).toHaveLength(0)
    expect(within(within(dialog).getByRole('list', { name: 'HA groups' })).queryByText('SW 01 + SW 02')).not.toBeInTheDocument()

    await userEvent.click(within(section).getByRole('button', { name: 'Confirm SW 01 + SW 02' }))
    await waitFor(() => {
      expect(backend.find('POST', /^\/ha-groups\/suggestions\/s1\/confirm$/)).toHaveLength(1)
    })
    expect(backend.find('POST', /confirm$/)[0]?.body).toEqual({ name: 'SW 01 + SW 02' })
    expect(backend.find('POST', /confirm$/)[0]?.csrf).toBe('csrf-1')
    expect(await screen.findByText('Confirmed SW 01 + SW 02.')).toBeInTheDocument()
    // It is a group now, and gone from the detected list; the other suggestion stays.
    await waitFor(() => {
      expect(item(dialog, 'SW 01 + SW 02')).toHaveTextContent('SW 01 (main), SW 02 (backup)')
    })
    await waitFor(() => {
      expect(rowsOf(within(section).getByRole('list', { name: 'Detected groups' }))).toHaveLength(1)
    })
    expect(backend.vdcms.find((v) => v.id === 'e')?.ha).toMatchObject({ groupId: 'new1', role: 'main', state: 'member' })
  })

  it('never lists a suggestion that rests on shared outputs alone', async () => {
    const { dialog } = await openDialog({
      haSuggestions: [
        suggestion({ id: 'so', reasons: ['shared_outputs'], detail: ['SW 01 and SW 02 have 39 of 39 output keys in common'] }),
      ],
    })
    await within(dialog).findByRole('list', { name: 'HA groups' })
    await waitFor(() => {
      expect(screen.getByRole('dialog', { name: 'HA groups' })).toBeInTheDocument()
    })
    expect(within(dialog).queryByText('Detected, not confirmed')).not.toBeInTheDocument()
    expect(within(dialog).queryByText('Declared, not confirmed')).not.toBeInTheDocument()
  })

  it('has no detected section when nothing was detected, and none of a declared-roles suggestion alone', async () => {
    const { dialog } = await openDialog({ haSuggestions: [suggestion({ reasons: ['declared_roles'] })] })
    await waitFor(() => {
      expect(within(dialog).getByText('Declared, not confirmed')).toBeInTheDocument()
    })
    expect(within(dialog).queryByText('Detected, not confirmed')).not.toBeInTheDocument()
  })

  it('shows the reason when a confirmation is refused', async () => {
    const { dialog } = await openDialog({
      haGroups: [...groups(), haGroupFixture({ id: 'x', name: 'SW 01 + SW 02' })],
      haSuggestions: [suggestion()],
    })
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Confirm SW 01 + SW 02' }))
    expect(await screen.findByText(/an HA group with this name exists/)).toBeInTheDocument()
  })
})

describe('HA groups dialog: declared, not confirmed', () => {
  const declaredDevices = () => [
    ...devices(),
    vdcmFixture({ id: 'x', name: 'GW 01', ha: { groupId: null, role: 'main', state: 'declared' } }),
    vdcmFixture({ id: 'y', name: 'GW 02', ha: { groupId: null, role: 'backup', state: 'declared' } }),
    vdcmFixture({ id: 'z', name: 'GW 03', ha: { groupId: null, role: 'member' } }), // an older backend: no state field
  ]

  it('lists devices that declare a role but are in no group, and opens a prefilled group form with Make a group', async () => {
    const { backend } = await openDialog({
      vdcms: declaredDevices(),
      haSuggestions: [
        suggestion({
          id: 'd1',
          reasons: ['declared_roles'],
          members: [
            { vdcmId: 'x', name: 'GW 01', role: 'main' },
            { vdcmId: 'y', name: 'GW 02', role: 'backup' },
          ],
          detail: ['GW 01 is declared main and GW 02 backup'],
        }),
      ],
    })
    const section = await screen.findByRole('region', { name: 'Declared, not confirmed' })
    expect(within(section).getByText(/only work for a group/)).toBeInTheDocument()
    const rows = within(within(section).getByRole('list', { name: 'Declared groups' })).getAllByRole('listitem')
    expect(rows.map((r) => r.textContent.replace('Make a group', '').replace('Not a pair', ''))).toEqual([
      'GW 01 (main), GW 02 (backup)',
      'GW 03 (member)',
    ])
    await userEvent.click(within(section).getByRole('button', { name: 'Make a group: GW 01 + GW 02' }))
    const form = await screen.findByRole('dialog', { name: 'New HA pair' })
    expect(within(form).getByLabelText(/^Name/)).toHaveValue('GW 01 + GW 02')
    expect(members(form).map((li) => li.textContent)).toEqual(['MainGW 01Remove', 'BackupGW 02Remove'])
    // The declared roles are kept: nothing to announce.
    expect(within(form).queryByText(/declared role is replaced/)).not.toBeInTheDocument()
    await userEvent.click(within(form).getByRole('button', { name: 'Create pair' }))
    await waitFor(() => {
      expect(backend.find('POST', /^\/ha-groups$/)).toHaveLength(1)
    })
    expect(backend.find('POST', /^\/ha-groups$/)[0]?.body).toEqual({
      name: 'GW 01 + GW 02',
      type: 'pair',
      mode: 'active_standby',
      members: [
        { vdcmId: 'x', role: 'main' },
        { vdcmId: 'y', role: 'backup' },
      ],
    })
    // Confirmed: the pair leaves the declared list.
    await waitFor(() => {
      expect(screen.queryByRole('region', { name: 'Declared, not confirmed' })).toBeInTheDocument()
    })
    const after = within(await screen.findByRole('dialog', { name: 'HA groups' }))
    await waitFor(() => {
      expect(after.queryByRole('button', { name: 'Make a group: GW 01 + GW 02' })).not.toBeInTheDocument()
    })
    expect(after.getByRole('button', { name: 'Make a group: GW 03' })).toBeInTheDocument()
  })

  it('makes a pool of a device declared as pool member, and a lone declared device is a row of its own', async () => {
    const { dialog } = await openDialog({ vdcms: declaredDevices() })
    const row = await within(dialog).findByRole('button', { name: 'Make a group: GW 03' })
    await userEvent.click(row)
    const form = await screen.findByRole('dialog', { name: 'New HA pool' })
    expect(members(form).map((li) => li.textContent)).toEqual(['GW 03MemberSpareRemove'])
    expect(within(form).getByLabelText('Role of GW 03')).toHaveValue('member')
  })

  it('shows the declared devices to a viewer, without a button', async () => {
    const { dialog } = await openDialog({ role: 'viewer', vdcms: declaredDevices() })
    await within(dialog).findByText('Declared, not confirmed')
    expect(within(dialog).getByText('GW 01 (main)')).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /Make a group/ })).not.toBeInTheDocument()
  })
})

describe('HA groups dialog: delete', () => {
  it('warns that the devices become standalone and that joined services of a pair split, and deletes only after confirming', async () => {
    const { backend, dialog } = await openDialog()
    const form = await openEdit(dialog, 'DGW pair')
    await userEvent.click(within(form).getByRole('button', { name: 'Delete group' }))
    const confirm = await screen.findByRole('alertdialog', { name: 'Delete DGW pair?' })
    expect(confirm).toHaveTextContent('The devices become standalone.')
    expect(confirm).toHaveTextContent('Services of this pair that were joined by name are separated again.')
    expect(backend.find('DELETE', /^\/ha-groups/)).toHaveLength(0)
    await userEvent.click(within(confirm).getByRole('button', { name: 'Cancel' }))
    expect(backend.find('DELETE', /^\/ha-groups/)).toHaveLength(0)

    await userEvent.click(within(form).getByRole('button', { name: 'Delete group' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete group' }))
    await waitFor(() => {
      expect(backend.find('DELETE', /^\/ha-groups\/g1$/)).toHaveLength(1)
    })
    expect(backend.find('DELETE', /^\/ha-groups\/g1$/)[0]?.csrf).toBe('csrf-1')
    expect(backend.vdcms.find((v) => v.id === 'a')?.ha).toMatchObject({ groupId: null, role: 'standalone' })
    const list = await within(await screen.findByRole('dialog', { name: 'HA groups' })).findByRole('list', { name: 'HA groups' })
    await waitFor(() => {
      expect(within(list).queryByText('DGW pair')).not.toBeInTheDocument()
    })
  })

  it('says only that the devices become standalone for a pool', async () => {
    const { dialog } = await openDialog()
    const form = await openEdit(dialog, 'Pool 1')
    await userEvent.click(within(form).getByRole('button', { name: 'Delete group' }))
    const confirm = await screen.findByRole('alertdialog', { name: 'Delete Pool 1?' })
    expect(confirm).toHaveTextContent('The devices become standalone.')
    expect(confirm).not.toHaveTextContent('joined by name')
  })
})

describe('HA groups dialog: not a pair', () => {
  const owners = () =>
    suggestion({
      id: 'src',
      reasons: ['backup_role', 'shared_outputs'],
      members: [
        { vdcmId: 'e', name: 'Source', role: 'main' },
        { vdcmId: 'f', name: 'vDCM-Source-01', role: 'backup' },
      ],
      detail: ['Source reports backup.role Main', 'Source and vDCM-Source-01 have 39 of 39 output keys in common'],
    })

  it('asks first, says what dismissing does, and sends the note with CSRF', async () => {
    const { backend, dialog } = await openDialog({
      haSuggestions: [
        owners(),
        suggestion({
          id: 's9',
          members: [
            { vdcmId: 'g', name: 'SW 03', role: 'main' },
            { vdcmId: 'a', name: 'DGW 01', role: 'backup' },
          ],
        }),
      ],
    })
    const detected = await screen.findByRole('region', { name: 'Detected, not confirmed' })
    await userEvent.click(within(detected).getByRole('button', { name: 'Not a pair: Source + vDCM-Source-01' }))
    const confirm = await screen.findByRole('alertdialog', { name: 'Not a pair: Source + vDCM-Source-01?' })
    expect(confirm).toHaveTextContent('stops proposing these devices as an HA group')
    expect(confirm).toHaveTextContent('no services are joined or split')
    expect(confirm).toHaveTextContent('under Dismissed suggestions')
    expect(backend.find('POST', /dismiss$/)).toHaveLength(0)
    // Cancel does nothing.
    await userEvent.click(within(confirm).getByRole('button', { name: 'Cancel' }))
    expect(backend.find('POST', /dismiss$/)).toHaveLength(0)

    await userEvent.click(within(detected).getByRole('button', { name: 'Not a pair: Source + vDCM-Source-01' }))
    const again = await screen.findByRole('alertdialog')
    await userEvent.type(within(again).getByLabelText('Note (optional)'), 'Two sites, same sources')
    await userEvent.click(within(again).getByRole('button', { name: 'Dismiss suggestion' }))
    await waitFor(() => {
      expect(backend.find('POST', /^\/ha-groups\/suggestions\/src\/dismiss$/)).toHaveLength(1)
    })
    expect(backend.find('POST', /dismiss$/)[0]?.body).toEqual({ note: 'Two sites, same sources' })
    expect(backend.find('POST', /dismiss$/)[0]?.csrf).toBe('csrf-1')
    expect(await screen.findByText(/Dismissed Source \+ vDCM-Source-01/)).toBeInTheDocument()
    // Gone from the detected list (the other one stays) and nothing else was written.
    await waitFor(() => {
      expect(within(detected).queryByText('Source + vDCM-Source-01')).not.toBeInTheDocument()
    })
    expect(within(detected).getByText('SW 03 + DGW 01')).toBeInTheDocument()
    expect(backend.writes()).toHaveLength(1)
    // It is in the collapsed list, with the note.
    const summary = await within(dialog).findByText('Dismissed suggestions (1)')
    expect(summary.closest('details')).not.toHaveAttribute('open')
    await userEvent.click(summary)
    const list = within(dialog).getByRole('list', { name: 'Dismissed suggestions' })
    expect(list).toHaveTextContent('Source + vDCM-Source-01')
    expect(list).toHaveTextContent('Two sites, same sources')
  })

  it('sends no note when none is typed, and can be done with the keyboard', async () => {
    const { backend } = await openDialog({ haSuggestions: [owners()] })
    const button = await screen.findByRole('button', { name: 'Not a pair: Source + vDCM-Source-01' })
    button.focus()
    await userEvent.keyboard('{Enter}')
    const confirm = await screen.findByRole('alertdialog')
    // The cancel button has the initial focus; Tab reaches the note and the confirm button.
    expect(within(confirm).getByRole('button', { name: 'Cancel' })).toHaveFocus()
    const dismissButton = within(confirm).getByRole('button', { name: 'Dismiss suggestion' })
    dismissButton.focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => {
      expect(backend.find('POST', /dismiss$/)).toHaveLength(1)
    })
    expect(backend.find('POST', /dismiss$/)[0]?.body).toEqual({})
  })

  it('restores a dismissed suggestion with Undo, and it is proposed again', async () => {
    const { backend, dialog } = await openDialog({ haSuggestions: [owners()] })
    await userEvent.click(await screen.findByRole('button', { name: 'Not a pair: Source + vDCM-Source-01' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Dismiss suggestion' }))
    const summary = await within(dialog).findByText('Dismissed suggestions (1)')
    await userEvent.click(summary)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Undo: Source + vDCM-Source-01' }))
    await waitFor(() => {
      expect(backend.find('DELETE', /^\/ha-groups\/suggestions\/dismissed\/src$/)).toHaveLength(1)
    })
    expect(backend.find('DELETE', /dismissed\/src$/)[0]?.csrf).toBe('csrf-1')
    expect(await within(dialog).findByRole('button', { name: 'Confirm Source + vDCM-Source-01' })).toBeInTheDocument()
    await waitFor(() => {
      expect(within(dialog).queryByText(/Dismissed suggestions/)).not.toBeInTheDocument()
    })
  })

  it('dismisses a suggestion from the declared list too', async () => {
    const { backend, dialog } = await openDialog({
      haSuggestions: [
        suggestion({
          id: 'd1',
          reasons: ['declared_roles', 'shared_outputs'],
          members: [
            { vdcmId: 'e', name: 'SW 01', role: 'main' },
            { vdcmId: 'f', name: 'SW 02', role: 'backup' },
          ],
        }),
      ],
    })
    const section = await screen.findByRole('region', { name: 'Declared, not confirmed' })
    expect(within(dialog).queryByText('Detected, not confirmed')).not.toBeInTheDocument()
    await userEvent.click(within(section).getByRole('button', { name: 'Not a pair: SW 01 + SW 02' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Dismiss suggestion' }))
    await waitFor(() => {
      expect(backend.find('POST', /^\/ha-groups\/suggestions\/d1\/dismiss$/)).toHaveLength(1)
    })
    await waitFor(() => {
      expect(screen.queryByRole('region', { name: 'Declared, not confirmed' })).not.toBeInTheDocument()
    })
  })

  it('shows the reason when the dismissal is refused, and keeps the dialog open', async () => {
    const { dialog } = await openDialog({ haSuggestions: [owners()] })
    await userEvent.click(await screen.findByRole('button', { name: 'Not a pair: Source + vDCM-Source-01' }))
    const confirm = await screen.findByRole('alertdialog')
    await userEvent.click(within(confirm).getByLabelText('Note (optional)'))
    await userEvent.paste('x'.repeat(501))
    await userEvent.click(within(confirm).getByRole('button', { name: 'Dismiss suggestion' }))
    expect(await screen.findByText(/at most 500 characters/)).toBeInTheDocument()
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
    expect(within(dialog).queryByText(/Dismissed suggestions/)).not.toBeInTheDocument()
  })

  it('gives an operator neither the buttons nor the dismissed list, and does not ask for it', async () => {
    const { backend, dialog } = await openDialog({ role: 'operator', haSuggestions: [owners()] })
    await within(dialog).findByRole('list', { name: 'HA groups' })
    expect(within(dialog).queryByRole('button', { name: /Not a pair/ })).not.toBeInTheDocument()
    expect(within(dialog).queryByText(/Dismissed suggestions/)).not.toBeInTheDocument()
    expect(backend.find('GET', /suggestions/)).toHaveLength(0)
  })

  it('opens the dismissed list with the keyboard, and its Undo buttons and the confirm dialog have names', async () => {
    const { dialog } = await openDialog({ haSuggestions: [owners()] })
    await userEvent.click(await screen.findByRole('button', { name: 'Not a pair: Source + vDCM-Source-01' }))
    const confirm = await screen.findByRole('alertdialog', { name: 'Not a pair: Source + vDCM-Source-01?' })
    expect(confirm).toHaveAccessibleDescription(/stops proposing these devices/)
    await userEvent.click(within(confirm).getByRole('button', { name: 'Dismiss suggestion' }))
    const summary = await within(dialog).findByText('Dismissed suggestions (1)')
    // A native <details>: the summary is in the tab order and the browser toggles it with Enter or Space.
    summary.focus()
    expect(summary).toHaveFocus()
    await userEvent.click(summary)
    expect(summary.closest('details')).toHaveAttribute('open')
    expect(within(dialog).getByRole('list', { name: 'Dismissed suggestions' })).toBeInTheDocument()
    const undo = within(dialog).getByRole('button', { name: 'Undo: Source + vDCM-Source-01' })
    undo.focus()
    expect(undo).toHaveFocus()
  })
})
