import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { FilterBar, type FilterDef, type FilterValue } from './FilterBar'

const filters: FilterDef[] = [
  {
    kind: 'select',
    id: 'state',
    label: 'State',
    options: [
      { value: 'ALARM', label: 'ALARM' },
      { value: 'WARNING', label: 'WARNING' },
    ],
  },
  { kind: 'toggle', id: 'unacked', label: 'Unacked' },
]

describe('FilterBar', () => {
  it('is a labelled group', () => {
    render(<FilterBar filters={filters} value={{}} onChange={() => undefined} />)
    expect(screen.getByRole('group', { name: 'Filters' })).toBeInTheDocument()
  })

  it('adds an option through the keyboard-operable menu', async () => {
    const onChange = vi.fn()
    const user = userEvent.setup()
    render(<FilterBar filters={filters} value={{}} onChange={onChange} />)
    screen.getByRole('button', { name: /State/ }).focus()
    await user.keyboard('{Enter}')
    await user.click(await screen.findByRole('menuitemcheckbox', { name: 'WARNING' }))
    expect(onChange).toHaveBeenCalledWith({ state: ['WARNING'] })
  })

  it('shows active values as removable chips with accessible names', async () => {
    const onChange = vi.fn()
    const value: FilterValue = { state: ['ALARM', 'WARNING'] }
    render(<FilterBar filters={filters} value={value} onChange={onChange} />)
    await userEvent.click(screen.getByRole('button', { name: 'Remove filter State: ALARM' }))
    expect(onChange).toHaveBeenCalledWith({ state: ['WARNING'] })
  })

  it('drops the key when the last value is removed', async () => {
    const onChange = vi.fn()
    render(<FilterBar filters={filters} value={{ state: ['ALARM'] }} onChange={onChange} />)
    await userEvent.click(screen.getByRole('button', { name: 'Remove filter State: ALARM' }))
    expect(onChange).toHaveBeenCalledWith({})
  })

  it('toggle chips expose aria-pressed and flip', async () => {
    const onChange = vi.fn()
    const { rerender } = render(<FilterBar filters={filters} value={{}} onChange={onChange} />)
    const toggle = screen.getByRole('button', { name: 'Unacked' })
    expect(toggle).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(toggle)
    expect(onChange).toHaveBeenLastCalledWith({ unacked: ['on'] })
    rerender(<FilterBar filters={filters} value={{ unacked: ['on'] }} onChange={onChange} />)
    expect(screen.getByRole('button', { name: 'Unacked' })).toHaveAttribute('aria-pressed', 'true')
  })

  it('clears everything with Clear all', async () => {
    const onChange = vi.fn()
    render(<FilterBar filters={filters} value={{ state: ['ALARM'], unacked: ['on'] }} onChange={onChange} />)
    await userEvent.click(screen.getByRole('button', { name: 'Clear all' }))
    expect(onChange).toHaveBeenCalledWith({})
  })

  it('hides Clear all when nothing is active', () => {
    render(<FilterBar filters={filters} value={{}} onChange={() => undefined} />)
    expect(screen.queryByRole('button', { name: 'Clear all' })).not.toBeInTheDocument()
  })
})
