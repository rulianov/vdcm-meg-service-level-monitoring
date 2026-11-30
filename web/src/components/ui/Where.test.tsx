import { render, screen } from '@testing-library/react'
import type { EntityRef } from '@/api/readApi'
import { EP } from '@/test/endpointFixtures'
import { Where } from './Where'

const ref = (patch: Partial<EntityRef> = {}): EntityRef => ({ entityId: 'e1', vdcmId: 'v3', vdcmName: 'xCoder 03', kind: 'output_ts', label: 'OUT RIST listener :26000', protocol: 'RIST', ...patch })

describe('Where', () => {
  it('is the line it always was without an endpoint: the name, an arrow and the label, the kind in the tooltip', () => {
    const { container } = render(<Where where={ref()} />)
    expect(container).toHaveTextContent('xCoder 03 › OUT RIST listener :26000')
    expect(container.querySelector('[data-net]')).toBeNull()
    expect(container.firstElementChild).toHaveAttribute('title', 'xCoder 03 › output ts OUT RIST listener :26000')
  })

  it('adds the network endpoint as a muted suffix and leaves the label, whose internal port is the name in charts, as it is', () => {
    render(<Where where={ref({ endpoint: EP.ristListenerOut })} />)
    const net = document.querySelector('[data-net]')
    expect(net).toHaveTextContent('net :34004')
    expect(net).toHaveClass('text-fg-2')
    expect(document.body).toHaveTextContent('xCoder 03 › OUT RIST listener :26000net :34004')
  })

  it('has the sentence in the tooltip, after the kind, and also when the kind is not known', () => {
    const { rerender, container } = render(<Where where={ref({ endpoint: EP.srtCallerOut, label: 'OUT SRT caller :26000', protocol: 'SRT' })} />)
    expect(container.firstElementChild).toHaveAttribute('title', `xCoder 03 › output ts OUT SRT caller :26000\n${EP.srtCallerOut.detail}`)
    rerender(<Where where={ref({ endpoint: EP.srtCallerOut, kind: undefined })} />)
    expect(container.firstElementChild).toHaveAttribute('title', EP.srtCallerOut.detail)
    expect(screen.getByText('net → 203.0.113.12:5000')).toBeInTheDocument()
  })

  it('names a node-level alarm after the device and shows no endpoint', () => {
    const { container } = render(<Where where={{ vdcmId: 'v3', vdcmName: 'xCoder 03', label: '', endpoint: EP.ristListenerOut }} />)
    expect(container).toHaveTextContent('xCoder 03 (device)')
    expect(container.querySelector('[data-net]')).toBeNull()
  })
})
