import type { ServicePath } from '@/api/path'
import { alternates, goldPlaza, goldPlazaRelations, inputUrl, inputUrlWithTs, manyBackups, mergeDual, mixedBackups, mux02Idle, mux02StandbyDevice, muxOutputAlternate, nestedAlternate, sameNameBackup } from '@/test/groupFixtures'
import { buildFlow, type FlowGraph, type FlowHop } from './flowModel'
import {
  allLanes,
  buildScene,
  chainSlots,
  chipText,
  feedChain,
  isCompactSelector,
  leaves,
  modeWord,
  onAirWords,
  ruleLines,
  sceneReason,
  spineLane,
  type ChainNode,
  type Scene,
  type SceneGroup,
} from './redundancyScene'
import { stripHeight } from './redundancy/stripSize'

/*
 * The scene the redundancy designs draw (docs/DESIGN_REDUNDANCY_VIEW.md): the groups of a hop nested into a tree, the rows of the lanes, the
 * numbers of the selectors, the chain behind a backup, the device upstream of the main, and the words of a lane and a rule. Pure, from the
 * flow graph of a stored path.
 */

const graphOf = (p: ServicePath, relations = goldPlazaRelations()): FlowGraph => buildFlow(p, true, { shared: { services: new Map(), main: 'x', relations } })
const hopOf = (g: FlowGraph): FlowHop => g.hops[g.hops.length - 1] as FlowHop
function sceneOf(p: ServicePath, absorb = true): Scene {
  const g = graphOf(p)
  const s = buildScene(hopOf(g), g, { absorb })
  if (!s) throw new Error('no scene')
  return s
}
const node = (label: string): ChainNode => ({ kind: 'block', label, sub: '', health: 'OK', device: 'D' })

describe('The Gold Plaza: the tree, the rows, the numbers', () => {
  const s = sceneOf(goldPlaza())

  it('nests the input TS group under the main lane of the service alternate, and numbers the selectors in signal order', () => {
    expect(s.input?.g.level).toBe('svc_alternate')
    expect(s.input?.lanes[0]?.nested?.g.level).toBe('input_ts')
    expect(s.out?.g.level).toBe('out_alternate')
    expect(s.all.map((p) => [p.g.level, p.no])).toEqual([['input_ts', 1], ['svc_alternate', 2], ['out_alternate', 3]])
    expect(s.input?.depth).toBe(2)
    expect(s.out?.depth).toBe(1)
  })

  it('puts the main on the spine (row 0), each backup on its own row below, the processed lane of the output on the spine', () => {
    expect(spineLane(s.input as NonNullable<Scene['input']>)?.leg.roleLabel).toBe('MAIN')
    expect(spineLane(s.input as NonNullable<Scene['input']>)?.row).toBe(0)
    const rows = [...allLanes(s.input as NonNullable<Scene['input']>), ...allLanes(s.out as NonNullable<Scene['out']>)].filter((l) => !l.nested).map((l) => [l.leg.label, l.row])
    expect(rows).toEqual([['IN SRT caller :25011', 0], ['IN SRT caller :55012', 1], ['IN UDP 233.30.1.4:50000', 2], ['The Gold Plaza (processed)', 0], ['Soccer pass-through', 3]])
    expect(s.rows).toBe(4)
  })

  it('has no crossing: a nested group is drawn before the lanes of its outer group, so the rows grow downward in drawing order', () => {
    const order = leaves(s.input as NonNullable<Scene['input']>).map((x) => x.lane.row)
    expect(order).toEqual([...order].sort((a, b) => a - b))
  })

  it('gives each backup its sender and the chain behind it, and the leaf the groups it feeds (its own first)', () => {
    const ls = leaves(s.input as NonNullable<Scene['input']>)
    expect(ls.map((x) => x.groups.map((g) => g.no))).toEqual([[1, 2], [1, 2], [2]])
    const nova = ls[1]?.lane
    expect(nova?.sender).toMatchObject({ device: 'Source', output: 'OUT SRT :26010', programme: 'Nova Tournament' })
    expect(nova?.sender?.chain?.map((c) => c.label)).toEqual(['IN SDI 2', 'Transcode', 'OUT SRT :26010'])
    expect(ls[0]?.lane.sender).toBeUndefined()
  })

  it('draws the Source device inside the scene (it feeds the main only), with the link that joins it', () => {
    expect(s.up?.hop.vdcmName).toBe('Source')
    expect(s.up?.nodes.map((n) => n.label)).toEqual(['IN TSFILE :25050', 'Transcode', 'OUT SRT :26013'])
    expect(s.up?.wire.id).toBe('x:o-13>x-a')
    expect(spineLane(s.input as NonNullable<Scene['input']>)?.cross?.id).toBe('x:o-13>x-a')
    expect(s.blocks.map((b) => b.title)).toEqual(['Transcode'])
    expect(s.output.title).toBe('OUT SRT :26007')
  })

  it('leaves the upstream card alone when asked not to absorb it (the narrow form)', () => {
    expect(sceneOf(goldPlaza(), false).up).toBeUndefined()
  })

  it('is deterministic', () => {
    const again = sceneOf(goldPlaza())
    expect(again.all.map((p) => p.no)).toEqual(s.all.map((p) => p.no))
    expect(again.rows).toBe(s.rows)
  })
})

