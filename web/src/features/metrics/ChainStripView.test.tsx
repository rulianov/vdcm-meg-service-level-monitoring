import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { StripRow } from './chainStrip'
import { ChainStrip, Sparkline, type ChainStripProps } from './ChainStripView'

const row: StripRow = {
  entityId: 'e1',
  vdcmName: 'xCoder 01',
  label: 'Input A',
  kindLabel: 'Input',
  hop: { key: 'stage:0', label: 'xCoder 01', order: 0 },
  carrying: true,
  colour: 'var(--hop-1)',
  style: { width: 2 },
  shape: 'circle',
  cells: {
    bitrate: { kind: 'bitrate', title: 'TS bitrate', text: '8 Mb/s', bad: false, reason: '', spark: [[0, 8e6], [60, 7e6]], summary: 'TS bitrate 8 Mb/s' },
    cc: { kind: 'cc', title: 'CC errors', text: '3', bad: true, reason: '3 CC errors in range', summary: 'CC errors 3 CC errors in range' },
  },
}
const props: ChainStripProps = { id: 'chain', rows: [row], loading: false, failed: false, stale: false, targetOf: () => ({ kind: 'section' }), onPick: vi.fn() }

describe('ChainStrip', () => {
  it('lists the blocks in an ordered list and each value as a button that reports what was picked', async () => {
    const onPick = vi.fn()
    render(<ChainStrip {...props} onPick={onPick} />)
    expect(screen.getByRole('region', { name: 'Signal chain' })).toBeInTheDocument()
    const list = screen.getByRole('list', { name: 'Blocks of the signal chain, in path order' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(1)
    await userEvent.click(screen.getByRole('button', { name: /CC errors 3 CC errors in range/ }))
    expect(onPick).toHaveBeenCalledWith(row, 'cc', { kind: 'section' })
  })

  it('shows a bad value with an icon and the reason in words, a fine one with neither', () => {
    render(<ChainStrip {...props} />)
    const bad = screen.getByRole('button', { name: /CC errors/ })
    expect(bad).toHaveTextContent('3 CC errors in range')
    expect(bad.querySelector('svg')).not.toBeNull()
    const fine = screen.getByRole('button', { name: /TS bitrate/ })
    expect(fine.querySelector('svg:not([data-sparkline])')).toBeNull()
  })

  it('shows a loading placeholder while there are no rows, and keeps the rows (dimmed, busy) while refetching', () => {
    const { rerender } = render(<ChainStrip {...props} rows={[]} loading />)
    expect(screen.getByRole('status', { name: '' })).toHaveTextContent('Loading the signal chain')
    rerender(<ChainStrip {...props} stale />)
    expect(screen.getByRole('list').parentElement).toHaveAttribute('aria-busy', 'true')
  })

  it('says what is missing when the numbers failed to load', () => {
    render(<ChainStrip {...props} failed />)
    expect(screen.getByText(/could not be loaded, so only the alarms/)).toBeInTheDocument()
  })
})

describe('Sparkline', () => {
  const style = { width: 2 }
  it('draws from zero, breaks at a gap, and draws nothing without a value', () => {
    const { container, rerender } = render(<Sparkline points={[[0, 10], [60, null], [120, 5], [180, 10]]} colour="var(--hop-1)" style={style} />)
    const d = container.querySelector('path')?.getAttribute('d') ?? ''
    expect(d.match(/M/g)).toHaveLength(2) // the null splits the line
    expect(d).toContain('L')
    rerender(<Sparkline points={[[0, null]]} colour="var(--hop-1)" style={style} />)
    expect(container.querySelector('svg')).toBeNull()
  })

  it('dashes the line of a standby leg and marks a single sample with a dot', () => {
    const { container } = render(<Sparkline points={[[0, 4]]} colour="var(--hop-2)" style={{ width: 1, dash: [6, 4] }} />)
    expect(container.querySelector('path')).toHaveAttribute('stroke-dasharray', '6 4')
    expect(container.querySelector('circle')).not.toBeNull()
  })
})
