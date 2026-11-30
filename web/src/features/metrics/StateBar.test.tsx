import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ComponentProps } from 'react'
import { StateBar } from './StateBar'
import type { ChartSeries } from './series'

const line = (id: string, label: string, ...values: (number | null)[]): ChartSeries => ({ id, label, points: values.map((v, i) => [i * 60, v] as const) })
const show = (props: Partial<ComponentProps<typeof StateBar>> = {}) => render(<StateBar title="Connection Up" status="ready" series={[line('a', 'MUX 01 › Output A · → cam-1', 1, 1), line('b', 'MUX 01 › Output A · → cam-2', 1, 0)]} {...props} />)

describe('StateBar, current state', () => {
  it('writes Up or Down for each connection from its newest value, with an icon', () => {
    show()
    const up = screen.getByRole('group', { name: 'MUX 01 › Output A · → cam-1: Up' })
    const down = screen.getByRole('group', { name: 'MUX 01 › Output A · → cam-2: Down' })
    expect(up).toHaveTextContent('Up')
    expect(down).toHaveTextContent('Down')
    expect(up.querySelector('svg')).not.toBeNull()
    expect(down.querySelector('svg')).not.toBeNull()
    expect(screen.getByRole('region', { name: 'Connection Up' })).toHaveTextContent('1 of 2 down')
  })

  it('draws a down connection as a short hatched stub and an up one as a full bar', () => {
    show()
    const [full, stub] = [...document.querySelectorAll<HTMLElement>('[data-bar]')]
    expect(full?.dataset.bar).toBe('up')
    expect(full?.style.width).toBe('100%')
    expect(stub?.dataset.bar).toBe('down')
    expect(stub?.className).toContain('state-hatch')
    expect(stub?.style.width).toBe('6%')
  })

  it('shows a line without a value as such, not as down', () => {
    show({ series: [line('a', 'No value', null, null), line('b', 'Other', 1)] })
    expect(screen.getByRole('group', { name: 'Other: Up' })).toBeInTheDocument()
  })
})

describe('StateBar, duration', () => {
  const series = [line('a', 'Output A · cam-1', 555_250_735), line('b', 'Output A · cam-2', 3_600_000)]

  it('writes the time of each line from its unit, and scales the bars to the longest', () => {
    show({ title: 'Up Time', series, kind: 'duration', unit: 'ms' })
    expect(screen.getByRole('group', { name: 'Output A · cam-1: 6 d 10 h' })).toBeInTheDocument()
    expect(screen.getByRole('group', { name: 'Output A · cam-2: 1 h' })).toBeInTheDocument()
    const bars = [...document.querySelectorAll<HTMLElement>('[data-bar]')]
    expect(bars[0]?.style.width).toBe('100%')
    expect(Number.parseFloat(bars[1]?.style.width ?? '0')).toBeLessThan(2.1)
  })
})

describe('StateBar, shared behaviour', () => {
  it('calls onFocusSeries from a row and marks the focused one', async () => {
    const onFocusSeries = vi.fn()
    show({ onFocusSeries, focusedId: 'b' })
    await userEvent.click(screen.getByRole('button', { name: /cam-1: Up\. Show this line only/ }))
    expect(onFocusSeries).toHaveBeenCalledWith('a')
    expect(screen.getByRole('button', { name: /cam-2: Down/ })).toHaveAttribute('aria-pressed', 'true')
  })

  it('has the context line, and loading, error and empty states', () => {
    const { rerender } = show({ context: { protocol: 'srt', direction: 'out', device: 'MUX 01', block: 'Output A' } })
    expect(screen.getByRole('group', { name: 'Chart context' })).toHaveTextContent('[SRT] [OUT] MUX 01 › Output A')
    rerender(<StateBar title="Connection Up" series={[]} status="loading" />)
    expect(screen.getByText('Loading Connection Up…')).toBeInTheDocument()
    rerender(<StateBar title="Connection Up" series={[]} status="error" />)
    expect(screen.getByText('History unavailable')).toBeInTheDocument()
    rerender(<StateBar title="Connection Up" series={[]} status="ready" />)
    expect(screen.getByText(/no samples/)).toBeInTheDocument()
  })
})