describe('the other fixtures of the catalogue', () => {
  it('same name (simple): one group, two lanes, no sender, a compact selector, no device upstream', () => {
    const s = sceneOf(sameNameBackup())
    expect(s.all).toHaveLength(1)
    expect(s.rows).toBe(2)
    expect(allLanes(s.input as NonNullable<Scene['input']>).every((l) => l.sender === undefined)).toBe(true)
    expect(isCompactSelector(s, s.all[0] as NonNullable<Scene['input']>)).toBe(true)
    expect(s.up).toBeUndefined()
  })

  it('N backups: one row each, in priority order', () => {
    const s = sceneOf(manyBackups(7))
    expect(s.rows).toBe(8)
    expect((s.input?.lanes ?? []).map((l) => l.leg.roleLabel)).toEqual(['MAIN', ...Array.from({ length: 7 }, (_, i) => `BACKUP #${String(i + 1)}`)])
    expect((s.input?.lanes ?? []).map((l) => l.row)).toEqual([0, 1, 2, 3, 4, 5, 6, 7])
  })

  it('Mixed: the last-priority backup is the fallback, the chain of 5 blocks is elided to first, +3 blocks, last', () => {
    const s = sceneOf(mixedBackups(0))
    const lanes = s.input?.lanes ?? []
    expect(lanes.map((l) => l.leg.fallback)).toEqual([false, false, false, true])
    const chain = lanes[2]?.sender?.chain as ChainNode[]
    expect(chain).toHaveLength(5)
    const shown = chainSlots(chain, 3)
    expect(shown).toHaveLength(3)
    expect('node' in (shown[0] ?? {}) && (shown[0] as { node: ChainNode }).node.label).toBe('IN SDI 1')
    expect('hidden' in (shown[1] ?? {}) && (shown[1] as { hidden: ChainNode[] }).hidden.map((h) => h.label)).toEqual(['Transcode', 'Overlay', 'Audio'])
    expect((shown[2] as { node: ChainNode }).node.label).toBe('OUT UDP 239.7.7.1:5000')
  })

  it('alternates (program switching): the virtual alternate is a lane with no node and no sender', () => {
    const s = sceneOf(alternates({ state: 'switched', carrying: [1], switched: true, legs: { 0: { health: 'ok' } } }))
    const v = s.input?.lanes[2]
    expect(v?.leg.virtual).toBe(true)
    expect(v?.node).toBeUndefined()
    expect(v?.kind).toBe('virtual')
    expect(chipText(s.input?.lanes[1] as never)).toBe('ALTERNATE #1 · ON AIR')
  })

  it('nested alternate: the alternate lane holds the group of its own backup; the numbers are 1 (main TS), 2 (alternate TS), 3 (service)', () => {
    const s = sceneOf(nestedAlternate())
    expect(s.all.map((p) => [p.g.id, p.no])).toEqual([['in-a:input_ts', 1], ['in-s:input_ts', 2], ['tc:svc_alternate', 3]])
    expect(s.input?.lanes[1]?.nested?.g.id).toBe('in-s:input_ts')
    expect(s.input?.depth).toBe(2)
    expect(s.rows).toBe(4)
    expect(leaves(s.input as NonNullable<Scene['input']>).map((x) => [x.lane.row, x.via.map((v) => v.name)])).toEqual([[0, []], [1, []], [2, ['Studio B']], [3, ['Studio B']]])
  })

  it('merge: both lanes carry and each has the sender of its router', () => {
    const s = sceneOf(mergeDual(1))
    const lanes = s.input?.lanes ?? []
    expect(lanes.every((l) => l.leg.carrying)).toBe(true)
    expect(lanes.map((l) => l.sender?.device)).toEqual(['Router 1', 'Router 2'])
    expect(lanes.map((l) => l.kind)).toEqual(['live', 'lost'])
  })
})

