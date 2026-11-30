import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Backup rule setting', () => {
  it('shows the default mode and explains the three modes', async () => {
    renderApp('/admin?tab=backup-rule', createFakeBackend({ role: 'admin' }))
    const failover = await screen.findByRole('radio', { name: /Only when the backup actually carries the service/ })
    expect(failover).toBeChecked()
    expect(screen.getByText('(default)')).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Whenever any backup leg or backup input is active/ })).not.toBeChecked()
    expect(screen.getByRole('radio', { name: /Never from the path/ })).not.toBeChecked()
    expect(screen.getAllByText(/hot standby/).length).toBeGreaterThan(0)
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  })

  it('saves a change, refreshes the services and keeps the new value', async () => {
    const backend = createFakeBackend({ role: 'admin' })
    const user = userEvent.setup()
    renderApp('/admin?tab=backup-rule', backend)
    await user.click(await screen.findByRole('radio', { name: /Never from the path/ }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(backend.find('PUT', /^\/settings\/protection$/)).toHaveLength(1) })
    expect(backend.find('PUT', /^\/settings\/protection$/)[0]?.body).toEqual({ mode: 'off' })
    expect(await screen.findByText(/Saved\. Services follow the new rule/)).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Never from the path/ })).toBeChecked()
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    expect(screen.getByText(/by admin/)).toBeInTheDocument()
  })

  it('discards an unsaved choice', async () => {
    const user = userEvent.setup()
    renderApp('/admin?tab=backup-rule', createFakeBackend({ role: 'admin', protectionSetting: { mode: 'any_backup' } }))
    expect(await screen.findByRole('radio', { name: /Whenever any backup leg/ })).toBeChecked()
    await user.click(screen.getByRole('radio', { name: /Only when the backup actually carries/ }))
    await user.click(screen.getByRole('button', { name: 'Discard changes' }))
    expect(screen.getByRole('radio', { name: /Whenever any backup leg/ })).toBeChecked()
  })

  it('says so when the setting cannot be read', async () => {
    const backend = createFakeBackend({ role: 'admin' })
    const real = backend.fetch.getMockImplementation()
    backend.fetch.mockImplementation((input, init) =>
      (input instanceof Request ? input.url : String(input)).includes('/settings/protection')
        ? Promise.resolve(new Response(JSON.stringify({ title: '500', status: 500, detail: 'boom' }), { status: 500, headers: { 'Content-Type': 'application/problem+json' } }))
        : (real?.(input, init) ?? Promise.reject(new Error('no impl'))),
    )
    renderApp('/admin?tab=backup-rule', backend)
    expect(await screen.findByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })

  it('is for administrators only', async () => {
    renderApp('/admin?tab=backup-rule', createFakeBackend({ role: 'engineer' }))
    await screen.findByRole('heading', { name: 'Admin' })
    expect(screen.queryByRole('tab', { name: 'Backup rule' })).not.toBeInTheDocument()
  })
})
