import '@/test/xyflow'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { RedundancyAction } from '@/api/actions'
import type { ServicePath, SharedPath } from '@/api/path'
import type { Role } from '@/domain/roles'
import { storageKey } from '@/preferences/preferences'
import { actionFixture } from '@/test/fakeActionsApi'
import { megDecoderFailure, megGridcast, megWithPlayout, mainBackupInput, singleHop, sourceMuxGatewayDecoder, sourceTwoFilesPaired, sourceTwoFilesStored, threeAlternateInputs, threeInputsToMux } from '@/test/flowFixtures'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { goldenPath, withManyOutputs } from '@/test/pathFixtures'
import { hdMpeg402 } from '@/test/pathLinkFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/*
 * The flow view of the Path tab, the default: the same fixtures as the table tests (PathPanel.test.tsx), drawn as blocks.
 * jsdom has no layout, so these tests read the DOM the component produces (names, attributes, order), not pixels.
 */

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const MEMBERS = [
  { id: 'dec', name: 'Halcyon Channel', functions: ['decode', 'protocol_conversion'], health: 'OK', alarmCount: 0, devices: ['MEG Gridcast'] },
  { id: 'gw', name: 'Halcyon Channel', functions: ['passthrough', 'protocol_conversion'], health: 'OK', alarmCount: 0, devices: ['MEG Gridcast'] },
]

/** The lab case: one merged service, `dec`, whose path is the union of the decoder's and the gateway's. */
function megBackend(shared: SharedPath = megGridcast()) {
  return createFakeBackend({
    ...labFleet(),
    services: [
      serviceFixture({ id: 'dec', name: 'Halcyon Channel', functions: ['passthrough', 'protocol_conversion', 'decode'], memberCount: 2, members: MEMBERS, healthCounts: { OK: 2 } }),
    ],
    path: { paths: { dec: goldenPath('single_device', 'dec'), gw: goldenPath('loop_through', 'gw') }, shared: { dec: shared } },
  })
}

async function waitForFlow() {
  const flow = await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  return flow
}

async function openMeg(shared?: SharedPath) {
  const backend = megBackend(shared)
  const view = renderApp('/services/dec?tab=path', backend)
  return { backend, flow: await waitForFlow(), ...view }
}

async function openPath(path: ServicePath, role?: Role, extra: Parameters<typeof createFakeBackend>[0] = {}) {
  const backend = createFakeBackend({ ...labFleet(), ...(role && { role }), path: { paths: { s1: path } }, ...extra })
  const view = renderApp('/services/s1?tab=path', backend)
  return { backend, flow: await waitForFlow(), ...view }
}

const node = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${CSS.escape(id)}"]`)
  if (!el) throw new Error(`no block ${id}`)
  return el
}
const nodeIds = () => [...document.querySelectorAll<HTMLElement>('[data-flow-node]')].map((n) => n.dataset.rowId ?? '')
const wire = (id: string) => document.querySelector<SVGGElement>(`g[data-edge="${CSS.escape(id)}"]`)
const pill = (id: string) => {
  const el = document.querySelector<HTMLElement>(`button[data-wire="${CSS.escape(id)}"]`)
  if (!el) throw new Error(`no pill ${id}`)
  return el
}
const pills = () => [...document.querySelectorAll<HTMLElement>('button[data-wire]')].map((b) => b.dataset.wire ?? '')
const card = (name: string) => screen.getByRole('group', { name })
const px = (el: HTMLElement, prop: 'left' | 'top' | 'width' | 'height') => Number.parseFloat(el.style[prop])
const litNodes = () => [...document.querySelectorAll<HTMLElement>('[data-flow-node]:not([data-dim])')].map((n) => n.dataset.rowId ?? '')
const dimmed = () => [...document.querySelectorAll<HTMLElement>('[data-flow-node][data-dim]')].map((n) => n.dataset.rowId ?? '')

describe('the flow is the default view of the Path tab', () => {
  it('draws the flow, not the table, and says which view is on', async () => {
    await openPath(goldenPath('chain', 's1'))
    expect(screen.queryByRole('group', { name: 'Service path diagram' })).not.toBeInTheDocument()
    const view = screen.getByRole('group', { name: 'Path view' })
    expect(within(view).getByRole('button', { name: 'Flow' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(view).getByRole('button', { name: 'Table' })).toHaveAttribute('aria-pressed', 'false')
    for (const name of ['vDCM-A', 'vDCM-B', 'vDCM-C']) expect(screen.getByRole('group', { name })).toBeInTheDocument()
  })

  it('switches to the table and back, and remembers the choice per user', async () => {
    const user = userEvent.setup()
    await openPath(goldenPath('chain', 's1'))
    await user.click(screen.getByRole('button', { name: 'Table' }))
    expect(await screen.findByRole('group', { name: 'Service path diagram' })).toBeInTheDocument()
    expect(screen.queryByRole('group', { name: 'Service path flow' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Table' })).toHaveAttribute('aria-pressed', 'true')
    expect(JSON.parse(localStorage.getItem(storageKey('alice')) ?? '{}')).toMatchObject({ pathView: 'table' })
    await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() })
    // The table is fully working: its rows are buttons and the selection panel opens.
    await user.click(within(screen.getByRole('group', { name: 'vDCM-A' })).getByRole('button', { name: /^IN SRT :25004/ }))
    expect(await screen.findByRole('complementary', { name: 'Selected block' })).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Flow' }))
    expect(await screen.findByRole('group', { name: 'Service path flow' })).toBeInTheDocument()
    expect(JSON.parse(localStorage.getItem(storageKey('alice')) ?? '{}')).toMatchObject({ pathView: 'flow' })
  })

  it('opens in the table for a user who chose it earlier', async () => {
    preferPathView('table')
    renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: { s1: goldenPath('chain', 's1') } } }))
    expect(await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.queryByRole('group', { name: 'Service path flow' })).not.toBeInTheDocument()
  })

  it('still works when the browser will not store anything', async () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new DOMException('denied', 'SecurityError') })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('full', 'QuotaExceededError') })
    await openPath(goldenPath('chain', 's1'))
    await userEvent.click(screen.getByRole('button', { name: 'Table' }))
    expect(await screen.findByRole('group', { name: 'Service path diagram' })).toBeInTheDocument()
  })

  it('keeps Path as text, the same hops in the same order', async () => {
    await openPath(goldenPath('pair', 's1'))
    const list = screen.getByRole('list', { name: 'Service path, source to delivery' })
    const hops = within(list).getAllByRole('listitem').filter((li) => li.hasAttribute('data-hop-text')).map((li) => li.getAttribute('data-hop-text'))
    const drawn = [...document.querySelectorAll<HTMLElement>('section[data-hop]')].map((s) => s.dataset.hop)
    expect(drawn).toEqual(hops)
    expect(hops).toEqual(['1:v-m', '1:v-k', '2:v-x'])
  })
})

