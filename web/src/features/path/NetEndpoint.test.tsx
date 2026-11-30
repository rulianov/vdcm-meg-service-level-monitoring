import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ServicePath } from '@/api/path'
import { EP, xcoderPath as xcoder } from '@/test/endpointFixtures'
import { singleHop } from '@/test/flowFixtures'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { goldPlaza } from '@/test/groupFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { buildFlow, nodeSentence, nodeTooltip, type FlowHop } from './flowModel'
import { buildGroups } from './groups'
import { buildModel, pathAsText, type HopModel } from './model'

/*
 * The network endpoint of SRT and RIST streams on the Path tab (docs/DESIGN_STREAM_ENDPOINTS.md section 5.3): the second line of a block, the
 * Selected panel, the origin chain, Path as text, the legs of a group. The label of an entity keeps the device's internal port; the endpoint is a
 * field beside it, and a path without it is drawn as before.
 */

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const hopOf = (m: ReturnType<typeof buildModel>): HopModel => {
  const hop = m.hops[0]
  if (!hop) throw new Error('no hop')
  return hop
}
const flowHop = (path: ServicePath): FlowHop => {
  const hop = buildFlow(path, true).hops[0]
  if (!hop) throw new Error('no hop')
  return hop
}
const node = (hop: FlowHop, id: string) => {
  const n = hop.nodes.find((x) => x.id === id)
  if (!n) throw new Error(`no node ${id}`)
  return n
}

describe('the model', () => {
  it('gives the rows of inputs and outputs their endpoint and leaves the label as it is', () => {
    const rows = hopOf(buildModel(xcoder(), true)).rows
    const row = (id: string) => rows.find((r) => r.id === id)
    expect(row('o-rist')).toMatchObject({ label: 'OUT RIST listener :26000', endpoint: EP.ristListenerOut })
    expect(row('in')).toMatchObject({ label: 'IN SRT caller :25005', endpoint: EP.srtCallerIn })
    expect(row('o-udp')?.endpoint).toBeUndefined()
    expect(row('tc')?.endpoint).toBeUndefined()
  })

  it('names the endpoint after the input and the output in the origin chain, the label before it unchanged', () => {
    const rows = hopOf(buildModel(xcoder(), true)).rows
    expect(rows.find((r) => r.id === 'o-rist')?.origin?.chain).toBe('IN SRT caller :25005 (net ← 192.0.2.16:34001) → Transcode → OUT RIST listener :26000 (net :34004)')
    expect(rows.find((r) => r.id === 'o-srt')?.origin?.chain).toBe('IN SRT caller :25005 (net ← 192.0.2.16:34001) → Transcode → OUT SRT caller :26001 (net → 203.0.113.12:5000)')
    expect(rows.find((r) => r.id === 'o-udp')?.origin?.chain).toBe('IN SRT caller :25005 (net ← 192.0.2.16:34001) → Transcode → OUT 233.31.1.10:50000')
  })

  it('says it in Path as text: the endpoint after the label, then the sentence', () => {
    const lines = pathAsText(xcoder()).flatMap((h) => h.lines)
    expect(lines).toContain('Input: IN SRT caller :25005 (net ← 192.0.2.16:34001), OK')
    expect(lines).toContain(`Network of IN SRT caller :25005: ${EP.srtCallerIn.detail}`)
    expect(lines.find((l) => l.startsWith('Output: OUT RIST listener :26000'))).toMatch(/^Output: OUT RIST listener :26000 \(net :34004\), OK, 6.00 Mb\/s, comes from /)
    expect(lines).toContain(`Network of OUT RIST listener :26000: ${EP.ristListenerOut.detail}`)
    expect(lines.filter((l) => l.startsWith('Network of '))).toHaveLength(3)
    expect(lines.find((l) => l.startsWith('Output: OUT 233.31.1.10:50000'))).not.toContain('net ')
  })

  it('is exactly what it was for a path without endpoints', () => {
    const plain = xcoder(false)
    const rows = hopOf(buildModel(plain, true)).rows
    expect(rows.every((r) => r.endpoint === undefined)).toBe(true)
    expect(rows.find((r) => r.id === 'o-rist')?.origin?.chain).toBe('IN SRT caller :25005 → Transcode → OUT RIST listener :26000')
    const lines = pathAsText(plain).flatMap((h) => h.lines)
    expect(lines.some((l) => l.includes('net ') || l.startsWith('Network of '))).toBe(false)
    expect(lines).toContain('Input: IN SRT caller :25005, OK')
  })
})

