import { render, screen } from '@testing-library/react'
import { Sparkline } from './Sparkline'

describe('Sparkline', () => {
  it('draws one line for a run of values', () => {
    render(<Sparkline values={[1, 2, 3, 2]} label="Load, last hour" />)
    const svg = screen.getByRole('img', { name: 'Load, last hour' })
    const d = svg.querySelector('path')?.getAttribute('d') ?? ''
    expect(d.match(/M/g)).toHaveLength(1)
    expect(d.match(/L/g)).toHaveLength(3)
  })

  it('breaks the line at a gap and never joins across it', () => {
    render(<Sparkline values={[1, 2, null, 3, 4]} label="CPU" />)
    const d = screen.getByRole('img', { name: 'CPU' }).querySelector('path')?.getAttribute('d') ?? ''
    expect(d.match(/M/g)).toHaveLength(2)
  })

  it('gives a value on its own a dot', () => {
    render(<Sparkline values={[null, 5, null]} label="Lone" />)
    const svg = screen.getByRole('img', { name: 'Lone' })
    expect(svg.querySelectorAll('circle')).toHaveLength(1)
  })

  it('says so when there is nothing to draw', () => {
    render(<Sparkline values={[null, null]} label="Memory" />)
    expect(screen.getByRole('img', { name: 'Memory: no data' })).toHaveTextContent('no history')
  })

  it('keeps a fixed range when asked (a percentage is 0 to 100)', () => {
    render(<Sparkline values={[50, 50]} label="Half" min={0} max={100} />)
    const d = screen.getByRole('img', { name: 'Half' }).querySelector('path')?.getAttribute('d') ?? ''
    expect(d).toMatch(/M2\.0,14\.0L118\.0,14\.0/) // halfway up a 28 px frame
  })
})
