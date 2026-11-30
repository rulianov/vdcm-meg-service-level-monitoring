import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { channelFixture, deliveryFixture, ruleFixture, windowFixture } from '@/test/fakeNotifyApi'
import { createFakeBackend, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const slack = () => channelFixture({ id: 'c1', name: 'NOC Slack' })
const mail = () =>
  channelFixture({
    id: 'c2',
    name: 'Duty mail',
    type: 'email',
    config: { host: 'smtp.example.com', port: 587, security: 'starttls', username: 'monitor', from: 'monitor@example.com', to: ['noc@example.com'] },
    secretsSet: { password: true },
  })

function setup(path: string, options: FakeOptions = {}) {
  const backend = createFakeBackend({ role: 'engineer', vdcms: [vdcmFixture({ id: 'v1', name: 'vdcm-lab-1' })], ...options })
  const app = renderApp(path, backend)
  return { backend, ...app, user: userEvent.setup() }
}

const search = (router: ReturnType<typeof renderApp>['router']) => router.state.location.search as Record<string, unknown>

describe('Notifications page', () => {
  it('opens on the rules tab and keeps the tab in the URL', async () => {
    const { router, user } = setup('/notifications', { notify: { channels: [slack()], rules: [] } })
    expect(await screen.findByRole('heading', { name: 'Notifications' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Rules' })).toHaveAttribute('aria-selected', 'true')
    expect(await screen.findByText('No rules yet')).toBeInTheDocument()

    await user.click(screen.getByRole('tab', { name: 'Channels' }))
    expect(await screen.findByRole('table', { name: 'Notification channels' })).toBeInTheDocument()
    expect(search(router)).toEqual({ tab: 'channels' })

    await user.click(screen.getByRole('tab', { name: 'Rules' }))
    await screen.findByText('No rules yet')
    expect(search(router)).toEqual({})
  })

  it('opens the tab named in the URL', async () => {
    setup('/notifications?tab=maintenance', { notify: { windows: [windowFixture({ id: 'w1' })] } })
    expect(await screen.findByRole('heading', { name: 'Maintenance windows' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Maintenance and silences' })).toHaveAttribute('aria-selected', 'true')
  })

  it('ignores a tab it does not know', async () => {
    setup('/notifications?tab=nonsense', { notify: {} })
    expect(await screen.findByRole('tab', { name: 'Rules' })).toHaveAttribute('aria-selected', 'true')
  })
})

describe('Channels', () => {
  it('lists channels without any secret and shows which are set', async () => {
    setup('/notifications?tab=channels', { notify: { channels: [slack(), mail()] } })
    const table = await screen.findByRole('table', { name: 'Notification channels' })
    const mailRow = within(table).getByRole('row', { name: /Duty mail/ })
    expect(within(mailRow).getByText('password set')).toBeInTheDocument()
    expect(within(mailRow).getByText(/smtp\.example\.com:587/)).toBeInTheDocument()
    expect(within(table).getByText('webhook URL set')).toBeInTheDocument()
  })

  it('shows an empty state with a way forward', async () => {
    setup('/notifications?tab=channels', { notify: {} })
    expect(await screen.findByText('No channels yet')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: /New channel/ }).length).toBeGreaterThan(0)
  })

  it('creates a Slack channel; the webhook URL is write-only', async () => {
    const { backend, user } = setup('/notifications?tab=channels', { notify: {} })
    await user.click((await screen.findAllByRole('button', { name: /New channel/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New channel' })
    await user.type(within(dialog).getByLabelText(/^Name/), 'NOC Slack')
    const url = within(dialog).getByLabelText(/^Webhook URL/)
    expect(url).toHaveAttribute('type', 'password')
    await user.type(url, 'https://hooks.slack.com/services/T000/B000/SECRETTOKEN')
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))

    expect(await screen.findByText('Channel “NOC Slack” saved.')).toBeInTheDocument()
    const row = within(await screen.findByRole('table', { name: 'Notification channels' })).getByRole('row', { name: /NOC Slack/ })
    expect(within(row).getByText('webhook URL set')).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('SECRETTOKEN')
    const [post] = backend.find('POST', /^\/notification-channels$/)
    expect(post?.body).toMatchObject({ name: 'NOC Slack', type: 'slack', secrets: { webhookUrl: 'https://hooks.slack.com/services/T000/B000/SECRETTOKEN' } })
    expect(post?.csrf).toBe('csrf-1')
  })

  it('checks the form before sending and says what is wrong', async () => {
    const { backend, user } = setup('/notifications?tab=channels', { notify: {} })
    await user.click((await screen.findAllByRole('button', { name: /New channel/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New channel' })
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    expect(await within(dialog).findAllByText('Required')).not.toHaveLength(0)
    await user.type(within(dialog).getByLabelText(/^Name/), 'x')
    await user.type(within(dialog).getByLabelText(/^Webhook URL/), 'ftp://example.com/hook')
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    expect(await within(dialog).findByText('Must start with http:// or https://')).toBeInTheDocument()
    expect(backend.writes()).toHaveLength(0)
  })

  it('builds the form of an email channel and refuses a password sent in clear', async () => {
    const { backend, user } = setup('/notifications?tab=channels', { notify: {} })
    await user.click((await screen.findAllByRole('button', { name: /New channel/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New channel' })
    await user.selectOptions(within(dialog).getByLabelText('Type'), 'email')
    await user.type(within(dialog).getByLabelText(/^Name/), 'Duty mail')
    await user.type(within(dialog).getByLabelText(/^SMTP server/), 'smtp.example.com')
    await user.type(within(dialog).getByLabelText(/^From/), 'monitor@example.com')
    await user.type(within(dialog).getByLabelText('Recipients'), 'noc@example.com{Enter}')
    expect(within(dialog).getByRole('list', { name: 'Selected: Recipients' })).toHaveTextContent('noc@example.com')
    await user.type(within(dialog).getByLabelText('User name'), 'monitor')
    await user.type(within(dialog).getByLabelText(/^Password/), 'hunter2')
    await user.selectOptions(within(dialog).getByLabelText('Encryption'), 'none')
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    expect(await within(dialog).findByText(/password would cross the network in clear/)).toBeInTheDocument()
    expect(backend.writes()).toHaveLength(0)

    await user.selectOptions(within(dialog).getByLabelText('Encryption'), 'starttls')
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    await screen.findByText('Channel “Duty mail” saved.')
    const [post] = backend.find('POST', /^\/notification-channels$/)
    expect(post?.body).toMatchObject({
      type: 'email',
      config: { host: 'smtp.example.com', port: 587, security: 'starttls', from: 'monitor@example.com', to: ['noc@example.com'], username: 'monitor' },
      secrets: { password: 'hunter2' },
    })
  })

  it('editing keeps a stored secret unless a new one is typed', async () => {
    const { backend, user } = setup('/notifications?tab=channels', { notify: { channels: [mail()] } })
    await user.click(await screen.findByRole('button', { name: 'Edit Duty mail' }))
    const dialog = await screen.findByRole('dialog', { name: /Edit channel/ })
    const password = within(dialog).getByLabelText(/^Password/)
    expect(password).toHaveValue('')
    expect(password).toHaveAttribute('placeholder', 'Set. Leave empty to keep it')
    await user.clear(within(dialog).getByLabelText('Subject prefix'))
    await user.click(within(dialog).getByLabelText('Subject prefix'))
    await user.paste('[device]')
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
    await screen.findByText('Channel “Duty mail” saved.')
    const [patch] = backend.find('PATCH', /^\/notification-channels\/c2$/)
    expect(patch?.body).toMatchObject({ config: { subjectPrefix: '[device]' } })
    expect((patch?.body as { secrets?: object }).secrets).toEqual({})
    // The type of a channel cannot change.
    await user.click(await screen.findByRole('button', { name: 'Edit Duty mail' }))
    expect(await screen.findByText(/cannot change/)).toBeInTheDocument()
  })

  it('shows what the server rejected next to the field', async () => {
    const { user } = setup('/notifications?tab=channels', { notify: {} })
    await user.click((await screen.findAllByRole('button', { name: /New channel/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New channel' })
    await user.type(within(dialog).getByLabelText(/^Name/), 'Local')
    // The browser-side check passes; the server's guard refuses the address.
    await user.type(within(dialog).getByLabelText(/^Webhook URL/), 'http://127.0.0.1:9/hook')
    await user.click(within(dialog).getByRole('button', { name: 'Create channel' }))
    expect(await within(dialog).findByText('address is not allowed for notifications')).toBeInTheDocument()
    expect(within(dialog).getByRole('alert')).toHaveTextContent('Some fields are not valid')
  })

  it('sends a test message and reports the result in a panel under the channel', async () => {
    const { backend, user } = setup('/notifications?tab=channels', {
      notify: { channels: [slack(), mail()], testFailures: { c2: 'connection refused' } },
    })
    await user.click(await screen.findByRole('button', { name: 'Send a test message to NOC Slack' }))
    const ok = await screen.findByRole('region', { name: 'Test result for NOC Slack' })
    expect(ok).toHaveTextContent('Test message sent to “NOC Slack” (HTTP 200, 42 ms)')
    await user.click(screen.getByRole('button', { name: 'Send a test message to Duty mail' }))
    const failed = await screen.findByRole('region', { name: 'Test result for Duty mail' })
    expect(failed).toHaveTextContent('Test message to “Duty mail” failed')
    expect(failed).toHaveTextContent('connection refused')
    // Both results stay until dismissed.
    expect(ok).toBeInTheDocument()
    await user.click(within(ok).getByRole('button', { name: 'Dismiss the test result of NOC Slack' }))
    expect(screen.queryByRole('region', { name: 'Test result for NOC Slack' })).not.toBeInTheDocument()
    expect(backend.find('POST', /\/test$/)).toHaveLength(2)
  })

  it('deletes after a confirmation', async () => {
    const { backend, user } = setup('/notifications?tab=channels', { notify: { channels: [slack()] } })
    await user.click(await screen.findByRole('button', { name: 'Delete NOC Slack' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent('removed from every rule')
    await user.click(within(dialog).getByRole('button', { name: 'Delete channel' }))
    expect(await screen.findByText('Channel “NOC Slack” deleted.')).toBeInTheDocument()
    expect(backend.notify.channels).toHaveLength(0)
    expect(await screen.findByText('No channels yet')).toBeInTheDocument()
  })

  it('is read-only for operators', async () => {
    setup('/notifications?tab=channels', { role: 'operator', notify: { channels: [slack()] } })
    expect(await screen.findByRole('table', { name: 'Notification channels' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /New channel/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Send a test/ })).not.toBeInTheDocument()
    expect(screen.getByText('Channels are managed by engineers.')).toBeInTheDocument()
  })

  it('keeps webhook headers write-only', async () => {
    const hooks = channelFixture({
      id: 'c3', name: 'Hook', type: 'webhook', config: { url: 'https://hooks.example.com/x', headerNames: ['Authorization'], format: 'json' },
      secretsSet: { headers: true, hmacSecret: true },
    })
    const { backend, user } = setup('/notifications?tab=channels', { notify: { channels: [hooks] } })
    await user.click(await screen.findByRole('button', { name: 'Edit Hook' }))
    const dialog = await screen.findByRole('dialog', { name: /Edit channel/ })
    expect(within(dialog).getByText(/1 header is set \(Authorization\)/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Replace all headers' }))
    await user.click(within(dialog).getByRole('button', { name: 'Add header' }))
    const headers = within(within(dialog).getByRole('group', { name: 'Custom headers' }))
    await user.type(headers.getByLabelText('Name'), 'X-Token')
    await user.type(headers.getByLabelText('Value'), 'abc123')
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
    await screen.findByText('Channel “Hook” saved.')
    const [patch] = backend.find('PATCH', /\/notification-channels\/c3$/)
    expect((patch?.body as { secrets: object }).secrets).toEqual({ headers: { 'X-Token': 'abc123' } })
  })
})

describe('Rules', () => {
  const rules = () => [
    ruleFixture({ id: 'r1', name: 'Critical to NOC', position: 0, channelIds: ['c1'], match: { minSeverity: 'critical', categories: ['etr290_p1'], events: ['open'] } }),
    ruleFixture({ id: 'r2', name: 'Business hours mail', position: 1, channelIds: ['c2'], repeatSeconds: 0, match: { minSeverity: 'major', schedule: { tz: 'Europe/Berlin', days: [1, 2, 3, 4, 5], from: '08:00', to: '18:00' } } }),
  ]

  it('lists the rules in order with their conditions in words', async () => {
    setup('/notifications', { notify: { channels: [slack(), mail()], rules: rules() } })
    const list = await screen.findByRole('list', { name: 'Notification rules in order' })
    const items = within(list).getAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(items[0]).toHaveTextContent('Critical to NOC')
    expect(items[0]).toHaveTextContent('severity ≥ critical')
    expect(items[0]).toHaveTextContent('category P1')
    expect(items[0]).toHaveTextContent('To NOC Slack')
    expect(items[0]).toHaveTextContent('reminds every 1 h while open')
    expect(items[1]).toHaveTextContent('days 1,2,3,4,5 08:00–18:00 Europe/Berlin')
    expect(items[1]).toHaveTextContent('no reminders')
  })

  it('warns about a rule that notifies nobody', async () => {
    setup('/notifications', { notify: { channels: [{ ...slack(), enabled: false }], rules: [ruleFixture({ id: 'r1', channelIds: ['c1'] }), ruleFixture({ id: 'r2', name: 'Orphan', channelIds: ['gone'] })] } })
    expect(await screen.findByText('Every channel of this rule is disabled, so it notifies nobody.')).toBeInTheDocument()
    expect(screen.getByText('This rule has no channel, so it notifies nobody.')).toBeInTheDocument()
  })

  it('says so when there are no channels at all', async () => {
    setup('/notifications', { notify: {} })
    expect(await screen.findByText(/There are no channels, so no rule can notify anybody/)).toBeInTheDocument()
    expect(await screen.findByText('No rules yet')).toBeInTheDocument()
  })

  it('creates a rule with conditions, a channel and timing', async () => {
    const { backend, user } = setup('/notifications', { notify: { channels: [slack()], rules: [] } })
    await user.click((await screen.findAllByRole('button', { name: 'New rule' }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New rule' })
    await user.type(within(dialog).getByLabelText(/^Name/), 'P1 to NOC')
    await user.selectOptions(within(dialog).getByLabelText('Severity at least'), 'major')
    await user.selectOptions(within(dialog).getByLabelText('Category'), 'etr290_p1')
    await user.type(within(dialog).getByLabelText('Service tags'), 'premium{Enter}')
    await user.type(within(dialog).getByLabelText(/Alarm name matches/), '^SRT')
    await user.selectOptions(within(dialog).getByLabelText('Channels'), 'c1')
    await user.clear(within(dialog).getByLabelText('Group alarms for (seconds)'))
    await user.type(within(dialog).getByLabelText('Group alarms for (seconds)'), '45')
    await user.clear(within(dialog).getByLabelText('Remind every (minutes)'))
    await user.type(within(dialog).getByLabelText('Remind every (minutes)'), '30')
    await user.click(within(dialog).getByRole('button', { name: 'Create rule' }))

    expect(await screen.findByText('Rule “P1 to NOC” saved.')).toBeInTheDocument()
    const [post] = backend.find('POST', /^\/notification-rules$/)
    expect(post?.body).toEqual({
      name: 'P1 to NOC', enabled: true, channelIds: ['c1'], groupWaitSeconds: 45, repeatSeconds: 1800, stopOnMatch: false, notifyOnResolve: true,
      match: { minSeverity: 'major', events: ['open'], categories: ['etr290_p1'], serviceTags: ['premium'], alarmNamePattern: '^SRT' },
    })
    expect(await screen.findByText('P1 to NOC')).toBeInTheDocument()
  })

  it('validates the rule before sending', async () => {
    const { backend, user } = setup('/notifications', { notify: { channels: [slack()], rules: [] } })
    await user.click((await screen.findAllByRole('button', { name: 'New rule' }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New rule' })
    await user.click(within(dialog).getByRole('button', { name: 'Create rule' }))
    expect(await within(dialog).findByText('Between 1 and 100 characters')).toBeInTheDocument()
    expect(within(dialog).getByText('Choose at least one channel')).toBeInTheDocument()
    await user.click(within(dialog).getByLabelText(/Alarm name matches/))
    await user.paste('([')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Opens' }))
    await user.click(within(dialog).getByRole('button', { name: 'Create rule' }))
    expect(await within(dialog).findByText(/Not a valid regular expression/)).toBeInTheDocument()
    expect(within(dialog).getByText('Choose at least one event to notify about')).toBeInTheDocument()
    expect(backend.writes()).toHaveLength(0)
  })

  it('offers a time-of-day schedule with a zone and days', async () => {
    const { backend, user } = setup('/notifications', { notify: { channels: [slack()], rules: [] } })
    await user.click((await screen.findAllByRole('button', { name: 'New rule' }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New rule' })
    await user.type(within(dialog).getByLabelText(/^Name/), 'Office hours')
    await user.selectOptions(within(dialog).getByLabelText('Channels'), 'c1')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Only during these hours' }))
    await user.selectOptions(within(dialog).getByLabelText('Time zone'), 'Europe/Berlin')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Mon' }))
    await user.click(within(dialog).getByRole('checkbox', { name: 'Tue' }))
    await user.clear(within(dialog).getByLabelText('From'))
    await user.type(within(dialog).getByLabelText('From'), '08:00')
    await user.clear(within(dialog).getByLabelText('To'))
    await user.type(within(dialog).getByLabelText('To'), '18:00')
    await user.click(within(dialog).getByRole('button', { name: 'Create rule' }))
    await screen.findByText('Rule “Office hours” saved.')
    const [post] = backend.find('POST', /^\/notification-rules$/)
    expect((post?.body as { match: { schedule: unknown } }).match.schedule).toEqual({ tz: 'Europe/Berlin', days: [1, 2], from: '08:00', to: '18:00' })
  })

  it('moves a rule down with the keyboard-reachable button', async () => {
    const { backend, user } = setup('/notifications', { notify: { channels: [slack(), mail()], rules: rules() } })
    expect(await screen.findByRole('button', { name: 'Move Critical to NOC up' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Move Critical to NOC down' }))
    await waitFor(() => {
      expect(backend.find('PUT', /\/order$/)[0]?.body).toEqual({ ids: ['r2', 'r1'] })
    })
    const items = within(await screen.findByRole('list', { name: 'Notification rules in order' })).getAllByRole('listitem')
    await waitFor(() => {
      expect(items[0]).toHaveTextContent('Business hours mail')
    })
  })

  it('tests a rule through its channels and reports a failure', async () => {
    const { user } = setup('/notifications', { notify: { channels: [slack(), mail()], rules: rules(), testFailures: { c2: 'connection refused' } } })
    await user.click(await screen.findByRole('button', { name: 'Send a test message through the channels of Critical to NOC' }))
    expect(await screen.findByText('Test message sent through 1 channel of “Critical to NOC”.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Send a test message through the channels of Business hours mail' }))
    expect(await screen.findByText(/Test of “Business hours mail”: Duty mail: connection refused/)).toBeInTheDocument()
  })

  it('enables, disables and deletes a rule', async () => {
    const { backend, user } = setup('/notifications', { notify: { channels: [slack(), mail()], rules: rules() } })
    await user.click(await screen.findByRole('button', { name: 'Disable Critical to NOC' }))
    expect(await screen.findByText('Rule “Critical to NOC” disabled.')).toBeInTheDocument()
    expect(backend.notify.rules[0]?.enabled).toBe(false)
    await user.click(screen.getByRole('button', { name: 'Delete Business hours mail' }))
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete rule' }))
    expect(await screen.findByText('Rule “Business hours mail” deleted.')).toBeInTheDocument()
  })

  it('is read-only for operators', async () => {
    setup('/notifications', { role: 'operator', notify: { channels: [slack(), mail()], rules: rules() } })
    expect(await screen.findByRole('list', { name: 'Notification rules in order' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'New rule' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Move/ })).not.toBeInTheDocument()
    expect(screen.getByText('Rules are managed by engineers.')).toBeInTheDocument()
  })
})

describe('Maintenance windows and silences', () => {
  const labels = { s1: { kind: 'service' as const, name: 'News HD' }, v1: { kind: 'vdcm' as const, name: 'vdcm-lab-1' } }

  it('lists windows with their scope and shows the calendar strip', async () => {
    setup('/notifications?tab=maintenance', {
      notify: {
        labels,
        windows: [
          windowFixture({ id: 'w1', reason: 'Core switch upgrade', scope: { serviceIds: ['s1'], vdcmIds: ['v1'], haGroupIds: [], tags: ['lab'] } }),
          windowFixture({ id: 'w2', reason: 'Nightly patching', from: '2026-11-06T02:00:00.000Z', to: '2026-11-06T04:00:00.000Z', recurrence: { freq: 'daily' }, state: 'upcoming' }),
        ],
      },
    })
    const table = await screen.findByRole('table', { name: 'Maintenance windows' })
    const row = within(table).getByRole('row', { name: /Core switch upgrade/ })
    expect(row).toHaveTextContent('Service: News HD')
    expect(row).toHaveTextContent('Devices: vdcm-lab-1')
    expect(row).toHaveTextContent('Tags: lab')
    expect(within(table).getByRole('row', { name: /Nightly patching/ })).toHaveTextContent('Every day')
    expect(screen.getByTestId('calendar-strip')).toHaveAttribute('aria-hidden', 'true')
    expect(within(screen.getByTestId('calendar-strip')).getAllByTitle(/Nightly patching/).length).toBeGreaterThan(1)
  })

  it('has an empty state for no windows and no silences', async () => {
    setup('/notifications?tab=maintenance', { notify: {} })
    expect(await screen.findByText('No maintenance windows')).toBeInTheDocument()
    expect(await screen.findByText('No silences')).toBeInTheDocument()
    expect(await screen.findByText(/No maintenance in these 14 days/)).toBeInTheDocument()
  })

  it('creates a window for a tag and sends the zone-aware times', async () => {
    const { backend, user } = setup('/notifications?tab=maintenance', { notify: {} })
    await user.click((await screen.findAllByRole('button', { name: /New window/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New maintenance window' })
    await user.click(within(dialog).getByRole('button', { name: 'Create window' }))
    expect(await within(dialog).findByText('Say why, in at most 500 characters')).toBeInTheDocument()
    expect(within(dialog).getByText('Choose at least one service, device, HA group or tag')).toBeInTheDocument()

    await user.type(within(dialog).getByLabelText(/^Reason/), 'Lab rewiring')
    await user.type(within(dialog).getByLabelText('Service tags'), 'lab{Enter}')
    await user.selectOptions(within(dialog).getByLabelText('Time zone'), 'Europe/Berlin')
    const starts = within(dialog).getByLabelText(/^Starts/)
    const ends = within(dialog).getByLabelText(/^Ends/)
    await user.clear(starts)
    await user.type(starts, '2026-11-10T22:00')
    await user.clear(ends)
    await user.type(ends, '2026-11-11T02:00')
    await user.selectOptions(within(dialog).getByLabelText('Repeats'), 'weekly')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Tue' }))
    await user.click(within(dialog).getByRole('button', { name: 'Create window' }))

    expect(await screen.findByText('Maintenance window saved.')).toBeInTheDocument()
    const [post] = backend.find('POST', /^\/maintenance-windows$/)
    expect(post?.body).toEqual({
      scope: { serviceIds: [], vdcmIds: [], haGroupIds: [], tags: ['lab'] },
      from: '2026-11-10T21:00:00.000Z', // 22:00 in Berlin (UTC+1 in November)
      to: '2026-11-11T01:00:00.000Z',
      tz: 'Europe/Berlin',
      recurrence: { freq: 'weekly', days: [2] },
      reason: 'Lab rewiring',
    })
  })

  it('rejects an end before the start', async () => {
    const { backend, user } = setup('/notifications?tab=maintenance', { notify: {} })
    await user.click((await screen.findAllByRole('button', { name: /New window/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New maintenance window' })
    await user.type(within(dialog).getByLabelText(/^Reason/), 'x')
    await user.type(within(dialog).getByLabelText('Service tags'), 'lab{Enter}')
    await user.clear(within(dialog).getByLabelText(/^Starts/))
    await user.type(within(dialog).getByLabelText(/^Starts/), '2026-11-10T22:00')
    await user.clear(within(dialog).getByLabelText(/^Ends/))
    await user.type(within(dialog).getByLabelText(/^Ends/), '2026-11-10T21:00')
    await user.click(within(dialog).getByRole('button', { name: 'Create window' }))
    expect(await within(dialog).findByText('The end must be after the start')).toBeInTheDocument()
    expect(backend.writes()).toHaveLength(0)
  })

  it('deletes an active window only after warning what that does', async () => {
    const { backend, user } = setup('/notifications?tab=maintenance', { notify: { windows: [windowFixture({ id: 'w1', state: 'active', from: '2026-11-06T09:00:00.000Z', to: '2026-11-06T12:00:00.000Z' })] } })
    await user.click(await screen.findByRole('button', { name: /Delete the window/ }))
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent('It is active now')
    await user.click(within(dialog).getByRole('button', { name: 'Delete window' }))
    expect(await screen.findByText('Maintenance window deleted.')).toBeInTheDocument()
    expect(backend.notify.windows).toHaveLength(0)
  })

  it('explains the difference between a silence and a mask', async () => {
    setup('/notifications?tab=maintenance', { notify: {} })
    expect(await screen.findByText(/only stops/)).toHaveTextContent('alarm mask')
  })

  it('creates and ends a silence', async () => {
    const { backend, user } = setup('/notifications?tab=maintenance', { notify: { labels } })
    await user.click((await screen.findAllByRole('button', { name: /New silence/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'Silence notifications' })
    await user.click(within(dialog).getByRole('button', { name: 'Silence' }))
    expect(await within(dialog).findByText(/Say what to silence/)).toBeInTheDocument()
    await user.type(within(dialog).getByLabelText('Alarm name'), 'SRT*')
    await user.selectOptions(within(dialog).getByLabelText('Device'), 'v1')
    await user.selectOptions(within(dialog).getByLabelText('For'), '14400')
    await user.type(within(dialog).getByLabelText(/^Reason/), 'Known issue, ticket 4711')
    await user.click(within(dialog).getByRole('button', { name: 'Silence' }))
    expect(await screen.findByText('Silence created.')).toBeInTheDocument()
    const [post] = backend.find('POST', /^\/silences$/)
    expect(post?.body).toEqual({ matcher: { alarmName: 'SRT*', vdcmId: 'v1' }, durationSeconds: 14400, reason: 'Known issue, ticket 4711' })

    const table = await screen.findByRole('table', { name: 'Silences' })
    const row = within(table).getByRole('row', { name: /SRT/ })
    expect(row).toHaveTextContent('alarm “SRT*” on device vdcm-lab-1')
    await user.click(within(row).getByRole('button', { name: /End the silence/ }))
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'End silence' }))
    expect(await screen.findByText('Silence ended.')).toBeInTheDocument()
    await waitFor(() => {
      expect(screen.queryByRole('table', { name: 'Silences' })).not.toBeInTheDocument()
    })
  })

  it('edits a silence: the form starts from it and a new end counts from now', async () => {
    const silence = { id: 's1', matcher: { alarmName: 'SRT*', serviceId: 's1' }, from: '2026-11-06T09:00:00.000Z', to: '2026-11-06T11:00:00.000Z', reason: 'Known issue', createdBy: 'alice', state: 'active' as const }
    const { backend, user } = setup('/notifications?tab=maintenance', { notify: { labels, silences: [silence] } })
    const table = await screen.findByRole('table', { name: 'Silences' })
    await user.click(within(table).getByRole('button', { name: /Edit the silence/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Edit silence' })
    expect(within(dialog).getByLabelText('Alarm name')).toHaveValue('SRT*')
    expect(within(dialog).getByLabelText(/^Reason/)).toHaveValue('Known issue')
    expect(within(dialog).getByLabelText('Ends')).toHaveValue('keep')

    await user.clear(within(dialog).getByLabelText('Alarm name'))
    await user.type(within(dialog).getByLabelText('Alarm name'), 'PTS*')
    await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
    expect(await screen.findByText('Silence updated.')).toBeInTheDocument()
    const [patch] = backend.find('PATCH', /^\/silences\/s1$/)
    // The end is left alone, the matcher is sent whole.
    expect(patch?.body).toEqual({ matcher: { alarmName: 'PTS*', serviceId: 's1' }, reason: 'Known issue' })
    expect(patch?.csrf).toBeTruthy()
  })
})

describe('Delivery log', () => {
  const log = () => [
    deliveryFixture({ id: 'd1' }),
    deliveryFixture({ id: 'd2', status: 'failed', attempts: 2, lastError: 'HTTP 503', nextAttemptAt: '2026-11-06T10:05:00.000Z', title: '[CRITICAL] Alarm opened: Output lost' }),
    deliveryFixture({ id: 'd3', status: 'suppressed', attempts: 0, note: 'suppressed by maintenance window w1: Core switch upgrade', title: '[MAJOR] Alarm opened: Input lost' }),
    deliveryFixture({ id: 'd4', status: 'dead', attempts: 7, lastError: 'HTTP 404', channelName: 'Duty mail', channelId: 'c2' }),
  ]

  it('shows what was sent, held back and given up, with the reason', async () => {
    setup('/notifications?tab=deliveries', { notify: { channels: [slack(), mail()], deliveries: log() } })
    const table = await screen.findByRole('table', { name: /Delivery log/ })
    const rows = within(table).getAllByRole('row')
    expect(rows).toHaveLength(5)
    expect(within(table).getByText('Retrying')).toBeInTheDocument()
    expect(within(table).getByText(/HTTP 503. Next try/)).toBeInTheDocument()
    expect(within(table).getByText('suppressed by maintenance window w1: Core switch upgrade')).toBeInTheDocument()
    expect(within(table).getByText('Gave up')).toBeInTheDocument()
    expect(within(table).getByText('HTTP 404')).toBeInTheDocument()
  })

  it('filters by result and keeps the filter in the URL', async () => {
    const { router, user } = setup('/notifications?tab=deliveries', { notify: { channels: [slack(), mail()], deliveries: log() } })
    await screen.findByRole('table', { name: /Delivery log/ })
    await user.selectOptions(screen.getByLabelText('Result'), 'suppressed')
    await waitFor(() => {
      expect(search(router)).toEqual({ tab: 'deliveries', status: 'suppressed' })
    })
    await waitFor(() => {
      expect(within(screen.getByRole('table', { name: /Delivery log/ })).getAllByRole('row')).toHaveLength(2)
    })
    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => {
      expect(search(router)).toEqual({ tab: 'deliveries' })
    })
  })

  it('filters by channel', async () => {
    const { user } = setup('/notifications?tab=deliveries', { notify: { channels: [slack(), mail()], deliveries: log() } })
    await screen.findByRole('table', { name: /Delivery log/ })
    await user.selectOptions(screen.getByLabelText('Channel'), 'c2')
    await waitFor(() => {
      expect(within(screen.getByRole('table', { name: /Delivery log/ })).getAllByRole('row')).toHaveLength(2)
    })
  })

  it('shows the attempts of a delivery on demand', async () => {
    const { user } = setup('/notifications?tab=deliveries', {
      notify: {
        channels: [slack()],
        deliveries: [log()[1] as ReturnType<typeof deliveryFixture>],
        attempts: { d2: [
          { at: '2026-11-06T09:55:01.000Z', ok: false, error: 'HTTP 503', httpStatus: 503, durationMs: 120 },
          { at: '2026-11-06T09:56:01.000Z', ok: false, error: 'connection refused', durationMs: 3 },
        ] },
      },
    })
    await user.click(await screen.findByRole('button', { name: /Show the attempts of/ }))
    const attempts = await screen.findByRole('list', { name: 'Attempts' })
    expect(within(attempts).getAllByRole('listitem')).toHaveLength(2)
    expect(attempts).toHaveTextContent('HTTP 503')
    expect(attempts).toHaveTextContent('connection refused')
  })

  it('has an empty state, and a different one when filters hide everything', async () => {
    const first = setup('/notifications?tab=deliveries', { notify: { channels: [slack()] } })
    expect(await screen.findByText('Nothing has been sent yet')).toBeInTheDocument()
    first.queryClient.clear()
    document.body.innerHTML = ''
    vi.unstubAllGlobals()
    setup('/notifications?tab=deliveries&status=dead', { notify: { channels: [slack()], deliveries: [deliveryFixture({ id: 'd1' })] } })
    expect(await screen.findByText('Nothing matches')).toBeInTheDocument()
  })

  it('shows more entries on request', async () => {
    const many = Array.from({ length: 60 }, (_, i) => deliveryFixture({ id: `d${i}`, title: `Alarm ${i}` }))
    const { user } = setup('/notifications?tab=deliveries', { notify: { channels: [slack()], deliveries: many } })
    await screen.findByRole('table', { name: /Delivery log/ })
    expect(within(screen.getByRole('table', { name: /Delivery log/ })).getAllByRole('row')).toHaveLength(51)
    await user.click(screen.getByRole('button', { name: 'Show more' }))
    await waitFor(() => {
      expect(within(screen.getByRole('table', { name: /Delivery log/ })).getAllByRole('row')).toHaveLength(61)
    })
  })

  it('shows an error state with a retry when the log cannot be read', async () => {
    const { backend, user } = setup('/notifications?tab=deliveries', { notify: { channels: [slack()], deliveries: [deliveryFixture({ id: 'd1' })], failDeliveries: true } })
    expect(await screen.findByText('Could not load the delivery log')).toBeInTheDocument()
    backend.notify.state.failDeliveries = false
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('table', { name: /Delivery log/ })).toBeInTheDocument()
  })
})

describe('Delivery log: the shared time window', () => {
  const NOW = new Date('2026-11-07T10:07:13Z')
  const deliveries = () => [deliveryFixture({ id: 'd1' }), deliveryFixture({ id: 'd2', status: 'dead', attempts: 7, lastError: 'HTTP 404' })]
  const last = (backend: ReturnType<typeof setup>['backend']) => backend.find('GET', /^\/notifications\/deliveries$/).at(-1)?.query

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(NOW)
    localStorage.setItem('vdcm.preferences.v1.alice', JSON.stringify({ theme: 'dark', density: 'compact', timeZone: 'utc', railCollapsed: false }))
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('has no period select of its own and keeps its own 7 days, saying so, when there is no window', async () => {
    const { backend } = setup('/notifications?tab=deliveries', { notify: { channels: [slack()], deliveries: deliveries() } })
    await screen.findByRole('table', { name: /Delivery log/ })
    expect(screen.queryByLabelText('Period')).not.toBeInTheDocument()
    expect(last(backend)?.get('from')).toBe('2026-10-31T10:00:00.000Z')
    expect(last(backend)?.has('to')).toBe(false)
    expect(screen.getByTestId('page-range')).toHaveTextContent('No time window is set, so this page shows the last 7 d, 31 Oct 10:00 to now UTC')
  })

  it('sends `from` only for a sliding window', async () => {
    const { backend } = setup('/notifications?tab=deliveries&from=now-24h', { notify: { channels: [slack()], deliveries: deliveries() } })
    await screen.findByRole('table', { name: /Delivery log/ })
    expect(last(backend)?.get('from')).toBe('2026-11-06T10:00:00.000Z')
    expect(last(backend)?.has('to')).toBe(false)
    expect(screen.getByTestId('page-range')).toHaveTextContent('Last 24 h: 06 Nov 10:00 to now UTC')
  })

  it('sends both ends of a frozen window; the log\'s `to` is exclusive, so the inclusive end is moved by 1 ms', async () => {
    const { backend } = setup('/notifications?tab=deliveries&from=2026-11-07T08:00:00Z&to=2026-11-07T09:00:00Z', {
      notify: { channels: [slack()], deliveries: deliveries() },
    })
    await screen.findByRole('table', { name: /Delivery log/ })
    expect(last(backend)?.get('from')).toBe('2026-11-07T08:00:00.000Z')
    expect(last(backend)?.get('to')).toBe('2026-11-07T09:00:00.001Z')
    expect(screen.getByTestId('page-range')).toHaveTextContent('Frozen window: 07 Nov 08:00–09:00 UTC.')
  })

  it.each([
    ['24h', 'now-24h', '2026-11-06T10:00:00.000Z'],
    ['7d', 'now-7d', '2026-10-31T10:00:00.000Z'],
    ['30d', 'now-30d', '2026-10-08T10:00:00.000Z'],
  ])('reads an old link range=%s, asks for that period at once and rewrites the address with a replace', async (range, from, asked) => {
    const { backend, router } = setup(`/notifications?tab=deliveries&status=dead&range=${range}`, { notify: { channels: [slack()], deliveries: deliveries() } })
    await screen.findByRole('table', { name: /Delivery log/ })
    expect(backend.find('GET', /^\/notifications\/deliveries$/)[0]?.query.get('from')).toBe(asked)
    await waitFor(() => {
      expect(search(router)).toEqual({ tab: 'deliveries', status: 'dead', from })
    })
    expect(router.history.length).toBe(1)
    expect(screen.getByRole('button', { name: /^Time window:/ })).toHaveTextContent(`Live · Last ${range.replace('h', ' h').replace('d', ' d')}`)
  })

  it('keeps the window of the page it came from', async () => {
    const { backend, user } = setup('/notifications?from=2026-11-07T08:00:00Z&to=2026-11-07T09:00:00Z', { notify: { channels: [slack()], deliveries: deliveries() } })
    await user.click(await screen.findByRole('tab', { name: 'Delivery log' }))
    await screen.findByRole('table', { name: /Delivery log/ })
    expect(last(backend)?.get('from')).toBe('2026-11-07T08:00:00.000Z')
    expect(last(backend)?.get('to')).toBe('2026-11-07T09:00:00.001Z')
  })

  it('says that nothing was sent in a chosen window, not that nothing was ever sent', async () => {
    setup('/notifications?tab=deliveries&from=now-15m', { notify: { channels: [slack()] } })
    expect(await screen.findByText('Nothing was sent in this window')).toBeInTheDocument()
  })

  it('does not count the window as a filter: Clear filters leaves it alone', async () => {
    const { router, user } = setup('/notifications?tab=deliveries&from=now-24h&status=dead', { notify: { channels: [slack()], deliveries: deliveries() } })
    await screen.findByRole('table', { name: /Delivery log/ })
    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => {
      expect(search(router)).toEqual({ tab: 'deliveries', from: 'now-24h' })
    })
    expect(screen.queryByRole('button', { name: 'Clear filters' })).not.toBeInTheDocument()
  })
})
