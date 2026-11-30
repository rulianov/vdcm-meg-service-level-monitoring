import { render, screen } from '@testing-library/react'
import { EmptyState } from './EmptyState'

describe('EmptyState', () => {
  it('shows icon, title and description', () => {
    const { container } = render(<EmptyState title="Not implemented yet" description="Coming later." />)
    expect(screen.getByRole('heading', { name: 'Not implemented yet' })).toBeInTheDocument()
    expect(screen.getByText('Coming later.')).toBeInTheDocument()
    expect(container.querySelector('svg[aria-hidden="true"]')).toBeInTheDocument()
  })

  it.each([
    ['neutral', 'status', 'inbox'],
    ['ok', 'status', 'circle-check'],
    ['error', 'alert', 'triangle-alert'],
  ] as const)('%s tone uses role %s and icon %s', (tone, role, icon) => {
    const { container } = render(<EmptyState tone={tone} title="T" />)
    expect(screen.getByRole(role)).toHaveAttribute('data-tone', tone)
    expect(container.querySelector(`[data-icon="${icon}"]`)).toBeInTheDocument()
  })

  it('renders an action', () => {
    render(<EmptyState title="T" action={<button>Retry</button>} />)
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })
})
