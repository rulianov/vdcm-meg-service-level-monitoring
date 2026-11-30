import '@/test/xyflow'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import type { ServicePath } from '@/api/path'
import { goldenPath, withManyOutputs, withoutOrigin } from '@/test/pathFixtures'
import { fourteenLinks, hdMpeg402, twentyFourLinks } from '@/test/pathLinkFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { preferPathView } from '@/test/pathView'

// These tests are about the table view (the rows of the device cards); the flow view has DeviceFlow.test.tsx.
beforeEach(() => {
  preferPathView('table')
})

afterEach(() => {
  vi.unstubAllGlobals()
})

const backendWith = (name: string) => createFakeBackend({ ...labFleet(), path: { paths: { s1: goldenPath(name, 's1') } } })

async function openPath(name: string) {
  const backend = backendWith(name)
  const view = renderApp('/services/s1?tab=path', backend)
  await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() }, { timeout: 5000 })
  return { backend, ...view }
}

/** Hop cards in the diagram, left to right and top to bottom, by the position React Flow gave them. */
function hopCardsInVisualOrder(): string[] {
  const nodes = [...document.querySelectorAll<HTMLElement>('.react-flow__node')].filter((n) => n.querySelector('[data-hop]'))
  return nodes
    .map((n) => {
      const m = /translate\((-?[\d.]+)px,\s*(-?[\d.]+)px\)/.exec(n.style.transform)
      return { key: n.querySelector<HTMLElement>('[data-hop]')?.dataset.hop ?? '', x: Number(m?.[1]), y: Number(m?.[2]) }
    })
    .sort((a, b) => a.x - b.x || a.y - b.y)
    .map((n) => n.key)
}

