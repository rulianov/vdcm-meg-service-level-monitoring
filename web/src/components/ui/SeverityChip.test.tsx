import { render, screen } from '@testing-library/react'
import { SEVERITIES, SEVERITY_META } from '@/domain/severity'
import { SeverityChip } from './SeverityChip'

describe('SeverityChip', () => {
  it.each(SEVERITIES)('%s shows label, icon and tone', (severity) => {
    const { container } = render(<SeverityChip severity={severity} />)
    const meta = SEVERITY_META[severity]
    const chip = screen.getByText(meta.label).closest('[data-severity]')
    expect(chip).toHaveAttribute('data-severity', severity)
    expect(chip).toHaveClass(meta.tone)
    expect(container.querySelector(`svg[data-icon="${meta.icon}"]`)).toBeInTheDocument()
  })

  it('has a distinct icon shape per severity', () => {
    expect(new Set(SEVERITIES.map((s) => SEVERITY_META[s].icon)).size).toBe(SEVERITIES.length)
  })

  it('marks acknowledged alarms with a check overlay and an accessible name', () => {
    const { container } = render(<SeverityChip severity="major" acknowledged />)
    expect(container.querySelector('[data-icon="acknowledged"]')).toBeInTheDocument()
    expect(screen.getByText(/acknowledged/)).toHaveClass('sr-only')
  })

  it('does not show the overlay when not acknowledged', () => {
    const { container } = render(<SeverityChip severity="major" />)
    expect(container.querySelector('[data-icon="acknowledged"]')).not.toBeInTheDocument()
  })

  it('shows the flap marker with count and a spoken equivalent', () => {
    render(<SeverityChip severity="minor" flapCount={7} />)
    expect(screen.getByText('↯ 7×')).toBeInTheDocument()
    expect(screen.getByText(/flapped 7 times since it started flapping/)).toBeInTheDocument()
  })
})
