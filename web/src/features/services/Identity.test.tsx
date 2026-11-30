import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ServiceIdentityInfo } from '@/api/services'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'
import { identityOf } from './Identity'

afterEach(() => {
  vi.unstubAllGlobals()
})

const reliable: ServiceIdentityInfo = { basis: 'channel_id', confidence: 0.95, reliable: true, reason: 'a channel ID names the programme' }
const low: ServiceIdentityInfo = { basis: 'generic_name', confidence: 0.4, reliable: false, reason: 'the device names the service with a word and a number only' }

const fleet = () =>
  createFakeBackend({
    services: [
      serviceFixture({ id: 'a1', name: 'Jackpot', identity: reliable }),
      serviceFixture({ id: 'b1', name: 'Program 7 @ feed.ts', identity: low }),
      serviceFixture({ id: 'c1', name: 'Dolly' }),
    ],
  })

const rowOf = (name: string) => screen.getByRole('row', { name: new RegExp(name) })

describe('Identity in the service list', () => {
  it('says reliable, low confidence with the reason and a link to Service identity, and a dash when nothing is assessed yet', async () => {
    renderApp('/services', fleet())
    await screen.findByText('Dolly')
    expect(within(rowOf('Jackpot')).getByText('Reliable')).toBeInTheDocument()
    const lowLink = within(rowOf('Program 7')).getByRole('link', { name: /Identity: low confidence \(generated name\)\. the device names the service/ })
    expect(lowLink).toHaveTextContent('Low confidence')
    expect(lowLink).toHaveAttribute('href', '/admin?tab=identity')
    const dolly = rowOf('Dolly')
    expect(within(dolly).queryByText('Reliable')).not.toBeInTheDocument()
    expect(within(dolly).queryByText('Low confidence')).not.toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: 'Identity' })).toBeInTheDocument()
  })

  it('filters to the unreliable ones and keeps the filter in the URL', async () => {
    const user = userEvent.setup()
    const backend = fleet()
    const { router } = renderApp('/services', backend)
    await screen.findByText('Dolly')
    await user.selectOptions(screen.getByLabelText('Identity'), 'unreliable')
    await waitFor(() => { expect(screen.queryByText('Dolly')).not.toBeInTheDocument() })
    expect(screen.getByText('Program 7 @ feed.ts')).toBeInTheDocument()
    expect(screen.queryByText('Jackpot')).not.toBeInTheDocument()
    expect(backend.requests.some((r) => r.path === '/services' && r.query.get('identity') === 'unreliable')).toBe(true)
    expect(router.state.location.search).toMatchObject({ identity: 'unreliable' })
    await user.selectOptions(screen.getByLabelText('Identity'), '')
    await screen.findByText('Dolly')
  })

  it('opens with the filter when the URL has it', async () => {
    renderApp('/services?identity=unreliable', fleet())
    await screen.findByText('Program 7 @ feed.ts')
    expect(screen.queryByText('Dolly')).not.toBeInTheDocument()
    expect(screen.getByLabelText('Identity')).toHaveValue('unreliable')
  })

  it('a channel group speaks with its least reliable instance', async () => {
    renderApp(
      '/services',
      createFakeBackend({
        services: [
          serviceFixture({ id: 'x1', name: 'AP Bot', channelId: 'AP-Bot', identity: reliable }),
          serviceFixture({ id: 'x2', name: 'AP Bot', channelId: 'AP Bot', identity: low }),
        ],
      }),
    )
    await screen.findByText('×2')
    const group = rowOf('AP Bot')
    expect(within(group).getByRole('link', { name: /low confidence/ })).toBeInTheDocument()
  })

  it('identityOf picks the lowest confidence', () => {
    const s = (identity?: ServiceIdentityInfo) => serviceFixture({ id: 'i', name: 'n', ...(identity && { identity }) })
    expect(identityOf([s(reliable), s(low), s()])).toEqual(low)
    expect(identityOf([s()])).toBeUndefined()
  })
})

describe('Identity in the service header', () => {
  it('says how far the identity can be trusted, why, and links to Service identity and to the programme overrides of the service', async () => {
    renderApp('/services/b1', fleet())
    await screen.findByRole('heading', { level: 1, name: 'Program 7 @ feed.ts' })
    const line = document.querySelector('[data-identity-line="low"]') as HTMLElement
    expect(line).toHaveTextContent('Identity: low confidence')
    expect(line).toHaveTextContent('generated name, 40 %')
    expect(line).toHaveTextContent('the device names the service with a word and a number only')
    expect(within(line).getByRole('link', { name: 'Service identity' })).toHaveAttribute('href', '/admin?tab=identity')
    expect(within(line).getByRole('link', { name: 'Programme overrides' })).toHaveAttribute('href', '/admin?tab=programmes&service=b1')
  })

  it('a reliable identity is one short line, an unassessed one has none', async () => {
    renderApp('/services/a1', fleet())
    await screen.findByRole('heading', { level: 1, name: 'Jackpot' })
    const line = document.querySelector('[data-identity-line="reliable"]') as HTMLElement
    expect(line).toHaveTextContent('Identity: reliable')
    expect(line).not.toHaveTextContent('a channel ID names the programme')
  })

  it('has no identity line when the server does not say', async () => {
    renderApp('/services/c1', fleet())
    await screen.findByRole('heading', { level: 1, name: 'Dolly' })
    expect(document.querySelector('[data-identity-line]')).toBeNull()
  })
})
