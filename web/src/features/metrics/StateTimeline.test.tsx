import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ComponentProps } from 'react'
import { StateTimeline } from './StateTimeline'
import type { ChartSeries } from './series'
import { UP_DOWN } from './states'

const win = { from: 0, to: 600 }
const line = (id: string, label: string, values: (number | null)[]): ChartSeries => ({ id, label, points: values.map((v, i) => [i * 60, v] as const) })
const main = line('src', 'Zixi receiver · source', [0, 0, 0, 0, 1, 1, 1, 0, 0, 0])
const show = (props: Partial<ComponentProps<typeof StateTimeline>> = {}) => render(<StateTimeline title="Main / BU state" series={[main]} step={60} window={win} status="ready" zone="utc" {...props} />)

describe('StateTimeline', () => {
  it('cuts a row into segments by state and writes the state in each wide enough', () => {
    show()
    const row = screen.getByRole('img', { name: /Zixi receiver · source: Main 70 %, Backup 30 %/ })
    const segments = [...row.querySelectorAll<HTMLElement>('[data-state]')]
    expect(segments.map((s) => [s.dataset.state, s.style.width])).toEqual([
      ['Main', '40%'],
      ['Backup', '30%'],
      ['Main', '30%'],
    ])
    expect(segments.map((s) => s.textContent)).toEqual(['Main', 'Backup', 'Main'])
    expect(segments[1]).toHaveAttribute('title', expect.stringMatching(/^Backup, .* to /))
  })

  it('hatches a bad state and shows "No data" for a stretch without samples, so colour is not the only cue', () => {
    show({ series: [line('a', 'Link', [1, 1, null, null, null, null, null, 0, 0, 0])], states: UP_DOWN })
    const row = screen.getByRole('img', { name: /Link:/ })
    const states = [...row.querySelectorAll<HTMLElement>('[data-state]')]
    expect(states.map((s) => s.dataset.state)).toEqual(['Up', 'No data', 'Down'])
    expect(states[2]?.className).toContain('state-hatch')
    expect(states[1]?.className).not.toContain('state-hatch')
    expect(states[1]).toHaveTextContent('No data')
  })

  it('leaves the word out of a segment too narrow for it (it is in the title and the table)', () => {
    const values = Array.from({ length: 20 }, (_, i) => (i === 3 ? 0 : 1)) // one Down step of 20 is 5 % of the row
    show({ series: [line('a', 'Link', values)], states: UP_DOWN, window: { from: 0, to: 1200 } })
    const row = screen.getByRole('img', { name: /Link:/ })
    const down = row.querySelector('[data-state="Down"]')
    expect(down?.textContent).toBe('')
    expect(down).toHaveAttribute('title', expect.stringMatching(/^Down, /))
    expect(row.querySelector('[data-state="Up"]')?.textContent).toBe('Up')
  })

  it('has a table for screen readers with every segment', () => {
    show()
    const table = screen.getByRole('table', { name: /Main \/ BU state: every state change/ })
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(3)
    expect(rows[1]).toHaveTextContent('Zixi receiver · source')
    expect(rows[1]).toHaveTextContent('Backup')
  })

  it('keeps the table inside a clipping wrapper, so it cannot widen the page', () => {
    show()
    expect(screen.getByRole('table').closest('.sr-only')?.tagName).toBe('DIV')
  })

  it('has the context line and the window in the header', () => {
    show({ context: { protocol: 'zixi', direction: 'in', device: 'xCoder-03', block: 'Receiver' } })
    expect(screen.getByRole('group', { name: 'Chart context' })).toHaveTextContent('[ZIXI] [IN] xCoder-03 › Receiver')
    expect(screen.getByRole('region', { name: 'Main / BU state' })).toHaveTextContent('1970')
  })

  it('calls onFocusSeries from the row title', async () => {
    const onFocusSeries = vi.fn()
    show({ onFocusSeries, focusedId: 'src' })
    const button = screen.getByRole('button', { name: /Zixi receiver · source\. Show this line only/ })
    expect(button).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(button)
    expect(onFocusSeries).toHaveBeenCalledWith('src')
  })

  it('has loading, error and empty states', () => {
    const { rerender } = show({ status: 'loading', series: [] })
    expect(screen.getByText('Loading Main / BU state…')).toBeInTheDocument()
    rerender(<StateTimeline title="Main / BU state" series={[]} step={60} window={win} status="error" zone="utc" problem="no source_selection" />)
    expect(screen.getByText('History unavailable')).toBeInTheDocument()
    expect(screen.getByText('no source_selection')).toBeInTheDocument()
    rerender(<StateTimeline title="Main / BU state" series={[]} step={60} window={win} status="ready" zone="utc" />)
    expect(screen.getByText(/no samples/)).toBeInTheDocument()
  })

  describe('status flags', () => {
    const flag = (type: string, ts: string, values: (number | null)[], service?: string): ChartSeries => ({
      id: `${type}|${ts}`,
      label: `${type} ${ts}`,
      points: values.map((v, i) => [i * 60, v] as const),
      labels: { type, direction: type.startsWith('Input') ? 'in' : 'out', TS: ts, ...(service && { service_id: service }) },
    })
    const rowStates = (name: RegExp) => [...screen.getByRole('img', { name }).querySelectorAll<HTMLElement>('[data-state]')].map((s) => s.dataset.state)

    it('gives every row the states of its own flag: a loss flag at 0 is Active, "present" at 1 is Present', () => {
      show({
        title: 'Service status flags',
        states: UP_DOWN,
        series: [
          flag('Input_Svc_Loss', ':25000', [0, 0, 0, 0, 0, 0, 0, 0, 0, 0], '1'),
          flag('Input_Svc_Present', ':25000', [1, 1, 1, 1, 1, 1, 1, 1, 1, 1], '1'),
        ],
      })
      expect(rowStates(/Input_Svc_Loss/)).toEqual(['Active'])
      expect(rowStates(/Input_Svc_Present/)).toEqual(['Present'])
      expect(screen.queryByText('Down')).not.toBeInTheDocument()
      expect(screen.queryByText('Up')).not.toBeInTheDocument()
    })

    it('shows the raised state of a flag by name, hatched, and the TS status code 3 as TS loss', () => {
      show({ series: [flag('Input_TSStatus', ':25003', [0, 0, 0, 0, 3, 3, 3, 3, 3, 3]), flag('Input_TSLoss', ':25003', [0, 0, 0, 0, 1, 1, 1, 1, 1, 1])] })
      expect(rowStates(/Input_TSStatus/)).toEqual(['OK', 'TS loss'])
      expect(rowStates(/Input_TSLoss/)).toEqual(['Active', 'TS loss'])
      expect(screen.getAllByText('TS loss')[0]?.closest('[data-state]')?.className).toContain('state-hatch')
    })

    it('says "No data" for the stretch before the first sample, whatever the flag', () => {
      show({ series: [flag('Input_TSLoss', ':25000', [null, null, null, null, null, 0, 0, 0, 0, 0])] })
      expect(rowStates(/Input_TSLoss/)).toEqual(['No data', 'Active'])
    })

    it('has a legend of the states shown, with "No data" last, and the one-line description', () => {
      show({
        description: 'Flags the vDCM raises for the stream itself.',
        series: [flag('Input_InBackup', ':25000', [null, null, null, 0, 0, 0, 1, 1, 1, 1]), flag('Input_TSLoss', ':25000', [0, 0, 0, 0, 0, 0, 0, 0, 0, 0])],
      })
      expect(screen.getByText('Flags the vDCM raises for the stream itself.')).toBeInTheDocument()
      const legend = screen.getByRole('list', { name: 'States' })
      expect(within(legend).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['Main', 'Backup', 'Active', 'No data'])
    })

    it('puts the meaning of the flag in the tooltip of the row', () => {
      show({ series: [flag('Output_Svc_Scrambled', ':26001', [0, 0, 0, 0, 0, 0, 0, 0, 0, 0], '1')] })
      expect(screen.getByTitle(/Output_Svc_Scrambled :26001: Raised while the output service is scrambled/)).toBeInTheDocument()
    })
  })
})