describe('the lab case (MEG Gridcast, merged service)', () => {
  it('draws one input, protocol conversion, a descrambler and two decoders into the five outputs', async () => {
    await openMeg()
    expect(nodeIds()).toEqual([
      'src',
      'blk:protocol_conversion:lt',
      'lt',
      'blk:descrambling:d-dec0',
      'd-ts-asi',
      'd-ts-udp',
      'd-proc0',
      'd-dec0',
      'd-proc1',
      'd-dec1',
    ])
    expect(screen.getByRole('group', { name: 'MEG Gridcast' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^IN HTTP :25000/ })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^Protocol conversion HTTP → UDP/ })).toBeInTheDocument()
    for (const n of ['OUT 224.223.222.2:2000', 'OUT 224.223.222.1:2000', 'OUT ASI ASI_P4', 'OUT SDI SDI3', 'OUT HDMI HDMI-1']) {
      expect(screen.getByRole('button', { name: new RegExp(`^${n}`) })).toBeInTheDocument()
    }
    // Nine wires, each from one block to the next; the pass-through is not a block.
    expect(document.querySelectorAll('g[data-edge]')).toHaveLength(9)
    expect(screen.queryByRole('button', { name: /^Passthrough/ })).not.toBeInTheDocument()
    expect(screen.getByRole('group', { name: 'Signal flow, left to right' })).toBeInTheDocument()
  })

  it('keeps the owner chips of the merged service: one service says its name, the shared input says how many', async () => {
    await openMeg()
    expect(node('lt').querySelector('[data-owner="gw"]')).toHaveTextContent('Halcyon Channel (GW PC)')
    expect(node('d-dec1').querySelector('[data-owner="dec"]')).toHaveTextContent('Halcyon Channel (DEC PC)')
    expect(node('src').querySelector('[data-owners]')).toHaveTextContent('2 services')
    expect(node('src')).toHaveAccessibleName(/owner Halcyon Channel \(DEC PC\) and Halcyon Channel \(GW PC\)/)
    expect(screen.getByText(/4 branches in 2 services/)).toBeInTheDocument()
    expect(screen.getByRole('list', { name: 'Services in this path' })).toBeInTheDocument()
  })

  it('says where each output comes from, and marks the ABR2TS and the locks as inferred', async () => {
    await openMeg()
    expect(within(node('lt')).getByText('PASS-THROUGH')).toBeInTheDocument()
    expect(within(node('d-ts-udp')).getByText('DESCRAMBLED')).toBeInTheDocument()
    expect(within(node('d-dec0')).getByText('DECODED')).toBeInTheDocument()
    const abr = node('src').querySelector<HTMLElement>('[data-pill="abr2ts"]')
    expect(abr).toHaveAttribute('data-inferred', 'true')
    expect(abr).toHaveTextContent('ABR2TS (inferred)')
    expect(node('src')).toHaveAccessibleName(/ABR2TS \(inferred\)/)
    const marks = [...document.querySelectorAll<HTMLElement>('[role="img"][data-mark]')]
    expect(marks.map((m) => m.dataset.mark).sort()).toEqual(['clear', 'clear', 'scrambled'])
    for (const m of marks) expect(m.getAttribute('aria-label')).toMatch(/\(inferred\)$/)
    // Nothing is claimed about the pass-through or the decoder lanes: no mark on their wires.
    expect(document.querySelector('[data-mark][data-edge="d:src>d-proc0"]')).toBeNull()
  })

  it('draws a wire that carries the service with a pulse that stops for reduced motion', async () => {
    await openMeg()
    const pulses = document.querySelectorAll('g[data-state="ok"] path[data-pulse]')
    expect(pulses).toHaveLength(9)
    for (const p of pulses) expect(p.getAttribute('class')).toContain('motion-reduce:animate-none')
    expect(wire('d:src>d-proc0')?.querySelector('path[marker-end]')).not.toBeNull()
  })

  it('reads as a sentence to a screen reader and puts the wires out of the tree', async () => {
    await openMeg()
    expect(node('blk:descrambling:d-dec0')).toHaveAccessibleName(
      'Descrambling, processing block, status OK, owner Halcyon Channel (DEC PC), fed by IN HTTP :25000, feeds OUT ASI ASI_P4; OUT 224.223.222.1:2000',
    )
    expect(document.querySelector('svg[aria-hidden="true"]')).not.toBeNull()
    expect(node('d-dec0').querySelector('[data-state]')).toHaveTextContent('OK')
  })

  it('lights the whole path of the block under the pointer or focus, and dims the rest', async () => {
    const user = userEvent.setup()
    await openMeg()
    expect(dimmed()).toEqual([])
    await user.hover(node('d-ts-udp'))
    // Upstream only: its descrambler and the input stay lit; the other branches dim.
    expect(dimmed().sort()).toEqual(['blk:protocol_conversion:lt', 'd-dec0', 'd-dec1', 'd-proc0', 'd-proc1', 'd-ts-asi', 'lt'].sort())
    expect(wire('d:blk:descrambling:d-dec0>d-ts-udp')).toHaveAttribute('data-lit', 'true')
    expect(wire('d:src>d-proc0')).toHaveAttribute('data-dim', 'true')
    await user.unhover(node('d-ts-udp'))
    expect(dimmed()).toEqual([])
    // An input lights everything downstream, so nothing dims.
    act(() => { node('src').focus() })
    expect(dimmed()).toEqual([])
    act(() => { node('src').blur() })
    act(() => { node('d-dec0').focus() })
    expect(dimmed()).toContain('lt')
    expect(dimmed()).not.toContain('d-proc0')
    act(() => { node('d-dec0').blur() })
    expect(dimmed()).toEqual([])
  })

  it('selects a block, shows the selection panel with what feeds it and what is inferred, and clears it with Escape', async () => {
    const user = userEvent.setup()
    await openMeg()
    await user.click(node('src'))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(node('src')).toHaveAttribute('aria-pressed', 'true')
    expect(within(panel).getByRole('heading', { name: 'IN HTTP :25000' })).toBeInTheDocument()
    expect(panel).toHaveTextContent('Feeds')
    expect(panel).toHaveTextContent('Protocol conversion, Descrambling, Decode, Decode')
    const type = within(panel).getByText('Input type').nextElementSibling
    expect(type).toHaveTextContent('ABR2TS')
    expect(type).toHaveTextContent('inferred')

    await user.click(node('blk:descrambling:d-dec0'))
    const dpanel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(dpanel).toHaveTextContent('Stream in')
    expect(dpanel).toHaveTextContent('expected scrambled (a descrambler is configured on it; the path stores no scrambling state)')
    expect(within(dpanel).getAllByText('inferred').length).toBeGreaterThanOrEqual(2)
    expect(dpanel).toHaveTextContent('none are stored for this block')

    act(() => { node('blk:descrambling:d-dec0').focus() })
    await user.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('complementary', { name: 'Selected block' })).not.toBeInTheDocument() })
  })

  it('shares the pick with the other tabs, as the table does', async () => {
    const user = userEvent.setup()
    await openMeg()
    await user.click(node('d-dec0'))
    await user.click(screen.getByRole('tab', { name: 'Members' }))
    await user.click(screen.getByRole('tab', { name: 'Path' }))
    await screen.findByRole('complementary', { name: 'Selected block' })
    expect(node('d-dec0')).toHaveAttribute('aria-pressed', 'true')
  })

  it('opens the vDCM on double-click', async () => {
    const { router } = await openMeg()
    await userEvent.dblClick(node('lt'))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/devices/v-m') })
  })

  it('explains the symbols of the flow in the legend, and the table\'s when the table is on', async () => {
    const user = userEvent.setup()
    await openMeg()
    await user.click(screen.getByText('Legend'))
    expect(screen.getByText('Dashed tag (inferred)', { selector: 'dt' })).toBeInTheDocument()
    expect(screen.getByText('Lock, open lock', { selector: 'dt' })).toBeInTheDocument()
    expect(screen.getByText('Pulse on a wire', { selector: 'dt' })).toBeInTheDocument()
    expect(screen.getByText('Name (GW PC)', { selector: 'dt' })).toBeInTheDocument()
    expect(screen.queryByText('One trunk', { selector: 'dt' })).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Table' }))
    await waitFor(() => { expect(screen.getByText('One trunk', { selector: 'dt' })).toBeInTheDocument() })
  })
})

describe('a failing decoder', () => {
  it('shows the alarm on the decoder, breaks its wire and marks what follows it, never touching the other service', async () => {
    await openMeg(megDecoderFailure())
    const decoder = node('d-proc0')
    expect(decoder).toHaveAttribute('data-health', 'ALARM')
    expect(within(decoder).getByText('ALARM')).toBeInTheDocument()
    expect(within(decoder).getByText('ROOT CAUSE')).toBeInTheDocument()
    expect(wire('d:d-proc0>d-dec0')).toHaveAttribute('data-state', 'broken')
    expect(screen.getByRole('img', { name: 'Broken: no signal leaves this block' })).toBeInTheDocument()

    const sdi = node('d-dec0')
    expect(sdi).toHaveAttribute('data-affected', 'inferred')
    expect(sdi).toHaveAttribute('data-health', 'OK') // its own health word is unchanged
    expect(within(sdi).getByText('OK')).toBeInTheDocument()
    expect(sdi.querySelector('[data-pill="affected"]')).toHaveAttribute('data-inferred', 'true')

    // Nothing else is touched: the gateway's output, the descrambler lane and the second decoder.
    for (const id of ['lt', 'd-ts-asi', 'd-ts-udp', 'd-dec1', 'd-proc1']) expect(node(id)).not.toHaveAttribute('data-affected')
    expect(document.querySelectorAll('g[data-state="broken"]')).toHaveLength(1)
    expect(document.querySelectorAll('g[data-state="dead"]')).toHaveLength(0)
  })

  it('says it in the selection panel, with the basis', async () => {
    await openMeg(megDecoderFailure())
    await userEvent.click(node('d-dec0'))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(panel).toHaveTextContent('downstream of Decode, which is in ALARM')
    expect(within(panel).getByText('Affected', { selector: 'dt' }).nextElementSibling).toHaveTextContent('inferred')
  })
})

