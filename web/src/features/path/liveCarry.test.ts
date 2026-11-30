import type { ServicePath } from '@/api/path'
import { goldPlaza, sameNameBackup, twoChains } from '@/test/groupFixtures'
import { mainBackupInput } from '@/test/flowFixtures'
import { buildFlow } from './flowModel'
import { buildGroups } from './groups'
import { airOfGroups, withLiveCarry } from './liveCarry'
import { buildScene, allLanes } from './redundancyScene'

/*
 * The live state over the stored flags (liveCarry.ts): after a switch the group states follow at once and the stored `active` flags of the
 * inputs, outputs and links do not. The fixtures are written the way the lab served them: group state of the moment, flags of the version
 * written before the switch.
 */

const flags = (path: ServicePath) => ({
  edges: Object.fromEntries(path.edges.map((e) => [e.id, e.active])),
  nodes: Object.fromEntries(path.stages.flatMap((s) => s.hops.flatMap((h) => [...h.inputs, ...h.outputs].map((n) => [n.entity.entityId, n.active] as const)))),
  blocks: Object.fromEntries(path.stages.flatMap((s) => s.hops.flatMap((h) => h.blocks.map((b) => [b.id, b.active ?? h.active] as const)))),
})

describe('withLiveCarry: Source to xCoder with two chains', () => {
  it('main carries: the backup route (its chain, link and input) is off, the main route is on', () => {
    const f = flags(withLiveCarry(twoChains()))
    expect(f.edges).toMatchObject({ 'd:in-3>tc-3': true, 'd:tc-3>o-3': true, 'x:o-3>x-m': true })
    expect(f.edges['d:in-4>tc-4']).toBe(false)
    expect(f.edges['d:tc-4>o-4']).toBe(false)
    expect(f.edges['x:o-4>x-b']).toBe(false)
    expect(f.nodes).toMatchObject({ 'in-3': true, 'o-3': true, 'x-m': true, 'in-4': false, 'o-4': false, 'x-b': false })
    expect(f.blocks).toMatchObject({ 'tc-3': true, 'tc-4': false })
  })

  it.each(['main', 'both'] as const)('on backup (stored: %s): the main route is off down to the input, the backup route is on', (stored) => {
    const f = flags(withLiveCarry(twoChains({ state: 'on_backup', carrying: [1] }, stored)))
    expect(f.edges['d:in-3>tc-3']).toBe(false)
    expect(f.edges['d:tc-3>o-3']).toBe(false)
    expect(f.edges['x:o-3>x-m']).toBe(false)
    expect(f.edges['d:in-4>tc-4']).toBe(true)
    expect(f.edges['d:tc-4>o-4']).toBe(true)
    expect(f.edges['x:o-4>x-b']).toBe(true)
    expect(f.edges['d:x-m>tc']).toBe(false)
    expect(f.edges['d:x-b>tc']).toBe(true)
    expect(f.edges['d:tc>o-1']).toBe(true)
    expect(f.nodes).toMatchObject({ 'in-3': false, 'o-3': false, 'x-m': false, 'in-4': true, 'o-4': true, 'x-b': true })
    expect(f.blocks).toMatchObject({ 'tc-3': false, 'tc-4': true, tc: true })
  })

  it('an unknown state carries nothing: no route is on', () => {
    const f = flags(withLiveCarry(twoChains(null)))
    expect(Object.values(f.edges)).not.toContain(true)
    expect(f.nodes['x-m']).toBe(false)
    expect(f.nodes['x-b']).toBe(false)
  })

  it('the path it is given is not touched, and a path that already agrees comes back as it is', () => {
    const stale = twoChains({ state: 'on_backup', carrying: [1] })
    const before = JSON.stringify(stale)
    const live = withLiveCarry(stale)
    expect(JSON.stringify(stale)).toBe(before)
    expect(live).not.toBe(stale)
    expect(withLiveCarry(live)).toBe(live)
    const plain = mainBackupInput()
    expect(withLiveCarry(plain)).toBe(plain)
  })
})

