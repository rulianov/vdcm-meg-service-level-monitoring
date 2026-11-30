import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { EnableRequest } from '@/api/readiness'
import type { Role } from '@/domain/roles'
import type { FakeReadinessOptions } from '@/test/fakeReadinessApi'
import { labThumbnails } from '@/test/fakeThumbnailApi'
import { createFakeBackend, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { goldenPath } from '@/test/pathFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import '@/test/xyflow'

afterEach(() => {
  vi.unstubAllGlobals()
})

const alpha = () => vdcmFixture({ id: 'a', name: 'Alpha', mgmtHost: '10.0.0.1', credentials: { read: { username: 'guest', passwordSet: true }, privileged: { username: 'admin', passwordSet: true } } })
const bravo = () => vdcmFixture({ id: 'b', name: 'Bravo', mgmtHost: '10.0.0.2' })

const ALL_OFF: FakeReadinessOptions = { states: { a: { alarms: 'needs_enable', thumbnails: 'needs_enable', metrics: 'needs_enable' } } }

async function openDetail(readiness: FakeReadinessOptions, role: Role = 'engineer', extra: FakeOptions = {}) {
  const backend = createFakeBackend({ vdcms: [alpha(), bravo()], role, readiness, ...extra })
  renderApp('/vdcms/a', backend)
  const panel = await screen.findByRole('region', { name: 'Monitoring readiness' }, { timeout: 5000 })
  return { backend, panel }
}

const lastBody = (backend: ReturnType<typeof createFakeBackend>): EnableRequest & { vdcmIds?: string[] } => {
  const posts = backend.find('POST', /readiness\/enable$/)
  return posts[posts.length - 1]?.body as EnableRequest
}

describe('Monitoring readiness panel', () => {
  it('lists the three items with state, reason and what was read when', async () => {
    const { panel } = await openDetail({ states: { a: { alarms: 'needs_enable', thumbnails: 'needs_enable', metrics: 'ok' } } })
    const rows = await within(panel).findAllByRole('listitem')
    expect(rows).toHaveLength(3)
    expect(within(rows[0] as HTMLElement).getByText('Alarms')).toBeInTheDocument()
    expect(within(rows[0] as HTMLElement).getByText('Off')).toBeInTheDocument()
    expect(within(rows[0] as HTMLElement).getByText(/5 of 10 required alarms are off/)).toBeInTheDocument()
    expect(within(rows[1] as HTMLElement).getByText(/thumbnail service is switched off/)).toBeInTheDocument()
    expect(within(rows[2] as HTMLElement).getByText('Metrics exposure')).toBeInTheDocument()
    expect(within(rows[2] as HTMLElement).getByText('On')).toBeInTheDocument()
    // The overall state is next to the title, in words.
    expect(within(panel).getAllByText('Off').length).toBeGreaterThanOrEqual(3)
    expect(panel.querySelectorAll('time')).toHaveLength(3) // "Read 1 h ago" for each item
  })

  it('shows only the state to a viewer: no reasons, no buttons', async () => {
    const { backend, panel } = await openDetail(ALL_OFF, 'viewer')
    await within(panel).findAllByRole('listitem')
    expect(within(panel).getAllByText('Off')).toHaveLength(4) // three items and the overall chip
    expect(within(panel).queryByText(/5 of 10 required alarms/)).not.toBeInTheDocument()
    expect(within(panel).queryByRole('button')).not.toBeInTheDocument()
    expect(backend.writes()).toHaveLength(0)
  })

  it('says it is loading, and shows an error with a retry', async () => {
    const backend = createFakeBackend({ vdcms: [alpha()], readiness: { failReadWith: 500 } })
    renderApp('/vdcms/a', backend)
    const panel = await screen.findByRole('region', { name: 'Monitoring readiness' }, { timeout: 5000 })
    expect(await within(panel).findByText('Could not load the monitoring readiness')).toBeInTheDocument()
    await userEvent.click(within(panel).getByRole('button', { name: 'Retry' }))
    await waitFor(() => { expect(backend.find('GET', /\/vdcms\/a\/readiness$/).length).toBeGreaterThan(1) })
  })

  it('checks the device now and shows the live result; a failed check is an alert', async () => {
    const { backend, panel } = await openDetail({ states: { a: { alarms: 'unknown', thumbnails: 'unknown', metrics: 'unknown' } } })
    expect(await within(panel).findAllByText('Unknown')).not.toHaveLength(0)
    expect(within(panel).getByText(/alarms setting has not been read yet/)).toBeInTheDocument()
    await userEvent.click(within(panel).getByRole('button', { name: 'Check now' }))
    await waitFor(() => { expect(backend.find('POST', /\/vdcms\/a\/readiness\/check$/)).toHaveLength(1) })
    expect(backend.writes().every((w) => w.path.endsWith('/check'))).toBe(true)
  })

  it('reports a check that cannot reach the device', async () => {
    const { panel } = await openDetail({ failCheckWith: 502 })
    await userEvent.click(await within(panel).findByRole('button', { name: 'Check now' }))
    expect(await within(panel).findByRole('alert')).toHaveTextContent('The device could not be read: the device cannot be reached')
  })

  it('switches thumbnails on after a confirmation that names the setting, the device and asks for a reason', async () => {
    const { backend, panel } = await openDetail(ALL_OFF)
    await userEvent.click(await within(panel).findByRole('button', { name: 'Enable thumbnails…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Enable monitoring settings on Alpha' })
    // Exactly one setting is ticked; the text says which setting changes.
    expect(within(dialog).getByRole('checkbox', { name: 'Thumbnails' })).toBeChecked()
    expect(within(dialog).getByRole('checkbox', { name: 'Metrics exposure' })).not.toBeChecked()
    expect(within(dialog).getByText(/Node configuration, Thumbnail: set enable to true/)).toBeInTheDocument()
    expect(within(dialog).getByText('Alpha')).toBeInTheDocument()

    const enable = within(dialog).getByRole('button', { name: 'Enable now' })
    const check = within(dialog).getByRole('button', { name: 'Check only' })
    expect(enable).toBeDisabled()
    expect(check).toBeDisabled()
    await userEvent.type(within(dialog).getByRole('textbox', { name: /Reason/ }), 'MUX shows no pictures')
    expect(enable).toBeEnabled()

    // Check only: a dry run, no confirm, nothing changes.
    await userEvent.click(check)
    expect(await within(dialog).findByText('Would switch on')).toBeInTheDocument()
    expect(within(dialog).getByText('Check only: nothing was written to the device')).toBeInTheDocument()
    expect(lastBody(backend)).toEqual({ items: ['thumbnails'], confirm: false, reason: 'MUX shows no pictures', dryRun: true })
    expect(backend.readiness.stateOf('a').thumbnails).toBe('needs_enable')

    await userEvent.click(within(dialog).getByRole('button', { name: 'Enable now' }))
    expect(await within(dialog).findByText('Switched on')).toBeInTheDocument()
    expect(within(dialog).getByText(/switched on and confirmed by reading it back/)).toBeInTheDocument()
    expect(lastBody(backend)).toEqual({ items: ['thumbnails'], confirm: true, reason: 'MUX shows no pictures', dryRun: false })
    expect(backend.readiness.stateOf('a').thumbnails).toBe('ok')
    expect(backend.find('POST', /\/vdcms\/a\/readiness\/enable$/).every((r) => r.csrf === 'csrf-1')).toBe(true)

    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    // The panel shows the new state without a reload.
    await waitFor(() => {
      expect(within(panel).queryByRole('button', { name: 'Enable thumbnails…' })).not.toBeInTheDocument()
    })
  })

  it('offers an engineer everything but alarms, and an administrator everything', async () => {
    const { panel } = await openDetail(ALL_OFF, 'engineer')
    await within(panel).findAllByRole('listitem')
    expect(within(panel).queryByRole('button', { name: 'Enable alarms…' })).not.toBeInTheDocument()
    expect(within(panel).getByText('Switching alarms on needs an administrator.')).toBeInTheDocument()
    await userEvent.click(within(panel).getByRole('button', { name: 'Enable all that are off…' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByRole('checkbox', { name: 'Thumbnails' })).toBeChecked()
    expect(within(dialog).getByRole('checkbox', { name: 'Metrics exposure' })).toBeChecked()
    const alarms = within(dialog).getByRole('checkbox', { name: 'Alarms' })
    expect(alarms).not.toBeChecked()
    expect(alarms).toBeDisabled()
    expect(alarms).toHaveAccessibleDescription(/Needs an administrator/)
  })

  it('lets an administrator switch all three on and shows each item with its result', async () => {
    const { backend, panel } = await openDetail(ALL_OFF, 'admin')
    await userEvent.click(await within(panel).findByRole('button', { name: 'Enable all that are off…' }))
    const dialog = await screen.findByRole('dialog')
    for (const name of ['Alarms', 'Thumbnails', 'Metrics exposure']) expect(within(dialog).getByRole('checkbox', { name })).toBeChecked()
    expect(within(dialog).getByText(/ApiMetricsMode from Disabled to DataPreloadAndParse/)).toBeInTheDocument()
    await userEvent.type(within(dialog).getByRole('textbox', { name: /Reason/ }), '  fleet fix  ')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Enable now' }))
    const result = await within(dialog).findByRole('region', { name: 'Result' })
    await waitFor(() => { expect(within(result).getAllByText('Switched on')).toHaveLength(3) })
    expect(lastBody(backend)).toEqual({ items: ['alarms', 'thumbnails', 'metrics'], confirm: true, reason: 'fleet fix', dryRun: false })
    // The alarms item lists the alarms behind it.
    await userEvent.click(within(result).getByText('1 alarm settings'))
    expect(within(result).getByText(/TS Loss/)).toBeInTheDocument()
  })

  it('shows a write that could not be confirmed or failed in words, not only in colour', async () => {
    const { panel } = await openDetail({ ...ALL_OFF, statuses: { 'a/thumbnails': 'unverified', 'a/metrics': 'failed' } }, 'engineer')
    await userEvent.click(await within(panel).findByRole('button', { name: 'Enable all that are off…' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.type(within(dialog).getByRole('textbox', { name: /Reason/ }), 'try it')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Enable now' }))
    const result = await within(dialog).findByRole('region', { name: 'Result' })
    expect(await within(result).findByText('Unverified')).toBeInTheDocument()
    expect(within(result).getByText('Failed')).toBeInTheDocument()
    expect(within(result).getByText('Finished with a problem')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Done' })).toBeInTheDocument()
  })

  it('explains a refusal and keeps the dialog open for another try', async () => {
    const { panel } = await openDetail({ ...ALL_OFF, failRunWith: 409 })
    await userEvent.click(await within(panel).findByRole('button', { name: 'Enable all that are off…' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.type(within(dialog).getByRole('textbox', { name: /Reason/ }), 'try it')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Enable now' }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('Nothing was changed: another switch-on or audit of this device is running.')
    expect(within(dialog).getByRole('button', { name: 'Enable now' })).toBeEnabled()
  })

  it('closes with Escape when nothing is running', async () => {
    const { panel } = await openDetail(ALL_OFF)
    await userEvent.click(await within(panel).findByRole('button', { name: 'Enable thumbnails…' }))
    await screen.findByRole('dialog')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('says why switching on is not possible and disables the buttons', async () => {
    const { panel } = await openDetail({ ...ALL_OFF, cannotEnable: { a: 'no_privileged_credential' } })
    expect(await within(panel).findByText(/No privileged \(Rest user\) credential is stored/)).toBeInTheDocument()
    expect(within(panel).getByRole('button', { name: 'Enable all that are off…' })).toBeDisabled()
    expect(within(panel).queryByRole('button', { name: 'Enable thumbnails…' })).not.toBeInTheDocument()
    expect(within(panel).getByRole('button', { name: 'Check now' })).toBeEnabled()
  })
})

describe('Enable thumbnails from the Thumbnails tab', () => {
  async function openTab(role: Role) {
    const fleet = labFleet()
    const backend = createFakeBackend({
      ...fleet,
      vdcms: [...(fleet.vdcms ?? []), vdcmFixture({ id: 'v3', name: 'Gateway C', mgmtHost: '10.0.0.3' })],
      role,
      path: { paths: { s1: goldenPath('pair', 's1') } },
      thumbnails: { positions: { s1: labThumbnails() } },
      readiness: { states: { v3: { thumbnails: 'needs_enable' } } },
    })
    renderApp('/services/s1?tab=thumbnails', backend)
    const panel = await screen.findByRole('region', { name: 'Thumbnails' }, { timeout: 5000 })
    return { backend, panel }
  }

  it('offers an engineer a button on the tile of a device with thumbnails off, opens the dialog and refreshes the tab', async () => {
    const { backend, panel } = await openTab('engineer')
    const tile = await within(panel).findByRole('article', { name: 'IN 235.1.1.1:7000' })
    // The other tiles have no such button.
    expect(within(panel).getAllByRole('button', { name: /Enable thumbnails on/ })).toHaveLength(1)
    const listBefore = backend.find('GET', /\/services\/s1\/thumbnails$/).length
    await userEvent.click(within(tile).getByRole('button', { name: 'Enable thumbnails on Gateway C…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Enable monitoring settings on Gateway C' })
    expect(within(dialog).getByRole('checkbox', { name: 'Thumbnails' })).toBeChecked()
    expect(within(dialog).getByRole('checkbox', { name: 'Metrics exposure' })).not.toBeChecked()
    await userEvent.type(within(dialog).getByRole('textbox', { name: /Reason/ }), 'no pictures on Gateway C')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Enable now' }))
    expect(await within(dialog).findByText('Switched on')).toBeInTheDocument()
    expect(backend.find('POST', /\/vdcms\/v3\/readiness\/enable$/)).toHaveLength(1)
    expect(lastBody(backend)).toMatchObject({ items: ['thumbnails'], confirm: true })
    // The listing is read again so the tile can show its picture.
    await waitFor(() => { expect(backend.find('GET', /\/services\/s1\/thumbnails$/).length).toBeGreaterThan(listBefore) })
  })

  it('does not offer the button to an operator', async () => {
    const { panel } = await openTab('operator')
    await within(panel).findByRole('article', { name: 'IN 235.1.1.1:7000' })
    expect(within(panel).queryByRole('button', { name: /Enable thumbnails on/ })).not.toBeInTheDocument()
  })
})

describe('Enable monitoring settings on the device list', () => {
  const mount = (role: Role, readiness: FakeReadinessOptions = {}) => {
    const backend = createFakeBackend({
      vdcms: [alpha(), bravo(), vdcmFixture({ id: 'c', name: 'Charlie', mgmtHost: '10.0.0.3', enabled: false })],
      role,
      readiness,
    })
    renderApp('/devices', backend)
    return backend
  }

  it('switches the settings on for the devices shown, skips disabled ones and reports each device', async () => {
    const backend = mount('engineer', {
      states: { a: { thumbnails: 'needs_enable', metrics: 'needs_enable' } },
      cannotEnable: { b: 'no_privileged_credential' },
    })
    // The Excel buttons are still there.
    expect(await screen.findByRole('button', { name: 'Export Excel' })).toBeInTheDocument()
    await userEvent.click(await screen.findByRole('button', { name: 'Enable monitoring settings…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Enable monitoring settings on 2 devices' })
    expect(within(dialog).getByText('Alpha')).toBeInTheDocument()
    expect(within(dialog).getByText('Bravo')).toBeInTheDocument()
    expect(within(dialog).queryByText('Charlie')).not.toBeInTheDocument()
    await userEvent.type(within(dialog).getByRole('textbox', { name: /Reason/ }), 'fleet fix')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Enable now' }))
    const result = await within(dialog).findByRole('region', { name: 'Result' })
    expect(await within(result).findByText('2 devices: 1 switched on, 0 already on, 1 not attempted')).toBeInTheDocument()
    expect(within(result).getByText(/No privileged \(Rest user\) credential is stored for the device\./)).toBeInTheDocument()
    expect(lastBody(backend)).toEqual({ items: ['thumbnails', 'metrics'], confirm: true, reason: 'fleet fix', dryRun: false, vdcmIds: ['a', 'b'] })
  })

  it('is not offered to an operator', async () => {
    mount('operator')
    await screen.findByRole('button', { name: 'Export Excel' })
    expect(screen.queryByRole('button', { name: 'Enable monitoring settings…' })).not.toBeInTheDocument()
  })
})
