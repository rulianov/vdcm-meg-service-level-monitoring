import { render, screen } from '@testing-library/react'
import { Skeleton, SkeletonRows } from './Skeleton'

describe('Skeleton', () => {
  it('is hidden from assistive technology', () => {
    const { container } = render(<Skeleton className="h-3" />)
    expect(container.firstElementChild).toHaveAttribute('aria-hidden', 'true')
  })

  it('SkeletonRows announces loading once and draws the requested rows', () => {
    const { container } = render(<SkeletonRows rows={4} label="Loading services" />)
    expect(screen.getByRole('status')).toHaveAttribute('aria-busy', 'true')
    expect(screen.getByText('Loading services…')).toBeInTheDocument()
    expect(container.querySelectorAll('[data-skeleton]').length).toBe(4 * 4)
  })

  it('does not animate (no looping motion)', () => {
    const { container } = render(<SkeletonRows />)
    expect(container.innerHTML).not.toMatch(/animate-/)
  })
})
