import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import type { ServicePath } from '@/api/path'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { goldenPath } from '@/test/pathFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/*
 * an internal note that is not part of this repository, drawn: the Path tab of the lab service "Eunet" after the owner's loopback on xCoder-03,
 * and of the service the loopback starts. jsdom has no layout, so the tests read what the components produce: the cards, the wires, the marks
 * on the two ends, the note above the picture and the legend.
 */

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const CHAIN = '92c4cda5-8c0d-4ccf-873c-a69dd2a2d047'
const LOOP = 'd0fdd95d-6fa2-4bf2-912c-075a77200c94'

async function openFlow(path: ServicePath) {
  renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: { s1: path } } }))
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
}

async function openTable(path: ServicePath) {
  preferPathView('table')
  renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: { s1: path } } }))
  await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() }, { timeout: 5000 })
}

const cards = () => [...document.querySelectorAll('[data-hop]')].map((e) => (e.getAttribute('aria-label') ?? '').replace(/ MAIN$/, ''))
const linkWires = () => [...document.querySelectorAll<SVGGElement>('g[data-edge^="x:"]')]

describe('Eunet after the loopback, in the flow view', () => {
  it('the chain: the same five cards and four links, the output of xCoder-03 marked, and a note that links the other service', async () => {
    await openFlow(goldenPath('checked_eunet_loopback_chain', 's1'))
    expect(cards()).toEqual(['vDCM-Source-01', 'CX vDCM-xCoder-03', 'CX vDCM-xCoder-02', 'CX vDCM-xCoder-04', 'CX vDCM-xCoder-05'])
    expect(linkWires()).toHaveLength(4)
    expect(screen.queryByTestId('path-check')).not.toBeInTheDocument()

    const marks = document.querySelectorAll('[data-pill="loopback"]')
    expect(marks).toHaveLength(1)
    expect(marks[0]?.closest('[data-hop]')?.getAttribute('aria-label')).toMatch(/^CX vDCM-xCoder-03/)
    expect(marks[0]?.textContent).toBe('↩ LOOPBACK')

    const note = screen.getByTestId('loopback-note')
    expect(note).toHaveTextContent(
      'CX vDCM-xCoder-03 sends 232.100.1.1:50000 and also takes it back in on its own input 232.100.1.1:50000, for the service Eunet.',
    )
    expect(note).toHaveTextContent('it is not a link between devices, and it changes no stage or health and raises no alarm')
    expect(within(note).getByRole('link', { name: 'Open the service Eunet' })).toHaveAttribute('href', `/services/${LOOP}`)
    expect(document.querySelector('[data-loopback="output"]')).not.toBeNull()
  })

  it('the service the loopback starts: one card, its input marked, and the note says it is the start of the path', async () => {
    await openFlow(goldenPath('checked_eunet_loopback_return', 's1'))
    expect(cards()).toEqual(['CX vDCM-xCoder-03'])
    expect(linkWires()).toHaveLength(0)
    expect(document.querySelectorAll('[data-pill="loopback"]')).toHaveLength(1)
    const note = screen.getByTestId('loopback-note')
    expect(note).toHaveTextContent(
      'CX vDCM-xCoder-03 takes its own output 232.100.1.1:50000 back in on the input 232.100.1.1:50000, where this path starts, from the service Eunet.',
    )
    expect(within(note).getByRole('link', { name: 'Open the service Eunet' })).toHaveAttribute('href', `/services/${CHAIN}`)
  })

  it('the service the loopback starts: the transcode says it feeds no output, and the legend explains it (section 10)', async () => {
    await openFlow(goldenPath('checked_eunet_loopback_return', 's1'))
    const pills = [...document.querySelectorAll('[data-pill="no-output"]')]
    expect(pills).toHaveLength(1)
    expect(pills[0]?.textContent).toBe('FEEDS NO OUTPUT')
    expect(pills[0]?.closest('[data-flow-node]')).toHaveTextContent('Transcode')
    expect(screen.getByText('FEEDS NO OUTPUT', { selector: 'dt' })).toBeInTheDocument()
  })

  it('the chain, whose every branch feeds an output, has no such pill and no such legend entry', async () => {
    await openFlow(goldenPath('checked_eunet_loopback_chain', 's1'))
    expect(document.querySelector('[data-pill="no-output"]')).toBeNull()
    expect(screen.queryByText('FEEDS NO OUTPUT', { selector: 'dt' })).not.toBeInTheDocument()
  })

  it('the legend explains the mark only when the path has a loopback', async () => {
    await openFlow(goldenPath('checked_eunet_loopback_chain', 's1'))
    expect(screen.getByText('↩ LOOPBACK', { selector: 'dt' })).toBeInTheDocument()
  })

  it('a path without a loopback has no mark, no note and no legend entry', async () => {
    await openFlow(goldenPath('checked_eunet_chain', 's1'))
    expect(document.querySelector('[data-pill="loopback"]')).toBeNull()
    expect(screen.queryByTestId('loopback-note')).not.toBeInTheDocument()
    expect(screen.queryByText('↩ LOOPBACK', { selector: 'dt' })).not.toBeInTheDocument()
  })
})

describe('Eunet after the loopback, in the table view', () => {
  it('marks the row of the output and says why to assistive technology; the note is there as well', async () => {
    await openTable(goldenPath('checked_eunet_loopback_chain', 's1'))
    const marks = [...document.querySelectorAll('[data-loopback=""]')]
    expect(marks).toHaveLength(1)
    const row = marks[0]?.closest('[data-row-id]')
    expect(row?.getAttribute('data-row-kind')).toBe('output')
    expect(row).toHaveTextContent('OUT 232.100.1.1:50000')
    expect(row?.getAttribute('title')).toContain('also takes this output back in on its own input 232.100.1.1:50000')
    expect(marks[0]).toHaveTextContent('for the service Eunet')
    expect(screen.getByTestId('loopback-note')).toBeInTheDocument()
  })
})
