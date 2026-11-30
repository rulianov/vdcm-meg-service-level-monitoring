import { render, screen } from '@testing-library/react'
import { FunctionChips } from './parts'

const many = ['protocol_conversion', 'transcode', 'abr', 'hls', 'dash', 'cmaf']

describe('FunctionChips', () => {
  it('shows every chip when no limit is given (service header)', () => {
    render(<FunctionChips functions={many} />)
    expect(screen.getAllByText(/^(PC|XC|ABR|HLS|DASH|CMAF)$/)).toHaveLength(6)
    expect(screen.queryByText(/^\+/)).toBeNull()
  })

  it('shows every chip when the list fits the limit', () => {
    render(<FunctionChips functions={many.slice(0, 4)} max={4} />)
    expect(screen.getAllByText(/^(PC|XC|ABR|HLS)$/)).toHaveLength(4)
    expect(screen.queryByText(/^\+/)).toBeNull()
  })

  it('folds the rest into one +N chip with the names in its tooltip', () => {
    render(<FunctionChips functions={many} max={4} />)
    // 3 chips plus "+3": never more than `max` chips in the row.
    expect(screen.getAllByText(/^(PC|XC|ABR)$/)).toHaveLength(3)
    const more = screen.getByText('+3')
    expect(more).toHaveAttribute('title', 'HLS packaging, DASH packaging, CMAF packaging')
    expect(screen.queryByText('DASH')).toBeNull()
  })

  it('shows a dash when there are no functions', () => {
    render(<FunctionChips functions={[]} max={4} />)
    expect(screen.getByText('–')).toBeInTheDocument()
  })
})
