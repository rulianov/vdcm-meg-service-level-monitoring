import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { SharedPath } from '@/api/path'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { goldenPath, goldenShared } from '@/test/pathFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { preferPathView } from '@/test/pathView'
import { buildModel, pathAsText, type SharedContext } from './model'

beforeEach(() => {
  preferPathView('table')
})

afterEach(() => {
  vi.unstubAllGlobals()
})

// The lab case: "Halcyon Channel" twice, a decoder (DEC PC, `dec`) and a loop-through gateway (GW PC, `gw`) on one input
// service. They are one merged service whose canonical id is `dec`.
const MEMBERS = [
  { id: 'dec', name: 'Halcyon Channel', functions: ['decode', 'protocol_conversion'], health: 'OK', alarmCount: 0, devices: ['MEG Gridcast'] },
  { id: 'gw', name: 'Halcyon Channel', functions: ['passthrough', 'protocol_conversion'], health: 'OK', alarmCount: 0, devices: ['MEG Gridcast'] },
]

function backend(shared: Partial<SharedPath> = {}, extra: Record<string, unknown> = {}) {
  return createFakeBackend({
    ...labFleet(),
    services: [
      serviceFixture({
        id: 'dec', name: 'Halcyon Channel', functions: ['passthrough', 'protocol_conversion', 'decode'],
        memberCount: 2, members: MEMBERS, healthCounts: { OK: 2 },
      }),
    ],
    path: {
      paths: { dec: goldenPath('single_device', 'dec'), gw: goldenPath('loop_through', 'gw') },
      shared: { dec: goldenShared('dec', 'gw', shared) },
      ...extra,
    },
  })
}

async function open(url: string, b = backend()) {
  const view = renderApp(url, b)
  await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() }, { timeout: 5000 })
  return { backend: b, ...view }
}