describe('a backup that is lost or degraded', () => {
  it('has a chain whose Transcode is not OK, and a lane of kind degraded (WARNING) or lost (ALARM), never an alarm kind', () => {
    const d = sceneOf(goldPlaza({ nova: 'WARNING' }))
    const nova = leaves(d.input as NonNullable<Scene['input']>)[1]?.lane
    expect(nova?.sender?.chain?.find((c) => c.label === 'Transcode')?.health).toBe('WARNING')
    expect(nova?.kind).toBe('degraded')
    expect(chipText(nova as never)).toBe('BACKUP · DEGRADED')
    const l = sceneOf(goldPlaza({ nova: 'ALARM' }))
    expect(leaves(l.input as NonNullable<Scene['input']>)[1]?.lane.kind).toBe('lost')
    expect(d.all[0]?.outKind).toBe('live')
  })

  it('falls back to the sender alone (device and output) when the server sends no feed', () => {
    const s = sceneOf(goldPlaza({ noFeed: true }))
    const nova = leaves(s.input as NonNullable<Scene['input']>)[1]?.lane
    expect(nova?.sender).toMatchObject({ device: 'Source', output: 'OUT SRT :26010' })
    expect(nova?.sender?.chain).toBeUndefined()
    expect(feedChain(nova?.leg as never)).toBeUndefined()
  })
})

describe('what the lanes cannot draw whole stays a classic card', () => {
  it('a hop without groups and a device-level group', () => {
    const p = goldPlaza()
    const g = graphOf(p)
    const hop = hopOf(g)
    expect(buildScene({ ...hop, groups: [] }, g)).toBeUndefined()
    const dev = { ...hop, groups: hop.groups.map((x, i) => (i === 0 ? { ...x, level: 'device' as const } : x)) }
    expect(buildScene(dev, g)).toBeUndefined()
  })

  it('several outputs in the lane of the groups are drawn: the one the output group protects on the spine, the others hanging off it', () => {
    const g = graphOf(goldPlaza())
    const hop = hopOf(g)
    const two = { ...hop, nodes: [...hop.nodes, { ...(hop.nodes.find((n) => n.kind === 'output') as FlowHop['nodes'][number]), id: 'o-extra', title: 'OUT extra' }] }
    const s = buildScene(two, g)
    expect(s?.output.id).toBe('o-26007')
    expect(s?.extraOutputs.map((n) => n.id)).toEqual(['o-extra'])
    expect(s?.rows).toBe(4)
  })

  it('an input that is not a leg of any group', () => {
    const g = graphOf(goldPlaza())
    const hop = hopOf(g)
    const extra = { ...(hop.nodes.find((n) => n.kind === 'input') as FlowHop['nodes'][number]), id: 'x-z' }
    expect(buildScene({ ...hop, nodes: [...hop.nodes, extra] }, g)).toBeUndefined()
  })

  it('a device that feeds more than the main is not absorbed (it stays a card)', () => {
    const g = graphOf(goldPlaza())
    const hop = hopOf(g)
    const src = g.hops[0] as FlowHop
    const extraWire = { ...(g.wires[0] as FlowGraph['wires'][number]), id: 'x:extra', toId: 'x-b' }
    const s = buildScene(hop, { ...g, wires: [...g.wires, extraWire] }, { absorb: true })
    expect(s?.up).toBeUndefined()
    expect(src.vdcmName).toBe('Source')
  })
})

