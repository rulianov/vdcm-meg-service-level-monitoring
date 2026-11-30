import { screen, within } from '@testing-library/react'
import { positionFixture } from '@/test/fakeThumbnailApi'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { EP } from '@/test/endpointFixtures'
import { goldenPath } from '@/test/pathFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import '@/test/xyflow'

/* The network endpoint on a thumbnail tile: a muted line, the sentence as tooltip and in the picture's text alternative. */

beforeEach(() => {
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: () => 'blob:fake', revokeObjectURL: () => undefined }))
})

afterEach(() => {
  vi.unstubAllGlobals()
})

async function open(positions: ReturnType<typeof positionFixture>[]) {
  renderApp('/services/s1?tab=thumbnails', createFakeBackend({ ...labFleet(), role: 'engineer', path: { paths: { s1: goldenPath('pair', 's1') } }, thumbnails: { positions: { s1: positions } } }))
  return screen.findByRole('region', { name: 'Thumbnails' }, { timeout: 5000 })
}

describe('a thumbnail tile of an SRT or RIST stream', () => {
  it('names the network endpoint under the label whose internal port stays, with the sentence as tooltip', async () => {
    const panel = await open([positionFixture({ id: 'out1', side: 'output', kind: 'output_ts', label: 'OUT RIST listener :26000', protocol: 'RIST', endpoint: EP.ristListenerOut })])
    const tile = await within(panel).findByRole('article', { name: 'OUT RIST listener :26000' })
    const net = tile.querySelector('[data-net]')
    expect(net).toHaveTextContent('net :34004')
    expect(net).toHaveAttribute('title', EP.ristListenerOut.detail)
    expect(await within(tile).findByRole('img', { name: `OUT RIST listener :26000 on Gateway A, ${EP.ristListenerOut.detail}` })).toBeInTheDocument()
    expect(within(tile).getByRole('button', { name: 'Enlarge the picture of OUT RIST listener :26000' })).toHaveAttribute('title', EP.ristListenerOut.detail)
  })

  it('is the tile it always was without an endpoint', async () => {
    const panel = await open([positionFixture({ id: 'in1', label: 'IN 233.1.1.1:5000' })])
    const tile = await within(panel).findByRole('article', { name: 'IN 233.1.1.1:5000' })
    expect(tile.querySelector('[data-net]')).toBeNull()
    expect(await within(tile).findByRole('img', { name: 'IN 233.1.1.1:5000 on Gateway A' })).toBeInTheDocument()
  })
})
