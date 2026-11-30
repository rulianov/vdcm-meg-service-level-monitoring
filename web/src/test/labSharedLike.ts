import type { PathBlock, PathEdge, PathGroup, PathHop, PathLane, PathNode, ServicePath, SharedPath } from '@/api/path'
import { pathContext } from '@/features/path/backup'
import type { SharedContext } from '@/features/path/model'
import raw from './labGoldPlaza.json'
import { feedNode, feedOf, groupState } from './groupFixtures'

/*
 * SYNTHETIC stand-in for the shared path the lab serves for Soccer and for The Gold Plaza (docs: the owner's screenshots), built from the REAL
 * stored path of The Gold Plaza (labGoldPlaza.json) and what a shared view adds to it: the Source device with four lanes (Soccer, The Gold Plaza,
 * Nova Tournament, Jackpot) whose outputs are wired to the four inputs of xCoder 01, and Soccer's own path through xCoder 01 (IN 233.31.1.8 >
 * Protocol conversion > OUT :26006) next to the lane of the groups, with live state. It is NOT what the server serves: the real exports are
 * labSharedSoccer.json and labSharedGoldPlaza.json (see Redundancy.lab.test.tsx, which uses them when they are in src/test).
 */

const SRC = { id: '52380700-96c5-42b7-8884-2c189084316d', name: 'Source' }
const XC = { id: 'd2aadcb3-4072-4a2e-b84b-8ac28650f2ba', name: 'xCoder 01' }
const clone = <T>(v: T): T => JSON.parse(JSON.stringify(v)) as T

const node = (vdcm: { id: string; name: string }, id: string, kind: string, label: string, protocol: string, o: Partial<PathNode> = {}): PathNode => ({
  entity: { entityId: id, vdcmId: vdcm.id, vdcmName: vdcm.name, kind, label, protocol },
  health: 'OK',
  role: 'main',
  active: true,
  rootCause: false,
  alarmCount: 0,
  ...o,
})
const block = (id: string, lane: string, type: PathBlock['type'], label: string, detail: Record<string, unknown>): PathBlock => ({ id, lane, type, label, detail, health: 'OK', rootCause: false, alarmCount: 0 })
const edge = (from: string, to: string, lane: string, protocol = ''): PathEdge => ({ id: `d:${from}>${to}`, fromEntity: from, toEntity: to, protocol, label: '', active: true, health: 'OK', ambiguous: false, lane })

export interface SharedLike {
  path: SharedPath
  context: SharedContext
}

export interface SharedLikeOptions {
  /** Health of the Nova transcode on Source: WARNING makes the input TS backup DEGRADED. */
  nova?: 'OK' | 'WARNING' | 'ALARM'
}