describe('the words', () => {
  it('writes the failover rule from the policy the device reports, and leaves out what it does not report', () => {
    expect(ruleLines({ selection: 'select', level: 'input_ts' }, { mode: 'Floating', delayMainToBackupS: 0 })).toEqual(['lost: switch after 0 s', 'no auto return'])
    expect(ruleLines({ selection: 'select', level: 'input_ts' }, { mode: 'Revertive', delayMainToBackupS: 2, delayBackupToMainS: 30 })).toEqual(['lost: switch after 2 s', 'back to main after 30 s'])
    expect(ruleLines({ selection: 'select', level: 'input_ts' }, { mode: 'NonRevertive' })).toEqual(['lost: switch', 'returns by hand only'])
    expect(ruleLines({ selection: 'select', level: 'svc_alternate' }, {})).toEqual(['switched by program, no failover rule'])
    expect(ruleLines({ selection: 'select', level: 'out_alternate' }, {})).toEqual(['switched by program, no failover rule'])
    // the output service's own mode is a real rule, said as for every other level
    expect(ruleLines({ selection: 'select', level: 'out_alternate' }, { mode: 'NonRevertive', delayMainToBackupS: 0, delayBackupToMainS: 10 })).toEqual(['lost: switch after 0 s', 'returns by hand only'])
    expect(ruleLines({ selection: 'select', level: 'out_alternate' }, { mode: 'Revertive', delayMainToBackupS: 3, delayBackupToMainS: 45 })).toEqual(['lost: switch after 3 s', 'back to main after 45 s'])
    expect(ruleLines({ selection: 'select', level: 'out_alternate' }, { mode: 'Floating' })).toEqual(['lost: switch', 'no auto return'])
    expect(ruleLines({ selection: 'merge', level: 'input_merge' }, {})).toEqual(['every leg carries', 'no switch'])
    expect(ruleLines({ selection: 'select', level: 'input_ts' }, {})).toEqual(['lost: switch'])
  })

  it('names the failover mode of the output alternate when the device reports one, and PROGRAM SWITCH only as the fallback', () => {
    const modeOfOut = (o: Parameters<typeof goldPlaza>[0]) => {
      const out = sceneOf(goldPlaza(o)).out
      if (!out) throw new Error('no output selector')
      return out.g
    }
    expect(modeWord(modeOfOut({}))).toBe('PROGRAM SWITCH')
    expect(modeWord(modeOfOut({ outPolicy: { mode: 'NonRevertive', delayMainToBackupS: 0, delayBackupToMainS: 10 } }))).toBe('NONREVERTIVE')
    expect(modeWord(modeOfOut({ outPolicy: { mode: 'Mixed' } }))).toBe('MIXED')
    expect(modeWord(modeOfOut({ outPolicy: { mode: 'Floating' } }))).toBe('FLOATING')
    expect(modeWord(modeOfOut({ outPolicy: { mode: 'Revertive' } }))).toBe('REVERTIVE')
    // the other two selectors are untouched by it
    const sc = sceneOf(goldPlaza({ outPolicy: { mode: 'Revertive' } }))
    expect(sc.all.map((p) => modeWord(p.g))).toEqual(['FLOATING', 'FLOATING', 'REVERTIVE'])
  })

  it('has a strip that is as tall as its rows: one row when the chips fit, more when they do not', () => {
    const s = sceneOf(goldPlaza())
    expect(stripHeight(s, 1400)).toBe(46)
    expect(stripHeight(s, 500)).toBeGreaterThan(46)
    expect(stripHeight({ all: [] }, 800)).toBe(0)
  })

  it('cuts a chain no longer than the slots to nothing, and keeps a short one whole', () => {
    expect(chainSlots([node('a'), node('b'), node('c')], 3)).toHaveLength(3)
    expect(chainSlots([node('a'), node('b')], 3)).toHaveLength(2)
    expect(chainSlots([node('a'), node('b'), node('c'), node('d')], 3).map((x) => ('hidden' in x ? x.hidden.length : x.node.label))).toEqual(['a', 2, 'd'])
  })
})

