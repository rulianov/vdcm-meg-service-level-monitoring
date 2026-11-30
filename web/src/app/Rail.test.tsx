import { render, screen } from '@testing-library/react'
import { RouterProvider, createMemoryHistory, createRootRoute, createRouter } from '@tanstack/react-router'
import type { Role } from '@/domain/roles'
import { Rail } from './Rail'
import type { NavId } from './nav'

async function renderRail(role: Role, collapsed = false, badges?: Partial<Record<NavId, number>>) {
  const rootRoute = createRootRoute({ component: () => <Rail role={role} collapsed={collapsed} badges={badges} /> })
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ['/'] }) })
  render(<RouterProvider router={router} />)
  await screen.findByRole('navigation', { name: 'Primary' })
}

const names = () => screen.getAllByRole('link').map((l) => l.getAttribute('aria-label') ?? l.textContent)

describe('Rail', () => {
  it('shows the pages a viewer may see and hides the rest', async () => {
    await renderRail('viewer')
    expect(names()).toEqual(['Overview', 'Services', 'Alarms', 'Devices', 'Reports'])
  })

  it('adds Notifications for operators', async () => {
    await renderRail('operator')
    expect(names()).toContain('Notifications')
    expect(names()).not.toContain('Admin')
  })

  it.each(['engineer', 'admin'] as const)('%s sees every page', async (role) => {
    await renderRail(role)
    expect(names()).toEqual(['Overview', 'Services', 'Alarms', 'Devices', 'Reports', 'Upgrades', 'Notifications', 'Admin', 'Alarm audit'])
  })

  it('collapsed rail keeps accessible names and is 56 px (w-14)', async () => {
    await renderRail('admin', true)
    expect(screen.getByRole('link', { name: 'Alarms' })).toBeInTheDocument()
    expect(screen.getByRole('navigation', { name: 'Primary' })).toHaveClass('w-14')
    expect(screen.queryByText('Alarms')).not.toBeInTheDocument()
  })

  it('expanded rail is 220 px (lg:w-55) from the lg breakpoint and shows labels', async () => {
    await renderRail('admin', false)
    expect(screen.getByRole('navigation', { name: 'Primary' })).toHaveClass('lg:w-55')
    expect(screen.getByText('Alarms')).toBeInTheDocument()
  })

  it('expanded rail is the 56 px rail below the lg breakpoint, labels stay for assistive technology', async () => {
    await renderRail('admin', false, { alarms: 12 })
    expect(screen.getByRole('navigation', { name: 'Primary' })).toHaveClass('w-14')
    expect(screen.getByText('Alarms')).toHaveClass('max-lg:sr-only')
    // The badge moves onto the icon, as in the collapsed rail, and the name still has the label and the count.
    expect(screen.getByRole('link', { name: /Alarms/ })).toHaveTextContent('12')
    expect(screen.getByText('12')).toHaveClass('max-lg:absolute')
  })

  it('marks the current page', async () => {
    await renderRail('viewer')
    expect(screen.getByRole('link', { name: 'Overview' })).toHaveAttribute('aria-current', 'page')
    expect(screen.getByRole('link', { name: 'Alarms' })).not.toHaveAttribute('aria-current')
  })

  it('shows a badge only for a positive count', async () => {
    await renderRail('admin', false, { alarms: 12, devices: 0 })
    expect(screen.getByRole('link', { name: /Alarms/ })).toHaveTextContent('12')
    expect(screen.getByRole('link', { name: /Devices/ })).not.toHaveTextContent('0')
  })
})
