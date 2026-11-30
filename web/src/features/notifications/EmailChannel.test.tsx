import { fireEvent, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { channelFixture } from '@/test/fakeNotifyApi'
import { createFakeBackend, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

const GUID = '11111111-2222-3333-4444-555555555555'

function setup(options: FakeOptions = {}) {
  const backend = createFakeBackend({ role: 'engineer', vdcms: [vdcmFixture({ id: 'v1', name: 'vdcm-lab-1' })], ...options })
  const app = renderApp('/notifications?tab=channels', backend)
  return { backend, ...app, user: userEvent.setup() }
}

const smtpChannel = (patch: Partial<ReturnType<typeof channelFixture>> = {}) =>
  channelFixture({
    id: 'c2', name: 'Duty mail', type: 'email',
    config: { host: 'smtp.example.com', port: 587, security: 'starttls', username: 'monitor', from: 'monitor@example.com', to: ['noc@example.com'] },
    secretsSet: { password: true },
    ...patch,
  })
const graphChannel = (patch: Partial<ReturnType<typeof channelFixture>> = {}) =>
  channelFixture({
    id: 'c5', name: 'M365 mail', type: 'email',
    config: { transport: 'graph', tenantId: GUID, clientId: GUID, cloud: 'global', from: 'health@example.com', to: ['noc@example.com'], layout: 'wide' },
    secretsSet: { clientSecret: true },
    ...patch,
  })

async function openNew(user: ReturnType<typeof userEvent.setup>) {
  await user.click((await screen.findAllByRole('button', { name: /New channel/ }))[0] as HTMLElement)
  const dialog = await screen.findByRole('dialog', { name: 'New channel' })
  await user.selectOptions(within(dialog).getByLabelText('Type'), 'email')
  return dialog
}

async function openEdit(user: ReturnType<typeof userEvent.setup>, name: string) {
  await user.click(await screen.findByRole('button', { name: `Edit ${name}` }))
  return screen.findByRole('dialog', { name: /Edit channel/ })
}

const SMTP_ONLY = ['SMTP server', 'Port', 'Encryption', 'User name', 'Password', 'Authentication', 'Trusted CA certificate (PEM)', 'Accept a self-signed certificate']
const GRAPH_ONLY = ['Tenant ID', 'Application (client) ID', 'Client secret', 'Cloud']
const BOTH = ['From', 'Recipients', 'Cc', 'Bcc', 'Reply-to', 'Subject prefix', 'Layout', 'Subject style', 'Time zone', 'Mark critical alarms as high importance', 'Secret expires on']

describe('email channel dialog: transport', () => {
  it('shows the SMTP fields first and swaps them for the Graph fields', async () => {
    const { user } = setup({ notify: {} })
    const dialog = await openNew(user)
    const has = (label: string | RegExp) => within(dialog).queryByLabelText(label) !== null
    const transport = within(dialog).getByLabelText('Transport')
    expect(transport).toHaveValue('smtp')
    for (const l of SMTP_ONLY) expect(has(l), l).toBe(true)
    for (const l of GRAPH_ONLY) expect(has(l), l).toBe(false)
    expect(within(dialog).getByText('Advanced')).toBeInTheDocument()
    expect(within(dialog).getByLabelText('HELO name')).toBeInTheDocument()
    expect(within(dialog).getByText(/better than “skip verification”/)).toBeInTheDocument()

    await user.selectOptions(transport, 'graph')
    for (const l of SMTP_ONLY) expect(has(l), l).toBe(false)
    expect(has('HELO name')).toBe(false)
    for (const l of GRAPH_ONLY) expect(has(l), l).toBe(true)
    for (const l of BOTH) expect(has(l), l).toBe(true)
    expect(within(dialog).getByText(/login\.microsoftonline\.com and graph\.microsoft\.com/)).toBeInTheDocument()
    expect(within(dialog).getByText(/Prefer a shared mailbox/)).toBeInTheDocument()
    expect(within(dialog).getByLabelText('Client secret')).toHaveAttribute('type', 'password')
    expect(within(dialog).getByText(/Stored encrypted, never shown again/)).toBeInTheDocument()
    expect(within(dialog).getByText(/Bcc is not shown to recipients/)).toBeInTheDocument()

    await user.selectOptions(transport, 'smtp')
    expect(has('SMTP server')).toBe(true)
    expect(has('Tenant ID')).toBe(false)
  })

  it('offers the three clouds, both layouts, both subject styles and the transports by name', async () => {
    const { user } = setup({ notify: {} })
    const dialog = await openNew(user)
    const names = (label: string) => within(within(dialog).getByLabelText(label)).getAllByRole('option').map((o) => o.textContent)
    expect(names('Transport')).toEqual(['SMTP server', 'Microsoft 365 / Exchange Online (Graph)'])
    expect(names('Authentication').map((n) => n.split(' ')[0])).toEqual(['Auto', 'PLAIN', 'LOGIN'])
    expect(names('Layout').map((n) => n.split(' ')[0])).toEqual(['Wide', 'Compact'])
    expect(names('Subject style')).toEqual(['Status first (RESOLVED · name)', 'Keep alarm and resolution in one thread'])
    await user.selectOptions(within(dialog).getByLabelText('Transport'), 'graph')
    expect(names('Cloud')).toEqual(['Commercial (also GCC)', 'US Government (GCC High, DoD)', 'China (21Vianet)'])
  })

  it('suggests common time zones and says that empty is UTC', async () => {
    const { user } = setup({ notify: {} })
    const dialog = await openNew(user)
    const zone = within(dialog).getByLabelText('Time zone')
    expect(zone).toHaveAttribute('list')
    const list = document.getElementById(zone.getAttribute('list') ?? '')
    expect(list?.querySelectorAll('option').length).toBeGreaterThan(10)
    expect(list?.querySelector('option[value="Europe/Berlin"]')).not.toBeNull()
    expect(within(dialog).getByText(/Empty shows UTC/)).toBeInTheDocument()
  })

  it('tells a new channel to be saved before it can be tested, and an edited one to save first too', async () => {
    const { user } = setup({ notify: { channels: [smtpChannel()] } })
    const fresh = await openNew(user)
    expect(within(fresh).getByText(/Save the channel first to test it/)).toBeInTheDocument()
    await user.click(within(fresh).getByRole('button', { name: 'Cancel' }))
    const edit = await openEdit(user, 'Duty mail')
    expect(within(edit).getByText(/save your changes first/)).toBeInTheDocument()
  })

  it('does not touch the other channel types', async () => {
    const { user } = setup({ notify: {} })
    await user.click((await screen.findAllByRole('button', { name: /New channel/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New channel' })
    expect(within(dialog).getByLabelText('Type')).toHaveValue('slack')
    for (const l of ['Transport', 'Layout', 'Cc', 'Time zone', 'Tenant ID', 'From']) expect(within(dialog).queryByLabelText(l), l).toBeNull()
    expect(within(dialog).getByLabelText(/^Webhook URL/)).toBeInTheDocument()
  })
})

describe('email channel dialog: new channel', () => {
  it('preselects the Wide layout and sends the SMTP body with it', async () => {
    const { backend, user } = setup({ notify: {} })
    const dialog = await openNew(user)
    expect(within(dialog).getByLabelText('Layout')).toHaveValue('wide')
    expect(within(dialog).getByLabelText('Subject style')).toHaveValue('status')
    expect(within(dialog).getByLabelText('Authentication')).toHaveValue('auto')
    expect(within(dialog).getByLabelText('Mark critical alarms as high importance')).toBeChecked()
    await user.type(within(dialog).getByLabelText(/^Name/), 'Ops mail')
    await user.type(within(dialog).getByLabelText(/^SMTP server/), 'smtp.example.com')
    await user.type(within(dialog).getByLabelText(/^From/), 'monitor@example.com')
    await user.type(within(dialog).getByLabelText('Recipients'), 'noc@example.com{Enter}')
    await user.type(within(dialog).getByLabelText('Cc'), 'lead@example.com{Enter}')
    await user.type(within(dialog).getByLabelText('Bcc'), 'archive@example.com{Enter}')
    await user.type(within(dialog).getByLabelText('Reply-to'), 'duty@example.com')
    await user.selectOptions(within(dialog).getByLabelText('Subject style'), 'thread')
    await user.type(within(dialog).getByLabelText('Time zone'), 'Europe/Berlin')
    await user.click(within(dialog).getByLabelText('Mark critical alarms as high importance'))
    await user.selectOptions(within(dialog).getByLabelText('Authentication'), 'login')
    await user.type(within(dialog).getByLabelText('HELO name'), 'monitor.example.com')
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    await screen.findByText('Channel “Ops mail” saved.')
    const [post] = backend.find('POST', /^\/notification-channels$/)
    expect(post?.body).toEqual({
      name: 'Ops mail', type: 'email', enabled: true,
      config: {
        host: 'smtp.example.com', port: 587, security: 'starttls', username: '', from: 'monitor@example.com', to: ['noc@example.com'], cc: ['lead@example.com'],
        bcc: ['archive@example.com'], replyTo: 'duty@example.com', subjectPrefix: '', tlsSkipVerify: false, layout: 'wide', subjectStyle: 'thread', importance: 'normal',
        timeZone: 'Europe/Berlin', authMechanism: 'login', heloName: 'monitor.example.com',
      },
      secrets: {},
    })
  })

  it('lists Exchange Online as a channel type that selects the Graph transport', async () => {
    const { user } = setup({ notify: {} })
    const dialog = await openNew(user)
    const type = within(dialog).getByLabelText('Type')
    expect(within(type).getByRole('option', { name: 'Email (Microsoft 365 / Exchange Online)' })).toBeInTheDocument()
    expect(within(type).getByRole('option', { name: /Exchange on-premises/ })).toBeInTheDocument()
    await user.selectOptions(type, 'exchange_online')
    expect(within(dialog).getByLabelText('Transport')).toHaveValue('graph')
    expect(within(dialog).getByLabelText(/^Tenant ID/)).toBeInTheDocument()
    await user.selectOptions(type, 'email')
    expect(within(dialog).getByLabelText('Transport')).toHaveValue('smtp')
    expect(within(dialog).getByLabelText('SMTP server')).toBeInTheDocument()
  })

  it('creates a Graph channel: identifiers in the config, the client secret in the secrets', async () => {
    const { backend, user } = setup({ notify: {} })
    const dialog = await openNew(user)
    await user.selectOptions(within(dialog).getByLabelText('Transport'), 'graph')
    await user.type(within(dialog).getByLabelText(/^Name/), 'M365 mail')
    await user.type(within(dialog).getByLabelText(/^Tenant ID/), GUID)
    await user.type(within(dialog).getByLabelText(/^Application \(client\) ID/), GUID)
    await user.type(within(dialog).getByLabelText('Client secret'), 's3cr3t-value')
    await user.selectOptions(within(dialog).getByLabelText('Cloud'), 'usgov')
    await user.type(within(dialog).getByLabelText('Secret expires on'), '2027-05-01')
    await user.type(within(dialog).getByLabelText(/^From/), 'health@example.com')
    await user.type(within(dialog).getByLabelText('Recipients'), 'noc@example.com{Enter}')
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    await screen.findByText('Channel “M365 mail” saved.')
    const [post] = backend.find('POST', /^\/notification-channels$/)
    expect(post?.body).toEqual({
      name: 'M365 mail', type: 'email', enabled: true,
      config: { transport: 'graph', tenantId: GUID, clientId: GUID, cloud: 'usgov', from: 'health@example.com', to: ['noc@example.com'], subjectPrefix: '', layout: 'wide', secretExpiresAt: '2027-05-01' },
      secrets: { clientSecret: 's3cr3t-value' },
    })
    const row = within(await screen.findByRole('table', { name: 'Notification channels' })).getByRole('row', { name: /M365 mail/ })
    expect(row).toHaveTextContent('Email (Microsoft 365 / Exchange Online)')
    expect(row).toHaveTextContent('Microsoft 365 as health@example.com')
    expect(row).toHaveTextContent('client secret set')
    expect(row).not.toHaveTextContent('s3cr3t-value')
  })

  it('says what is missing before sending anything', async () => {
    const { backend, user } = setup({ notify: {} })
    const dialog = await openNew(user)
    await user.selectOptions(within(dialog).getByLabelText('Transport'), 'graph')
    await user.type(within(dialog).getByLabelText(/^Name/), 'M365 mail')
    await user.type(within(dialog).getByLabelText(/^Tenant ID/), GUID)
    await user.type(within(dialog).getByLabelText(/^Application \(client\) ID/), 'not-a-guid')
    await user.type(within(dialog).getByLabelText(/^From/), 'a/b@example.com')
    await user.type(within(dialog).getByLabelText('Time zone'), 'Mars/Olympus')
    await user.type(within(dialog).getByLabelText('Secret expires on'), '2020-01-01')
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    expect(await within(dialog).findByText(/application \(client\) ID, a GUID/)).toBeInTheDocument()
    expect(within(dialog).getByLabelText('Client secret')).toHaveAttribute('aria-invalid', 'true')
    expect(within(dialog).getByText(/must not contain \//)).toBeInTheDocument()
    expect(within(dialog).getByText(/Unknown time zone/)).toBeInTheDocument()
    expect(within(dialog).getByText('At least one recipient')).toBeInTheDocument()
    expect(backend.writes()).toHaveLength(0)
  })

  it('opens Advanced when its field has an error', async () => {
    const { user } = setup({ notify: {} })
    const dialog = await openNew(user)
    await user.type(within(dialog).getByLabelText(/^Name/), 'x')
    await user.type(within(dialog).getByLabelText(/^SMTP server/), 'smtp.example.com')
    await user.type(within(dialog).getByLabelText(/^From/), 'monitor@example.com')
    await user.type(within(dialog).getByLabelText('Recipients'), 'noc@example.com{Enter}')
    await user.type(within(dialog).getByLabelText('HELO name'), 'bad name')
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    expect(await within(dialog).findByText('A host name such as monitor.example.com')).toBeInTheDocument()
    expect(within(dialog).getByText('Advanced').closest('details')).toHaveAttribute('open')
  })
})

describe('email channel dialog: existing channels', () => {
  it('opens an existing email channel as SMTP and Compact and saves its body unchanged', async () => {
    const { backend, user } = setup({ notify: { channels: [smtpChannel()] } })
    const dialog = await openEdit(user, 'Duty mail')
    expect(within(dialog).getByLabelText('Transport')).toHaveValue('smtp')
    expect(within(dialog).getByLabelText('Layout')).toHaveValue('compact')
    expect(within(dialog).getByLabelText('Subject style')).toHaveValue('status')
    expect(within(dialog).getByLabelText('Authentication')).toHaveValue('auto')
    expect(within(dialog).getByLabelText('Time zone')).toHaveValue('')
    expect(within(dialog).getByLabelText('Mark critical alarms as high importance')).toBeChecked()
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
    await screen.findByText('Channel “Duty mail” saved.')
    const [patch] = backend.find('PATCH', /^\/notification-channels\/c2$/)
    expect(patch?.body).toEqual({
      name: 'Duty mail', type: 'email', enabled: true,
      config: { host: 'smtp.example.com', port: 587, security: 'starttls', username: 'monitor', from: 'monitor@example.com', to: ['noc@example.com'], subjectPrefix: '', tlsSkipVerify: false },
      secrets: {},
    })
  })

  it('never shows a stored password or client secret, and keeps them unless a new one is typed', async () => {
    const { backend, user } = setup({ notify: { channels: [graphChannel()] } })
    const dialog = await openEdit(user, 'M365 mail')
    expect(within(dialog).getByLabelText('Transport')).toHaveValue('graph')
    expect(within(dialog).getByLabelText('Layout')).toHaveValue('wide')
    const secret = within(dialog).getByLabelText('Client secret')
    expect(secret).toHaveValue('')
    expect(secret).toHaveAttribute('placeholder', 'Set. Leave empty to keep it')
    await user.type(within(dialog).getByLabelText('Subject prefix'), 'M365-alarm')
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
    await screen.findByText('Channel “M365 mail” saved.')
    const [patch] = backend.find('PATCH', /^\/notification-channels\/c5$/)
    expect((patch?.body as { secrets: object }).secrets).toEqual({})
    expect(patch?.body).toMatchObject({ config: { transport: 'graph', tenantId: GUID, subjectPrefix: 'M365-alarm' } })

    const again = await openEdit(user, 'M365 mail')
    await user.type(within(again).getByLabelText('Client secret'), 'new-value')
    await user.click(within(again).getByRole('button', { name: 'Save changes' }))
    await screen.findAllByText('Channel “M365 mail” saved.')
    const patches = backend.find('PATCH', /^\/notification-channels\/c5$/)
    expect((patches[1]?.body as { secrets: object }).secrets).toEqual({ clientSecret: 'new-value' })
  })

  it('refuses to move a channel that holds an SMTP password to Graph', async () => {
    const { backend, user } = setup({ notify: { channels: [smtpChannel()] } })
    const dialog = await openEdit(user, 'Duty mail')
    await user.selectOptions(within(dialog).getByLabelText('Transport'), 'graph')
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
    expect(await within(dialog).findByText(/stores an SMTP password that cannot be removed/)).toBeInTheDocument()
    expect(backend.writes()).toHaveLength(0)
  })

  it('shows what the server rejected next to the Graph field', async () => {
    const { user } = setup({ notify: {} })
    const dialog = await openNew(user)
    await user.selectOptions(within(dialog).getByLabelText('Transport'), 'graph')
    await user.type(within(dialog).getByLabelText(/^Name/), 'x')
    await user.type(within(dialog).getByLabelText(/^Tenant ID/), GUID)
    await user.type(within(dialog).getByLabelText(/^Application \(client\) ID/), GUID)
    await user.type(within(dialog).getByLabelText('Client secret'), 'v')
    await user.type(within(dialog).getByLabelText(/^From/), 'health@example.com')
    await user.type(within(dialog).getByLabelText('Recipients'), 'noc@example.com{Enter}')
    // The fake server wants a tenant: clear it after the browser-side check would pass.
    fireEvent.change(within(dialog).getByLabelText(/^Tenant ID/), { target: { value: ' ' } })
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    expect(await within(dialog).findByText('Required')).toBeInTheDocument()
  })
})

describe('channel list: test result panel', () => {
  const today = new Date()
  const inDays = (n: number) => new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), today.getUTCDate() + n)).toISOString().slice(0, 10)

  it('shows a successful test with its steps, reply and warnings', async () => {
    const { user } = setup({
      notify: {
        channels: [smtpChannel()],
        testAnswers: {
          c2: {
            deliveryId: 'dlv-1',
            detail: { reply: '250 2.6.0 Queued mail for delivery', steps: [{ name: 'connect', ok: true, ms: 12 }, { name: 'auth plain', ok: true, ms: 40, note: 'mechanism PLAIN' }, { name: 'data', ok: true, ms: 30 }], warnings: ['VDCM_MON_PUBLIC_BASE_URL is not set: the message has no link'] },
          },
        },
      },
    })
    await user.click(await screen.findByRole('button', { name: 'Send a test message to Duty mail' }))
    const panel = await screen.findByRole('region', { name: 'Test result for Duty mail' })
    expect(panel).toHaveTextContent('Test message sent to “Duty mail” (HTTP 200, 42 ms)')
    const steps = within(within(panel).getByRole('list', { name: 'Steps of the test' })).getAllByRole('listitem')
    expect(steps).toHaveLength(3)
    expect(steps[1]).toHaveTextContent('OKauth plain40 msmechanism PLAIN')
    expect(panel).toHaveTextContent('250 2.6.0 Queued mail for delivery')
    expect(within(within(panel).getByRole('list', { name: 'Warnings' })).getByText(/no link/)).toBeInTheDocument()
    expect(panel).toHaveTextContent('Delivery dlv-1')
    expect(within(panel).queryByTestId('test-hint')).toBeNull()
  })

  it('shows a failure with a cause-and-fix line above the raw text', async () => {
    const { user } = setup({
      notify: {
        channels: [graphChannel()],
        testFailures: { c5: 'graph: token request failed: AADSTS7000215: Invalid client secret provided' },
        testAnswers: { c5: { detail: { steps: [{ name: 'token', ok: false, ms: 210, note: 'HTTP 401' }] } } },
      },
    })
    await user.click(await screen.findByRole('button', { name: 'Send a test message to M365 mail' }))
    const panel = await screen.findByRole('region', { name: 'Test result for M365 mail' })
    expect(within(panel).getByRole('alert')).toHaveTextContent('failed')
    const hint = within(panel).getByTestId('test-hint')
    expect(hint).toHaveTextContent('Create a new one and paste its Value (not the Secret ID).')
    const raw = within(panel).getByText(/AADSTS7000215: Invalid client secret provided/)
    // Hint first, raw text after it.
    expect(hint.compareDocumentPosition(raw) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(within(panel).getByRole('listitem')).toHaveTextContent('Failedtoken210 msHTTP 401')
  })

  it('shows a plain failure when it is not one we know, and survives a detail of an unexpected shape', async () => {
    const { user } = setup({
      notify: {
        channels: [smtpChannel(), graphChannel({ id: 'c6', name: 'Odd mail' })],
        testFailures: { c2: 'connection refused', c6: 'weird' },
        testAnswers: { c2: { detail: 'not an object' }, c6: { detail: { reply: 5, steps: { a: 1 }, warnings: 'x' } } },
      },
    })
    await user.click(await screen.findByRole('button', { name: 'Send a test message to Duty mail' }))
    const first = await screen.findByRole('region', { name: 'Test result for Duty mail' })
    expect(first).toHaveTextContent('connection refused')
    expect(within(first).queryByTestId('test-hint')).toBeNull()
    expect(within(first).queryByRole('list')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Send a test message to Odd mail' }))
    const odd = await screen.findByRole('region', { name: 'Test result for Odd mail' })
    expect(odd).toHaveTextContent('weird')
    expect(within(odd).queryByRole('list')).toBeNull()
  })

  it('copies the result to the clipboard', async () => {
    const { user } = setup({ notify: { channels: [smtpChannel()], testFailures: { c2: '550 5.7.1 Unable to relay' } } })
    await user.click(await screen.findByRole('button', { name: 'Send a test message to Duty mail' }))
    const panel = await screen.findByRole('region', { name: 'Test result for Duty mail' })
    await user.click(within(panel).getByRole('button', { name: 'Copy the test result of Duty mail' }))
    const copied = await navigator.clipboard.readText()
    expect(copied).toContain('Channel: Duty mail')
    expect(copied).toContain('Likely cause: The server does not relay for this sender.')
    expect(copied).toContain('Error: 550 5.7.1 Unable to relay')
    expect(await within(panel).findByText('Copied.')).toBeInTheDocument()
  })

  it('tells the user when copying is not possible', async () => {
    const { user } = setup({ notify: { channels: [smtpChannel()] } })
    await user.click(await screen.findByRole('button', { name: 'Send a test message to Duty mail' }))
    const panel = await screen.findByRole('region', { name: 'Test result for Duty mail' })
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: () => Promise.reject(new Error('denied')) } })
    await user.click(within(panel).getByRole('button', { name: 'Copy the test result of Duty mail' }))
    expect((await within(panel).findAllByText(/Could not copy/)).length).toBeGreaterThan(0)
  })

  it('warns about a secret that expires within 30 days or has expired, and not before', async () => {
    const channel = (id: string, name: string, days: number) => graphChannel({ id, name, config: { ...graphChannel().config, secretExpiresAt: inDays(days) } })
    setup({ notify: { channels: [channel('e1', 'In 31 days', 31), channel('e2', 'In 29 days', 29), channel('e3', 'In 30 days', 30), channel('e4', 'Past', -3), graphChannel({ id: 'e5', name: 'No date' })] } })
    await screen.findByRole('table', { name: 'Notification channels' })
    expect(screen.queryByTestId('secret-expiry-e1')).toBeNull()
    expect(screen.queryByTestId('secret-expiry-e5')).toBeNull()
    expect(screen.getByTestId('secret-expiry-e2')).toHaveTextContent('in 29 days')
    expect(screen.getByTestId('secret-expiry-e2')).toHaveAttribute('role', 'status')
    expect(screen.getByTestId('secret-expiry-e3')).toHaveTextContent('in 30 days')
    const past = screen.getByTestId('secret-expiry-e4')
    expect(past).toHaveTextContent('expired on')
    expect(past).toHaveAttribute('role', 'alert')
  })

  it('shows the banner and the result together under the same row', async () => {
    const { user } = setup({ notify: { channels: [graphChannel({ config: { ...graphChannel().config, secretExpiresAt: inDays(5) } })] } })
    expect(await screen.findByTestId('secret-expiry-c5')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Send a test message to M365 mail' }))
    expect(await screen.findByRole('region', { name: 'Test result for M365 mail' })).toBeInTheDocument()
    expect(screen.getByTestId('secret-expiry-c5')).toBeInTheDocument()
  })

  it('is shown to operators too, who cannot test but can see the warning', async () => {
    setup({ role: 'operator', notify: { channels: [graphChannel({ config: { ...graphChannel().config, secretExpiresAt: inDays(-1) } })] } })
    expect(await screen.findByTestId('secret-expiry-c5')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Send a test/ })).toBeNull()
  })
})