describe('main and backup input, and a standby device', () => {
  it('draws the backup input and its wire dashed and dimmed, with STANDBY in words, and no pulse', async () => {
    await openPath(mainBackupInput())
    expect(node('in-k')).toHaveAttribute('data-standby', 'true')
    expect(within(node('in-k')).getByText('STANDBY')).toBeInTheDocument()
    expect(within(node('in-k')).getByText('B · BACKUP')).toBeInTheDocument()
    expect(within(node('in-m')).getByText('A · MAIN')).toBeInTheDocument()
    expect(node('in-m')).not.toHaveAttribute('data-standby')
    expect(wire('d:in-k>tc')).toHaveAttribute('data-state', 'standby')
    expect(wire('d:in-k>tc')?.querySelector('path[data-pulse]')).toBeNull()
    expect(wire('d:in-m>tc')?.querySelector('path[data-pulse]')).not.toBeNull()
    expect(wire('d:tc>o-1')).toHaveAttribute('data-state', 'ok')
  })

  it('stacks the legs of a pair, hides the standby one on request, and wires the connections to their inputs', async () => {
    const user = userEvent.setup()
    await openPath(goldenPath('pair', 's1'))
    expect(screen.getByRole('group', { name: 'vDCM-Source-01 MAIN' })).toHaveAttribute('data-active', 'false')
    expect(within(screen.getByRole('group', { name: 'vDCM-Source-01 MAIN' })).getByText('standby')).toBeInTheDocument()
    expect(screen.getByRole('group', { name: 'Source BACKUP' })).toHaveAttribute('data-active', 'true')
    const x = screen.getByRole('group', { name: 'CX vDCM-xCoder-03' })
    expect(within(x).getAllByText('STANDBY')).toHaveLength(1)
    expect(within(x).getByRole('button', { name: /^ABR transcode ×2/ })).toBeInTheDocument()
    expect(within(x).getByRole('button', { name: /^Packager DASH \+ HLS/ })).toBeInTheDocument()
    // The standby connection is a dashed wire with a dashed pill; the carrying one is solid. Both reach their own input.
    const standby = screen.getByRole('button', { name: /^UDP link from vDCM-Source-01 output 233\.31\.1\.11:50000 to CX vDCM-xCoder-03 input A .*standby/ })
    expect(standby).toHaveAttribute('data-active', 'false')
    expect(standby).toHaveClass('border-dashed')
    expect(wire('x:m-ts>x-srcA')).toHaveAttribute('data-state', 'standby')
    const carrying = screen.getByRole('button', { name: /^UDP link from Source output 233\.31\.2\.11:50000 to CX vDCM-xCoder-03 input B/ })
    expect(carrying).toHaveAttribute('data-active', 'true')
    expect(wire('x:k-ts>x-srcB')).toHaveAttribute('data-state', 'ok')
    expect(screen.queryByRole('list', { name: /Connections into/ })).not.toBeInTheDocument()
    await user.click(screen.getByRole('checkbox', { name: 'Show standby' }))
    await waitFor(() => { expect(screen.queryByRole('group', { name: 'vDCM-Source-01 MAIN' })).not.toBeInTheDocument() })
    expect(screen.getByRole('group', { name: 'Source BACKUP' })).toBeInTheDocument()
  })

  it('ends a path with the unresolved stub, and a receive-only device with its input only', async () => {
    await openPath(goldenPath('partial', 's1'))
    const stub = screen.getByRole('note')
    expect(stub).toHaveTextContent('the stream on this input carries a service that is not part of this one')
    expect(stub).toHaveTextContent('Upstream-A')
    expect(within(stub).queryByRole('link')).not.toBeInTheDocument()
  })

  it('draws the receive-only stage with its chip and note', async () => {
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { s1: goldenPath('receive_only_alarm', 's1', { receiversOmitted: 3 }) } } })
    renderApp('/services/s1?tab=path', backend)
    await waitForFlow()
    expect(screen.getByTestId('receive-only-note')).toHaveTextContent('Received at MUX 01 and MUX 02, not forwarded.')
    const main = screen.getByRole('group', { name: 'MUX 01 MAIN' })
    expect(main).toHaveAttribute('data-receive-only', 'true')
    expect(within(main).getByText('Receive only')).toBeInTheDocument()
    expect(within(main).getByText('Received, not forwarded')).toBeInTheDocument()
    expect(main.querySelectorAll('[data-flow-node]')).toHaveLength(1)
    expect(main.querySelector('[data-flow-node]')).toHaveAttribute('data-health', 'WARNING')
    expect(within(screen.getByRole('group', { name: 'MUX 02 BACKUP' })).getByText('standby')).toBeInTheDocument()
  })

  it('shows the pool spares and the failed main of a take-over', async () => {
    await openPath(goldenPath('pool_takeover', 's1'))
    expect(within(screen.getByRole('group', { name: 'Service path flow' })).getAllByText('Pool Pool: 0 of 1 spare available')).toHaveLength(2)
    expect(within(screen.getByRole('group', { name: 'Main-1 MAIN' })).getByText('unreachable')).toBeInTheDocument()
  })
})

describe('three inputs into one multiplexer', () => {
  it('draws the three inputs converging on a block marked MUX, because the output says it carries services of all three', async () => {
    await openPath(threeInputsToMux())
    expect(nodeIds()).toEqual(['in-a', 'in-b', 'in-c', 'blk:passthrough:mx', 'o-mx'])
    const mux = node('blk:passthrough:mx')
    expect(within(mux).getByText('Multiplexer')).toBeInTheDocument()
    expect(within(mux).getByText('3 inputs → 1 output')).toBeInTheDocument()
    expect(mux.querySelector('[data-pill="mux"]')).not.toHaveAttribute('data-inferred')
    expect(mux).not.toHaveAccessibleName(/MUX \(inferred\)/)
    expect(document.querySelectorAll('g[data-edge]')).toHaveLength(4)
    expect(document.querySelector('[data-pairing-note]')).toBeNull()
    expect(node('in-b')).toHaveAttribute('data-health', 'WARNING')
    await userEvent.click(mux)
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(panel).toHaveTextContent('stores this step as Passthrough')
    expect(within(panel).getByText('Multiplexer').nextElementSibling).toHaveTextContent('stored')
  })

  it('draws no multiplexer when the same inputs carry no feeders: they are alternates of one output', async () => {
    await openPath(threeAlternateInputs())
    expect(nodeIds()).toEqual(['in-a', 'in-b', 'in-c', 'o-mx'])
    expect(screen.queryByText('Multiplexer')).not.toBeInTheDocument()
    expect(document.querySelector('[data-pill="mux"]')).toBeNull()
  })
})

