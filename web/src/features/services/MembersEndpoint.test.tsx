import { screen, within } from '@testing-library/react'
import { createFakeBackend, memberFixture } from '@/test/fakeVdcmApi'
import { EP } from '@/test/endpointFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/* The Members tab column "Network endpoint" (docs/DESIGN_STREAM_ENDPOINTS.md section 5.3, item 7). */

const members = [
  memberFixture({ entityId: 'm1', role: 'input', kind: 'source', label: 'SRT caller 192.0.2.16:34001', protocol: 'SRT', endpoint: EP.srtCallerIn }),
  memberFixture({ entityId: 'm2', label: 'SRT :26001', protocol: 'SRT', endpoint: EP.srtListenerOut }),
  memberFixture({ entityId: 'm3', label: 'SRT :26000', protocol: 'SRT', endpoint: EP.srtCallerOut }),
  memberFixture({ entityId: 'm4', label: 'RIST :26000', protocol: 'RIST', endpoint: EP.ristListenerOut }),
  memberFixture({ entityId: 'm5', label: 'SRT :26002', protocol: 'SRT', endpoint: EP.srtTwoLegs }),
  memberFixture({ entityId: 'm6', label: '233.31.1.10:50000 (Data1)', protocol: 'UDP' }),
]

async function open(list: ReturnType<typeof memberFixture>[]) {
  renderApp('/services/s1?tab=members', createFakeBackend({ ...labFleet(), members: { s1: list } }))
  const table = await screen.findByRole('table')
  return { table, rows: within(table).getAllByRole('row').slice(1) }
}

describe('Members tab', () => {
  it('has a Network endpoint column after Protocol: the short text without the word net, a dash for a stream that has none', async () => {
    const { table, rows } = await open(members)
    const heads = within(table).getAllByRole('columnheader').map((h) => h.textContent.trim())
    expect(heads.slice(0, 6)).toEqual(['Role', 'Kind', 'Label', 'Device', 'Protocol', 'Network endpoint'])
    const cell = (r: HTMLElement) => within(r).getAllByRole('cell')[5] as HTMLElement
    expect(rows.map((r) => cell(r).textContent.trim().replace('No network endpoint', ''))).toEqual([
      '← 192.0.2.16:34001',
      ':34003',
      '→ 203.0.113.12:5000',
      ':34004',
      '→ 203.0.113.12:5000 + → 203.0.113.13:5000',
      '–',
    ])
    // the label column is as it was; the sentence is the tooltip of the cell
    expect(rows[3]).toHaveTextContent('RIST :26000')
    expect(cell(rows[3] as HTMLElement)).toHaveAttribute('title', EP.ristListenerOut.detail)
    expect(cell(rows[5] as HTMLElement)).not.toHaveAttribute('title')
  })

  it('has the table it always had when no member has an endpoint (an older server, or UDP only)', async () => {
    const { table, rows } = await open([memberFixture({ entityId: 'm6', label: '233.31.1.10:50000 (Data1)', protocol: 'UDP' })])
    expect(within(table).queryByRole('columnheader', { name: 'Network endpoint' })).toBeNull()
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent.trim())).toEqual(['Role', 'Kind', 'Label', 'Device', 'Protocol', 'PIDs'])
    expect(rows).toHaveLength(1)
  })

  it('drops an endpoint it cannot read instead of failing', async () => {
    const { table } = await open([{ ...(members[0] as ReturnType<typeof memberFixture>), endpoint: { mode: 'caller' } as never }])
    expect(within(table).queryByRole('columnheader', { name: 'Network endpoint' })).toBeNull()
  })
})
