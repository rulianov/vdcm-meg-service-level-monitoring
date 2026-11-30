import { render, screen } from '@testing-library/react'
import { HEALTH_META, HEALTH_STATES } from '@/domain/health'
import { ProtectedChip, StateBadge } from './StateBadge'

describe('StateBadge', () => {
  it.each(HEALTH_STATES)('%s shows a text label, an icon and a tone class', (state) => {
    const { container } = render(<StateBadge state={state} />)
    const meta = HEALTH_META[state]
    const badge = screen.getByText(meta.label).closest('[data-state]')
    expect(badge).toHaveAttribute('data-state', state)
    expect(badge).toHaveClass(meta.tone)
    expect(container.querySelector(`svg[data-icon="${meta.icon}"]`)).toBeInTheDocument()
    expect(badge).toHaveAttribute('title', meta.meaning)
  })

  it('uses a different icon shape and label for every state (never colour alone)', () => {
    expect(new Set(HEALTH_STATES.map((s) => HEALTH_META[s].icon)).size).toBe(HEALTH_STATES.length)
    expect(new Set(HEALTH_STATES.map((s) => HEALTH_META[s].label)).size).toBe(HEALTH_STATES.length)
  })

  it('labels follow the spec (MAINTENANCE reads MAINT)', () => {
    render(<StateBadge state="MAINTENANCE" />)
    expect(screen.getByText('MAINT')).toBeInTheDocument()
  })

  it('hides decorative icons from assistive technology', () => {
    const { container } = render(<StateBadge state="ALARM" />)
    expect(container.querySelector('svg')).toHaveAttribute('aria-hidden', 'true')
  })
})

describe('ProtectedChip', () => {
  it('shows shield icon and PROTECTED text', () => {
    const { container } = render(<ProtectedChip />)
    expect(screen.getByText('PROTECTED')).toBeInTheDocument()
    expect(container.querySelector('[data-icon="shield"]')).toBeInTheDocument()
  })
})
