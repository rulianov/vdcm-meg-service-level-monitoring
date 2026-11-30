import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { FP_A, createFakeBackend, okTestResult, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { haGroupFixture } from '@/test/fakeHaGroupsApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const alpha = () =>
  vdcmFixture({
    id: 'a',
    name: 'Alpha',
    deviceName: 'xcoder-01',
    mgmtHost: '10.0.0.1',
    swVersion: '26.1.1-80',
    health: 'WARNING',
    reachability: { rest: 'up', serviceMetrics: 'down', hostMetrics: 'up', since: '2026-11-05T20:00:00.000Z' },
    credentials: { read: { username: 'guest', passwordSet: true }, privileged: { username: 'admin-ro', passwordSet: true } },
    ha: { groupId: 'g1', role: 'main' },
    tags: ['site-a'],
    lastDiscoveryAt: '2026-11-05T20:30:00.000Z',
    nodeActiveState: 'active',
  })

const mount = (options: FakeOptions = {}, path = '/devices/a') => {
  const backend = createFakeBackend({ vdcms: [alpha()], ...options })
  return { backend, ...renderApp(path, backend) }
}

const heading = () => screen.findByRole('heading', { level: 1, name: 'Alpha' })

describe('Device detail', () => {
  it('shows the header and the definition without any secret', async () => {
    const { backend } = mount()
    backend.secrets.set('a', { read: 'topsecret-read', priv: 'topsecret-priv' })
    await heading()
    expect(screen.getByText('WARNING')).toBeInTheDocument()
    expect(screen.getByText('xcoder-01')).toBeInTheDocument()
    expect(screen.getByText('10.0.0.1:8443', { selector: 'p span' })).toBeInTheDocument()
    expect(screen.getByText('Version 26.1.1-80')).toBeInTheDocument()
    const header = screen.getByRole('heading', { level: 1 }).closest('header') as HTMLElement
    expect(header.querySelector('[data-channel="serviceMetrics"]')).toHaveTextContent('Svc down')
    expect(header.querySelector('[data-channel="rest"]')).toHaveTextContent('REST up')

    const tls = screen.getByRole('region', { name: 'TLS' })
    expect(tls).toHaveTextContent('Trust this certificate (pin fingerprint)')
    expect(within(tls).getByText(FP_A.match(/.{2}/g)?.join(':') ?? '')).toBeInTheDocument()
    const credentials = screen.getByRole('region', { name: 'Credentials' })
    expect(credentials).toHaveTextContent('Read user')
    expect(credentials).toHaveTextContent('guest')
    expect(credentials).toHaveTextContent('admin-ro')
    expect(within(credentials).getAllByText('Password set')).toHaveLength(2)
    expect(screen.getByRole('region', { name: 'High availability' })).toHaveTextContent('Main')
    expect(screen.getByRole('region', { name: 'High availability' })).toHaveTextContent('g1')
    expect(document.body.innerHTML).not.toContain('topsecret')
  })

  it('names the HA group of the device and badges a pair that runs Active / Active', async () => {
    mount({ haGroups: [haGroupFixture({ id: 'g1', name: 'DGW pair', mode: 'active_active' })] })
    await heading()
    const ha = screen.getByRole('region', { name: 'High availability' })
    await waitFor(() => { expect(ha).toHaveTextContent('DGW pair') })
    expect(within(ha).getByTitle('Both devices carry the service all the time')).toHaveTextContent('Active / Active')
    expect(ha).not.toHaveTextContent('g1')
  })

  it('does not badge a pair that runs Active / Standby', async () => {
    mount({ haGroups: [haGroupFixture({ id: 'g1', name: 'DGW pair' })] })
    await heading()
    const ha = screen.getByRole('region', { name: 'High availability' })
    await waitFor(() => { expect(ha).toHaveTextContent('DGW pair') })
    expect(within(ha).queryByTitle('Both devices carry the service all the time')).not.toBeInTheDocument()
  })

  it('has the tabs of the design, each with its own panel', async () => {
    const { router } = mount()
    await heading()
    const tabs = screen.getAllByRole('tab').map((t) => t.textContent)
    expect(tabs).toEqual(['Overview', 'Health', 'Services', 'Alarms', 'Metrics', 'Interfaces', 'Processes', 'Licences', 'Upgrade'])
    await userEvent.click(screen.getByRole('tab', { name: 'Interfaces' }))
    const panel = await screen.findByRole('tabpanel', { name: 'Interfaces' })
    // The fake monitor has not scraped this device: the tab says so instead of showing made-up figures.
    expect(await within(panel).findByText('No interface data yet')).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ tab: 'interfaces' })
    await userEvent.click(screen.getByRole('tab', { name: 'Overview' }))
    expect(await screen.findByRole('region', { name: 'TLS' })).toBeInTheDocument()
    expect(router.state.location.search).toEqual({})
  })

  it('opens on the tab named in the URL', async () => {
    mount({}, '/devices/a?tab=licences')
    expect(await screen.findByRole('tab', { name: 'Licences', selected: true })).toBeInTheDocument()
  })

  it('says when the device does not exist', async () => {
    mount({}, '/devices/nope')
    expect(await screen.findByRole('heading', { name: 'This device does not exist' })).toBeInTheDocument()
    // the rail item and the page's own back link
    for (const link of screen.getAllByRole('link', { name: 'Devices' })) expect(link).toHaveAttribute('href', '/devices')
  })

  it.each(['viewer', 'operator'] as const)('gives a %s no way to change anything', async (role) => {
    mount({ role })
    await heading()
    for (const name of ['Test connection', 'Rediscover', 'Edit', 'Delete']) {
      expect(screen.queryByRole('button', { name })).not.toBeInTheDocument()
    }
    expect(screen.getByRole('region', { name: 'Credentials' })).toBeInTheDocument()
  })

  describe('Test connection', () => {
    it('tests the stored definition with the CSRF token and lists the steps', async () => {
      const { backend } = mount()
      await heading()
      await userEvent.click(screen.getByRole('button', { name: 'Test connection' }))
      const steps = await screen.findByRole('list', { name: 'Connection test steps' })
      expect(within(steps).getByText('Device information')).toBeInTheDocument()
      expect(backend.writes()).toHaveLength(1)
      expect(backend.writes()[0]).toMatchObject({ method: 'POST', path: '/vdcms/a/test', csrf: 'csrf-1' })
    })

    it('shows a failing step', async () => {
      mount({
        testResult: okTestResult({ ok: false, steps: [{ name: 'tls', ok: false, detail: 'certificate does not match the pinned fingerprint', durationMs: 9 }] }),
      })
      await heading()
      await userEvent.click(screen.getByRole('button', { name: 'Test connection' }))
      expect(await screen.findByText('Connection test failed.')).toBeInTheDocument()
      expect(screen.getByText('certificate does not match the pinned fingerprint')).toBeInTheDocument()
    })
  })

  describe('Rediscover', () => {
    it('queues discovery (202) and waits until a newer discovery time appears', async () => {
      const { backend } = mount()
      await heading()
      await userEvent.click(screen.getByRole('button', { name: 'Rediscover' }))
      expect(await screen.findByText('Discovery queued. Waiting for the device to report.')).toBeInTheDocument()
      expect(backend.writes()[0]).toMatchObject({ method: 'POST', path: '/vdcms/a/discover', csrf: 'csrf-1' })
      expect(screen.getByRole('button', { name: 'Rediscover' })).toBeDisabled()

      const stored = backend.vdcms[0]
      if (stored) stored.lastDiscoveryAt = '2026-11-05T21:00:00.000Z' // the collector finished
      // While waiting, the page asks every 2 s instead of every 15 s.
      expect(await screen.findByText(/Discovery completed at/, {}, { timeout: 6000 })).toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Rediscover' })).toBeEnabled()
    }, 10_000)

    it('explains a 503 clearly and offers the action again', async () => {
      mount({ discoverStatus: 503 })
      await heading()
      await userEvent.click(screen.getByRole('button', { name: 'Rediscover' }))
      const alert = await screen.findByRole('alert')
      expect(alert).toHaveTextContent('Discovery cannot be started right now')
      expect(alert).toHaveTextContent('not running on the monitor')
      expect(screen.queryByText(/Discovery queued/)).not.toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Rediscover' })).toBeEnabled()
    })
  })

  describe('Delete', () => {
    it('states what happens and does nothing on Cancel', async () => {
      const { backend } = mount()
      await heading()
      await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
      const dialog = await screen.findByRole('alertdialog', { name: 'Delete Alpha?' })
      expect(dialog).toHaveTextContent('Services found on it are retired')
      expect(dialog).toHaveTextContent('history, incidents and alarms are kept')
      expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus()
      await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
      await waitFor(() => { expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument() })
      expect(backend.writes()).toHaveLength(0)
    })

    it('deletes after confirmation, returns to the list and confirms', async () => {
      const { backend, router } = mount()
      await heading()
      await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
      await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete device' }))
      await waitFor(() => { expect(router.state.location.pathname).toBe('/devices') })
      expect(backend.writes()[0]).toMatchObject({ method: 'DELETE', path: '/vdcms/a', csrf: 'csrf-1' })
      expect(await screen.findByText('Deleted device Alpha.')).toBeInTheDocument()
      expect(await screen.findByRole('heading', { name: 'No devices registered yet' })).toBeInTheDocument()
    })
  })
})