describe('withLiveCarry: The Gold Plaza', () => {
  it('TS group on its backup: the main input, the link into it and the chain of Source behind it are off', () => {
    const f = flags(withLiveCarry(goldPlaza({ ts: { state: 'on_backup', carrying: [1] } })))
    expect(f.edges).toMatchObject({ 'd:x-a>tc': false, 'd:x-b>tc': true, 'd:x-c>tc': false, 'd:tc>o-26007': true })
    expect(f.edges['x:o-13>x-a']).toBe(false)
    expect(f.edges['d:in-gp>tc-src']).toBe(false)
    expect(f.edges['d:tc-src>o-13']).toBe(false)
    expect(f.nodes).toMatchObject({ 'x-a': false, 'x-b': true, 'x-c': false, 'o-13': false, 'in-gp': false })
  })

  it('service group on the Jackpot backup: only that input carries, the main and the TS backup are off', () => {
    const f = flags(withLiveCarry(goldPlaza({ svc: { state: 'on_backup', carrying: [1] } })))
    expect(f.edges).toMatchObject({ 'd:x-a>tc': false, 'd:x-b>tc': false, 'd:x-c>tc': true, 'd:tc>o-26007': true })
    expect(f.edges['x:o-13>x-a']).toBe(false)
  })

  it('output group on Soccer: no input is on air, the processed chain does not leave the device, the output is still on air', () => {
    const f = flags(withLiveCarry(goldPlaza({ out: { state: 'on_backup', carrying: [1] } })))
    expect(f.edges).toMatchObject({ 'd:x-a>tc': false, 'd:x-b>tc': false, 'd:x-c>tc': false, 'd:tc>o-26007': false })
    expect(f.nodes['o-26007']).toBe(true)
  })

  it('everything on main: the stored flags stand', () => {
    const f = flags(withLiveCarry(goldPlaza()))
    expect(f.edges).toMatchObject({ 'd:x-a>tc': true, 'd:x-b>tc': false, 'd:x-c>tc': false, 'd:tc>o-26007': true, 'x:o-13>x-a': true })
  })
})

describe('withLiveCarry: the same-name case', () => {
  it('on backup the backup input and its wire carry, the main ones do not', () => {
    const f = flags(withLiveCarry(sameNameBackup({ state: 'on_backup', carrying: [1] })))
    expect(f.edges).toMatchObject({ 'd:in-m>tc': false, 'd:in-k>tc': true, 'd:tc>o-1': true })
    expect(f.nodes).toMatchObject({ 'in-m': false, 'in-k': true })
  })
})

describe('the flow model follows the live carry', () => {
  it('wires and blocks of the route that went to standby are standby, the ones on air are ok', () => {
    const g = buildFlow(withLiveCarry(twoChains({ state: 'on_backup', carrying: [1] })), true)
    const wire = (id: string) => g.wires.find((w) => w.id === id)?.state
    expect(wire('x:o-3>x-m')).toBe('standby')
    expect(wire('x:o-4>x-b')).toBe('ok')
    const src = g.hops.find((h) => h.vdcmName === 'Source')
    expect(src?.edges.filter((e) => e.state === 'ok').map((e) => e.id).sort()).toEqual(['d:in-4>tc-4', 'd:tc-4>o-4'])
    expect(src?.nodes.filter((n) => n.standby).map((n) => n.id).sort()).toEqual(['in-3', 'o-3', 'tc-3'])
  })

  it('without the live carry the stale flags still draw the main route as carrying (what the owner saw)', () => {
    const g = buildFlow(twoChains({ state: 'on_backup', carrying: [1] }), true)
    expect(g.wires.find((w) => w.id === 'x:o-3>x-m')?.state).toBe('ok')
  })
})

describe('airOfGroups agrees with the scene (the on-air rule is one rule)', () => {
  const cases: [string, () => ServicePath][] = [
    ['gold plaza', () => goldPlaza()],
    ['ts on backup', () => goldPlaza({ ts: { state: 'on_backup', carrying: [1] } })],
    ['svc on backup', () => goldPlaza({ svc: { state: 'on_backup', carrying: [1] } })],
    ['out on backup', () => goldPlaza({ out: { state: 'on_backup', carrying: [1] } })],
    ['ts and out on backup', () => goldPlaza({ ts: { state: 'on_backup', carrying: [1] }, out: { state: 'on_backup', carrying: [1] } })],
    ['same name on backup', () => sameNameBackup({ state: 'on_backup', carrying: [1] })],
    ['two chains on backup', () => twoChains({ state: 'on_backup', carrying: [1] })],
  ]
  it.each(cases)('%s', (_name, make) => {
    const path = make()
    const graph = buildFlow(path, true)
    for (const hop of graph.hops) {
      const scene = buildScene(hop, graph)
      if (!scene) continue
      const stored = path.stages.flatMap((s) => s.hops).find((h) => h.vdcm.id === hop.vdcmId)
      if (!stored) continue
      const air = airOfGroups(buildGroups(stored, { relations: [], splicing: false }))
      const leaves = [...(scene.input ? allLanes(scene.input) : []), ...(scene.out ? allLanes(scene.out) : [])].filter((l) => l.node && !l.nested && !l.processed)
      for (const l of leaves) expect(air.inputs.get(l.node?.id ?? '')).toBe(l.air)
    }
  })
})