describe('the Source device: two files, two outputs', () => {
  it('draws one chain per file when the path stores one lane per file: no multiplexer, no joined wires, nothing unknown', async () => {
    await openPath(sourceTwoFilesPaired())
    expect(nodeIds()).toEqual(['f-25013', 'blk:protocol_conversion:src:f-25013', 'o-233-32', 'f-25016', 'blk:protocol_conversion:src:f-25016', 'o-233-33'])
    expect(screen.queryByText('Multiplexer')).not.toBeInTheDocument()
    expect(document.querySelector('[data-pairing-note]')).toBeNull()
    expect(document.querySelector('[data-pairing]')).toBeNull()
    expect(document.querySelector('[data-pill="pairing"]')).toBeNull()
    expect(document.body).not.toHaveTextContent('1 TS')
    expect(node('o-233-33')).toHaveAccessibleName(/fed by Protocol conversion/)
    expect(document.querySelectorAll('g[data-edge]')).toHaveLength(4)
  })

  it('draws the path as stored before, one lane with both files, as a group that says it does not know the pairing', async () => {
    const user = userEvent.setup()
    await openPath(sourceTwoFilesStored())
    expect(nodeIds()).toEqual(['f-25013', 'f-25016', 'blk:passthrough:src', 'blk:protocol_conversion:src', 'o-233-33', 'o-233-32'])
    // No multiplexer, and never a claim of one TS.
    expect(screen.queryByText('Multiplexer')).not.toBeInTheDocument()
    expect(document.querySelector('[data-pill="mux"]')).toBeNull()
    expect(document.body).not.toHaveTextContent('1 TS')
    // The shared step says what it is, and the card says what is not stored.
    const shared = node('blk:passthrough:src')
    expect(within(shared).getByText('2 inputs · 2 outputs')).toBeInTheDocument()
    expect(shared.querySelector('[data-pill="pairing"]')).toHaveTextContent('PAIRING NOT STORED')
    expect(shared).toHaveAccessibleName(/which input feeds which output is not stored/)
    const note = document.querySelector<HTMLElement>('[data-pairing-note]')
    expect(note).toHaveTextContent('which input feeds which output is not stored')
    expect(note).toHaveAccessibleName(/TSFILE :25013, TSFILE :25016.*233\.33\.1\.2:50000, 233\.32\.1\.8:50000/)
    // Every wire of the lane is dotted, neutral and does not pulse.
    const wires = [...document.querySelectorAll<SVGGElement>('g[data-edge^="d:"]')]
    expect(wires).toHaveLength(5)
    expect(wires.every((w) => w.getAttribute('data-pairing') === 'unknown' && w.getAttribute('data-state') === 'ok')).toBe(true)
    expect(document.querySelector('[data-pulse]')).toBeNull()
    // The selection panel marks the pairing as unknown, not as stored or inferred.
    await user.click(node('f-25013'))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(within(panel).getByText('Pairing').nextElementSibling).toHaveTextContent('unknown')
    expect(panel).toHaveTextContent('which of the outputs of this chain this input feeds is not stored')
  })

  it('shows the lab path (version 611 of HD MPEG4 02) without a multiplexer, and keeps the links across', async () => {
    await openPath(hdMpeg402())
    expect(screen.queryByText('Multiplexer')).not.toBeInTheDocument()
    expect(document.querySelectorAll('[data-pairing-note]')).toHaveLength(1)
    expect(within(card('Source')).getByText('PAIRING NOT STORED')).toBeInTheDocument()
    expect(pills()).toHaveLength(4)
  })
})

describe('connections between devices', () => {
  it('draws each as a pill on a curve into the input it feeds, named from output to input', async () => {
    const user = userEvent.setup()
    await openPath(hdMpeg402())
    const pills = [...document.querySelectorAll<HTMLElement>('button[data-wire]')].map((b) => b.getAttribute('aria-label'))
    expect(pills).toEqual(
      expect.arrayContaining([
        'UDP link from Source output 233.32.1.8:50000 to MUX 01 input A 233.32.1.8:50000, OK',
        'UDP link from Source output 233.33.1.2:50000 to MUX 01 input B 233.33.1.2:50000, standby, WARNING',
      ]),
    )
    expect(screen.queryByRole('list', { name: /Connections into/ })).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /^UDP link from Source output 233\.32\.1\.8:50000 to MUX 01 input A/ }))
    expect(await screen.findByRole('complementary', { name: 'Selected link' })).toHaveTextContent('233.32.1.8:50000')
  })

  it('lights the link of the row of the links table under the pointer', async () => {
    const user = userEvent.setup()
    await openPath(hdMpeg402())
    await user.click(screen.getByRole('button', { name: 'Links (4)' }))
    const table = screen.getByRole('table', { name: /Links between devices/ })
    const row = within(table).getAllByRole('row')[1] as HTMLElement
    await user.hover(row)
    const lit = [...document.querySelectorAll('button[data-edge][data-lit]')]
    expect(lit).toHaveLength(1)
    expect(lit[0]?.getAttribute('data-edge')).toBe(row.getAttribute('data-link-row'))
  })
})

describe('zoom, width and size', () => {
  it('zooms in and out and fits again', async () => {
    const user = userEvent.setup()
    await openPath(goldenPath('novax', 's1'))
    const root = screen.getByRole('group', { name: 'Service path flow' })
    const scale = () => Number(root.dataset.scale)
    const fit = scale()
    expect(fit).toBeGreaterThan(0.3)
    await user.click(screen.getByRole('button', { name: 'Zoom out' }))
    expect(scale()).toBeLessThan(fit)
    await user.click(screen.getByRole('button', { name: 'Zoom in' }))
    await user.click(screen.getByRole('button', { name: 'Zoom in' }))
    expect(scale()).toBeGreaterThan(fit)
    await user.click(screen.getByRole('button', { name: 'Fit the flow to the view' }))
    expect(scale()).toBeCloseTo(fit, 2)
  })

  it('draws an outline, top to bottom, in a narrow container such as the 450 px side panel', async () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(450)
    await openMeg()
    const root = screen.getByRole('group', { name: 'Service path flow' })
    expect(root).toHaveAttribute('data-orientation', 'v')
    expect(root.dataset.scale).toBe('1.00')
    expect(screen.getByRole('group', { name: 'Signal flow, top to bottom' })).toHaveAttribute('data-orientation', 'v')
    // One block per row, in reading order, indented by rank; nothing to zoom.
    const tops = nodeIds().map((id) => Number.parseFloat(node(id).parentElement?.style.top ?? 'NaN'))
    expect(tops).toEqual([...tops].sort((a, b) => a - b))
    expect(new Set(tops).size).toBe(tops.length)
    const left = (id: string) => Number.parseFloat(node(id).parentElement?.style.left ?? 'NaN')
    expect(left('src')).toBeLessThan(left('lt'))
    for (const id of nodeIds()) expect(left(id) + Number.parseFloat(node(id).parentElement?.style.width ?? '0')).toBeLessThanOrEqual(450)
    expect(screen.queryByRole('button', { name: 'Zoom in' })).not.toBeInTheDocument()
    // Everything still works there: select, and the owner chips are on the blocks.
    await userEvent.click(node('d-dec1'))
    expect(await screen.findByRole('complementary', { name: 'Selected block' })).toBeInTheDocument()
    expect(node('lt').querySelector('[data-owner="gw"]')).not.toBeNull()
  })

  it('draws the columns again in a wide container', async () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(1100)
    await openMeg()
    expect(screen.getByRole('group', { name: 'Service path flow' })).toHaveAttribute('data-orientation', 'h')
    const left = (id: string) => Number.parseFloat(node(id).parentElement?.style.left ?? 'NaN')
    expect(left('src')).toBeLessThan(left('blk:descrambling:d-dec0'))
    expect(left('blk:descrambling:d-dec0')).toBeLessThan(left('d-ts-udp'))
  })

  it('folds a lane of more than 6 outputs into one block, opens it on click and folds it again', async () => {
    const user = userEvent.setup()
    await openPath(withManyOutputs(goldenPath('novax', 's1'), 25))
    const folded = screen.getByRole('button', { name: '27 outputs, worst ALARM. Show them' })
    expect(folded).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByRole('button', { name: /^OUT SRT listener :27003/ })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^OUT SRT listener :26005/ })).toBeInTheDocument()
    await user.click(folded)
    expect(await screen.findByRole('button', { name: /^OUT SRT listener :27003/ })).toBeInTheDocument()
    const fold = screen.getByRole('button', { name: /^Fold the 27 outputs of/ })
    await user.click(fold)
    expect(await screen.findByRole('button', { name: '27 outputs, worst ALARM. Show them' })).toBeInTheDocument()
  })

  it('draws a path with no lanes, as stored before lanes existed', async () => {
    const stored = singleHop({
      inputs: [{ id: 'i', label: 'IN UDP 239.1.1.1:5000', protocol: 'UDP' }],
      blocks: [{ id: 'blk:passthrough:i', type: 'passthrough', label: 'Passthrough' }],
      outputs: [{ id: 'o', label: 'OUT SRT listener :26000', protocol: 'SRT' }],
      edges: [['i', 'blk:passthrough:i'], ['blk:passthrough:i', 'o']],
    })
    await openPath(stored)
    expect(nodeIds()).toEqual(['i', 'o'])
    expect(document.querySelector('[data-pill="origin"]')).toBeNull()
  })

  it('gives way to the table for a path with too many blocks to read', async () => {
    const outputs = Array.from({ length: 70 }, (_, i) => ({ id: `o${String(i)}`, label: `OUT UDP 239.9.9.${String(i)}:5000`, protocol: 'UDP' }))
    const big = singleHop({
      inputs: [{ id: 'i', label: 'IN UDP 239.1.1.1:5000', protocol: 'UDP' }],
      outputs,
      edges: outputs.map((o): [string, string] => ['i', o.id]),
    })
    renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: { s1: big } } }))
    expect(await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.getByText(/more than 60 blocks, too many to read as a flow/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Flow' })).toBeDisabled()
    expect(screen.queryByRole('group', { name: 'Service path flow' })).not.toBeInTheDocument()
  })
})

