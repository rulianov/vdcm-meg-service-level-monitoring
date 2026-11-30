import { render, screen, within } from '@testing-library/react'
import { ChartContext } from './ChartContext'

const single = { protocol: 'srt', direction: 'in' as const, device: 'xCoder-03', deviceColour: 'var(--series-3)', block: 'Input', port: ':25005', peer: 'caller 192.0.2.16:34001' }

describe('ChartContext', () => {
  it('says what the chart is in words, for one connection', () => {
    render(<ChartContext info={single} />)
    const group = screen.getByRole('group', { name: 'Chart context' })
    expect(group).toHaveTextContent('[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001')
    expect(group).toHaveAttribute('title', '[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001')
  })

  it('writes the chips as text, not colour alone: a letter-coded protocol, an arrow with the direction, the device name beside its dot', () => {
    render(<ChartContext info={single} />)
    const group = screen.getByRole('group', { name: 'Chart context' })
    expect(group.querySelector('[data-context-protocol]')).toHaveTextContent('SRT')
    expect(group.querySelector('[data-context-protocol]')).toHaveAttribute('title', 'SRT')
    expect(group.querySelector('[data-context-direction]')).toHaveTextContent('↓ IN')
    expect(group.querySelector('[data-context-direction]')).toHaveAttribute('title', 'Input')
    expect(group.querySelector('[data-context-device]')).toHaveTextContent('xCoder-03')
    // The dot is decoration with the device's colour; the name is what identifies.
    expect(group.querySelector<HTMLElement>('.rounded-full')?.style.background).toBe('var(--series-3)')
  })

  it('shows an outgoing stream with an up arrow', () => {
    render(<ChartContext info={{ protocol: 'rist', direction: 'out', device: 'MUX 01' }} />)
    expect(screen.getByRole('group', { name: 'Chart context' })).toHaveTextContent('↑ OUT')
    expect(screen.getByRole('group', { name: 'Chart context' })).toHaveTextContent('[RIST] [OUT] MUX 01')
  })

  it('says how many connections and devices when there are many', () => {
    render(<ChartContext info={{ protocol: 'srt', direction: 'in', connections: 5, devices: 3 }} />)
    const group = screen.getByRole('group', { name: 'Chart context' })
    expect(group).toHaveTextContent('[SRT] [IN] · 5 connections · 3 devices')
    expect(group.querySelector('[data-context-peer]')).toBeNull()
  })

  it('cuts the far end in the middle on a narrow header and keeps the device name; the whole text stays for screen readers', () => {
    render(<ChartContext info={single} maxChars={46} />)
    const group = screen.getByRole('group', { name: 'Chart context' })
    expect(group).toHaveAttribute('data-chart-context', 'truncated')
    const peer = group.querySelector('[data-context-peer]')
    expect(peer?.textContent).toContain('…')
    expect(peer?.textContent).toMatch(/…\d{3}$/) // the end of the address, where the port is, stays
    expect(group.querySelector('[data-context-device]')).toHaveTextContent('xCoder-03')
    // Visible text is cut, the sr-only text and the title are whole.
    expect(within(group).getByText('[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001', { selector: '.sr-only' })).toBeInTheDocument()
    expect(group).toHaveAttribute('title', '[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001')
  })

  it('does not cut a line that fits', () => {
    render(<ChartContext info={single} maxChars={200} />)
    expect(screen.getByRole('group', { name: 'Chart context' })).toHaveAttribute('data-chart-context', 'full')
  })

  it('renders nothing for an empty context', () => {
    const { container } = render(<ChartContext info={{}} />)
    expect(container).toBeEmptyDOMElement()
  })
})