/** The shared path of Soccer (or of The Gold Plaza: it is the same picture, the services are the same four). */
export function sharedSoccerLike(o: SharedLikeOptions = {}): SharedLike {
  const base = clone(raw) as unknown as ServicePath
  const [srcStage, xcStage] = base.stages
  if (!srcStage || !xcStage) throw new Error('labGoldPlaza.json changed shape')
  const src = srcStage.hops[0] as PathHop
  const xc = xcStage.hops[0] as PathHop
  const own = (n: PathNode, services: string[]) => ({ ...n, services })
  const tag = <T extends object>(v: T, services: string[]) => ({ ...v, services })

  // ---- Source: four lanes
  const lanes: PathLane[] = [
    { id: 'lane:soccer', kind: 'passthrough', label: 'Pass-through · Soccer', summary: '1 output', inputs: ['s-in-soc'], blocks: [], outputs: ['s-out-soc'], packagers: [], services: ['soccer'] },
    { ...(src.lanes?.[0] as PathLane), services: ['gp'] },
    { id: 'lane:nova', kind: 'processed', label: 'Transcode · Nova Tournament', summary: '1 output', inputs: ['s-in-nova'], blocks: ['s-tc-nova'], outputs: ['s-out-nova'], packagers: [], services: ['nova'] },
    { id: 'lane:jeo', kind: 'processed', label: 'Transcode · Jackpot', summary: '1 output', inputs: ['s-in-jeo'], blocks: ['s-tc-jeo'], outputs: ['s-out-jeo'], packagers: [], services: ['jeo'] },
  ]
  src.lanes = lanes
  src.inputs = [
    own(node(SRC, 's-in-soc', 'source', 'IN SRT :7020', 'SRT'), ['soccer']),
    ...src.inputs.map((n) => own(n, ['gp'])),
    own(node(SRC, 's-in-nova', 'source', 'IN SDI 2', 'SDI'), ['nova']),
    own(node(SRC, 's-in-jeo', 'source', 'IN SDI 4', 'SDI'), ['jeo']),
  ]
  src.blocks = [
    ...src.blocks.map((b) => tag(b, ['gp'])),
    tag(block('s-tc-nova', 'lane:nova', 'transcode', 'Transcode', { name: 'Nova Tournament' }), ['nova']),
    tag(block('s-tc-jeo', 'lane:jeo', 'transcode', 'Transcode', { name: 'Jackpot' }), ['jeo']),
  ]
  if (o.nova && o.nova !== 'OK') (src.blocks.find((b) => b.id === 's-tc-nova') as PathBlock).health = o.nova
  const outSoc = node(SRC, 's-out-soc', 'output_ts', 'OUT 233.31.1.8:50000', 'UDP', { origin: { kind: 'passthrough', lane: 'lane:soccer' } })
  const outNova = node(SRC, 's-out-nova', 'output_ts', 'OUT SRT listener :26010', 'SRT', { origin: { kind: 'processed', lane: 'lane:nova' } })
  const outJeo = node(SRC, 's-out-jeo', 'output_ts', 'OUT 233.30.1.4:50000', 'UDP', { origin: { kind: 'processed', lane: 'lane:jeo' } })
  src.outputs = [own(outSoc, ['soccer']), ...src.outputs.map((n) => own(n, ['gp'])), own(outNova, ['nova']), own(outJeo, ['jeo'])]

  // ---- xCoder 01: the lane of the groups and Soccer's own lane
  const xlane = xc.lanes?.[0] as PathLane
  const LANE_X = xlane.id
  xc.lanes = [{ ...xlane, services: ['gp'] }, { id: 'lane:x-soccer', kind: 'passthrough', label: 'Pass-through · Soccer', summary: '1 output', inputs: ['99b3338c-70af-4c91-b34c-bd69091bdc44'], blocks: ['x-pc-soccer'], outputs: ['x-out-soccer'], packagers: [], services: ['soccer'] }]
  xc.inputs = xc.inputs.map((n) => own(n, n.entity.entityId.startsWith('99b3338c') ? ['gp', 'soccer'] : ['gp']))
  xc.blocks = [tag(xc.blocks[0] as PathBlock, ['gp']), tag(block('x-pc-soccer', 'lane:x-soccer', 'protocol_conversion', 'Protocol conversion', { from: ['UDP'], to: ['SRT'] }), ['soccer'])]
  xc.outputs = [
    own(xc.outputs[0] as PathNode, ['gp']),
    own(node(XC, 'x-out-soccer', 'output_ts', 'OUT SRT listener :26006', 'SRT', { origin: { kind: 'passthrough', lane: 'lane:x-soccer' } }), ['soccer']),
  ]

  // ---- the stored wires inside the devices, and the links between them
  const inner = (list: PathEdge[], more: PathEdge[]) => [...list.filter((e) => e.linkId === undefined && !e.id.startsWith('x:')), ...more]
  const XD = '99b3338c-70af-4c91-b34c-bd69091bdc44'
  const link = (id: string, from: string, to: string, label: string, protocol: string, linkId: string): PathEdge => ({
    id: `x:${from}>${to}`,
    fromEntity: from,
    toEntity: to,
    protocol,
    label,
    linkId,
    active: true,
    health: 'OK',
    ambiguous: false,
    services: [id],
  })
  base.edges = [
    ...inner(base.edges, [
      edge('s-in-soc', 's-out-soc', 'lane:soccer', 'UDP'),
      edge('s-in-nova', 's-tc-nova', 'lane:nova'),
      edge('s-tc-nova', 's-out-nova', 'lane:nova', 'SRT'),
      edge('s-in-jeo', 's-tc-jeo', 'lane:jeo'),
      edge('s-tc-jeo', 's-out-jeo', 'lane:jeo', 'UDP'),
      edge(XD, 'x-pc-soccer', 'lane:x-soccer', 'UDP'),
      edge('x-pc-soccer', 'x-out-soccer', 'lane:x-soccer', 'SRT'),
    ]).map((e) => (e.lane === undefined && e.id.startsWith('d:') ? { ...e, lane: LANE_X } : e)),
    link('gp', 'e490b313-411f-479e-acd6-5557f0250600', '3c67f8ad-51f8-4587-91bc-f07e3ff513e4', ':55010', 'SRT', 'l-gp'),
    link('nova', 's-out-nova', '2aa85af3-2962-4a60-b782-4b231df837ae', ':55012', 'SRT', 'l-nova'),
    link('jeo', 's-out-jeo', 'a620446a-9713-432d-ae07-d779f3cf8326', '233.30.1.4:50000', 'UDP', 'l-jeo'),
    link('soccer', 's-out-soc', XD, '233.31.1.8:50000', 'UDP', 'l-soc'),
  ]

  // ---- live state of the three groups (all OK; the Nova chain says what is wrong with it when asked)
  const groups = xc.groups as PathGroup[]
  const feed = feedOf([feedNode(SRC, 'input', 'IN SDI 2', 'SDI'), feedNode(SRC, 'block', 'Transcode', 'Nova Tournament', o.nova ?? 'OK'), feedNode(SRC, 'output', 'OUT SRT listener :26010', 'SRT')])
  for (const g of groups) {
    const issue = g.level === 'input_ts' && o.nova === 'WARNING' ? { backupIssue: 'degraded' as const, health: 'WARNING', legs: { 1: { health: 'degraded' as const, feed } } } : g.level === 'input_ts' && o.nova === 'ALARM' ? { state: 'redundancy_lost' as const, backupIssue: 'lost' as const, health: 'WARNING', legs: { 1: { health: 'lost' as const, feed } } } : {}
    g.state = groupState(g, { ...issue })
  }
  xc.groups = groups.map((g) => ({ ...g, lane: LANE_X }))

  const path: SharedPath = {
    ...base,
    serviceId: 'soccer',
    version: 1,
    computedAt: '2026-11-12T09:00:00.000Z',
    liveAt: '2026-11-12T09:00:00.000Z',
    label: 'IN 233.31.1.10',
    services: [
      { id: 'soccer', name: 'Soccer', functions: ['transcode'], health: 'OK' },
      { id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], health: 'OK' },
      { id: 'nova', name: 'Nova Tournament', functions: ['transcode'], health: 'OK' },
      { id: 'jeo', name: 'Jackpot', functions: ['transcode'], health: 'OK' },
    ],
    branches: 6,
    omitted: 0,
    skipped: [],
    // the chains of the TS backups of The Gold Plaza are drawn in the picture; they are not owners of it
    backups: [
      { serviceId: 'nova', name: 'Nova Tournament', health: 'OK', active: false, viaEntityId: '2aa85af3-2962-4a60-b782-4b231df837ae' },
      { serviceId: 'jeo', name: 'Jackpot', health: 'OK', active: false, viaEntityId: 'a620446a-9713-432d-ae07-d779f3cf8326' },
    ],
  }
  const context = pathContext(path, [], 'Soccer') as SharedContext
  return { path, context }
}