describe('keyboard', () => {
  it('has the signal as its tab order, and arrows that follow it', async () => {
    const user = userEvent.setup()
    await openMeg()
    const order = nodeIds()
    expect(order.slice(0, 3)).toEqual(['src', 'blk:protocol_conversion:lt', 'lt'])
    act(() => { node('src').focus() })
    await user.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(node('blk:protocol_conversion:lt'))
    await user.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(node('lt'))
    await user.keyboard('{ArrowLeft}')
    expect(document.activeElement).toBe(node('blk:protocol_conversion:lt'))
    await user.keyboard('{ArrowDown}')
    expect(document.activeElement).toBe(node('lt'))
    await user.keyboard('{ArrowDown}')
    expect(document.activeElement).toBe(node('blk:descrambling:d-dec0'))
    await user.keyboard('{ArrowUp}{ArrowUp}{ArrowLeft}')
    expect(document.activeElement).toBe(node('src'))
    // Tab walks the same order.
    await user.tab()
    expect(nodeIds()).toContain((document.activeElement as HTMLElement).dataset.rowId)
  })

  it('picks the block on Enter and on Space', async () => {
    const user = userEvent.setup()
    await openMeg()
    act(() => { node('d-dec1').focus() })
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('complementary', { name: 'Selected block' })).toHaveTextContent('HDMI-1')
    expect(node('d-dec1')).toHaveAttribute('aria-pressed', 'true')
  })
})

describe('Make active on the standby input', () => {
  const B = { role: 'alternate' as const, label: 'IN 233.31.2.11:50000', entityId: 'x-srcB' }
  const A = { role: 'main' as const, label: 'IN 233.31.1.11:50000', entityId: 'x-srcA' }
  const toA = (): RedundancyAction =>
    actionFixture({
      id: 'act_a',
      title: 'Use input 233.31.1.11:50000 on CX vDCM-xCoder-03',
      vdcmId: 'v-x',
      vdcmName: 'CX vDCM-xCoder-03',
      entity: { entityId: 'x-srcA', kind: 'source', label: A.label },
      from: B,
      to: A,
    })
  const healthy = () => {
    const path = goldenPath('pair', 's1')
    for (const st of path.stages) for (const h of st.hops) for (const n of h.inputs) n.health = 'OK'
    return path
  }
  const open = (role: Role) => openPath(healthy(), role, { actions: { actions: { s1: [toA()] } } })

  it('puts the button on the standby input only, for an engineer, reachable by keyboard', async () => {
    await open('engineer')
    const button = await screen.findByRole('button', { name: /Make input A active/ })
    expect(button).toHaveAttribute('data-switch-row', 'v-x|x-srcA')
    expect(node('x-srcA').parentElement).toContainElement(button)
    expect(document.querySelectorAll('[data-switch-row]')).toHaveLength(1)
    // Hidden until the card is pointed at, focused or picked, but never out of the tab order.
    expect(button).toHaveClass('opacity-0')
    expect(button).toHaveClass('group-focus-within/row:opacity-100')
    expect(button.className).not.toContain('hidden')
    expect(node('x-srcB').parentElement?.querySelector('[data-switch-row]')).toBeNull()
  })

  it('opens the popover from the card, with one check of the device first', async () => {
    const user = userEvent.setup()
    const { backend } = await open('engineer')
    await user.click(await screen.findByRole('button', { name: /Make input A active/ }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByRole('heading', { name: /Switch input to A/ })).toBeInTheDocument()
    await waitFor(() => { expect(backend.find('POST', /\/actions\/act_a$/)).toHaveLength(1) })
    expect(backend.find('POST', /\/actions\/act_a$/)[0]?.body).toMatchObject({ dryRun: true, via: 'path' })
    await user.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('has the same button in the selection panel, and nothing for an operator or a viewer', async () => {
    const user = userEvent.setup()
    await open('engineer')
    await user.click(node('x-srcA'))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(await within(panel).findByRole('button', { name: /Make input A active/ })).toBeInTheDocument()
  })

  it.each<Role>(['operator', 'viewer'])('shows %s no button', async (role) => {
    await open(role)
    expect(document.querySelector('[data-switch-row]')).toBeNull()
  })
})

describe('states of the flow tab', () => {
  it('keeps the empty state for a service without a path', async () => {
    renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: { s1: goldenPath('chain', 's1', { version: 0, stages: [], edges: [], unresolved: [] }) } } }))
    expect(await screen.findByRole('heading', { name: 'No path yet' })).toBeInTheDocument()
  })

  it('keeps the error state', async () => {
    renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { failWith: 403 } }))
    expect(await screen.findByRole('heading', { name: 'Could not load the service path' })).toBeInTheDocument()
  })

  it('draws a device with inputs only, without lanes or wires', async () => {
    const path = goldenPath('single_device', 's1')
    await openPath(path)
    expect(document.querySelectorAll('[data-flow-node]').length).toBeGreaterThan(1)
  })
})