const laneHeader = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-lane-header="${id}"]`)
  if (!el) throw new Error(`no lane header ${id}`)
  return el
}

describe('Path tab of a merged service', () => {
  it('always draws the union of the services: no switch, no per-service view', async () => {
    const { backend: b } = await open('/services/dec?tab=path')
    expect(b.find('GET', /\/services\/dec\/shared-path$/)).toHaveLength(1)
    expect(b.find('GET', /\/services\/[a-z]+\/path$/)).toHaveLength(0)
    expect(screen.queryByRole('group', { name: 'What the path shows' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'This service' })).not.toBeInTheDocument()
    expect(screen.queryByText(/Path version/)).not.toBeInTheDocument()
  })

  it('draws a lane per branch, each owned by its service, none of them "current"', async () => {
    await open('/services/dec?tab=path')
    await waitFor(() => { expect(screen.getByText(/4 branches in 2 services/)).toBeInTheDocument() }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-lane-header]')).not.toBeNull() }, { timeout: 5000 })

    // The four branches, in order: pass-through (GW PC), descrambled and the two decoders (DEC PC).
    const ids = [...document.querySelectorAll<HTMLElement>('[data-lane-header]')].map((e) => e.dataset.laneHeader ?? '')
    expect(ids[0]).toBe('lane:passthrough')
    expect(ids[1]).toBe('lane:descrambled')
    expect(ids).toHaveLength(4)
    expect(within(laneHeader('lane:passthrough')).getByText(/Halcyon Channel \(GW PC\)/)).toBeInTheDocument()
    expect(laneHeader('lane:descrambled').querySelector('[data-owner="dec"]')).not.toBeNull()
    expect(document.querySelector('[data-current]')).toBeNull()

    // Every service is listed with its own health in words; there are no links to "the other service".
    const services = screen.getByRole('list', { name: 'Services in this path' })
    expect(within(services).getAllByRole('listitem')).toHaveLength(2)
    expect(within(services).queryByRole('link')).not.toBeInTheDocument()
    expect(within(services).getAllByText('OK')).toHaveLength(2)

    // The gateway's output sits in the card next to the decoders' outputs; the card belongs to the device once.
    const diagram = screen.getByRole('group', { name: 'Service path diagram' })
    expect(within(diagram).getAllByRole('group', { name: 'MEG Gridcast' })).toHaveLength(1)
    const gwOut = within(diagram).getByRole('button', { name: /OUT 224\.223\.222\.2:2000/ })
    expect(gwOut).toHaveTextContent('Service: Halcyon Channel (GW PC)') // for assistive technology
    // No branch is drawn quieter than another because of whose it is.
    expect(gwOut.className).not.toContain('opacity-70')
    expect(within(diagram).getByRole('button', { name: /OUT SDI SDI3/ }).className).not.toContain('opacity-70')
  })

  it('opens from an old link to one of its services, with or without scope=input, and moves to the canonical URL', async () => {
    const { router } = await open('/services/gw?tab=path&scope=input')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/dec') })
    expect(router.state.location.search).toMatchObject({ tab: 'path' })
    expect(router.state.location.search).not.toHaveProperty('scope')
    await screen.findByText(/4 branches in 2 services/)
    expect(screen.getByRole('heading', { level: 1, name: 'Halcyon Channel' })).toBeInTheDocument()
  })

  it('draws a service of one from its own stored path, with no banner and no owners', async () => {
    const b = createFakeBackend({ ...labFleet(), path: { paths: { s1: goldenPath('chain', 's1') } } })
    renderApp('/services/s1?tab=path', b)
    await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
    expect(b.find('GET', /\/shared-path$/)).toHaveLength(0)
    expect(screen.queryByRole('list', { name: 'Services in this path' })).not.toBeInTheDocument()
    expect(screen.getByText(/Path version/)).toBeInTheDocument()
  })

  it('says what is not drawn: the cap and a service that could not be placed', async () => {
    await open('/services/dec?tab=path', backend({
      omitted: 3,
      skipped: [{ id: 'x', name: 'Odd channel', reason: 'it places a shared entity on another device' }],
    }))
    await screen.findByText(/4 branches/)
    expect(screen.getByText(/3 more services read this input and are not drawn/)).toBeInTheDocument()
    expect(screen.getByText(/Odd channel is part of this service but is not drawn here: it places a shared entity on another device/)).toBeInTheDocument()
  })

  it('keeps each service\'s own health in the list and shows an alarming branch on its lane', async () => {
    const shared = goldenShared('dec', 'gw')
    const hop = shared.stages[0]?.hops[0]
    const out = hop?.outputs.find((o) => o.entity.label === 'OUT 224.223.222.2:2000')
    if (!hop || !out) throw new Error('fixture')
    out.health = 'ALARM'
    out.alarmCount = 1
    hop.health = 'ALARM'
    const services = shared.services.map((s) => (s.id === 'gw' ? { ...s, health: 'ALARM' } : s))
    await open('/services/dec?tab=path', backend({ stages: shared.stages, services }))
    await screen.findByText(/4 branches/)
    const list = screen.getByRole('list', { name: 'Services in this path' })
    expect(within(list).getAllByText('OK')).toHaveLength(1) // the decoder service is OK on its own
    expect(within(list).getByText('ALARM')).toBeInTheDocument()
    await waitFor(() => { expect(document.querySelector('[data-lane-header="lane:descrambled"]')).not.toBeNull() }, { timeout: 5000 })
    const alarmRow = screen.getByRole('button', { name: /OUT 224\.223\.222\.2:2000/ })
    expect(alarmRow).toHaveAttribute('data-health', 'ALARM')
    expect(screen.getByRole('button', { name: /OUT SDI SDI3/ })).toHaveAttribute('data-health', 'OK')
  })

  it('shares the picked block with the other tabs, which aggregate the services', async () => {
    const user = userEvent.setup()
    await open('/services/dec?tab=path')
    const diagram = screen.getByRole('group', { name: 'Service path diagram' })
    await user.click(within(diagram).getByRole('button', { name: /OUT SDI SDI3/ }))
    expect(await screen.findByRole('complementary', { name: 'Selected block' })).toBeInTheDocument()
  })

  it('reports a failure to build the path', async () => {
    renderApp('/services/dec?tab=path', backend({}, { sharedFailWith: 500 }))
    expect(await screen.findByText(/service path/i, undefined, { timeout: 5000 })).toBeInTheDocument()
  })
})

describe('merged-service path model', () => {
  const ctx: SharedContext = {
    services: new Map([
      ['dec', { id: 'dec', name: 'Halcyon Channel', functions: 'DEC PC' }],
      ['gw', { id: 'gw', name: 'Halcyon Channel', functions: 'GW PC' }],
    ]),
  }

  it('names the owners of a lane and of the shared input, and treats every service alike', () => {
    const path = goldenShared('dec', 'gw')
    const model = buildModel(path, true, { expandAll: true, shared: ctx })
    const rows = model.hops.flatMap((h) => h.rows)
    const lane = rows.find((r) => r.lane?.id === 'lane:passthrough')
    expect(lane?.lane?.owners).toEqual([ctx.services.get('gw')])
    expect(rows.find((r) => r.lane?.id === 'lane:descrambled')?.lane?.owners).toEqual([ctx.services.get('dec')])
    // The shared input belongs to both.
    const input = rows.find((r) => r.kind === 'input')
    expect(input?.owners).toHaveLength(2)
    // Without a shared context nothing changes.
    const plain = buildModel(path, true, { expandAll: true }).hops.flatMap((h) => h.rows)
    expect(plain.some((r) => r.owners)).toBe(false)
  })

  it('says whose each lane is in the text form', () => {
    const lines = pathAsText(goldenShared('dec', 'gw'), ctx).flatMap((h) => h.lines)
    expect(lines).toContain('Lane: Pass-through, 1 output · protocol conversion, service: Halcyon Channel (GW PC)')
    expect(lines.some((l) => l.startsWith('Output: OUT 224.223.222.2:2000') && l.endsWith('service: Halcyon Channel (GW PC)'))).toBe(true)
  })
})
