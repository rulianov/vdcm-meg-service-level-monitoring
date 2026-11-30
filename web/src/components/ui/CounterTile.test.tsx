import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { CounterTile } from './CounterTile'

describe('CounterTile', () => {
  it('groups thousands with a no-break space', () => {
    const { container } = render(<CounterTile label="Services" value={1248} />)
    expect(container.querySelector('[data-value]')?.textContent).toBe('1\u00a0248')
  })

  it('shows an en dash, never 0, when the value is unknown', () => {
    const { container } = render(<CounterTile label="Services" value={null} />)
    const value = container.querySelector('[data-value]')
    expect(value).toHaveTextContent('–')
    expect(value).not.toHaveTextContent('0')
    expect(screen.getByText('no data')).toBeInTheDocument()
  })

  it('shows 0 when the value really is zero', () => {
    const { container } = render(<CounterTile label="Alarm" value={0} state="ALARM" />)
    expect(container.querySelector('[data-value]')).toHaveTextContent('0')
  })

  it('adds the state icon and tone for state tiles', () => {
    const { container } = render(<CounterTile label="ALARM" value={7} state="ALARM" detail="2 unacked" />)
    expect(container.querySelector('[data-icon="octagon-x"]')).toBeInTheDocument()
    expect(container.firstElementChild).toHaveClass('tone-alarm')
    expect(screen.getByText('2 unacked')).toBeInTheDocument()
  })

  it('acts as a toggle button with an accessible name when selectable', async () => {
    const onSelect = vi.fn()
    render(<CounterTile label="ALARM" value={7} state="ALARM" onSelect={onSelect} selected />)
    const tile = screen.getByRole('button', { name: /ALARM.*7/ })
    expect(tile).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(tile)
    expect(onSelect).toHaveBeenCalledTimes(1)
  })

  it('is not a button without onSelect', () => {
    render(<CounterTile label="Services" value={5} />)
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })
})

describe('CounterTile as a link', () => {
  it('renders through the render prop with its classes and content', () => {
    render(
      <CounterTile
        label="ALARM"
        value={21}
        state="ALARM"
        render={({ className, children }) => (
          <a href="/services?state=ALARM" className={className}>
            {children}
          </a>
        )}
      />,
    )
    const link = screen.getByRole('link', { name: /ALARM/ })
    expect(link).toHaveAttribute('href', '/services?state=ALARM')
    expect(link).toHaveTextContent('21')
    expect(link).toHaveClass('tone-alarm')
  })
})