describe('devices wired across: source, MUX main and backup, gateway, decoder', () => {
  const open = () => openPath(sourceMuxGatewayDecoder())

  it('lays the stages out left to right, a main and its backup stacked in one column', async () => {
    await open()
    const [src, m1, m2, gw, dec] = ['Source', 'MUX 01 MAIN', 'MUX 02 BACKUP', 'Gateway', 'Decoder'].map(card)
    if (!src || !m1 || !m2 || !gw || !dec) throw new Error('missing card')
    expect(px(src, 'left')).toBeLessThan(px(m1, 'left'))
    expect(px(m1, 'left')).toBe(px(m2, 'left'))
    expect(px(m1, 'top')).toBeLessThan(px(m2, 'top'))
    expect(px(m1, 'top') + px(m1, 'height')).toBeLessThan(px(m2, 'top'))
    expect(px(m1, 'left') + px(m1, 'width')).toBeLessThan(px(gw, 'left'))
    expect(px(gw, 'left') + px(gw, 'width')).toBeLessThan(px(dec, 'left'))
    expect(m2).toHaveAttribute('data-active', 'false')
    expect(within(m2).getByText('standby')).toBeInTheDocument()
  })

  it('draws a curve and a named pill for each of the five links, and no chips above the cards', async () => {
    await open()
    expect(pills()).toEqual(['x:src-o1>m1-in', 'x:src-o2>m2-in', 'x:m1-out>gw-a', 'x:m2-out>gw-b', 'x:gw-out>dec-in'])
    expect(document.querySelectorAll('[data-cross-wires] g[data-edge]')).toHaveLength(5)
    expect(screen.queryByRole('list', { name: /Connections into/ })).not.toBeInTheDocument()
    expect(pill('x:src-o1>m1-in')).toHaveAccessibleName('SRT link from Source output SRT listener :9001 to MUX 01 input SRT :9001, 10.1.1.5:9001, OK')
    expect(pill('x:m1-out>gw-a')).toHaveAccessibleName('UDP link from MUX 01 output 239.2.1.1:6000 to Gateway input A 239.2.1.1:6000, 10.00 Mb/s, OK')
    expect(pill('x:m2-out>gw-b')).toHaveAccessibleName('UDP link from MUX 02 output 239.2.2.1:6000 to Gateway input B 239.2.2.1:6000, 10.00 Mb/s, standby, OK')
    expect(pill('x:gw-out>dec-in')).toHaveAccessibleName(/to Decoder input SRT :7000, 10\.1\.4\.2:7000, 8\.00 Mb\/s, WARNING$/)
    // The pill says protocol, port and bit rate.
    expect(pill('x:m1-out>gw-a')).toHaveTextContent('UDP :6000 · 10.00 Mb/s')
  })

  it('starts each curve at the right side of the output block and ends it at the left side of the input block', async () => {
    await open()
    // Block position in the picture: the card, its border, its header (44 px), the border of the body, then the block.
    const at = (cardName: string, id: string) => {
      const c = card(cardName)
      const n = node(id).parentElement as HTMLElement
      return { left: px(c, 'left') + 2 + px(n, 'left'), right: px(c, 'left') + 2 + px(n, 'left') + px(n, 'width'), mid: px(c, 'top') + 2 + 44 + 1 + px(n, 'top') + px(n, 'height') / 2 }
    }
    const ends = (id: string) => {
      const d = wire(id)?.querySelector('path:nth-of-type(2)')?.getAttribute('d') ?? ''
      const n = d.match(/-?\d+\.?\d*/g)?.map(Number) ?? []
      return { x1: n[0], y1: n[1], x2: n[n.length - 2], y2: n[n.length - 1] }
    }
    const cases: [string, [string, string], [string, string]][] = [
      ['x:src-o1>m1-in', ['Source', 'src-o1'], ['MUX 01 MAIN', 'm1-in']],
      ['x:src-o2>m2-in', ['Source', 'src-o2'], ['MUX 02 BACKUP', 'm2-in']],
      ['x:m1-out>gw-a', ['MUX 01 MAIN', 'm1-out'], ['Gateway', 'gw-a']],
      ['x:m2-out>gw-b', ['MUX 02 BACKUP', 'm2-out'], ['Gateway', 'gw-b']],
      ['x:gw-out>dec-in', ['Gateway', 'gw-out'], ['Decoder', 'dec-in']],
    ]
    for (const [id, from, to] of cases) {
      const a = at(...from)
      const b = at(...to)
      const e = ends(id)
      expect(e.x1, id).toBeCloseTo(a.right, 1)
      expect(e.y1, id).toBeCloseTo(a.mid, 1)
      expect(e.x2, id).toBeCloseTo(b.left, 1)
      expect(e.y2, id).toBeCloseTo(b.mid, 1)
    }
  })

  it('draws the standby legs dashed and dimmed, without the pulse of a carrying wire', async () => {
    await open()
    for (const id of ['x:src-o2>m2-in', 'x:m2-out>gw-b']) {
      expect(wire(id)).toHaveAttribute('data-state', 'standby')
      expect(wire(id)?.querySelector('path[data-pulse]')).toBeNull()
      expect(wire(id)?.querySelector('path[stroke-dasharray="5 6"]')).not.toBeNull()
      expect(pill(id)).toHaveClass('border-dashed')
      expect(pill(id)).toHaveAttribute('data-active', 'false')
    }
    for (const id of ['x:src-o1>m1-in', 'x:m1-out>gw-a', 'x:gw-out>dec-in']) {
      expect(wire(id)).toHaveAttribute('data-state', 'ok')
      expect(wire(id)?.querySelector('path[data-pulse]')).not.toBeNull()
      expect(pill(id)).not.toHaveClass('border-dashed')
    }
    // The wire into the decoder has a warning health: its pill says so in words, not only in colour.
    expect(pill('x:gw-out>dec-in')).toHaveTextContent('WARNING')
    expect(card('MUX 02 BACKUP')).toHaveClass('border-dashed')
  })

  it('shows a broken link in red with a cross, and says it in its name', async () => {
    const path = sourceMuxGatewayDecoder()
    const e = path.edges.find((x) => x.id === 'x:m1-out>gw-a')
    if (e) e.health = 'ALARM'
    await openPath(path)
    expect(wire('x:m1-out>gw-a')).toHaveAttribute('data-state', 'broken')
    expect(pill('x:m1-out>gw-a')).toHaveAttribute('data-state', 'broken')
    expect(pill('x:m1-out>gw-a')).toHaveAccessibleName(/, ALARM$/)
    expect(pill('x:m1-out>gw-a')).toHaveTextContent('ALARM')
  })

  it('lights the whole path through a block across the cards, and dims the rest, standby legs included', async () => {
    const user = userEvent.setup()
    await open()
    expect(dimmed()).toEqual([])
    await user.hover(node('m1-out'))
    expect(litNodes().sort()).toEqual(['dec', 'dec-in', 'dec-out', 'gw-a', 'gw-out', 'm1-in', 'm1-out', 'src-in', 'src-o1'].sort())
    for (const id of ['x:src-o1>m1-in', 'x:m1-out>gw-a', 'x:gw-out>dec-in']) {
      expect(wire(id)).toHaveAttribute('data-lit', 'true')
      expect(pill(id)).toHaveAttribute('data-lit', 'true')
    }
    for (const id of ['x:src-o2>m2-in', 'x:m2-out>gw-b']) {
      expect(wire(id)).toHaveAttribute('data-dim', 'true')
      expect(pill(id)).toHaveAttribute('data-dim', 'true')
    }
    expect(dimmed()).toEqual(expect.arrayContaining(['m2-in', 'm2-out', 'gw-b', 'src-o2']))
    await user.unhover(node('m1-out'))
    expect(dimmed()).toEqual([])
  })

  it('lights the path through a link under the pointer or in focus, from the first block to the last', async () => {
    const user = userEvent.setup()
    await open()
    await user.hover(pill('x:m2-out>gw-b'))
    expect(litNodes()).toEqual(expect.arrayContaining(['src-in', 'src-o2', 'm2-in', 'm2-out', 'gw-b', 'gw-out', 'dec-in', 'dec-out']))
    expect(litNodes()).not.toContain('m1-out')
    await user.unhover(pill('x:m2-out>gw-b'))
    act(() => { pill('x:m1-out>gw-a').focus() })
    expect(litNodes()).toContain('m1-in')
    expect(litNodes()).not.toContain('m2-in')
    act(() => { pill('x:m1-out>gw-a').blur() })
    expect(dimmed()).toEqual([])
  })

  it('picks a link with a click or Enter and shows protocol, health, bit rate and both ends in the panel', async () => {
    const user = userEvent.setup()
    await open()
    await user.click(pill('x:gw-out>dec-in'))
    const panel = await screen.findByRole('complementary', { name: 'Selected link' })
    expect(within(panel).getByRole('heading', { name: 'SRT link' })).toBeInTheDocument()
    const facts = (name: string) => within(panel).getByText(name, { selector: 'dt' }).nextElementSibling?.textContent
    expect(facts('Protocol')).toBe('SRT')
    expect(facts('Address')).toBe('10.1.4.2:7000')
    expect(facts('Bit rate')).toBe('8.00 Mb/s')
    expect(facts('Health')).toBe('WARNING')
    expect(facts('From')).toBe('Gateway · output SRT listener :7000')
    expect(facts('To')).toContain('Decoder · input SRT :7000')
    expect(pill('x:gw-out>dec-in')).toHaveAttribute('aria-pressed', 'true')
    // Its path stays lit without the pointer.
    expect(litNodes()).toContain('dec-out')
    // The standby leg feeds the gateway too, so it is on the path through the link out of the gateway: nothing dims.
    expect(dimmed()).toEqual([])
  })

  it('clears the picked link with Escape or the button, and picking a block drops the link', async () => {
    const user = userEvent.setup()
    await open()
    act(() => { pill('x:m1-out>gw-a').focus() })
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('complementary', { name: 'Selected link' })).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('complementary', { name: 'Selected link' })).not.toBeInTheDocument() })
    await user.click(pill('x:m1-out>gw-a'))
    await user.click(await within(await screen.findByRole('complementary', { name: 'Selected link' })).findByRole('button', { name: 'Clear selection' }))
    expect(screen.queryByRole('complementary', { name: 'Selected link' })).not.toBeInTheDocument()
    await user.click(pill('x:m1-out>gw-a'))
    await user.click(node('dec'))
    expect(screen.queryByRole('complementary', { name: 'Selected link' })).not.toBeInTheDocument()
    expect(await screen.findByRole('complementary', { name: 'Selected block' })).toBeInTheDocument()
    expect(pill('x:m1-out>gw-a')).toHaveAttribute('aria-pressed', 'false')
  })

  it('opens the receiving input from the link panel', async () => {
    const user = userEvent.setup()
    await open()
    await user.click(pill('x:m1-out>gw-a'))
    await user.click(await screen.findByRole('button', { name: 'Select the input' }))
    expect(await screen.findByRole('complementary', { name: 'Selected block' })).toHaveTextContent('IN 239.2.1.1:6000')
  })

  it('puts the links in the tab order stage by stage: the cards of a stage, then the links that leave them', async () => {
    await open()
    const order = [...document.querySelectorAll<HTMLElement>('[data-flow-node], [data-wire]')].map((e) => e.dataset.rowId ?? `~${e.dataset.wire ?? ''}`)
    const at = (id: string) => order.indexOf(id)
    // Every block of a card comes before the links that leave the card, and those before the next stage.
    expect(at('src-in')).toBeLessThan(at('src-o2'))
    expect(at('src-o2')).toBeLessThan(at('~x:src-o1>m1-in'))
    expect(at('~x:src-o2>m2-in')).toBeLessThan(at('m1-in'))
    expect(at('m1-out')).toBeLessThan(at('~x:m1-out>gw-a'))
    expect(at('~x:m1-out>gw-a')).toBeLessThan(at('m2-in'))
    expect(at('m2-out')).toBeLessThan(at('~x:m2-out>gw-b'))
    expect(at('~x:m2-out>gw-b')).toBeLessThan(at('gw-a'))
    expect(at('gw-out')).toBeLessThan(at('~x:gw-out>dec-in'))
    expect(at('~x:gw-out>dec-in')).toBeLessThan(at('dec-in'))
  })

  it('moves along the links with the arrow keys: from an output to the input it feeds, and back', async () => {
    const user = userEvent.setup()
    await open()
    act(() => { node('src-o1').focus() })
    await user.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(node('m1-in'))
    await user.keyboard('{ArrowLeft}')
    expect(document.activeElement).toBe(node('src-o1'))
    // Inside a card the arrows still follow the stored wires; at the end of a card they cross to the next.
    act(() => { node('m1-in').focus() })
    await user.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(node('m1-out'))
    await user.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(node('gw-a'))
    // From a link: Left to its source block, Right to the block it feeds.
    act(() => { pill('x:gw-out>dec-in').focus() })
    await user.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(node('dec-in'))
    act(() => { pill('x:gw-out>dec-in').focus() })
    await user.keyboard('{ArrowLeft}')
    expect(document.activeElement).toBe(node('gw-out'))
    // Down and Up go through the reading order, from one card into the next.
    act(() => { node('src-o2').focus() })
    await user.keyboard('{ArrowDown}')
    expect(document.activeElement).toBe(node('m1-in'))
    await user.keyboard('{ArrowUp}')
    expect(document.activeElement).toBe(node('src-o2'))
  })

  it('names what a block receives and sends over a link', async () => {
    await open()
    expect(node('gw-a')).toHaveAccessibleName(/receives UDP link from MUX 01 output 239\.2\.1\.1:6000/)
    expect(node('src-o1')).toHaveAccessibleName(/sends SRT link to MUX 01 input SRT :9001/)
  })

  it('keeps Path as text right: every link of the picture is in the list, from output to input', async () => {
    const user = userEvent.setup()
    await open()
    await user.click(screen.getByRole('button', { name: 'Path as text' }))
    const list = screen.getByRole('list', { name: 'Service path, source to delivery' })
    expect(list).toHaveTextContent('goes to MUX 01 over SRT 10.1.1.5:9001 (active, OK)')
    expect(list).toHaveTextContent('goes to Gateway over UDP 239.2.2.1:6000 (inactive, OK)')
    expect(list).toHaveTextContent('goes to Decoder over SRT 10.1.4.2:7000 (active, WARNING)')
    const hops = within(list).getAllByRole('listitem').filter((li) => li.hasAttribute('data-hop-text')).map((li) => li.getAttribute('data-hop-text'))
    expect(hops).toEqual([...document.querySelectorAll<HTMLElement>('section[data-hop]')].map((s) => s.dataset.hop))
  })

  it('hides the standby leg and its links with Show standby off, and keeps the rest wired', async () => {
    const user = userEvent.setup()
    await open()
    await user.click(screen.getByRole('checkbox', { name: 'Show standby' }))
    await waitFor(() => { expect(screen.queryByRole('group', { name: 'MUX 02 BACKUP' })).not.toBeInTheDocument() })
    expect(pills()).toEqual(['x:src-o1>m1-in', 'x:m1-out>gw-a', 'x:gw-out>dec-in'])
  })

  it('shows the links in the table too, and the Table view is the Table', async () => {
    const user = userEvent.setup()
    await open()
    await user.click(screen.getByRole('button', { name: 'Links (5)' }))
    expect(within(screen.getByRole('table', { name: /Links between devices/ })).getAllByRole('row')).toHaveLength(6)
    await user.click(screen.getByRole('button', { name: 'Table' }))
    expect(await screen.findByRole('group', { name: 'Service path diagram' })).toBeInTheDocument()
    expect(document.querySelector('[data-cross-wires]')).toBeNull()
  })

  it('fits the view without shrinking below the size at which Make active still shows, and scrolls sideways beyond', async () => {
    await open()
    const root = screen.getByRole('group', { name: 'Service path flow' })
    expect(Number(root.dataset.scale)).toBeGreaterThanOrEqual(0.5)
    expect(screen.getByRole('group', { name: 'Signal flow, left to right' })).toHaveClass('overflow-x-auto')
    expect(screen.getByRole('button', { name: 'Zoom out' })).toBeEnabled()
  })

  it('leaves a link between two cards of one stage as a chip on the card it ends in', async () => {
    const path = sourceMuxGatewayDecoder()
    path.edges.push({ id: 'x:m1-out>m2-in', fromEntity: 'm1-out', toEntity: 'm2-in', protocol: 'UDP', label: '239.2.1.1:6000', active: true, health: 'OK', ambiguous: false, linkId: 'odd' })
    await openPath(path)
    expect(pills()).toHaveLength(5)
    const chips = within(screen.getByRole('list', { name: 'Connections into MUX 02' })).getAllByRole('button')
    expect(chips.map((c) => c.getAttribute('aria-label'))).toEqual(['Link UDP 239.2.1.1:6000, MUX 01 OUT to MUX 02 IN, OK'])
  })
})

