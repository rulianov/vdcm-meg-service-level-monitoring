import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alarmFixture, createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const rowNames = () => screen.getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('link')[0]?.textContent)
const rowOf = (name: string) => screen.getByRole('row', { name: new RegExp(name) })

describe('Device detail: Services tab', () => {
  it('lists the services of this device only, worst first, with health as icon and word', async () => {
    const backend = createFakeBackend(labFleet())
    const { router } = renderApp('/devices/a?tab=services', backend)
    await screen.findByRole('grid', { name: 'Services on this device' })
    await screen.findByText('Skiff Action HD')
    // RTX2 runs on Bravo only.
    expect(rowNames()).toEqual(['Skiff Action HD', 'ULTRA Champions League', 'Halcyon Channel'])
    expect(backend.requests.some((r) => r.path === '/services' && r.query.get('vdcmId') === 'a')).toBe(true)

    expect(within(rowOf('Skiff Action HD')).getByText('ALARM')).toBeInTheDocument()
    expect(within(rowOf('ULTRA')).getByText('WARNING')).toBeInTheDocument()
    expect(within(rowOf('ULTRA')).getByText('PROTECTED')).toBeInTheDocument()
    expect(rowOf('Skiff Action HD')).toHaveTextContent('TS Loss')

    // The name is a real link; Enter on the row opens the same page.
    expect(within(rowOf('Skiff Action HD')).getByRole('link', { name: 'Skiff Action HD' })).toHaveAttribute('href', '/services/s1')
    screen.getByRole('grid', { name: 'Services on this device' }).focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s1') })
  })

  it('says so when no service runs on the device', async () => {
    renderApp('/devices/a?tab=services', createFakeBackend({ ...labFleet(), services: [] }))
    expect(await screen.findByRole('heading', { name: 'No services' })).toBeInTheDocument()
  })

  it('loads more with the cursor', async () => {
    const many = Array.from({ length: 130 }, (_, i) => serviceFixture({ id: `m${String(i).padStart(3, '0')}`, name: `Svc ${String(i).padStart(3, '0')}` }))
    const backend = createFakeBackend({ ...labFleet(), services: many })
    renderApp('/devices/a?tab=services', backend)
    expect(await screen.findByText('Showing 100 of 130')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => { expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument() })
    expect(backend.requests.some((r) => r.path === '/services' && r.query.get('cursor') === '100' && r.query.get('vdcmId') === 'a')).toBe(true)
  })
})

describe('Device detail: Alarms tab', () => {
  it('lists the open alarms of this device, with severity, state and the services they affect', async () => {
    const backend = createFakeBackend(labFleet())
    renderApp('/devices/a?tab=alarms', backend)
    await screen.findByRole('grid', { name: 'Alarms on this device' })
    await screen.findByText('TS Loss')
    // Licensing Warning belongs to Bravo; the cleared one is not open.
    expect(screen.getAllByRole('row').slice(1).map((r) => within(r).getByRole('button').textContent)).toEqual(['TS Loss', 'PTS Error'])
    expect(backend.requests.some((r) => r.path === '/alarms' && r.query.get('vdcmId') === 'a')).toBe(true)

    const loss = rowOf('TS Loss')
    expect(within(loss).getByText('Critical')).toBeInTheDocument()
    expect(within(loss).getByText('Open')).toBeInTheDocument()
    expect(within(loss).getByRole('link', { name: 'Skiff Action HD' })).toHaveAttribute('href', '/services/s1')
    expect(within(rowOf('PTS Error')).getByText('Flapping')).toBeInTheDocument()
  })

  it('filters by state', async () => {
    renderApp('/devices/a?tab=alarms', createFakeBackend(labFleet()))
    await screen.findByText('TS Loss')
    await userEvent.selectOptions(screen.getByLabelText('State'), 'All')
    await screen.findByText('Input bitrate low')
    expect(screen.getAllByRole('row')).toHaveLength(4)
    await userEvent.selectOptions(screen.getByLabelText('State'), 'Cleared')
    await waitFor(() => { expect(screen.queryByText('TS Loss')).not.toBeInTheDocument() })
    expect(rowOf('Input bitrate low')).toHaveTextContent('Cleared (inferred)')
  })

  it('opens the alarm drawer from a row and closes it again', async () => {
    renderApp('/devices/a?tab=alarms', createFakeBackend(labFleet()))
    await userEvent.click(await screen.findByRole('button', { name: 'TS Loss' }))
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    expect(await within(drawer).findByRole('region', { hidden: true, name: 'Affected services' })).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('shows good news when nothing is open, and loads more with the cursor', async () => {
    renderApp('/devices/a?tab=alarms', createFakeBackend({ ...labFleet(), alarms: [] }))
    expect(await screen.findByRole('heading', { name: 'No open alarms' })).toBeInTheDocument()
    vi.unstubAllGlobals()
    document.body.innerHTML = ''

    const many = Array.from({ length: 130 }, (_, i) => alarmFixture({ id: `x${String(i).padStart(3, '0')}`, name: `Alarm ${String(i).padStart(3, '0')}` }))
    const backend = createFakeBackend({ ...labFleet(), alarms: many })
    renderApp('/devices/a?tab=alarms', backend)
    expect(await screen.findByText('Showing 100 of 130')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => { expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument() })
    expect(backend.requests.some((r) => r.path === '/alarms' && r.query.get('cursor') === '100')).toBe(true)
  })
})
