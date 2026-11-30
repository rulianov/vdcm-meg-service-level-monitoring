import '@/test/xyflow'
import { screen, waitFor } from '@testing-library/react'
import type { ServicePath, SharedPath } from '@/api/path'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { goldPlaza, sameNameBackup, twoChains } from '@/test/groupFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/*
 * What animates in the Path tab: a link or a chain pulses only when it is on the route of a lane that is on air. After a switch the group
 * states say which lane that is at once, while the stored flags of the links and the chain behind the standby input still say "carrying"
 * (the lab, 2026-11-13: Jackpot, FIESTA on the main of xCoder 01 and Jackpot on its backup). jsdom has no layout: the tests read the DOM.
 */

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const backend = (path: ServicePath) => {
  const shared: SharedPath = { ...path, serviceId: 'gp', label: '', services: [{ id: 'gp', name: 'Jackpot', functions: ['transcode'], health: 'OK' }], branches: 1, omitted: 0, skipped: [] }
  return createFakeBackend({
    ...labFleet(),
    services: [serviceFixture({ id: 'gp', name: 'Jackpot', functions: ['transcode'] })],
    path: { paths: { gp: path }, shared: { gp: shared } },
  })
}

async function open(path: ServicePath, view: 'flow' | 'table' = 'flow') {
  preferPathView(view)
  const view_ = renderApp('/services/gp?tab=path', backend(path))
  if (view === 'table') await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
  else {
    await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  }
  return view_
}

/** The wires that pulse: the edge ids of the cards and of the links between them. */
const pulsing = () => [...document.querySelectorAll<SVGGElement>('g[data-edge]')].filter((g) => g.querySelector('path[data-pulse]')).map((g) => g.dataset.edge ?? '').sort()
const edge = (id: string) => document.querySelector<SVGGElement>(`g[data-edge="${CSS.escape(id)}"]`)
const lanePulses = () => document.querySelectorAll('[data-lanes-wires] path[data-pulse]').length

describe('layout C, Source with two chains into xCoder 01', () => {
  it('the main carries: the main chain and link pulse, the backup chain and link do not', async () => {
    await open(twoChains())
    expect(pulsing()).toEqual(['d:in-3>tc-3', 'd:tc-3>o-3', 'x:o-3>x-m'])
    expect(lanePulses()).toBeGreaterThan(0)
  })

  it.each(['main', 'both'] as const)('on the backup (the stored version says %s): the chain and the link of the main are static and dashed, the backup route pulses', async (stored) => {
    await open(twoChains({ state: 'on_backup', carrying: [1] }, stored))
    expect(pulsing()).toEqual(['d:in-4>tc-4', 'd:tc-4>o-4', 'x:o-4>x-b'])
    for (const id of ['d:in-3>tc-3', 'd:tc-3>o-3', 'x:o-3>x-m']) expect(edge(id)).toHaveAttribute('data-state', 'standby')
    for (const id of ['d:in-4>tc-4', 'd:tc-4>o-4', 'x:o-4>x-b']) expect(edge(id)).toHaveAttribute('data-state', 'ok')
    // the blocks of the standby chain are drawn as standby, those of the chain on air are not
    expect(document.querySelector('[data-flow-node][data-row-id="in-3"]')).toHaveAttribute('data-standby', 'true')
    expect(document.querySelector('[data-flow-node][data-row-id="tc-3"]')).toHaveAttribute('data-standby', 'true')
    expect(document.querySelector('[data-flow-node][data-row-id="o-3"]')).toHaveAttribute('data-standby', 'true')
    expect(document.querySelector('[data-flow-node][data-row-id="in-4"]')).not.toHaveAttribute('data-standby')
    expect(document.querySelector('[data-flow-node][data-row-id="o-4"]')).not.toHaveAttribute('data-standby')
  })

  it('an unknown state animates nothing: no group state, no pulse anywhere', async () => {
    await open(twoChains(null))
    expect(pulsing()).toEqual([])
    expect(lanePulses()).toBe(0)
  })

  it('a group that is evaluated unknown animates nothing either', async () => {
    await open(twoChains({ state: 'unknown', activeKnown: false, noActive: true, carrying: [] }))
    expect(pulsing()).toEqual([])
    expect(lanePulses()).toBe(0)
  })
})

describe('layout C, The Gold Plaza', () => {
  it('on the TS backup: the device that feeds the main, drawn inside the card, is not on air', async () => {
    await open(goldPlaza({ ts: { state: 'on_backup', carrying: [1] } }))
    // one wire group of the lanes is on air: nothing of the main route pulses (the sender of the main is `running`, the lane is standby)
    const live = [...document.querySelectorAll('[data-lanes-wires] g[data-wire-kind="live"]')]
    expect(live.length).toBeGreaterThan(0)
    const main = document.querySelector('[data-lane-row="0"]')
    expect(main?.getAttribute('data-lane-kind')).not.toBe('live')
    expect(document.querySelector('[data-lane-row][data-lane-live]')).not.toBeNull()
    expect(document.querySelector('[data-lane-row="0"][data-lane-live]')).toBeNull()
  })

  it('a stateless group animates nothing', async () => {
    await open(goldPlaza({ ts: null, svc: null, out: null }))
    expect(lanePulses()).toBe(0)
  })
})

describe('the classic card (a narrow container)', () => {
  beforeEach(() => { vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(450) })

  it('The Gold Plaza on the TS backup: the wire into the main input, the link into it and the Source chain behind it do not pulse', async () => {
    await open(goldPlaza({ ts: { state: 'on_backup', carrying: [1] } }))
    expect(pulsing()).toEqual(['d:tc>o-26007', 'd:x-b>tc'])
    for (const id of ['d:x-a>tc', 'x:o-13>x-a', 'd:in-gp>tc-src', 'd:tc-src>o-13']) expect(edge(id)).toHaveAttribute('data-state', 'standby')
  })

  it('The Gold Plaza on its service backup (Jackpot): only the wire of that input pulses', async () => {
    await open(goldPlaza({ svc: { state: 'on_backup', carrying: [1] } }))
    expect(pulsing()).toEqual(['d:tc>o-26007', 'd:x-c>tc'])
  })

  it('the same-name case on backup: the backup wire pulses, the main one does not', async () => {
    await open(sameNameBackup({ state: 'on_backup', carrying: [1] }))
    expect(pulsing()).toEqual(['d:in-k>tc', 'd:tc>o-1'])
  })

  it('the same-name case on main: the main wire pulses, the backup one does not', async () => {
    await open(sameNameBackup())
    expect(pulsing()).toEqual(['d:in-m>tc', 'd:tc>o-1'])
  })

  it('Source with two chains on the backup: the main chain and its link are static', async () => {
    await open(twoChains({ state: 'on_backup', carrying: [1] }))
    expect(pulsing()).toEqual(expect.arrayContaining(['d:in-4>tc-4', 'd:tc-4>o-4', 'x:o-4>x-b']))
    for (const id of ['d:in-3>tc-3', 'd:tc-3>o-3', 'x:o-3>x-m']) expect(pulsing()).not.toContain(id)
  })
})

describe('the table view', () => {
  it('says standby on the link into the main input and on the chain behind it, carrying on the backup route', async () => {
    await open(twoChains({ state: 'on_backup', carrying: [1] }), 'table')
    expect(document.querySelector('[data-edge="x:o-3>x-m"]')).toHaveAttribute('data-active', 'false')
    expect(document.querySelector('[data-edge="x:o-4>x-b"]')).toHaveAttribute('data-active', 'true')
  })
})