describe('devices wired across: a pair and a pool', () => {
  it('wires the main and the backup of a pair into the two inputs of the next device', async () => {
    await openPath(goldenPath('pair', 's1'))
    expect(pills().sort()).toEqual(['x:k-ts>x-srcB', 'x:m-ts>x-srcA'])
    expect(wire('x:m-ts>x-srcA')).toHaveAttribute('data-state', 'standby')
    expect(wire('x:k-ts>x-srcB')).toHaveAttribute('data-state', 'ok')
    // The main leg of the pair is at the top of its column even though it is the standby one.
    expect(px(card('vDCM-Source-01 MAIN'), 'top')).toBeLessThan(px(card('Source BACKUP'), 'top'))
    expect(px(card('vDCM-Source-01 MAIN'), 'left')).toBe(px(card('Source BACKUP'), 'left'))
    expect(pill('x:m-ts>x-srcA')).toHaveAccessibleName(/standby, ALARM$/)
  })

  it('wires a pool: the main that failed and the spare that carries into one input, with the note of the pool', async () => {
    await openPath(goldenPath('pool_takeover', 's1'))
    expect(pills().sort()).toEqual(['x:b-ts>d-src', 'x:m-ts>d-src'])
    expect(wire('x:m-ts>d-src')).toHaveAttribute('data-state', 'standby')
    expect(wire('x:b-ts>d-src')).toHaveAttribute('data-state', 'ok')
    expect(document.querySelectorAll('section[data-hop]')).toHaveLength(3)
    expect(within(screen.getByRole('group', { name: 'Service path flow' })).getAllByText('Pool Pool: 0 of 1 spare available')).toHaveLength(2)
    // Both end at the one input of the downstream device.
    const [a, b] = ['x:b-ts>d-src', 'x:m-ts>d-src'].map((id) => wire(id)?.querySelector('path:nth-of-type(2)')?.getAttribute('d')?.split(' ').slice(-2).join(' '))
    expect(a).toBe(b)
  })

  it('draws the ambiguous link dotted with the word, and keeps the unresolved note with its candidate, with no wire to it', async () => {
    await openPath(goldenPath('ambiguous', 's1'))
    expect(pills()).toEqual(['x:p-ts>x-srcA'])
    expect(wire('x:p-ts>x-srcA')).toHaveAttribute('data-ambiguous', 'true')
    expect(wire('x:p-ts>x-srcA')?.querySelector('path[stroke-dasharray="1 6"]')).not.toBeNull()
    expect(pill('x:p-ts>x-srcA')).toHaveTextContent('ambiguous')
    expect(pill('x:p-ts>x-srcA')).toHaveAccessibleName(/, ambiguous, OK$/)
    const stub = screen.getByRole('note')
    expect(stub).toHaveTextContent('several devices could feed this input')
    expect(stub).toHaveTextContent('Gateway-Q')
  })

  it('draws an unresolved upstream as a stub alone, with no wire', async () => {
    await openPath(goldenPath('partial', 's1'))
    expect(pills()).toEqual([])
    expect(document.querySelector('[data-cross-wires] g[data-edge]')).toBeNull()
    expect(screen.getByRole('note')).toHaveTextContent('Unresolved')
    expect(screen.getByRole('note')).toHaveTextContent('Upstream-A')
  })
})

