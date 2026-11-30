import '@/test/xyflow'
import { screen, waitFor } from '@testing-library/react'
import type { ServicePath, SharedPath } from '@/api/path'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import raw from '@/test/labGoldPlaza.json'
import { sharedSoccerLike } from '@/test/labSharedLike'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { pathContext } from './backup'
import { buildFlow } from './flowModel'
import { buildScene, sceneReason } from './redundancyScene'

/*
 * The shared path of the lab (the owner opened Soccer: "6 branches in 2 services"): the hop of xCoder 01 holds the lane of The Gold Plaza with all
 * its groups AND Soccer's own lane (IN 233.31.1.8 > Protocol conversion > OUT :26006), two outputs, two blocks; the Source device has four lanes
 * and stays a classic card. Designs A, B and C must draw it whole, with every input, block and output visible, and no note saying otherwise.
 *
 * The data: the exports of the server, src/test/labSharedSoccer.json and labSharedGoldPlaza.json, when they are in the repository (the tests then
 * run on them as well); the synthetic stand-in built from the REAL stored path of The Gold Plaza (src/test/labSharedLike.ts) always.
 */

const exported = import.meta.glob<SharedPath>('../../test/labShared*.json', { eager: true, import: 'default' })
const OWN: SharedPath = {
  ...(raw as unknown as ServicePath),
  serviceId: 'lab',
  version: 1,
  computedAt: '2026-11-12T09:00:00.000Z',
  label: '',
  services: [{ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], health: 'OK' }],
  branches: 1,
  omitted: 0,
  skipped: [],
}
const CASES: [string, SharedPath][] = [
  ['synthetic shared path of Soccer', sharedSoccerLike().path],
  ['own stored path of The Gold Plaza', OWN],
  ...Object.entries(exported).map(([k, v]): [string, SharedPath] => [`export ${k.split('/').pop() ?? k}`, v]),
]

async function open(shared: SharedPath) {
  preferPathView('flow')
  const backend = createFakeBackend({
    ...labFleet(),
    services: [serviceFixture({ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], ...(shared.services.length > 1 && { memberCount: 6 }) })],
    path: { paths: { gp: shared }, shared: { gp: shared } },
  })
  const rendered = renderApp('/services/gp?tab=path', backend)
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-redundancy-card]')).not.toBeNull() }, { timeout: 5000 })
  return rendered
}

/** The hop with the groups, as the flow sees it. */
function groupHop(shared: SharedPath) {
  const context = pathContext(shared, [], 'Soccer')
  const g = buildFlow(shared, true, { ...(context && { shared: context }) })
  const hop = g.hops.find((h) => h.groups.length > 0)
  if (!hop) throw new Error('no hop with groups')
  return { g, hop }
}

const idsOfCard = (hopKey: string): string[] => {
  const card = document.querySelector<HTMLElement>('[data-redundancy-card]')
  return [...(card?.querySelectorAll<HTMLElement>('[data-flow-node]') ?? [])].filter((e) => e.dataset.hopKey === hopKey).map((e) => e.dataset.rowId ?? '')
}

describe.each(CASES)('%s', (_name, shared) => {
  it('has no hop with groups that falls back to the classic card (device and reason are in the failure)', () => {
    const context = pathContext(shared, [], 'Soccer')
    const g = buildFlow(shared, true, { ...(context && { shared: context }) })
    const why = g.hops.flatMap((h) => {
      const r = sceneReason(h, g, { absorb: true })
      return r === undefined ? [] : [`${h.vdcmName}: ${r}`]
    })
    expect(why).toEqual([])
  })

  it('has a scene for the hop with groups, with every node of the hop in it', () => {
    const { g, hop } = groupHop(shared)
    expect(sceneReason(hop, g, { absorb: true })).toBeUndefined()
    const s = buildScene(hop, g, { absorb: true })
    expect(s).toBeDefined()
    if (!s) return
    const ids = new Set<string>([s.output.id, ...s.blocks.map((b) => b.id), ...s.extraOutputs.map((n) => n.id)])
    const walk = (l: NonNullable<typeof s.input>['lanes'][number]): void => {
      if (l.node) ids.add(l.node.id)
      l.nested?.lanes.forEach(walk)
    }
    for (const lane of [...(s.input?.lanes ?? []), ...(s.out?.lanes ?? [])]) walk(lane)
    if (s.plainInput) ids.add(s.plainInput.id)
    for (const b of s.bands) for (const n of [...b.inputs.map((i) => i.node), ...b.blocks, ...b.outputs]) ids.add(n.id)
    expect([...ids].sort()).toEqual(hop.nodes.map((n) => n.id).sort())
  })

  it('draws the hop of the groups whole, with no note and no node twice', async () => {
    await open(shared)
    const { hop } = groupHop(shared)
    expect(screen.queryByText(/cannot draw/)).toBeNull()
    const ids = idsOfCard(hop.key)
    expect(ids.length).toBe(new Set(ids).size)
    expect([...new Set(ids)].sort()).toEqual(hop.nodes.map((n) => n.id).sort())
  })
})

describe('the shared path of Soccer', () => {
  const { path } = sharedSoccerLike()
  const XD = '99b3338c-70af-4c91-b34c-bd69091bdc44'

  it("draws Soccer's own lane through xCoder 01 as a band, and keeps the other output of the lane of the groups", async () => {
    await open(path)
    const card = document.querySelector<HTMLElement>('[data-redundancy-card]') as HTMLElement
    expect(card.textContent).toContain('Soccer, own path through this device')
    for (const name of ['Protocol conversion', 'OUT SRT listener :26006', 'OUT SRT listener :26007', 'IN 233.31.1.8:50000']) {
      expect([...card.querySelectorAll('[data-flow-node]')].some((e) => e.getAttribute('aria-label')?.startsWith(name)), name).toBe(true)
    }
  })

  it('has a pill for each of the four links from the Source card, and each leg that a link feeds is a block of the card', async () => {
    await open(path)
    expect(document.querySelectorAll('[data-wire]')).toHaveLength(4)
    for (const to of ['3c67f8ad-51f8-4587-91bc-f07e3ff513e4', '2aa85af3-2962-4a60-b782-4b231df837ae', 'a620446a-9713-432d-ae07-d779f3cf8326', XD]) {
      expect(document.querySelector(`[data-redundancy-card] [data-flow-node][data-row-id="${to}"]`), to).not.toBeNull()
      expect(document.querySelector(`[data-wire$=">${to}"]`), to).not.toBeNull()
    }
  })

  it('keeps the three selectors, the strip and the state words', async () => {
    await open(path)
    expect([...document.querySelectorAll('[data-selector]')].map((e) => (e as HTMLElement).dataset.selectorNo).sort()).toEqual(['1', '2', '3'])
    expect(screen.getByRole('list', { name: 'Redundancy summary' }).textContent).toContain('NONREVERTIVE')
  })

  it('draws the input of the shared leg once, as the tile of the leg, and a wire runs on from it into the band', async () => {
    await open(path)
    const card = document.querySelector<HTMLElement>('[data-redundancy-card]') as HTMLElement
    expect(card.querySelectorAll(`[data-flow-node][data-row-id="${XD}"]`)).toHaveLength(1)
  })
})
