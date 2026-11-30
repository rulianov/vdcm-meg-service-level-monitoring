import { render, screen } from '@testing-library/react'
import { LiveIndicator, type LiveStatus } from './LiveIndicator'

describe('LiveIndicator', () => {
  it.each([
    ['live', 'Live', 'tone-ok'],
    ['reconnecting', 'Reconnecting…', 'tone-warning'],
    ['polling', 'Polling', 'tone-info'],
    ['stale', 'Stale', 'tone-unknown'],
  ] as [LiveStatus, string, string][])('%s shows text, icon and tone', (status, label, tone) => {
    const { container } = render(<LiveIndicator status={status} />)
    const el = screen.getByRole('status')
    expect(el).toHaveTextContent(label)
    expect(el).toHaveClass(tone)
    expect(el).toHaveAttribute('data-status', status)
    expect(container.querySelector(`svg[data-icon="${status}"]`)).toBeInTheDocument()
  })

  it('has a distinct icon per status', () => {
    const icons = (['live', 'reconnecting', 'polling', 'stale'] as const).map((s) => {
      const { container, unmount } = render(<LiveIndicator status={s} />)
      const icon = container.querySelector('svg')?.innerHTML
      unmount()
      return icon
    })
    expect(new Set(icons).size).toBe(4)
  })

  it('shows optional detail such as the data age', () => {
    render(<LiveIndicator status="stale" detail="2 min" />)
    expect(screen.getByRole('status')).toHaveTextContent('Stale2 min')
  })
})