describe('devices wired across: the lab case and a merged path', () => {
  it('draws the MEG case as one card with no link, as before', async () => {
    await openMeg()
    expect(document.querySelectorAll('section[data-hop]')).toHaveLength(1)
    expect(pills()).toEqual([])
    expect(nodeIds()).toHaveLength(10)
  })

  it('wires the gateway of a merged service to the device after it, and no other output', async () => {
    const backend = createFakeBackend({
      ...labFleet(),
      services: [serviceFixture({ id: 'dec', name: 'Halcyon Channel', functions: ['passthrough', 'protocol_conversion', 'decode'], memberCount: 2, members: MEMBERS, healthCounts: { OK: 2 } })],
      path: { paths: { dec: goldenPath('single_device', 'dec'), gw: goldenPath('loop_through', 'gw') }, shared: { dec: megWithPlayout() } },
    })
    renderApp('/services/dec?tab=path', backend)
    await waitForFlow()
    expect(pills()).toEqual(['x:lt>play-in'])
    expect(pill('x:lt>play-in')).toHaveAccessibleName('UDP link from MEG Gridcast output 224.223.222.2:2000 to Playout 1 input 224.223.222.2:2000, 6.00 Mb/s, OK')
    // The owner chips are on the blocks as before; the link starts at the gateway's output and nowhere else.
    expect(node('lt').querySelector('[data-owner="gw"]')).not.toBeNull()
    expect(node('src').querySelector('[data-owners]')).not.toBeNull()
    expect(document.querySelectorAll('[data-cross-wires] g[data-edge]')).toHaveLength(1)
    expect(px(card('MEG Gridcast'), 'left')).toBeLessThan(px(card('Playout 1'), 'left'))
    // Pointing at the link lights the gateway's branch only, not the decoder's.
    await userEvent.hover(pill('x:lt>play-in'))
    expect(litNodes()).toEqual(expect.arrayContaining(['lt', 'src', 'play-in', 'play-out']))
    expect(litNodes()).not.toContain('d-ts-udp')
    expect(litNodes()).not.toContain('d-dec0')
  })
})

describe('devices wired across: a narrow container', () => {
  beforeEach(() => { vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(450) })

  it('stacks the cards top to bottom and joins each to the next with a connector and its pill', async () => {
    await openPath(sourceMuxGatewayDecoder())
    expect(screen.getByRole('group', { name: 'Service path flow' })).toHaveAttribute('data-orientation', 'v')
    expect(screen.getByRole('group', { name: 'Signal flow, top to bottom' })).toBeInTheDocument()
    const names = ['Source', 'MUX 01 MAIN', 'MUX 02 BACKUP', 'Gateway', 'Decoder']
    const tops = names.map((n) => px(card(n), 'top'))
    expect(tops).toEqual([...tops].sort((a, b) => a - b))
    for (const n of names) expect(px(card(n), 'left') + px(card(n), 'width')).toBeLessThanOrEqual(450)
    // Still wired: every link has its connector and its pill, named the same.
    expect(pills()).toEqual(['x:src-o1>m1-in', 'x:src-o2>m2-in', 'x:m1-out>gw-a', 'x:m2-out>gw-b', 'x:gw-out>dec-in'])
    expect(document.querySelectorAll('[data-cross-wires] g[data-edge]')).toHaveLength(5)
    expect(pill('x:m1-out>gw-a')).toHaveAccessibleName('UDP link from MUX 01 output 239.2.1.1:6000 to Gateway input A 239.2.1.1:6000, 10.00 Mb/s, OK')
    // The pill of a link sits in the gap right above the card it ends in, under the card it leaves.
    const into = px(card('Gateway'), 'top')
    const pillBox = (id: string) => ({ top: px(pill(id), 'top'), bottom: px(pill(id), 'top') + px(pill(id), 'height') })
    expect(pillBox('x:m1-out>gw-a').bottom).toBeLessThanOrEqual(into)
    expect(pillBox('x:m1-out>gw-a').top).toBeGreaterThanOrEqual(px(card('MUX 02 BACKUP'), 'top') + px(card('MUX 02 BACKUP'), 'height'))
    expect(wire('x:m2-out>gw-b')).toHaveAttribute('data-state', 'standby')
    expect(screen.queryByRole('button', { name: 'Zoom in' })).not.toBeInTheDocument()
  })

  it('still lights a path across the cards, and picks a link', async () => {
    const user = userEvent.setup()
    await openPath(sourceMuxGatewayDecoder())
    await user.hover(pill('x:m1-out>gw-a'))
    expect(litNodes()).toEqual(expect.arrayContaining(['src-in', 'm1-out', 'gw-a', 'dec-out']))
    expect(litNodes()).not.toContain('m2-out')
    await user.click(pill('x:m1-out>gw-a'))
    expect(await screen.findByRole('complementary', { name: 'Selected link' })).toBeInTheDocument()
  })

  it('keeps Make active on the standby input and the zoom-free outline', async () => {
    const path = goldenPath('pair', 's1')
    for (const st of path.stages) for (const h of st.hops) for (const n of h.inputs) n.health = 'OK'
    const A = { role: 'main' as const, label: 'IN 233.31.1.11:50000', entityId: 'x-srcA' }
    const B = { role: 'alternate' as const, label: 'IN 233.31.2.11:50000', entityId: 'x-srcB' }
    const act = actionFixture({ id: 'act_a', title: 'Use input A', vdcmId: 'v-x', vdcmName: 'CX vDCM-xCoder-03', entity: { entityId: 'x-srcA', kind: 'source', label: A.label }, from: B, to: A })
    await openPath(path, 'engineer', { actions: { actions: { s1: [act] } } })
    expect(await screen.findByRole('button', { name: /Make input A active/ })).toBeInTheDocument()
    expect(document.querySelectorAll('[data-switch-row]')).toHaveLength(1)
  })

  it('draws a link that skips a card in a lane at the left, clear of the cards', async () => {
    await openPath(sourceMuxGatewayDecoder())
    // Source -> MUX 02 skips the card of MUX 01 in the stack.
    const d = wire('x:src-o2>m2-in')?.querySelector('path:nth-of-type(2)')?.getAttribute('d') ?? ''
    const xs = (d.match(/-?\d+\.?\d*/g) ?? []).map(Number).filter((_, i) => i % 2 === 0)
    expect(Math.min(...xs)).toBeLessThan(px(card('Source'), 'left'))
  })
})