describe('the second line of a flow block', () => {
  it('says the endpoint in place of the protocol word, then the bit rate', () => {
    const hop = flowHop(xcoder())
    expect(node(hop, 'o-rist').param).toBe('net :34004 · 6.00 Mb/s')
    expect(node(hop, 'o-srt').param).toBe('net → 203.0.113.12:5000')
    expect(node(hop, 'in').param).toBe('net ← 192.0.2.16:34001')
    expect(node(hop, 'o-udp').param).toBe('UDP')
    expect(node(hop, 'o-rist').net).toEqual({ endpoint: EP.ristListenerOut, rest: '6.00 Mb/s' })
    expect(node(hop, 'o-udp').net).toBeUndefined()
    // the title is the label, with the internal port
    expect(node(hop, 'o-rist').title).toBe('OUT RIST listener :26000')
  })

  it('has the sentence in the tooltip and in the name a screen reader hears', () => {
    const hop = flowHop(xcoder())
    const n = node(hop, 'o-srt')
    expect(nodeTooltip(n)).toBe(`OUT SRT caller :26001 · net → 203.0.113.12:5000\n${EP.srtCallerOut.detail}`)
    expect(nodeSentence(hop, n)).toContain(EP.srtCallerOut.detail)
    expect(nodeTooltip(node(hop, 'o-udp'))).toBe('OUT 233.31.1.10:50000 · UDP')
  })

  it('keeps the role of one of several inputs after the endpoint', () => {
    const path = singleHop({
      inputs: [
        { id: 'a', label: 'IN SRT listener :25001', protocol: 'SRT', role: 'main', endpoint: EP.srtListenerIn },
        { id: 'b', label: 'IN SRT caller :25005', protocol: 'SRT', role: 'backup', active: false, endpoint: EP.srtCallerIn },
      ],
      outputs: [{ id: 'o', label: 'OUT SRT :26000', protocol: 'SRT' }],
      edges: [['a', 'o'], ['b', 'o']],
    })
    const hop = flowHop(path)
    expect(node(hop, 'a').param).toBe('net :7900 · main · active')
    expect(node(hop, 'b').param).toBe('net ← 192.0.2.16:34001 · backup · standby')
  })

  it('is the line it was without an endpoint', () => {
    const hop = flowHop(xcoder(false))
    expect(node(hop, 'o-rist').param).toBe('RIST · 6.00 Mb/s')
    expect(node(hop, 'in').param).toBe('SRT')
    expect(node(hop, 'o-rist').net).toBeUndefined()
    expect(nodeTooltip(node(hop, 'o-rist'))).toBe('OUT RIST listener :26000 · RIST · 6.00 Mb/s')
  })
})

describe('the legs of a group', () => {
  it('carry the endpoint of their input', () => {
    const path = goldPlaza({ endpoints: true })
    const hop = path.stages[1]?.hops[0]
    if (!hop) throw new Error('no hop')
    const legs = buildGroups(hop, { relations: [], splicing: false }).flatMap((g) => g.legs)
    const main = legs.find((l) => l.nodeId === 'x-a')
    expect(main?.endpoint).toEqual(EP.srtCallerIn)
    expect(main?.sentence).toContain('net ← 192.0.2.16:34001')
    expect(main?.label).toBe('IN SRT caller :25011')
  })

  it('have none from an older server', () => {
    const hop = goldPlaza().stages[1]?.hops[0]
    if (!hop) throw new Error('no hop')
    expect(buildGroups(hop, { relations: [], splicing: false }).flatMap((g) => g.legs).every((l) => l.endpoint === undefined)).toBe(true)
  })
})

function backend(path: ServicePath) {
  return createFakeBackend({ ...labFleet(), services: [serviceFixture({ id: 's1', name: 'ULTRA Champions League', functions: ['transcode'] })], path: { paths: { s1: path } } })
}

describe('the flow view', () => {
  async function open(path: ServicePath) {
    preferPathView('flow')
    renderApp('/services/s1?tab=path', backend(path))
    await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  }
  const block = (id: string) => {
    const el = document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${CSS.escape(id)}"]`)
    if (!el) throw new Error(`no block ${id}`)
    return el
  }

  it('draws the endpoint on the second line of the block, the sentence as its tooltip, and the label as it was', async () => {
    await open(xcoder())
    const rist = block('o-rist')
    expect(rist).toHaveTextContent('OUT RIST listener :26000')
    expect(rist.querySelector('[data-net]')).toHaveTextContent('net :34004')
    expect(rist).toHaveTextContent('net :34004 · 6.00 Mb/s')
    expect(rist).toHaveAttribute('title', expect.stringContaining(EP.ristListenerOut.detail))
    expect(rist).toHaveAccessibleName(expect.stringContaining(EP.ristListenerOut.detail))
    expect(block('in').querySelector('[data-net]')).toHaveTextContent('net ← 192.0.2.16:34001')
    expect(block('o-udp').querySelector('[data-net]')).toBeNull()
  })

  it('opens the Selected panel with a Network row, a Metrics label row, and the endpoint in the origin line', async () => {
    await open(xcoder())
    await userEvent.click(block('o-rist'))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    const network = panel.querySelector('[data-row="network"]')
    expect(network).toHaveTextContent('listener :34004')
    expect(network).toHaveTextContent(EP.ristListenerOut.detail)
    const metrics = panel.querySelector('[data-row="metrics-label"]')
    expect(metrics).toHaveTextContent(':26000')
    expect(metrics).toHaveTextContent('internal handover port')
    expect(within(panel).getByText('Network')).toBeInTheDocument()
    expect(within(panel).getByText('Metrics label')).toBeInTheDocument()
    expect(within(panel).getByRole('heading', { name: 'OUT RIST listener :26000' })).toBeInTheDocument()
    expect(panel).toHaveTextContent('IN SRT caller :25005 (net ← 192.0.2.16:34001) → Transcode → OUT RIST listener :26000 (net :34004)')
  })

  it('has no Network row for a stream without an endpoint, and no new text anywhere on a path from an older server', async () => {
    await open(xcoder(false))
    expect(document.querySelector('[data-net]')).toBeNull()
    await userEvent.click(block('o-rist'))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(panel.querySelector('[data-row="network"]')).toBeNull()
    expect(panel.querySelector('[data-row="metrics-label"]')).toBeNull()
    expect(block('o-rist')).toHaveTextContent('RIST · 6.00 Mb/s')
  })
})