describe('the on-air rule: a lane is on air only when every selector on its route to the output carries it', () => {
  /** The kind of each lane of The Gold Plaza: its main chain, the two input backups, the output alternate, and the processed lane of the output group. */
  function kindsOf(s: Scene) {
    const ins = leaves(s.input as NonNullable<Scene['input']>).map((x) => x.lane)
    const out = leaves(s.out as NonNullable<Scene['out']>).map((x) => x.lane)
    return {
      main: ins[0]?.kind,
      nova: ins[1]?.kind,
      jeo: ins[2]?.kind,
      soccer: out[0]?.kind,
      processed: s.out?.lanes.find((l) => l.processed)?.kind,
      chain: s.input?.outKind,
      out: s.out?.outKind,
    }
  }
  const words = (s: Scene) => s.all.map((p) => onAirWords(p))

  it('all on main: the main chain is on air through the three selectors, every backup is standby', () => {
    const s = sceneOf(goldPlaza())
    expect(kindsOf(s)).toEqual({ main: 'live', nova: 'standby', jeo: 'standby', soccer: 'standby', processed: 'live', chain: 'live', out: 'live' })
    expect(words(s)).toEqual(['main on air', 'main on air', 'main on air'])
  })

  it('the output on its backup (the lab case): the main chain runs but is NOT on air, and only the carried backup lane is on air', () => {
    const s = sceneOf(goldPlaza({ out: { state: 'on_backup', carrying: [1] } }))
    expect(kindsOf(s)).toEqual({ main: 'running', nova: 'standby', jeo: 'standby', soccer: 'live', processed: 'running', chain: 'running', out: 'live' })
    // the lane flags: the main chain does not reach the output, the carried backup does
    expect(s.input?.reach).toBe(false)
    expect(s.out?.reach).toBe(true)
    expect(leaves(s.input as NonNullable<Scene['input']>)[0]?.lane.air).toBe(false)
    expect(leaves(s.out as NonNullable<Scene['out']>)[0]?.lane.air).toBe(true)
    // the selectors 1 and 2 still select the main; the output selector carries the backup
    expect(words(s)).toEqual(['main on air', 'main on air', 'backup on air'])
    expect(chipText(leaves(s.input as NonNullable<Scene['input']>)[0]?.lane as never)).toBe('MAIN · NOT ON AIR')
  })

  it('the TS group on backup with the output on main: the Nova lane is on air through all three, the main input is standby', () => {
    const s = sceneOf(goldPlaza({ ts: { state: 'on_backup', carrying: [1] } }))
    expect(kindsOf(s)).toEqual({ main: 'standby', nova: 'live', jeo: 'standby', soccer: 'standby', processed: 'live', chain: 'live', out: 'live' })
    expect(words(s)).toEqual(['backup on air', 'main on air', 'main on air'])
  })

  it('two selectors on backup (the TS group and the output): the Nova lane runs, not on air; Soccer is on air', () => {
    const s = sceneOf(goldPlaza({ ts: { state: 'on_backup', carrying: [1] }, out: { state: 'on_backup', carrying: [1] } }))
    expect(kindsOf(s)).toEqual({ main: 'standby', nova: 'running', jeo: 'standby', soccer: 'live', processed: 'running', chain: 'running', out: 'live' })
  })

  it('the service group on its alternate while the TS group is on main: the main input is carried by its own selector and does not go out', () => {
    const s = sceneOf(goldPlaza({ svc: { state: 'on_backup', carrying: [1] } }))
    expect(kindsOf(s)).toEqual({ main: 'running', nova: 'standby', jeo: 'live', soccer: 'standby', processed: 'live', chain: 'live', out: 'live' })
  })

  it('a merge group: every leg carries, every lane is on air', () => {
    const s = sceneOf(mergeDual())
    expect((s.input?.lanes ?? []).map((l) => l.kind)).toEqual(['live', 'live'])
    expect(s.input?.outKind).toBe('live')
  })

  it('the same-name case and a plain input before an output group follow the same rule', () => {
    expect((sceneOf(sameNameBackup()).input?.lanes ?? []).map((l) => l.kind)).toEqual(['live', 'standby'])
    expect((sceneOf(sameNameBackup({ state: 'on_backup', carrying: [1] })).input?.lanes ?? []).map((l) => l.kind)).toEqual(['standby', 'live'])
  })

  it('a leg that is lost while carrying is never drawn as running or on air from a selector it is not on', () => {
    const s = sceneOf(goldPlaza({ out: { state: 'on_backup', carrying: [1] }, ts: { legs: { 0: { health: 'lost' } } } }))
    expect(kindsOf(s).main).toBe('lost')
  })
})