describe('Path tab', () => {
  it('draws a chain left to right with the root cause, the affected rows and the broken connections', async () => {
    const { backend } = await openPath('chain')
    expect(backend.find('GET', /^\/services\/s1\/path$/)).toHaveLength(1)

    const diagram = screen.getByRole('group', { name: 'Service path diagram' })
    for (const name of ['vDCM-A', 'vDCM-B', 'vDCM-C']) expect(within(diagram).getByRole('group', { name })).toBeInTheDocument()
    expect(hopCardsInVisualOrder()).toEqual(['1:v-a', '2:v-b', '3:v-c'])

    // One root cause, on the input of the first hop.
    const tags = within(diagram).getAllByText('ROOT CAUSE')
    expect(tags).toHaveLength(1)
    const firstHop = within(diagram).getByRole('group', { name: 'vDCM-A' })
    expect(within(firstHop).getByText('ROOT CAUSE')).toBeInTheDocument()

    // Downstream rows are affected, with the reason as text and tooltip.
    const bHop = within(diagram).getByRole('group', { name: 'vDCM-B' })
    const bInput = within(bHop).getByRole('button', { name: /IN 233\.31\.1\.11:50000/ })
    expect(bInput).toHaveAttribute('title', 'Affected by upstream: IN SRT :25004 at vDCM-A')
    expect(within(bInput).getByText('Affected by upstream: IN SRT :25004 at vDCM-A')).toBeInTheDocument()

    // Connections are tags on the lines: protocol and health on the tag, the address on the rows at both ends
    // and in the tag's name; both are broken at the receiving end.
    expect(within(diagram).getByRole('button', { name: 'Link UDP 233.31.1.11:50000, vDCM-A OUT to vDCM-B IN, ALARM' })).toHaveTextContent('UDP ALARM')
    expect(within(diagram).getByRole('button', { name: 'Link UDP 233.31.2.11:50000, vDCM-B OUT to vDCM-C IN, ALARM' })).toBeInTheDocument()
    expect(within(diagram).queryByText('UDP 233.31.1.11:50000')).not.toBeInTheDocument()
    expect(within(bHop).getByRole('button', { name: /IN 233\.31\.1\.11:50000/ })).toBeInTheDocument()
    expect(within(diagram).getAllByRole('img', { name: 'Broken: no signal reaches this input' })).toHaveLength(2)

    // Blocks carry their state: a derived block is affected (WARNING) by the failing input, not the owner of the alarm.
    expect(within(firstHop).getByRole('button', { name: /Passthrough/ })).toHaveAttribute('data-health', 'WARNING')
    expect(screen.queryByText(/not implemented/i)).not.toBeInTheDocument()
  })

  it('stacks the legs of a pair, dims the standby one and hides it on request', async () => {
    await openPath('pair')
    const diagram = screen.getByRole('group', { name: 'Service path diagram' })
    const main = within(diagram).getByRole('group', { name: 'vDCM-Source-01 MAIN' })
    const backup = within(diagram).getByRole('group', { name: 'Source BACKUP' })
    expect(main).toHaveAttribute('data-active', 'false')
    expect(within(main).getByText('standby')).toBeInTheDocument()
    expect(backup).toHaveAttribute('data-active', 'true')

    // The inputs of the transcoder are rows A and B, B is the one in use.
    const x = within(diagram).getByRole('group', { name: 'CX vDCM-xCoder-03' })
    expect(within(x).getByText('A')).toBeInTheDocument()
    expect(within(x).getByText('B')).toBeInTheDocument()
    expect(within(x).getAllByText('● active')).toHaveLength(1)
    expect(within(x).getByRole('button', { name: /ABR transcode ×2/ })).toBeInTheDocument()
    expect(within(x).getByRole('button', { name: /Packager DASH \+ HLS/ })).toBeInTheDocument()
    expect(within(x).getByRole('button', { name: /OUT SRT listener :34003/ })).toBeInTheDocument()

    // Standby connection is dimmed and marked.
    const standbyEdge = document.querySelector('[data-edge="x:m-ts>x-srcA"]')
    expect(standbyEdge).toHaveAttribute('data-active', 'false')
    expect(document.querySelector('[data-edge="x:k-ts>x-srcB"]')).toHaveAttribute('data-active', 'true')

    await userEvent.click(screen.getByRole('checkbox', { name: 'Show standby' }))
    // The diagram is laid out again without the standby leg.
    await waitFor(() => { expect(screen.queryByRole('group', { name: 'vDCM-Source-01 MAIN' })).not.toBeInTheDocument() })
    expect(await screen.findByRole('group', { name: 'Source BACKUP' })).toBeInTheDocument()
    expect(document.querySelector('[data-edge="x:m-ts>x-srcA"]')).toBeNull()
    expect(document.querySelector('[data-edge="x:k-ts>x-srcB"]')).not.toBeNull()
  })

  it('shows the backup of a declared pair without an HA group as a standby branch of the same stage', async () => {
    // internal/path/testdata/mux_pair.golden.json: the lab's MUX 01 (main) and MUX 02 (backup) fed by one multicast.
    await openPath('mux_pair')
    const diagram = screen.getByRole('group', { name: 'Service path diagram' })
    const main = within(diagram).getByRole('group', { name: 'MUX 01 MAIN' })
    const backup = within(diagram).getByRole('group', { name: 'MUX 02 BACKUP' })
    expect(main).toHaveAttribute('data-active', 'true')
    expect(backup).toHaveAttribute('data-active', 'false')
    expect(within(backup).getByText('standby')).toBeInTheDocument()
    expect(within(main).queryByText('standby')).not.toBeInTheDocument()
    // Both are fed by the transcoder, the standby link is the dimmed one.
    expect(hopCardsInVisualOrder()).toEqual(['1:v-x', '2:v-1', '2:v-2'])
    expect(document.querySelector('[data-edge="x:x-ts>m1-src"]')).toHaveAttribute('data-active', 'true')
    expect(document.querySelector('[data-edge="x:x-ts>m2-src"]')).toHaveAttribute('data-active', 'false')

    const toggle = screen.getByRole('checkbox', { name: 'Show standby' })
    expect(toggle).toBeEnabled()
    await userEvent.click(toggle)
    await waitFor(() => { expect(screen.queryByRole('group', { name: 'MUX 02 BACKUP' })).not.toBeInTheDocument() })
    expect(screen.getByRole('group', { name: 'MUX 01 MAIN' })).toBeInTheDocument()
  })

  it('ends the path with an unresolved stub when part of it could not be correlated', async () => {
    await openPath('partial')
    const diagram = screen.getByRole('group', { name: 'Service path diagram' })
    const stub = within(diagram).getByRole('note')
    expect(stub).toHaveTextContent('Unresolved')
    expect(stub).toHaveTextContent('the stream on this input carries a service that is not part of this one')
    expect(stub).toHaveTextContent('Upstream-A')
    expect(within(stub).queryByRole('link')).not.toBeInTheDocument() // there is no correlation page to link to yet
  })

  it('marks an ambiguous connection and the other candidates', async () => {
    await openPath('ambiguous')
    const label = document.querySelector('[data-edge="x:p-ts>x-srcA"]')
    expect(label).toHaveTextContent('ambiguous')
    expect(within(screen.getByRole('note')).getByText(/several devices could feed this input/)).toBeInTheDocument()
  })

  it('shows the pool spares and the failed main of a take-over', async () => {
    await openPath('pool_takeover')
    const diagram = screen.getByRole('group', { name: 'Service path diagram' })
    expect(within(diagram).getAllByText('Pool Pool: 0 of 1 spare available')).toHaveLength(2)
    const main = within(diagram).getByRole('group', { name: 'Main-1 MAIN' })
    expect(within(main).getByText('unreachable')).toBeInTheDocument()
    expect(within(diagram).getByRole('group', { name: 'Spare-1 BACKUP' })).toHaveAttribute('data-active', 'true')
  })

  it('lists the same hops in the same order as text, always in the accessibility tree', async () => {
    await openPath('pair')
    const list = screen.getByRole('list', { name: 'Service path, source to delivery' })
    const items = within(list).getAllByRole('listitem').filter((li) => li.hasAttribute('data-hop-text'))
    const textOrder = items.map((li) => li.getAttribute('data-hop-text'))
    expect(textOrder).toEqual(hopCardsInVisualOrder())
    expect(items[0]).toHaveTextContent('Stage 1 · vDCM-Source-01 · MAIN · standby · ALARM')
    expect(items[1]).toHaveTextContent('Stage 1 · Source · BACKUP · active · OK')
    expect(items[2]).toHaveTextContent('Stage 2 · CX vDCM-xCoder-03 · active · ALARM')
    expect(items[0]).toHaveTextContent('Input: IN SRT :25004, ALARM, ROOT CAUSE')
    expect(items[0]).toHaveTextContent('goes to CX vDCM-xCoder-03 over UDP 233.31.1.11:50000 (inactive, ALARM)')

    // Hidden visually until asked for, but present either way.
    const section = list.closest('section') as HTMLElement
    expect(section).toHaveClass('sr-only')
    const toggle = screen.getByRole('button', { name: 'Path as text' })
    expect(toggle).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-pressed', 'true')
    expect(section).not.toHaveClass('sr-only')

    // The text keeps standby legs even when the diagram hides them.
    await userEvent.click(screen.getByRole('checkbox', { name: 'Show standby' }))
    await waitFor(() => { expect(hopCardsInVisualOrder()).toHaveLength(2) })
    expect(within(list).getAllByRole('listitem').filter((li) => li.hasAttribute('data-hop-text'))).toHaveLength(3)
  })

  it('ends the path with a labelled receive-only stage for devices that get the stream and forward none of it', async () => {
    // internal/path/testdata/receive_only_alarm.golden.json: the lab's "AP Bot" at MUX 01 (main) and MUX 02 (backup).
    const backend = createFakeBackend({
      ...labFleet(),
      path: { paths: { s1: goldenPath('receive_only_alarm', 's1', { receiversOmitted: 3 }) } },
    })
    renderApp('/services/s1?tab=path', backend)
    await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() }, { timeout: 5000 })
    const diagram = screen.getByRole('group', { name: 'Service path diagram' })

    // The sentence above the diagram, with the cap.
    const note = screen.getByTestId('receive-only-note')
    expect(note).toHaveTextContent('Received at MUX 01 and MUX 02, not forwarded.')
    expect(note).toHaveTextContent('3 more receivers are not drawn (the service lists up to 16).')

    // The sender is the only live stage; the receivers are the last column.
    expect(hopCardsInVisualOrder()).toEqual(['1:v-g', '2:v-1', '2:v-2'])
    const main = within(diagram).getByRole('group', { name: 'MUX 01 MAIN' })
    const backup = within(diagram).getByRole('group', { name: 'MUX 02 BACKUP' })
    for (const card of [main, backup]) {
      expect(within(card).getByText('Receive only')).toBeInTheDocument()
      expect(within(card).getByText('Received, not forwarded')).toBeInTheDocument()
      expect(card).toHaveAttribute('data-receive-only', 'true')
      // Inputs only: no block, no output row.
      expect(within(card).queryByRole('button', { name: /OUT / })).not.toBeInTheDocument()
      expect(within(card).queryByRole('button', { name: /Passthrough/ })).not.toBeInTheDocument()
      expect(within(card).getAllByRole('button')).toHaveLength(1)
    }
    // The pair keeps its semantics: the standby device is dashed and says so.
    expect(main).toHaveAttribute('data-active', 'true')
    expect(backup).toHaveAttribute('data-active', 'false')
    expect(within(backup).getByText('standby')).toBeInTheDocument()
    // The alarm on the receiving input shows as a warning, the sender stays OK.
    expect(within(main).getByRole('button', { name: /IN 233\.31\.1\.1:50000/ })).toHaveAttribute('data-health', 'WARNING')
    const sender = within(diagram).getByRole('group', { name: 'vDCM-Source-01' })
    expect(within(sender).queryByText('Receive only')).not.toBeInTheDocument()
    expect(within(sender).queryByText('ALARM')).not.toBeInTheDocument()
    // The connections end at the receivers.
    expect(document.querySelector('[data-edge="x:g-ts>r1-src"]')).toHaveAttribute('data-active', 'true')
    expect(document.querySelector('[data-edge="x:g-ts>r2-src"]')).toHaveAttribute('data-active', 'false')

    // Path as text says it too.
    const list = screen.getByRole('list', { name: 'Service path, source to delivery' })
    const items = within(list).getAllByRole('listitem').filter((li) => li.hasAttribute('data-hop-text'))
    expect(items.map((li) => li.getAttribute('data-hop-text'))).toEqual(hopCardsInVisualOrder())
    expect(items[1]).toHaveTextContent('Stage 2 · MUX 01 · receive only · MAIN · active · WARNING')
    expect(items[1]).toHaveTextContent('Received, not forwarded')
    expect(items[2]).toHaveTextContent('Stage 2 · MUX 02 · receive only · BACKUP · standby · OK')

    // The legend explains the chip.
    await userEvent.click(screen.getByText('Legend'))
    expect(screen.getByText('Receive only', { selector: 'dt' })).toBeInTheDocument()
    expect(screen.getByText(/not counted as an outage or a failover/)).toBeInTheDocument()
  })

  it('says nothing about receivers on a path that has none', async () => {
    await openPath('chain')
    expect(screen.queryByTestId('receive-only-note')).not.toBeInTheDocument()
    expect(screen.queryByText('Receive only', { selector: 'span' })).not.toBeInTheDocument()
  })

  it('selects a block, shows what it is, and opens the vDCM on double-click', async () => {
    const { router } = await openPath('chain')
    const diagram = screen.getByRole('group', { name: 'Service path diagram' })
    const input = within(within(diagram).getByRole('group', { name: 'vDCM-A' })).getByRole('button', { name: /^IN SRT :25004/ })
    expect(screen.queryByRole('complementary', { name: 'Selected block' })).not.toBeInTheDocument()
    await userEvent.click(input)
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(input).toHaveAttribute('aria-pressed', 'true')
    expect(within(panel).getByRole('heading', { name: 'IN SRT :25004' })).toBeInTheDocument()
    expect(within(panel).getByRole('link', { name: 'vDCM-A' })).toHaveAttribute('href', '/devices/v-a')
    expect(within(panel).getByText('ROOT CAUSE')).toBeInTheDocument()

    await userEvent.click(within(panel).getByRole('button', { name: 'Clear selection' }))
    expect(screen.queryByRole('complementary', { name: 'Selected block' })).not.toBeInTheDocument()

    await userEvent.dblClick(input)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/devices/v-a') })
  })

  it('keeps the selection when the tab is left and entered again', async () => {
    await openPath('chain')
    const input = within(screen.getByRole('group', { name: 'vDCM-A' })).getByRole('button', { name: /^IN SRT :25004/ })
    await userEvent.click(input)
    await userEvent.click(screen.getByRole('tab', { name: 'Members' }))
    await userEvent.click(screen.getByRole('tab', { name: 'Path' }))
    await screen.findByRole('complementary', { name: 'Selected block' })
  })
})