describe('the table view', () => {
  it('puts the endpoint, muted, after the label of an input and an output, and the sentence in the tooltip', async () => {
    preferPathView('table')
    renderApp('/services/s1?tab=path', backend(xcoder()))
    const row = await waitFor(() => {
      const el = document.querySelector<HTMLElement>('[data-row-id="o-rist"]')
      if (!el) throw new Error('no row')
      return el
    }, { timeout: 5000 })
    expect(row).toHaveTextContent('OUT RIST listener :26000 net :34004')
    expect(row.querySelector('span.opacity-70')).toHaveTextContent('net :34004')
    expect(row).toHaveAttribute('title', expect.stringContaining(EP.ristListenerOut.detail))
    expect(document.querySelector('[data-row-id="o-udp"]')).not.toHaveTextContent('net ')
  })
})

describe('the signal lanes (layout C)', () => {
  async function open(path: ServicePath) {
    preferPathView('flow')
    renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), services: [serviceFixture({ id: 's1', name: 'The Gold Plaza', functions: ['transcode'] })], path: { paths: { s1: path } } }))
    await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-redundancy-card]')).not.toBeNull() }, { timeout: 5000 })
  }
  const tile = (id: string) => {
    const el = document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${CSS.escape(id)}"]`)
    if (!el) throw new Error(`no tile ${id}`)
    return el
  }

  it('turns the second line of a tile into the endpoint, with the bit rate after it, and the title keeps the internal port', async () => {
    await open(goldPlaza({ endpoints: true }))
    const out = tile('o-26007')
    expect(out).toHaveTextContent('OUT SRT :26007')
    expect(out.querySelector('[data-net]')).toHaveTextContent('net :34003')
    expect(out).toHaveTextContent('net :34003 · 6.00 Mb/s')
    expect(out).toHaveAttribute('title', expect.stringContaining(EP.srtListenerOut.detail))
  })

  it('cuts an address that does not fit in the middle and keeps the port, and drops the word net for the arrow', async () => {
    await open(goldPlaza({ endpoints: true }))
    const shown = tile('x-a').querySelector('[data-net]')?.textContent ?? ''
    expect(shown).toMatch(/^← .*:34001$/)
    expect(shown.length).toBeLessThanOrEqual(24)
    // the whole address stays in the tooltip
    expect(tile('x-a')).toHaveAttribute('title', expect.stringContaining('SRT caller: pulls from 192.0.2.16, UDP port 34001.'))
  })

  it('is the tile it was when the server sends no endpoint', async () => {
    await open(goldPlaza())
    expect(document.querySelector('[data-net]')).toBeNull()
    expect(tile('o-26007')).toHaveTextContent('SRT · 6.00 Mb/s')
  })
})

describe('the classic card, where a group is a box of legs', () => {
  // The classic card is what a hop with groups gets in a narrow container.
  beforeEach(() => { vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(450) })

  async function open(path: ServicePath) {
    preferPathView('flow')
    renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), services: [serviceFixture({ id: 's1', name: 'The Gold Plaza', functions: ['transcode'] })], path: { paths: { s1: path } } }))
    await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-group]')).not.toBeNull() }, { timeout: 5000 })
  }

  it('says the endpoint of an SRT input leg after its label, with the sentence as tooltip', async () => {
    await open(goldPlaza({ endpoints: true }))
    const leg = document.querySelector<HTMLElement>('[data-group="x-a:input_ts"] [data-leg="0"]')
    expect(leg).toHaveTextContent('IN SRT caller :25011')
    expect(leg?.querySelector('[data-net]')).toHaveTextContent('net ← 192.0.2.16:34001')
    expect(leg?.querySelector('[data-net]')).toHaveAttribute('title', EP.srtCallerIn.detail)
  })

  it('has no endpoint on a leg from an older server', async () => {
    await open(goldPlaza())
    expect(document.querySelector('[data-group] [data-net]')).toBeNull()
  })
})
