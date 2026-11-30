import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, serviceFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const fleet = (extra: Partial<FakeOptions> = {}): FakeOptions => ({
  role: 'admin',
  services: [
    serviceFixture({ id: 'x1', name: 'AP Bot', channelId: 'AP-Bot', health: 'ALARM' }),
    serviceFixture({ id: 'x2', name: 'AP Botanical', channelId: 'AP Bot' }),
    serviceFixture({ id: 'x3', name: 'Dolly' }),
  ],
  ...extra,
})

const gridRows = () => screen.getAllByRole('row').slice(1)

describe('Service grouping setting', () => {
  it('shows the default and saves a change that the Services list follows', async () => {
    const backend = createFakeBackend(fleet())
    const user = userEvent.setup()
    renderApp('/admin?tab=services', backend)
    expect(await screen.findByRole('radio', { name: /Channel ID first, then the service name/ })).toBeChecked()
    expect(screen.getByRole('radio', { name: /The service name/ })).toBeChecked()
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()

    await user.click(screen.getByRole('radio', { name: /^The Channel ID/ }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(backend.find('PUT', /^\/settings\/services$/)).toHaveLength(1) })
    expect(backend.find('PUT', /^\/settings\/services$/)[0]?.body).toEqual({ groupBy: 'channel_id', nameFrom: 'channel_id' })
    expect(await screen.findByText(/Saved\. The Services list uses it now\./)).toBeInTheDocument()
  })

  it('is for administrators only', async () => {
    renderApp('/admin?tab=services', createFakeBackend(fleet({ role: 'engineer' })))
    await screen.findByRole('heading', { name: 'Admin' })
    expect(screen.queryByRole('tab', { name: 'Service grouping' })).not.toBeInTheDocument()
  })

  it('names a group by its Channel ID when asked to', async () => {
    renderApp('/services', createFakeBackend(fleet({ servicesSetting: { nameFrom: 'channel_id' } })))
    await screen.findByText('Dolly')
    const group = screen.getAllByRole('row')[1] as HTMLElement
    expect(within(group).getByText('AP-Bot')).toBeInTheDocument()
    expect(within(group).getByText('×2')).toBeInTheDocument()
  })

  it('lists every service on its own row when grouping is off', async () => {
    renderApp('/services', createFakeBackend(fleet({ servicesSetting: { groupBy: 'none' } })))
    await screen.findByText('Dolly')
    expect(gridRows()).toHaveLength(3)
    expect(screen.queryByText(/Grouped by/)).not.toBeInTheDocument()
  })

  it('keeps services without a Channel ID apart when grouping by Channel ID only', async () => {
    const options = fleet({
      servicesSetting: { groupBy: 'channel_id_only' },
      services: [serviceFixture({ id: 'a', name: 'Same' }), serviceFixture({ id: 'b', name: 'Same' }), serviceFixture({ id: 'c', name: 'Twin', channelId: 'tw' }), serviceFixture({ id: 'd', name: 'Twin B', channelId: 'TW' })],
    })
    renderApp('/services', createFakeBackend(options))
    await screen.findByText(/Grouped by Channel ID \(only services that have one\)/)
    expect(gridRows()).toHaveLength(3) // Same, Same, and the Twin group
  })

  it('tells an administrator where to change the grouping', async () => {
    renderApp('/services', createFakeBackend(fleet()))
    expect(await screen.findByText(/^Grouped by Channel ID/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Change' })).toHaveAttribute('href', expect.stringContaining('tab=services'))
  })
})
