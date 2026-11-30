import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ComponentProps } from 'react'
import { caller, client, connectionSeries, MUX_01, points, XCODER_03, XCODER_04 } from '@/test/connectionFixtures'
import { ConnectionRoster } from './ConnectionRoster'
import { buildRoster } from './roster'

const rows = buildRoster(
  [
    connectionSeries({ metric: 'srt.connected', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, () => 1) }),
    connectionSeries({ metric: 'srt.bitrate', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, (i) => (i + 1) * 1e6) }),
    connectionSeries({ metric: 'srt.rtt', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, () => 24) }),
    connectionSeries({ metric: 'srt.lost', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, (i) => (i === 2 ? 12 : 0)), kind: 'events' }),
    connectionSeries({ metric: 'srt.connected', entity: XCODER_04, labels: caller('192.0.2.17'), points: points(5, () => 0) }),
    connectionSeries({ metric: 'srt.bitrate', entity: MUX_01, labels: client('192.0.2.4', 'cam-1'), points: points(3, () => 2e6) }),
  ],
  { addressOf: (id) => (id === 'e-in-3' ? ':25005' : undefined) },
)

const show = (props: Partial<ComponentProps<typeof ConnectionRoster>> = {}) => render(<ConnectionRoster rows={rows} title="SRT connections" {...props} />)

describe('ConnectionRoster', () => {
  it('lists a row for each connection with device, block, address, far end, state, bit rate, loss and RTT', () => {
    show()
    const list = screen.getByRole('list', { name: /SRT connections, one row for each/ })
    expect(within(list).getAllByRole('listitem')).toHaveLength(3)
    const first = within(list).getByRole('group', { name: /xCoder-03 › Input :25005, ← 192.0.2.16, Up, 5 Mb\/s, 12 packets lost in range, RTT 24 ms/ })
    expect(first).toHaveTextContent('Up')
    expect(first).toHaveTextContent('5 Mb/s')
    expect(first).toHaveTextContent('12 packets')
    expect(first).toHaveTextContent('24 ms')
    expect(screen.getByText('3 connections')).toBeInTheDocument()
  })

  it('writes the state out with an icon, and marks loss with an icon and the number, not colour alone', () => {
    show()
    const down = screen.getByRole('group', { name: /xCoder-04 › Input, ← 192.0.2.17, Down/ })
    expect(down).toHaveTextContent('Down')
    expect(down.querySelector('svg')).not.toBeNull()
    const lossy = screen.getByRole('group', { name: /xCoder-03/ })
    expect(lossy.querySelector('.text-state-warning')).toHaveTextContent('12 packets')
    expect(lossy.querySelector('.text-state-warning svg')).not.toBeNull()
  })

  it('shows blank values as a dash, not zero', () => {
    show()
    const mux = screen.getByRole('group', { name: /MUX 01 › Output A/ })
    expect(mux).not.toHaveTextContent('0 packets')
    expect(mux).toHaveTextContent('–')
  })

  it('draws a bit rate trend only when there are samples to draw', () => {
    show()
    expect(screen.getByRole('group', { name: /xCoder-03/ }).querySelector('[data-spark]')).not.toBeNull()
    expect(screen.getByRole('group', { name: /xCoder-04/ }).querySelector('[data-spark]')).toBeNull()
  })

  it('filters on click, clears on a second press, and on Enter and Space', async () => {
    const onFilter = vi.fn()
    const { rerender } = show({ onFilter })
    const row = screen.getByRole('button', { name: /xCoder-03 › Input :25005/ })
    expect(row).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(row)
    expect(onFilter).toHaveBeenLastCalledWith(rows.find((r) => r.device === 'xCoder-03')?.key)
    // The owner says it is filtered: the row is pressed and pressing it again clears.
    const key = rows.find((r) => r.device === 'xCoder-03')?.key ?? ''
    rerender(<ConnectionRoster rows={rows} title="SRT connections" onFilter={onFilter} activeKey={key} />)
    expect(screen.getByRole('button', { name: /xCoder-03 › Input :25005/ })).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(screen.getByRole('button', { name: /xCoder-03 › Input :25005/ }))
    expect(onFilter).toHaveBeenLastCalledWith(null)
    onFilter.mockClear()
    screen.getByRole('button', { name: /MUX 01/ }).focus()
    await userEvent.keyboard('{Enter}')
    await userEvent.keyboard(' ')
    expect(onFilter).toHaveBeenCalledTimes(2)
    expect(onFilter).toHaveBeenCalledWith(rows.find((r) => r.device === 'MUX 01')?.key)
  })

  it('offers "Show all connections" while filtered', async () => {
    const onFilter = vi.fn()
    show({ onFilter, activeKey: rows[0]?.key ?? '' })
    await userEvent.click(screen.getByRole('button', { name: 'Show all connections' }))
    expect(onFilter).toHaveBeenCalledWith(null)
  })

  it('draws the dot in the colour the section gives the connection, which is the colour of its lines in the charts', () => {
    const colours = new Map(rows.map((r, i) => [r.key, `var(--series-${String(i + 4)})`]))
    show({ colours })
    const dots = screen.getAllByRole('group').map((g) => g.querySelector<HTMLElement>('.rounded-full')?.style.background)
    expect(dots).toEqual(rows.map((r) => colours.get(r.key)))
  })

  it('has no buttons when it is read only', () => {
    show()
    expect(screen.queryAllByRole('button')).toHaveLength(0)
  })

  it('turns each row into a card on a phone: the labels of the values are shown and the grid columns only apply from md up', () => {
    show({ onFilter: vi.fn() })
    const row = screen.getByRole('button', { name: /xCoder-03/ })
    expect(row.className).toContain('grid-cols-1')
    expect(row.className).toContain('md:grid-cols-')
    // Each value carries its name; on a wide screen the column header says it and the name is spoken only.
    const names = [...row.querySelectorAll('.md\\:sr-only')].map((n) => n.textContent)
    expect(names).toEqual(['Address', 'State', 'Bit rate', 'Lost', 'RTT', 'Trend'])
  })

  it('has loading, error and empty states', () => {
    const { rerender } = render(<ConnectionRoster rows={[]} status="loading" title="SRT connections" />)
    expect(screen.getByText('Loading SRT connections…')).toBeInTheDocument()
    rerender(<ConnectionRoster rows={[]} status="error" title="SRT connections" />)
    expect(screen.getByRole('status')).toHaveTextContent('metrics store did not answer')
    rerender(<ConnectionRoster rows={[]} title="SRT connections" />)
    expect(screen.getByRole('status')).toHaveTextContent('No connections found in this section')
    rerender(<ConnectionRoster rows={[]} title="SRT connections" emptyText="Nothing is connected." />)
    expect(screen.getByRole('status')).toHaveTextContent('Nothing is connected.')
  })
})