describe('a MUX: an output alternate over two plain inputs, no blocks, a pass-through output', () => {
  it('is drawn: two lanes (A the main tile, B the backup tile), one selector OUTPUT, the output on the spine', () => {
    const s = sceneOf(muxOutputAlternate())
    expect(s.blocks).toEqual([])
    expect(s.input).toBeUndefined()
    expect(s.plainInput).toBeUndefined()
    expect(s.out?.g.level).toBe('out_alternate')
    expect((s.out?.lanes ?? []).map((l) => [l.leg.roleLabel, l.node?.title, l.row, l.processed ?? false])).toEqual([['MAIN', 'IN 233.32.1.8:50000', 0, false], ['BACKUP', 'IN 233.33.1.2:50000', 1, false]])
    expect(s.output.title).toBe('OUT 235.10.1.1:50000')
    expect(s.rows).toBe(2)
    expect(s.all.map((p) => [p.g.level, p.no, modeWord(p.g)])).toEqual([['out_alternate', 1, 'NONREVERTIVE']])
  })

  it('puts the lane that the output group carries on air, and the other on standby; on backup the main is standby', () => {
    expect((sceneOf(muxOutputAlternate()).out?.lanes ?? []).map((l) => l.kind)).toEqual(['live', 'standby'])
    expect((sceneOf(muxOutputAlternate({ state: 'on_backup', carrying: [1] })).out?.lanes ?? []).map((l) => l.kind)).toEqual(['standby', 'live'])
  })
})

