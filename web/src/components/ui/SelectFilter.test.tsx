import { render, screen } from '@testing-library/react'
import { SelectFilter } from './SelectFilter'

const options = [
  { value: 'a', label: 'Alpha' },
  { value: 'long', label: 'edge-transcoder-frankfurt-rack-12-slot-4-primary.broadcast.corp.example.internal' },
]

describe('SelectFilter', () => {
  it('is allowed to shrink below its longest option, so a long name cannot widen the page', () => {
    render(<SelectFilter label="Device" anyLabel="All devices" value="" options={options} onChange={() => undefined} />)
    const select = screen.getByRole('combobox', { name: 'Device' })
    expect(select).toHaveClass('min-w-0', 'truncate')
    expect(select.parentElement).toHaveClass('max-w-full', 'min-w-0')
  })

  it('has the chosen option as its tooltip, for the text that does not fit', () => {
    const { rerender } = render(<SelectFilter label="Device" anyLabel="All devices" value="" options={options} onChange={() => undefined} />)
    expect(screen.getByRole('combobox', { name: 'Device' })).toHaveAttribute('title', 'All devices')
    rerender(<SelectFilter label="Device" anyLabel="All devices" value="long" options={options} onChange={() => undefined} />)
    expect(screen.getByRole('combobox', { name: 'Device' })).toHaveAttribute('title', options[1]?.label)
  })
})
