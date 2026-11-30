import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import type { ServicePath } from '@/api/path'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { goldenPath } from '@/test/pathFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/*
 * an internal note that is not part of this repository, drawn: the DOM of the Flow view for the lab service "Eunet", before the fix (the links of the
 * old engine, unchecked: the owner's screenshot) and after (the links of the fixed engine). jsdom has no layout, so the tests read what the
 * component produces: the cards, the wires between them and the connection chips on the cards.
 */

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

async function open(path: ServicePath) {
  renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: { s1: path } } }))
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
}

const cards = () => [...document.querySelectorAll('[data-hop]')].map((e) => (e.getAttribute('aria-label') ?? '').replace(/ MAIN$/, ''))
const linkWires = () => [...document.querySelectorAll<SVGGElement>('g[data-edge^="x:"]')]
const chipsOn = (device: string) => {
  const list = screen.queryByRole('list', { name: `Connections into ${device}` })
  return list ? within(list).queryAllByRole('listitem').length : 0
}

describe('Eunet in the flow view', () => {
  it('before the fix: two of the six links are drawn, and four stay chips on the cards, two of them on the gateways upstream of the sender', async () => {
    await open(goldenPath('eunet_unchecked_scrambled', 's1'))
    expect(linkWires()).toHaveLength(2)
    expect(chipsOn('Source')).toBe(1)
    expect(chipsOn('vDCM-Source-01')).toBe(1)
    expect(chipsOn('CX vDCM-xCoder-02')).toBe(1)
    expect(chipsOn('CX vDCM-xCoder-05')).toBe(1)
  })

  it('after the fix: five cards, the four links of the chain drawn, no chip, no note about the path', async () => {
    await open(goldenPath('checked_eunet_chain', 's1'))
    expect(cards()).toEqual(['vDCM-Source-01', 'CX vDCM-xCoder-03', 'CX vDCM-xCoder-02', 'CX vDCM-xCoder-04', 'CX vDCM-xCoder-05'])
    for (const name of cards()) expect(chipsOn(name)).toBe(0)
    expect(linkWires()).toHaveLength(4)
    expect(screen.queryByTestId('path-check')).not.toBeInTheDocument()
  })

  it('the stored links of the old engine under the path check: the same four links, and the note says what was left out', async () => {
    await open(goldenPath('checked_eunet_stored_links', 's1'))
    expect(linkWires()).toHaveLength(4)
    for (const name of ['Source', 'vDCM-Source-01', 'CX vDCM-xCoder-02', 'CX vDCM-xCoder-05']) expect(chipsOn(name)).toBe(0)
    const note = await screen.findByTestId('path-check')
    expect(within(note).getAllByText(/was ignored: that input plays a file/)).toHaveLength(2)
    expect(note.querySelectorAll('[data-diagnostic="link_into_origin"]')).toHaveLength(2)
  })
})
