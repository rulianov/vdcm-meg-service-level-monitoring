import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Role } from '@/domain/roles'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'
import { labFleet } from '@/test/readFixtures'

afterEach(() => {
  vi.unstubAllGlobals()
})

const backend = (role: Role = 'admin') => createFakeBackend({ ...labFleet(), role })

describe('Thumbnail settings', () => {
  it('shows the defaults and saves a change', async () => {
    const b = backend()
    const user = userEvent.setup()
    renderApp('/admin?tab=thumbnails', b)
    const refresh = await screen.findByRole('spinbutton', { name: 'Refresh every (seconds)' })
    expect(refresh).toHaveValue(5)
    expect(screen.getByRole('checkbox', { name: 'Live thumbnails are on' })).toBeChecked()
    expect(screen.getByRole('spinbutton', { name: 'Captures at the same time per device' })).toHaveValue(4)
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()

    await user.clear(refresh)
    await user.type(refresh, '10')
    await user.click(screen.getByRole('checkbox', { name: 'Live thumbnails are on' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(b.find('PUT', /^\/settings\/thumbnails$/)).toHaveLength(1) })
    expect(b.find('PUT', /^\/settings\/thumbnails$/)[0]?.body).toEqual({ enabled: false, refreshSeconds: 10, maxPerDevice: 4 })
    expect(await screen.findByText(/Saved\. Pages pick it up within seconds\./)).toBeInTheDocument()
  })

  it('refuses values outside the limits before sending anything', async () => {
    const b = backend()
    const user = userEvent.setup()
    renderApp('/admin?tab=thumbnails', b)
    const refresh = await screen.findByRole('spinbutton', { name: 'Refresh every (seconds)' })
    await user.clear(refresh)
    await user.type(refresh, '1')
    expect(refresh).toBeInvalid()
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    const perDevice = screen.getByRole('spinbutton', { name: 'Captures at the same time per device' })
    await user.clear(perDevice)
    await user.type(perDevice, '9')
    expect(perDevice).toBeInvalid()
    expect(b.find('PUT', /thumbnails/)).toHaveLength(0)
  })

  it('is for administrators only', async () => {
    renderApp('/admin?tab=thumbnails', backend('engineer'))
    await screen.findByRole('heading', { name: 'Admin' })
    expect(screen.queryByRole('tab', { name: 'Thumbnails' })).not.toBeInTheDocument()
  })
})