describe('MUX 01 / MUX 02 of HD MPEG4 02 (lab 2026-11-22): the lanes of the active and of the standby device of an HA pair', () => {
  const lanesOf = (p: ServicePath) => sceneOf(p).out?.lanes ?? []
  const outWords = (p: ServicePath) => sceneOf(p).all.map((g) => onAirWords(g))

  it('MUX 02, the standby device: the main lane says the device uses it, nothing is on air, and the reason is the standby device', () => {
    const lanes = lanesOf(mux02StandbyDevice())
    expect(lanes.map((l) => chipText(l))).toEqual(['MAIN · IN USE (STANDBY DEVICE)', 'BACKUP · STANDBY (STANDBY DEVICE)'])
    // drawn as before: nothing leaves a standby device, so no lane is on air and no wire is live
    expect(lanes.map((l) => l.kind)).toEqual(['off', 'off'])
    expect(outWords(mux02StandbyDevice())).toEqual(['main in use on the standby device, not on air'])
    expect(outWords(mux02StandbyDevice())[0]).not.toMatch(/alternate/)
  })

  it('MUX 02 with its selector on the backup, and MUX 02 when the device says nothing', () => {
    expect(lanesOf(mux02StandbyDevice(1)).map((l) => chipText(l))).toEqual(['MAIN · STANDBY (STANDBY DEVICE)', 'BACKUP · IN USE (STANDBY DEVICE)'])
    expect(outWords(mux02StandbyDevice(1))).toEqual(['backup in use on the standby device, not on air'])
    expect(outWords(mux02StandbyDevice(-1))).toEqual(['standby device, not on air'])
  })

  it('MUX 01, the active device, with a degraded backup: unchanged', () => {
    const p = muxOutputAlternate({ backupIssue: 'degraded', health: 'WARNING', legs: { 1: { health: 'degraded' } } })
    expect(lanesOf(p).map((l) => chipText(l))).toEqual(['MAIN · ON AIR', 'BACKUP · DEGRADED'])
    expect(outWords(p)).toEqual(['main on air'])
  })

  it('both devices active, a device with no pair, a revertive pair on its backup: unchanged', () => {
    expect(lanesOf(muxOutputAlternate()).map((l) => chipText(l))).toEqual(['MAIN · ON AIR', 'BACKUP · STANDBY'])
    const rev = muxOutputAlternate({ state: 'on_backup', carrying: [1] })
    expect(lanesOf(rev).map((l) => chipText(l))).toEqual(['MAIN · STANDBY', 'BACKUP · ON AIR'])
    expect(outWords(rev)).toEqual(['backup on air'])
  })

  it('an older server (no nodeStandby) keeps NOT IN USE, but never blames an alternate that is not there', () => {
    const s = sceneOf(mux02Idle())
    expect(s.all.map((g) => onAirWords(g))).toEqual(['not in use'])
    const alt = sceneOf(alternates({ state: 'switched', carrying: [1], switched: true, legs: { 0: { health: 'n/a' }, 2: { health: 'n/a' } } }))
    expect(alt.all.map((g) => onAirWords(g))).toEqual(['alternate #1 on air'])
  })
})

describe('the URLs of an ABR2TS source are not a selector', () => {
  it('has no scene for a service whose only group is the URLs: no selector, no lanes, no strip, and no note that it is drawn as a classic card', () => {
    const g = graphOf(inputUrl(4))
    expect(hopOf(g).groups).toEqual([])
    expect(buildScene(hopOf(g), g)).toBeUndefined()
    expect(sceneReason(hopOf(g), g)).toBeUndefined()
  })

  it('draws only the TS selector of a service with both, and the URLs stay a pill on the source', () => {
    const g = graphOf(inputUrlWithTs(4))
    const hop = hopOf(g)
    expect(hop.groups.map((v) => v.level)).toEqual(['input_ts'])
    const s = sceneOf(inputUrlWithTs(4), false)
    expect(s.all.map((p) => p.g.level)).toEqual(['input_ts'])
    expect(hop.nodes.find((n) => n.id === 'in-abr')?.pills.map((p) => p.text)).toEqual(expect.arrayContaining(['4 URLs', 'MAIN · ACTIVE']))
    expect(s.all.map((p) => [onAirWords(p), modeWord(p.g)])).toEqual([['main on air', 'FLOATING']])
  })

  it('has no words of its own in the helpers, should a group of it ever reach them', () => {
    expect(ruleLines({ selection: 'select', level: 'input_url' }, {})).toEqual([])
    expect(modeWord({ selection: 'select', level: 'input_url', modeText: 'mode not reported' })).toBe('')
    expect(onAirWords({ g: { level: 'input_url', selection: 'select' }, lanes: [] } as unknown as SceneGroup)).toBe('')
  })
})
