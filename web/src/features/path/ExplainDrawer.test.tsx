import { render, screen, within } from '@testing-library/react'
import type { Explained } from '@/api/correlation'
import { ExplainBody } from './ExplainDrawer'

const entity = (id: string, vdcmName: string, name: string) => ({ entityId: id, vdcmId: `v-${id}`, vdcmName, kind: 'output_ts', name })

// The backup input of a gateway: the sender address keeps xCoder 02 and drops xCoder 01, and the programme reaches
// the gateway's other segment through the TS backup of the input.
const backupInput: Explained = {
  input: { ...entity('b', 'Pylon DGW 01', '234.1.3.1:50000 (Data2)'), kind: 'source' },
  class: 'resolved',
  trace: {
    keys: [
      { type: 'udp', value: 'udp:234.1.3.1:50000', confidence: 0.9 },
      { type: 'channel_id', value: 'syncastsport', confidence: 0.95, skipped: 'non_identifying', holders: 10 },
    ],
    named: ['192.168.77.30'],
    resolution: 'single',
    candidates: [
      { output: 'e1', vdcmId: 'v-e1', matched: ['udp:234.1.3.1:50000'], fate: 'sender_other' },
      { output: 'e2', vdcmId: 'v-e2', matched: ['udp:234.1.3.1:50000'], fate: 'kept', confidence: 0.99, status: 'auto', sender: { named: ['192.168.77.30'], state: 'output', address: '192.168.77.30' } },
    ],
  },
  links: [
    {
      from: entity('e2', 'Pylon xCoder 02', 'UDP 234.1.3.1:50000'),
      status: 'auto',
      confidence: 0.99,
      resolution: 'single',
      method: 'backup_group',
      result: 'joined',
      outputServices: ['syncast sport'],
      inputServices: ['Syncast Sport'],
    },
  ],
  tsBackup: { role: 'backup', main: 'a', backups: ['b'] },
  candidates: { e1: entity('e1', 'Pylon xCoder 01', 'UDP 234.1.3.1:50000'), e2: entity('e2', 'Pylon xCoder 02', 'UDP 234.1.3.1:50000') },
  summary: ['Resolved (single).', 'This input is the TS backup of another input of the same device: its sender is the backup source of the service.'],
}

describe('ExplainBody', () => {
  it('says which sender was kept, which was dropped and why', () => {
    render(<ExplainBody ex={backupInput} />)
    const cands = screen.getByRole('region', { name: 'Candidates' })
    expect(within(cands).getByText(/dropped: the input names another sender address/)).toBeInTheDocument()
    expect(within(cands).getByText(/linked, auto 0\.99; sender output 192\.168\.77\.30/)).toBeInTheDocument()
    expect(within(cands).getByText('Pylon xCoder 01')).toBeInTheDocument()
  })

  it('lists the keys, marks a non-identifying one and explains the service step', () => {
    render(<ExplainBody ex={backupInput} />)
    expect(screen.getByText(/syncastsport/)).toHaveTextContent('not used: held by 10 entities')
    expect(screen.getByText(/backup source: paired through the TS backup of the input/)).toBeInTheDocument()
    expect(screen.getByText(/joined this service/)).toBeInTheDocument()
  })

  it('shows an unresolved link with its reason', () => {
    const ex: Explained = {
      ...backupInput,
      links: backupInput.links.map((l) => ({ ...l, result: 'not_joined' as const, method: '' as const, reason: 'no service of the stream matched by service ID or name' })),
    }
    render(<ExplainBody ex={ex} />)
    expect(screen.getByText('no service of the stream matched by service ID or name')).toBeInTheDocument()
    expect(screen.getByText(/not part of this service/)).toBeInTheDocument()
  })
})