describe('Path tab states', () => {
  it('says so while loading', async () => {
    renderApp('/services/s1?tab=path', backendWith('chain'))
    expect(await screen.findByRole('status', { name: '' })).toBeInTheDocument()
    await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
  })

  it('says when the service has no path', async () => {
    renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: {} } }))
    expect(await screen.findByRole('heading', { name: 'This service has no path' })).toBeInTheDocument()
  })

  it('says when the service has nothing to draw yet', async () => {
    const empty = goldenPath('chain', 's1', { version: 0, stages: [], edges: [], unresolved: [] })
    renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: { s1: empty } } }))
    expect(await screen.findByRole('heading', { name: 'No path yet' })).toBeInTheDocument()
  })

  it('shows the error with a retry when the path cannot be read', async () => {
    renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { failWith: 403 } }))
    expect(await screen.findByRole('heading', { name: 'Could not load the service path' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })
})

describe('Path tab lanes', () => {
  const openPathOf = async (path: ServicePath) => {
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { s1: path } } })
    const view = renderApp('/services/s1?tab=path', backend)
    await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() }, { timeout: 5000 })
    return { backend, ...view }
  }
  const passLane = () => screen.getByRole('group', { name: /^Pass-through, / })
  const abrLane = () => screen.getByRole('group', { name: /^ABR transcode ×2 · novax, / })
  const row = (scope: HTMLElement, name: RegExp | string) => within(scope).getByRole('button', { name })

  it('groups the outputs of novax by where they come from and names the origin of each', async () => {
    await openPathOf(goldenPath('novax', 's1'))
    // Lane summaries say what each lane holds; the unrouted rung is a note, not an error.
    expect(passLane()).toHaveAccessibleName('Pass-through, 1 output · protocol conversion')
    expect(abrLane()).toHaveAccessibleName('ABR transcode ×2 · novax, 2 outputs · 2 rungs · 1 unrouted rung')
    expect(within(abrLane()).getByText('2 outputs · 2 rungs · 1 unrouted rung')).toBeInTheDocument()

    // Pass-through side: the input feeds passthrough and protocol conversion, and the output carries the chip.
    expect(row(passLane(), /Passthrough/)).toBeInTheDocument()
    expect(row(passLane(), /Protocol conversion TSFILE → SRT/)).toBeInTheDocument()
    const pass = row(passLane(), /OUT SRT listener :26005/)
    expect(within(pass).getByText('PASS-THROUGH')).toBeInTheDocument()
    expect(within(passLane()).queryByRole('button', { name: /ABR/ })).not.toBeInTheDocument()

    // Processed side: a sub-header per rung, chips with the rung, the packager in its lane.
    expect(within(abrLane()).getByText('1080p29.97 @ 6 Mb/s · VideoProfile#1')).toBeInTheDocument()
    expect(within(abrLane()).queryByText(/720p29.97/)).not.toBeInTheDocument()
    const srt = row(abrLane(), /OUT SRT listener :26001/)
    expect(within(srt).getByText('1080p29.97 @ 6 Mb/s')).toBeInTheDocument()
    expect(within(srt).queryByText('PASS-THROUGH')).not.toBeInTheDocument()
    expect(row(abrLane(), /ABR transcode ×2/)).toBeInTheDocument()
    expect(row(abrLane(), /Packager HLS/)).toBeInTheDocument()
    expect(within(passLane()).queryByRole('button', { name: /Packager/ })).not.toBeInTheDocument()

    // The chip is text: a screen reader hears where the output comes from.
    expect(pass).toHaveAccessibleName(/OUT SRT listener :26005.*Origin:\s*PASS-THROUGH/)
    expect(srt).toHaveAccessibleName(/Origin:\s*1080p29\.97 @ 6 Mb\/s/)
  })

  it('lights the chain of the output under the pointer and dims everything else', async () => {
    await openPathOf(goldenPath('novax', 's1'))
    const hop = screen.getByRole('group', { name: 'xCoder 01' })
    const dimmed = () => [...hop.querySelectorAll<HTMLElement>('[data-row-id][data-dim], [data-lane-header][data-dim], [data-profile-header][data-dim]')]
      .map((el) => el.getAttribute('data-row-id') ?? el.getAttribute('data-lane-header') ?? el.getAttribute('data-profile-header'))
    expect(dimmed()).toEqual([])

    await userEvent.hover(row(passLane(), /OUT SRT listener :26005/))
    // The ABR lane, its outputs and the packager dim; the pass-through chain and the input stay lit.
    expect(dimmed()).toEqual(expect.arrayContaining(['n-proc', 'n-ts-srt', 'n-ts-udp', 'n-pkg', 'lane:proc:n-proc']))
    expect(dimmed()).not.toEqual(expect.arrayContaining(['n-src', 'n-ts-pass', 'lane:passthrough']))
    expect(dimmed()).not.toContain('n-src')
    await userEvent.unhover(row(passLane(), /OUT SRT listener :26005/))
    expect(dimmed()).toEqual([])

    // The packaged UDP output lights the packager; the unpackaged SRT output of the same lane does not.
    await userEvent.hover(row(abrLane(), /OUT 235\.1\.1\.1:49410/))
    expect(dimmed()).not.toContain('n-pkg')
    expect(dimmed()).toEqual(expect.arrayContaining(['n-ts-pass', 'n-ts-srt', 'lane:passthrough']))
    await userEvent.unhover(row(abrLane(), /OUT 235\.1\.1\.1:49410/))
    await userEvent.hover(row(abrLane(), /OUT SRT listener :26001/))
    expect(dimmed()).toContain('n-pkg')
  })

  it('does the same for keyboard focus and for the selection', async () => {
    await openPathOf(goldenPath('novax', 's1'))
    const hop = screen.getByRole('group', { name: 'xCoder 01' })
    const isDim = (id: string) => hop.querySelector(`[data-row-id="${id}"]`)?.hasAttribute('data-dim')
    const out = row(passLane(), /OUT SRT listener :26005/)
    act(() => { out.focus() })
    expect(isDim('n-proc')).toBe(true)
    expect(isDim('n-ts-pass')).toBe(false)
    act(() => { out.blur() })
    expect(isDim('n-proc')).toBe(false)

    await userEvent.click(row(abrLane(), /OUT SRT listener :26001/))
    expect(isDim('blk:passthrough:n-hls')).toBe(true)
    expect(isDim('n-proc')).toBe(false)
    // Pointing at an input keeps the selection's highlight.
    await userEvent.hover(row(hop, /IN TSFILE :25000/))
    expect(isDim('blk:passthrough:n-hls')).toBe(true)
  })

  it('says in the side panel where the selected output comes from', async () => {
    await openPathOf(goldenPath('novax', 's1'))
    await userEvent.click(row(passLane(), /OUT SRT listener :26005/))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(within(panel).getByText('Origin')).toBeInTheDocument()
    expect(panel).toHaveTextContent('Pass-through: IN TSFILE :25000 → Passthrough → Protocol conversion TSFILE → SRT → OUT SRT listener :26005 (protocol conversion)')
    await userEvent.click(row(abrLane(), /OUT 235\.1\.1\.1:49410/))
    expect(await screen.findByRole('complementary', { name: 'Selected block' })).toHaveTextContent(
      'Processed: IN TSFILE :25000 → ABR transcode ×2 → VideoProfile#1 (1920x1080p29.97 @ 6000 kbps) → OUT 235.1.1.1:49410, packaged by Packager HLS',
    )
  })

  it('folds a lane with many outputs into one row and opens it from the keyboard', async () => {
    await openPathOf(withManyOutputs(goldenPath('novax', 's1'), 25))
    const header = screen.getByRole('button', { name: /^ABR transcode ×2 · novax, 27 outputs.*Show the 27 outputs$/ })
    expect(header).toHaveAttribute('aria-expanded', 'false')
    const lane = abrLane()
    expect(within(lane).queryByRole('button', { name: /OUT SRT listener :27003/ })).not.toBeInTheDocument()
    const folded = within(lane).getByRole('button', { name: '27 outputs, worst ALARM. Show them' })
    expect(folded).toHaveTextContent('27 outputs, worst health')
    expect(within(folded).getByText('ALARM')).toBeInTheDocument()
    // The pass-through lane has one output and stays open.
    expect(screen.getByRole('button', { name: /OUT SRT listener :26005/ })).toBeInTheDocument()

    header.focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => { expect(screen.getByRole('button', { name: /^ABR transcode ×2 · novax, 27 outputs.*Collapse the 27 outputs$/ })).toHaveAttribute('aria-expanded', 'true') })
    expect(within(abrLane()).getAllByRole('button', { name: /OUT SRT listener :27\d{3}/ })).toHaveLength(25)
    expect(within(abrLane()).queryByRole('button', { name: /Show them/ })).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: /Collapse the 27 outputs$/ }))
    await waitFor(() => { expect(within(abrLane()).getByRole('button', { name: /Show them/ })).toBeInTheDocument() })
  })

  it('draws a path stored before lanes existed as one flat card, without chips', async () => {
    await openPathOf(withoutOrigin(goldenPath('novax', 's1')))
    const hop = screen.getByRole('group', { name: 'xCoder 01' })
    expect(within(hop).queryByRole('group', { name: /Pass-through|ABR transcode/ })).not.toBeInTheDocument()
    expect(hop.querySelector('[data-lane]')).toBeNull()
    expect(hop.querySelector('[data-origin]')).toBeNull()
    expect(within(hop).queryByText('PASS-THROUGH')).not.toBeInTheDocument()
    for (const name of [/IN TSFILE :25000/, /Passthrough/, /ABR transcode ×2/, /OUT SRT listener :26005/, /OUT SRT listener :26001/, /Packager HLS/]) {
      expect(within(hop).getByRole('button', { name })).toBeInTheDocument()
    }
    await userEvent.click(within(hop).getByRole('button', { name: /OUT SRT listener :26005/ }))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(within(panel).queryByText('Origin')).not.toBeInTheDocument()
    // The text list has no lane or origin lines either.
    const list = screen.getByRole('list', { name: 'Service path, source to delivery' })
    expect(list).not.toHaveTextContent('comes from')
    expect(list).not.toHaveTextContent('Lane:')
  })

  it('says in the text list where each output comes from and which rung feeds nothing', async () => {
    await openPathOf(goldenPath('novax', 's1'))
    const item = within(screen.getByRole('list', { name: 'Service path, source to delivery' }))
      .getAllByRole('listitem')
      .find((li) => li.hasAttribute('data-hop-text')) as HTMLElement
    expect(item).toHaveTextContent('Lane: Pass-through, 1 output · protocol conversion')
    expect(item).toHaveTextContent('Lane: ABR transcode ×2 · novax, 2 outputs · 2 rungs · 1 unrouted rung')
    expect(item).toHaveTextContent('Unrouted rung: 720p29.97 @ 3 Mb/s (VideoProfile#2) feeds no output')
    expect(item).toHaveTextContent('Output: OUT SRT listener :26005, OK, comes from pass-through (IN TSFILE :25000) with protocol conversion')
    expect(item).toHaveTextContent('Output: OUT SRT listener :26001, OK, comes from ABR transcode ×2 · novax, profile 1080p29.97 @ 6 Mb/s (VideoProfile#1)')
    expect(item).toHaveTextContent('comes from ABR transcode ×2 · novax, profile 1080p29.97 @ 6 Mb/s (VideoProfile#1), packaged by Packager HLS')
  })

  it('lists a mixed output with both lanes', async () => {
    await openPathOf(goldenPath('mpts_mixed', 's1'))
    const out = screen.getByRole('button', { name: /OUT 235\.1\.1\.1:50010/ })
    expect(within(out).getByText('MIXED')).toBeInTheDocument()
    expect(within(passLane()).getByRole('button', { name: /OUT 235\.1\.1\.1:50010/ })).toBe(out)
    await userEvent.click(out)
    expect(await screen.findByRole('complementary', { name: 'Selected block' })).toHaveTextContent('Mixed origin: IN TSFILE :25000')
    const text = within(screen.getByRole('list', { name: 'Service path, source to delivery' })).getAllByRole('listitem')[0] as HTMLElement
    expect(text).toHaveTextContent('Output: OUT 235.1.1.1:50010, OK, comes from several lanes: Pass-through + ABR transcode ×2 · novax')
  })
})

