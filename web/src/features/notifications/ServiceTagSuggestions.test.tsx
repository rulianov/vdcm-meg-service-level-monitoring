import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { channelFixture } from '@/test/fakeNotifyApi'
import { createFakeBackend, serviceFixture, vdcmFixture } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

/** premium on three services (twice as `Premium`), news on two, lab on one. */
const services = () => [
  serviceFixture({ id: 's1', tags: ['premium', 'news'] }),
  serviceFixture({ id: 's2', tags: ['Premium'] }),
  serviceFixture({ id: 's3', tags: ['premium', 'news', 'lab'] }),
]

function setup(path: string) {
  const backend = createFakeBackend({
    role: 'engineer',
    vdcms: [vdcmFixture({ id: 'v1', name: 'vdcm-lab-1' })],
    services: services(),
    notify: { channels: [channelFixture({ id: 'c1', name: 'NOC Slack' })], rules: [] },
  })
  renderApp(path, backend)
  return { backend, user: userEvent.setup() }
}

describe('Rule dialog: service tag suggestions', () => {
  async function openRuleDialog(user: ReturnType<typeof userEvent.setup>) {
    await user.click((await screen.findAllByRole('button', { name: 'New rule' }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New rule' })
    return { dialog, input: within(dialog).getByLabelText('Service tags') }
  }

  it('offers the tags services carry while typing, most used first and as the server spells them', async () => {
    const { user } = setup('/notifications')
    const { dialog, input } = await openRuleDialog(user)
    expect(input).toHaveAttribute('role', 'combobox')
    await user.type(input, 'e')
    const options = within(await within(dialog).findByRole('listbox')).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['premium3 services', 'news2 services'])
  })

  it('adds a suggestion by click or by the keyboard, and the rule is sent with it', async () => {
    const { backend, user } = setup('/notifications')
    const { dialog, input } = await openRuleDialog(user)
    await user.type(input, 'NEW')
    await user.click(await within(dialog).findByRole('option', { name: /^news/ }))
    expect(within(within(dialog).getByRole('list', { name: 'Selected: Service tags' })).getByText('news')).toBeInTheDocument()
    expect(within(dialog).queryByRole('listbox')).not.toBeInTheDocument()
    await user.type(input, 'pre')
    await within(dialog).findByRole('listbox')
    await user.keyboard('{ArrowDown}{Enter}')
    // The dialog is still open: Enter picked the option, it did not submit the form.
    expect(screen.getByRole('dialog', { name: 'New rule' })).toBeInTheDocument()
    await user.type(within(dialog).getByLabelText(/^Name/), 'Premium to NOC')
    await user.selectOptions(within(dialog).getByLabelText('Channels'), 'c1')
    await user.click(within(dialog).getByRole('button', { name: 'Create rule' }))
    await waitFor(() => { expect(backend.find('POST', /^\/notification-rules$/)).toHaveLength(1) })
    expect((backend.find('POST', /^\/notification-rules$/)[0]?.body as { match: { serviceTags: string[] } }).match.serviceTags).toEqual(['news', 'premium'])
  })

  it('does not take away free text: a tag nobody carries is added as typed', async () => {
    const { user } = setup('/notifications')
    const { dialog, input } = await openRuleDialog(user)
    await user.type(input, 'brand new{Enter}')
    expect(within(within(dialog).getByRole('list', { name: 'Selected: Service tags' })).getByText('brand new')).toBeInTheDocument()
    // Enter on a typed word adds the word, not the suggestion that happens to be first.
    await user.type(input, 'prem{Enter}')
    expect(within(within(dialog).getByRole('list', { name: 'Selected: Service tags' })).getByText('prem')).toBeInTheDocument()
  })

  it('does not offer a tag that is already in the rule', async () => {
    const { user } = setup('/notifications')
    const { dialog, input } = await openRuleDialog(user)
    await user.type(input, 'premium{Enter}')
    await user.type(input, 'p')
    await waitFor(() => { expect(within(dialog).queryByRole('option', { name: /^premium/ })).not.toBeInTheDocument() })
  })

  it('leaves the recipients field of a channel alone: no service tags there', async () => {
    const { backend, user } = setup('/notifications?tab=channels')
    await user.click((await screen.findAllByRole('button', { name: /New channel|Add channel/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByLabelText('Type'))
    expect(backend.find('GET', /^\/service-tags$/)).toHaveLength(0)
  })
})

describe('Maintenance window dialog: service tag suggestions', () => {
  it('offers the same suggestions for the tags a window covers', async () => {
    const { user } = setup('/notifications?tab=maintenance')
    await user.click((await screen.findAllByRole('button', { name: /New window/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New maintenance window' })
    const input = within(dialog).getByLabelText('Service tags')
    await user.type(input, 'la')
    await user.click(await within(dialog).findByRole('option', { name: /^lab/ }))
    expect(within(within(dialog).getByRole('list', { name: 'Selected: Service tags' })).getByText('lab')).toBeInTheDocument()
    await user.type(input, 'custom{Enter}')
    expect(within(within(dialog).getByRole('list', { name: 'Selected: Service tags' })).getByText('custom')).toBeInTheDocument()
  })
})