describe('Edit device', () => {
  async function openEdit() {
    const user = userEvent.setup()
    const ctx = mount()
    await heading()
    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const dialog = await screen.findByRole('dialog', { name: 'Edit Alpha' })
    return { user, dialog, ...ctx }
  }
  const field = (dialog: HTMLElement, label: string) => within(dialog).getByLabelText(label)
  const save = (dialog: HTMLElement) => within(dialog).getByRole('button', { name: 'Save' })

  it('loads the stored definition but never a password', async () => {
    const { backend, dialog } = await openEdit()
    backend.secrets.set('a', { read: 'topsecret-read' })
    expect(field(dialog, 'Display name')).toHaveValue('Alpha')
    expect(field(dialog, 'Management IP or host name')).toHaveValue('10.0.0.1')
    expect(field(dialog, 'Read user name')).toHaveValue('guest')
    expect(field(dialog, 'Read password')).toHaveValue('')
    expect(field(dialog, 'Read password')).toHaveAccessibleDescription('Password set — leave blank to keep.')
    expect(field(dialog, 'Privileged user name')).toHaveValue('admin-ro')
    expect(field(dialog, 'Privileged password')).toHaveValue('')
    expect(field(dialog, 'Privileged password')).toHaveAccessibleDescription('Password set — leave blank to keep.')
    expect(field(dialog, 'Certificate fingerprint (SHA-256)')).toHaveValue(FP_A)
    expect(field(dialog, 'Tags')).toHaveValue('site-a')
    expect(document.body.innerHTML).not.toContain('topsecret')
    for (const input of dialog.querySelectorAll<HTMLInputElement>('input[type="password"]')) {
      expect(input.value).toBe('')
      expect(input.getAttribute('value') ?? '').toBe('')
    }
  })

  it('cannot be saved while nothing changed', async () => {
    const { dialog, backend } = await openEdit()
    expect(save(dialog)).toBeDisabled()
    expect(save(dialog)).toHaveAccessibleDescription('There are no changes to save.')
    expect(backend.writes()).toHaveLength(0)
  })

  it('sends only the changed field: no credentials when the password was left blank', async () => {
    const { user, dialog, backend } = await openEdit()
    await user.clear(field(dialog, 'Tags'))
    await user.type(field(dialog, 'Tags'), 'site-a, prod')
    await user.click(save(dialog))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(backend.writes()).toHaveLength(1)
    expect(backend.writes()[0]).toMatchObject({ method: 'PATCH', path: '/vdcms/a', csrf: 'csrf-1' })
    expect(backend.writes()[0]?.body).toEqual({ tags: ['site-a', 'prod'] })
    expect(await screen.findByText('Saved changes to Alpha.')).toBeInTheDocument()
    // The page shows the saved value at once.
    expect(await screen.findByText('site-a, prod')).toBeInTheDocument()
  })

  it('sends a password only when the user typed one, and never shows it again', async () => {
    const { user, dialog, backend } = await openEdit()
    await user.type(field(dialog, 'Read password'), 'brand-new-pw')
    await user.click(save(dialog))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(backend.writes()[0]?.body).toEqual({ credentials: { read: { password: 'brand-new-pw' } } })
    expect(backend.secrets.get('a')?.read).toBe('brand-new-pw')
    expect(document.body.innerHTML).not.toContain('brand-new-pw')
  })

  it('treats a typed-then-cleared password as no change', async () => {
    const { user, dialog } = await openEdit()
    await user.type(field(dialog, 'Read password'), 'x')
    expect(save(dialog)).toBeEnabled()
    await user.clear(field(dialog, 'Read password'))
    expect(save(dialog)).toBeDisabled()
  })

  it('removes the privileged credential on request', async () => {
    const { user, dialog, backend } = await openEdit()
    await user.click(within(dialog).getByRole('button', { name: 'Remove privileged credential' }))
    expect(within(dialog).getByText('The privileged credential will be removed when you save.')).toBeInTheDocument()
    await user.click(save(dialog))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(backend.writes()[0]?.body).toEqual({ removePrivileged: true })
    expect(await screen.findByText('None', { selector: 'dd' })).toBeInTheDocument()
  })

  it('tests the saved definition when connection settings are untouched', async () => {
    const { user, dialog, backend } = await openEdit()
    await user.click(within(dialog).getByRole('button', { name: 'Test connection' }))
    expect(await within(dialog).findByText('Result for the saved definition.')).toBeInTheDocument()
    expect(backend.writes()[0]).toMatchObject({ method: 'POST', path: '/vdcms/a/test', csrf: 'csrf-1' })
  })

  it('needs the password to test changed connection settings, then tests what is in the form', async () => {
    const { user, dialog, backend } = await openEdit()
    await user.type(field(dialog, 'Management IP or host name'), '5')
    const test = within(dialog).getByRole('button', { name: 'Test connection' })
    expect(test).toBeDisabled()
    expect(test).toHaveAccessibleDescription('Enter the read password to test the changed settings.')
    await user.type(field(dialog, 'Read password'), 'pw-for-test')
    expect(test).toBeEnabled()
    await user.click(test)
    await within(dialog).findByRole('list', { name: 'Connection test steps' })
    expect(backend.writes()[0]).toMatchObject({ path: '/vdcms/test' })
    expect(backend.writes()[0]?.body).toMatchObject({ mgmtHost: '10.0.0.15', credentials: { read: { username: 'guest', password: 'pw-for-test' } } })
  })

  it('switches TLS mode (the passwords are asked for again), and blocks pinned mode without any fingerprint', async () => {
    const { user, dialog, backend } = await openEdit()
    await user.click(within(dialog).getByRole('radio', { name: 'Verify against trusted authorities' }))
    // Another TLS mode points the stored credentials at a different endpoint: see VdcmRetarget.test.tsx.
    await user.type(field(dialog, 'Read password'), 'pw-read')
    await user.type(field(dialog, 'Privileged password'), 'pw-priv')
    await user.click(save(dialog))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(backend.writes()[0]?.body).toEqual({
      tls: { mode: 'verify' },
      credentials: { read: { username: 'guest', password: 'pw-read' }, privileged: { username: 'admin-ro', password: 'pw-priv' } },
    })

    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const again = await screen.findByRole('dialog', { name: 'Edit Alpha' })
    await user.click(within(again).getByRole('radio', { name: 'Trust this certificate (pin fingerprint)' }))
    // The stored fingerprint is still there (the server keeps it), so no review is needed:
    expect(field(again, 'Certificate fingerprint (SHA-256)')).toHaveValue(FP_A)
    await user.clear(field(again, 'Certificate fingerprint (SHA-256)'))
    expect(save(again)).toBeDisabled()
    expect(save(again)).toHaveAccessibleDescription(/Run “Test connection” first/)
  })
})