describe('Path tab links', () => {
  const openPathOf = async (path: ServicePath, wait = '[data-edge]') => {
    const backend = createFakeBackend({ ...labFleet(), path: { paths: { s1: path } } })
    const view = renderApp('/services/s1?tab=path', backend)
    await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector(wait)).not.toBeNull() }, { timeout: 5000 })
    return { backend, ...view }
  }
  const tags = () => [...document.querySelectorAll<HTMLElement>('button[data-edge]')]
  const standbyB = 'Link UDP 233.33.1.2:50000, Source OUT to MUX 01 IN B, standby, WARNING'
  const activeA = 'Link UDP 233.32.1.8:50000, Source OUT to MUX 01 IN A, OK'

  it('puts one tag on each line of the HD MPEG4 02 service, named by its ends, with the address on the rows only', async () => {
    await openPathOf(hdMpeg402())
    const diagram = screen.getByRole('group', { name: 'Service path diagram' })
    expect(tags()).toHaveLength(4)
    expect(within(diagram).getByRole('button', { name: standbyB })).toBeInTheDocument()
    expect(within(diagram).getByRole('button', { name: activeA })).toHaveTextContent(/^UDP$/)
    expect(within(diagram).getByRole('button', { name: 'Link UDP 233.33.1.2:50000, Source OUT to MUX 02 IN B, standby, WARNING' })).toHaveTextContent('UDP WARNING')
    // The address is printed on the output row and on the input row, not on the line.
    const source = within(diagram).getByRole('group', { name: 'Source' })
    expect(within(source).getByRole('button', { name: /OUT 233\.33\.1\.2:50000/ })).toBeInTheDocument()
    expect(within(diagram).queryByText('UDP 233.33.1.2:50000')).not.toBeInTheDocument()
  })

  it('draws a standby tag with a dashed border and an active one with a solid border', async () => {
    await openPathOf(hdMpeg402())
    const standby = screen.getByRole('button', { name: standbyB })
    const active = screen.getByRole('button', { name: activeA })
    expect(standby).toHaveAttribute('data-active', 'false')
    expect(standby).toHaveClass('border-dashed')
    expect(active).toHaveAttribute('data-active', 'true')
    expect(active).not.toHaveClass('border-dashed')
    // The health icon is a shape as well as a colour.
    expect(standby.querySelector('[data-icon="triangle-alert"]')).not.toBeNull()
    expect(active.querySelector('[data-icon="circle-check"]')).not.toBeNull()
  })

  it('opens one card with the details on hover and on focus, and closes it again', async () => {
    await openPathOf(hdMpeg402())
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
    const standby = screen.getByRole('button', { name: standbyB })
    await userEvent.hover(standby)
    const card = await screen.findByRole('tooltip')
    expect(card).toHaveTextContent('UDP 233.33.1.2:50000')
    expect(card).toHaveTextContent('Protocol')
    expect(card).toHaveTextContent('BACKUP input, standby')
    expect(card).toHaveTextContent('Source · OUT 233.33.1.2:50000')
    expect(card).toHaveTextContent('MUX 01 · B IN 233.33.1.2:50000')
    expect(within(card).getByText('WARNING')).toBeInTheDocument()
    expect(standby).toHaveAttribute('aria-describedby', card.id)
    await userEvent.unhover(standby)
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()

    // Keyboard focus shows it too, and there is never more than one.
    act(() => { standby.focus() })
    expect(await screen.findAllByRole('tooltip')).toHaveLength(1)
    act(() => { standby.blur() })
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
  })

  it('pins the card on a click and closes it with Escape', async () => {
    await openPathOf(hdMpeg402())
    const active = screen.getByRole('button', { name: activeA })
    await userEvent.click(active)
    expect(await screen.findByRole('tooltip')).toHaveTextContent('MAIN input, carrying the service')
    await userEvent.unhover(active)
    expect(screen.getByRole('tooltip')).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('tooltip')).not.toBeInTheDocument() })
  })

  it('selects the receiving row on Enter', async () => {
    await openPathOf(hdMpeg402())
    expect(screen.queryByRole('complementary', { name: 'Selected block' })).not.toBeInTheDocument()
    act(() => { screen.getByRole('button', { name: standbyB }).focus() })
    await userEvent.keyboard('{Enter}')
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    expect(within(panel).getByRole('heading', { name: 'IN 233.33.1.2:50000' })).toBeInTheDocument()
    expect(within(panel).getByRole('link', { name: 'MUX 01' })).toBeInTheDocument()
  })

  it('lights the lines of the output row under the pointer and dims the others', async () => {
    await openPathOf(hdMpeg402())
    const source = screen.getByRole('group', { name: 'Source' })
    const out = within(source).getByRole('button', { name: /OUT 233\.33\.1\.2:50000/ })
    expect(tags().some((t) => t.hasAttribute('data-lit') || t.hasAttribute('data-dim'))).toBe(false)
    await userEvent.hover(out)
    const lit = tags().filter((t) => t.hasAttribute('data-lit'))
    expect(lit.map((t) => t.getAttribute('aria-label'))).toEqual(
      expect.arrayContaining([standbyB, 'Link UDP 233.33.1.2:50000, Source OUT to MUX 02 IN B, standby, WARNING']),
    )
    expect(lit).toHaveLength(2)
    expect(tags().filter((t) => t.hasAttribute('data-dim'))).toHaveLength(2)
    expect(screen.getByRole('button', { name: activeA })).toHaveAttribute('data-dim', 'true')
    await userEvent.unhover(out)
    expect(tags().some((t) => t.hasAttribute('data-lit') || t.hasAttribute('data-dim'))).toBe(false)

    // An input row lights the one line that feeds it.
    const mux = screen.getByRole('group', { name: 'MUX 02 BACKUP' })
    await userEvent.hover(within(mux).getByRole('button', { name: /IN 233\.32\.1\.8:50000/ }))
    expect(tags().filter((t) => t.hasAttribute('data-lit')).map((t) => t.getAttribute('aria-label'))).toEqual([
      'Link UDP 233.32.1.8:50000, Source OUT to MUX 02 IN A, OK',
    ])
  })

  it('offers the links as a table on request, sorted worst first, and lights the line of the row under the pointer', async () => {
    await openPathOf(hdMpeg402())
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    const toggle = screen.getByRole('button', { name: 'Links (4)' })
    expect(toggle).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-pressed', 'true')
    const table = screen.getByRole('table', { name: /Links between devices/ })
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['From', 'To', 'Protocol', 'Address', 'Bitrate', 'Role', 'Health'])
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(4)
    expect(rows).toHaveLength(tags().length)
    // The two WARNING links (standby) come before the two OK ones.
    expect(rows.map((r) => within(r).getAllByRole('cell')[6]?.textContent)).toEqual(['WARNING', 'WARNING', 'OK', 'OK'])
    expect(within(rows[0] as HTMLElement).getAllByRole('cell')[5]).toHaveTextContent('BACKUP · standby')
    expect(rows[0]).toHaveTextContent('Source › OUT 233.33.1.2:50000')
    expect(rows[0]).toHaveTextContent('MUX 01 › B IN 233.33.1.2:50000')

    await userEvent.hover(rows[0] as HTMLElement)
    const lit = tags().filter((t) => t.hasAttribute('data-lit'))
    expect(lit).toHaveLength(1)
    expect(lit[0]?.getAttribute('data-edge')).toBe(rows[0]?.getAttribute('data-link-row'))
    await userEvent.unhover(rows[0] as HTMLElement)
    expect(tags().some((t) => t.hasAttribute('data-lit'))).toBe(false)

    // A button in the row picks the receiving input.
    await userEvent.click(within(rows[2] as HTMLElement).getByRole('button', { name: /MUX 01 › A IN 233\.32\.1\.8:50000/ }))
    expect(await screen.findByRole('complementary', { name: 'Selected block' })).toHaveTextContent('IN 233.32.1.8:50000')

    await userEvent.click(toggle)
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
  })

  it('opens the table by itself from 16 links, with a row for every line, and lets the operator close it', async () => {
    const full = twentyFourLinks()
    const keep = (n: number): ServicePath => ({ ...full, edges: full.edges.slice(0, n) })
    await openPathOf(keep(16))
    const table = await screen.findByRole('table')
    expect(within(table).getAllByRole('row').slice(1)).toHaveLength(16)
    expect(tags()).toHaveLength(16)
    const toggle = screen.getByRole('button', { name: 'Links (16)' })
    expect(toggle).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(toggle)
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
  })

  it('keeps the table closed at 15 links', async () => {
    const full = twentyFourLinks()
    await openPathOf({ ...full, edges: full.edges.slice(0, 15) })
    expect(tags()).toHaveLength(15)
    expect(screen.getByRole('button', { name: 'Links (15)' })).toHaveAttribute('aria-pressed', 'false')
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
  })

  it('draws 24 links with a tag and a table row each', async () => {
    await openPathOf(twentyFourLinks())
    const table = await screen.findByRole('table')
    expect(within(table).getAllByRole('row').slice(1)).toHaveLength(24)
    expect(tags()).toHaveLength(24)
    expect(table.closest('section')).toHaveTextContent('Links (24)')
    // Hiding the standby legs removes the lines of the backup card but not the table rows: the table is the whole path.
    await userEvent.click(screen.getByRole('checkbox', { name: 'Show standby' }))
    await waitFor(() => { expect(tags()).toHaveLength(12) })
    expect(within(table).getAllByRole('row').slice(1)).toHaveLength(24)
  })

  it('has no table to open for a service without links', async () => {
    await openPathOf(goldenPath('single_device', 's1'), '[data-hop]')
    expect(screen.queryByRole('button', { name: /^Links \(/ })).not.toBeInTheDocument()
  })

  it('draws the 14-link service without opening the table', async () => {
    await openPathOf(fourteenLinks())
    expect(tags()).toHaveLength(14)
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
  })
})
