import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ComponentProps } from 'react'
import { ShareChart } from './ShareChart'
import type { ChartSeries } from './series'

const line = (id: string, label: string, values: number[], extra: Partial<ChartSeries> = {}): ChartSeries => ({ id, label, points: values.map((v, i) => [i * 60, v] as const), ...extra })
const series = [line('a', 'xCoder-03 › Input · ← 192.0.2.16', [0, 2, 0, 6]), line('b', 'xCoder-04 › Input · ← 192.0.2.17', [1, 0, 1, 0]), line('c', 'MUX 01 › Output A · → cam-1', [0, 0, 0, 0])]
const show = (props: Partial<ComponentProps<typeof ShareChart>> = {}) => render(<ShareChart title="Lost / TS" unit="packets" series={series} status="ready" {...props} />)

describe('ShareChart', () => {
  it('shows the total in the middle of the ring and a ranked list with count and percent for each line', () => {
    show()
    const chart = screen.getByRole('img', { name: /Lost \/ TS: 10 packets in the range, shared by 2 of 3 lines/ })
    expect(chart).toHaveTextContent('10')
    const list = screen.getByRole('list', { name: 'Lost / TS, ranked' })
    const items = within(list).getAllByRole('listitem')
    expect(items).toHaveLength(2) // the line with nothing lost has no slice
    expect(items[0]).toHaveTextContent('1')
    expect(items[0]).toHaveTextContent('xCoder-03 › Input · ← 192.0.2.16')
    expect(items[0]).toHaveTextContent('8')
    expect(items[0]).toHaveTextContent('80 %')
    expect(items[1]).toHaveTextContent('2')
    expect(items[1]).toHaveTextContent('20 %')
    expect(chart.querySelectorAll('[data-slice]')).toHaveLength(2)
  })

  it('says over what: the unit and the whole range', () => {
    show()
    expect(screen.getByRole('region', { name: 'Lost / TS' })).toHaveTextContent('packets over the range')
  })

  it('carries the context line', () => {
    show({ context: { protocol: 'srt', direction: 'in', connections: 3, devices: 2 } })
    expect(screen.getByRole('group', { name: 'Chart context' })).toHaveTextContent('[SRT] [IN] · 3 connections · 2 devices')
  })

  it('folds the tail into "Other" and keeps the colour of a line that has its own', () => {
    const many = Array.from({ length: 6 }, (_, i) => line(`s${String(i)}`, `Line ${String(i)}`, [10 - i], i === 0 ? { colour: 'var(--series-5)' } : {}))
    show({ series: many, maxSlices: 3 })
    const items = within(screen.getByRole('list', { name: 'Lost / TS, ranked' })).getAllByRole('listitem')
    expect(items).toHaveLength(3)
    expect(items[2]).toHaveTextContent('Other (4)')
    expect(screen.getByRole('img').querySelector<SVGPathElement>('[data-slice="s0"]')?.style.fill).toBe('var(--series-5)')
  })

  it('calls onFocusSeries for a ranked entry, with the id of the line, and not for "Other"', async () => {
    const onFocusSeries = vi.fn()
    const many = Array.from({ length: 6 }, (_, i) => line(`s${String(i)}`, `Line ${String(i)}`, [10 - i]))
    show({ series: many, maxSlices: 3, onFocusSeries, focusedId: 's1' })
    const first = screen.getByRole('button', { name: /^1\. Line 0: 10 packets, \d+ %\. Show this line only/ })
    await userEvent.click(first)
    expect(onFocusSeries).toHaveBeenCalledWith('s0')
    expect(screen.getByRole('button', { name: /^2\. Line 1/ })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByRole('button', { name: /Other/ })).not.toBeInTheDocument()
    screen.getByRole('button', { name: /^2\. Line 1/ }).focus()
    await userEvent.keyboard('{Enter}')
    expect(onFocusSeries).toHaveBeenLastCalledWith('s1')
  })

  it('says so when the counters did not move, and when there is no history', () => {
    const { rerender } = show({ series: [line('a', 'A', [0, 0, 0])] })
    expect(screen.getByText('No packets in this range')).toBeInTheDocument()
    rerender(<ShareChart title="Lost / TS" unit="packets" series={[]} status="ready" />)
    expect(screen.getByText('History unavailable')).toBeInTheDocument()
    rerender(<ShareChart title="Lost / TS" unit="packets" series={[]} status="error" problem="srt.lost on xCoder-03: the metrics store did not answer" />)
    expect(screen.getByText(/srt.lost on xCoder-03/)).toBeInTheDocument()
    rerender(<ShareChart title="Lost / TS" unit="packets" series={[]} status="loading" />)
    expect(screen.getByText('Loading Lost / TS…')).toBeInTheDocument()
  })

  it('dims the chart while a refetch keeps its frame', () => {
    show({ stale: true })
    expect(screen.getByRole('region', { name: 'Lost / TS' }).querySelector('.opacity-60')).not.toBeNull()
  })
})
