import type {
  LegFeed,
  LegFeedNode,
  PathCandidate,
  PathGroup,
  PathGroupLeg,
  PathGroupLevel,
  PathGroupPolicy,
  PathGroupRole,
  PathGroupStateKind,
  PathLegState,
  PathGroupState,
  PathSplice,
  ServicePath,
} from '@/api/path'
import type { ServiceRelation } from '@/api/relations'
import type { SharedContext } from '@/features/path/model'
import { EP } from './endpointFixtures'
import { singleHop, type HopSpec, type SpecInput } from './flowFixtures'

/*
 * Paths of schema v3 (docs/REDUNDANCY_REBUILD.md A.8): hops with redundancy groups, hand-written in the shape the Go JSON tags
 * give (internal/path/model_v3.go, internal/redgroup/types.go). The lab case is The Gold Plaza on xCoder 01 after the fix
 * (docs/REDUNDANCY_DESIGN.md section 4): three group boxes in one lane, an input TS group (Floating) with the Nova
 * Tournament backup, a service alternate group with Jackpot, and an output alternate group on :26007 with Soccer.
 *
 * Nothing here is invented beyond what the contract allows: a state is only what the server would send, and a path that has no
 * `groups` is the path of before.
 */

export const XC = { id: 'v-xc', name: 'xCoder 01' }
export const SRC = { id: 'v-src', name: 'Source' }

/** A leg as the builder stores it; defaults are a main leg that carries, in the service. */
export function leg(o: Partial<PathGroupLeg> & { entity: string; role: PathGroupRole }): PathGroupLeg {
  return { index: o.role === 'main' ? 0 : 1, active: o.role === 'main', upstream: 'in_service', ...o }
}

export function candidate(device: { id: string; name: string }, entityId: string, label: string): PathCandidate {
  return { linkId: `l-${entityId}`, entityId, vdcmId: device.id, vdcmName: device.name, label, confidence: 0.99 }
}

export interface StateSpec {
  state?: PathGroupStateKind
  /** Positions that carry (default: the main, 0). */
  carrying?: number[]
  health?: string
  note?: string
  activeKnown?: boolean
  basis?: string
  conflict?: boolean
  onBackup?: boolean
  switched?: boolean
  fallback?: boolean
  cause?: string
  /** What differs from a healthy leg, by position. */
  legs?: Record<number, Partial<Omit<PathLegState, 'pos'>>>
  /** Leave `active` null, as a Go nil slice is. */
  noActive?: boolean
  /** A standby is lost or degraded (state.backupIssue). */
  backupIssue?: 'lost' | 'degraded'
}

/** One block of the chain behind a backup's sender. */
export function feedNode(device: { id: string; name: string }, kind: LegFeedNode['kind'], label: string, sub = '', health = 'OK'): LegFeedNode {
  return { kind, entityId: `${device.id}:${label}`, vdcmId: device.id, vdcmName: device.name, label, ...(sub !== '' && { sub }), health }
}

/** The chain of a backup, in signal order; its health is the worst of its blocks and `reasons` say which one is not OK. */
export function feedOf(nodes: LegFeedNode[]): LegFeed {
  const rank = (h: string) => (h === 'ALARM' ? 3 : h === 'WARNING' ? 2 : h === 'UNKNOWN' ? 1 : 0)
  const worst = nodes.reduce((a, n) => (rank(n.health) > rank(a) ? n.health : a), 'OK')
  const bad = nodes.filter((n) => n.health !== 'OK')
  return { nodes, health: worst, ...(bad.length > 0 && { reasons: bad.map((n) => `${n.label} ${n.health}`) }) }
}

/** The state of a group as the server sends it: every leg healthy, the main carrying, unless the spec says otherwise. */
export function groupState(g: Pick<PathGroup, 'id' | 'legs'>, spec: StateSpec = {}): PathGroupState {
  const carrying = spec.carrying ?? [0]
  const state = spec.state ?? 'ok'
  return {
    groupId: g.id,
    state,
    active: spec.noActive === true ? null : carrying,
    activeKnown: spec.activeKnown ?? true,
    basis: spec.basis ?? 'rest',
    ...(spec.conflict !== undefined && { conflict: spec.conflict }),
    onBackup: spec.onBackup ?? carrying.some((p) => g.legs[p]?.role === 'backup'),
    redundancyLost: state === 'redundancy_lost',
    protected: false,
    health: spec.health ?? (state === 'both_lost' ? 'ALARM' : state === 'redundancy_lost' || state === 'carrying_lost' ? 'WARNING' : 'OK'),
    ...(spec.note !== undefined && { note: spec.note }),
    legs: g.legs.map((l, pos): PathLegState => {
      const root = l.parent ?? pos
      return {
        pos,
        entityId: l.entity,
        role: l.role,
        health: 'ok',
        carrying: carrying.includes(pos),
        chain: root,
        ...(spec.legs?.[pos] ?? {}),
      }
    }),
    program: 0,
    ...(spec.switched !== undefined && { switched: spec.switched }),
    ...(spec.fallback !== undefined && { fallback: spec.fallback }),
    ...(spec.cause !== undefined && { cause: spec.cause }),
    ...(spec.backupIssue !== undefined && { backupIssue: spec.backupIssue }),
  }
}

/** A group with its state; `state: null` leaves it out (a stored version, or a group the server could not evaluate). */
export function group(
  o: { id: string; level: PathGroupLevel; owner: string; legs: PathGroupLeg[]; policy?: PathGroupPolicy; selection?: PathGroup['selection']; lane?: string },
  state?: StateSpec | null,
): PathGroup {
  const g: PathGroup = {
    id: o.id,
    level: o.level,
    selection: o.selection ?? 'select',
    policy: o.policy ?? {},
    owner: o.owner,
    ...(o.lane !== undefined && { lane: o.lane }),
    legs: o.legs,
  }
  if (state !== null) g.state = groupState(g, state ?? {})
  return g
}

/** A path with `groups` put on the first hop of its last stage (the device the case is about). */
export function withGroups(path: ServicePath, groups: PathGroup[]): ServicePath {
  const stage = path.stages[path.stages.length - 1]
  const hop = stage?.hops[0]
  if (!hop) throw new Error('fixture: no hop')
  hop.groups = groups
  for (const lane of hop.lanes ?? []) lane.groups = groups.filter((g) => g.lane === lane.id).map((g) => g.id)
  for (const n of hop.inputs) {
    const mine = groups.filter((g) => g.legs.some((l) => l.entity === n.entity.entityId || l.via === n.entity.entityId)).map((g) => g.id)
    if (mine.length > 0) n.groups = mine
  }
  path.schema = 3
  path.liveAt = '2026-11-12T09:00:00.000Z'
  return path
}

const LANE = 'lane:proc:tc'

/** The chains behind the three backups of The Gold Plaza (the sender device is Source). `nova` is the health of the Nova transcode. */
export function goldPlazaFeeds(nova = 'OK'): { nova: LegFeed; jackpot: LegFeed; soccer: LegFeed } {
  return {
    nova: feedOf([feedNode(SRC, 'input', 'IN SDI 2', 'SDI'), feedNode(SRC, 'block', 'Transcode', 'Nova Tournament', nova), feedNode(SRC, 'output', 'OUT SRT :26010', 'SRT')]),
    jackpot: feedOf([feedNode(SRC, 'input', 'IN SDI 4', 'SDI'), feedNode(SRC, 'block', 'Transcode', 'Jackpot'), feedNode(SRC, 'output', 'OUT UDP 233.30.1.4:50000', 'UDP')]),
    soccer: feedOf([feedNode(SRC, 'input', 'IN SRT :7020', 'SRT'), feedNode(SRC, 'output', 'OUT SRT :26020', 'SRT')]),
  }
}

export interface GoldPlazaOptions {
  /** Health of the Transcode block in the Nova Tournament chain: WARNING makes the input TS backup DEGRADED, ALARM makes it LOST. */
  nova?: 'OK' | 'WARNING' | 'ALARM'
  /** Leave the `feed` of the legs out, as an older server does. */
  noFeed?: boolean
  /** The state of the three groups; `null` leaves it out; default: all OK. */
  ts?: StateSpec | null
  svc?: StateSpec | null
  out?: StateSpec | null
  tsPolicy?: PathGroupPolicy
  /** The output alternate group's policy (the output service's own serviceBackup); absent, as a path stored before it was read. */
  outPolicy?: PathGroupPolicy
  /** The SRT inputs and the SRT output carry the network endpoint of a newer server (SRT callers in, an SRT listener out); absent, as an older server sends them. */
  endpoints?: boolean
}

/**
 * The Gold Plaza after the fix (REDUNDANCY_DESIGN section 4): stage 1 Source (IN TSFILE :25050, Transcode, OUT SRT :26013), stage 2
 * xCoder 01 with the three groups of the lane "Transcode · The Gold Plaza".
 */
export function goldPlaza(o: GoldPlazaOptions = {}): ServicePath {
  const path = singleHop(
    {
      vdcm: XC,
      inputs: [
        { id: 'x-a', label: 'IN SRT caller :25011', protocol: 'SRT', role: 'main', active: true, ...(o.endpoints === true && { endpoint: EP.srtCallerIn }) },
        { id: 'x-b', label: 'IN SRT caller :55012', protocol: 'SRT', role: 'backup', active: false, ...(o.endpoints === true && { endpoint: { ...EP.srtCallerIn, host: '192.0.2.17', port: 34002, text: '← 192.0.2.17:34002', detail: 'SRT caller: pulls from 192.0.2.17, UDP port 34002.' } }) },
        { id: 'x-c', label: 'IN UDP 233.30.1.4:50000', protocol: 'UDP', role: 'backup', active: false },
      ],
      blocks: [{ id: 'tc', type: 'transcode', label: 'Transcode', detail: { family: 'transcode', name: 'The Gold Plaza' } }],
      outputs: [{ id: 'o-26007', label: 'OUT SRT :26007', protocol: 'SRT', origin: 'processed', bitrate: 6_000_000, ...(o.endpoints === true && { endpoint: EP.srtListenerOut }) }],
      edges: [
        ['x-a', 'tc', LANE],
        ['x-b', 'tc', LANE],
        ['x-c', 'tc', LANE],
        ['tc', 'o-26007', LANE],
      ],
      lanes: [{ id: LANE, kind: 'processed', label: 'Transcode · The Gold Plaza', summary: '1 output', inputs: ['x-a', 'x-b', 'x-c'], blocks: ['tc'], outputs: ['o-26007'], packagers: [] }],
    },
    'gp',
  )
  // Stage 1: the device Source, which sends the main SRT to xCoder 01.
  const entity = (id: string, kind: string, label: string, protocol: string) => ({ entityId: id, vdcmId: SRC.id, vdcmName: SRC.name, kind, label, protocol })
  const node = (id: string, kind: string, label: string, protocol: string) => ({
    entity: entity(id, kind, label, protocol),
    health: 'OK',
    role: 'main' as const,
    active: true,
    rootCause: false,
    alarmCount: 0,
  })
  path.stages.unshift({
    index: 1,
    redundancy: 'none',
    hops: [
      {
        vdcm: { ...SRC, reachable: true },
        leg: 'main',
        active: true,
        health: 'OK',
        inputs: [node('in-gp', 'source', 'IN TSFILE :25050', 'TSFILE')],
        blocks: [{ id: 'tc-src', type: 'transcode', label: 'Transcode', health: 'OK', detail: { family: 'transcode', name: 'The Gold Plaza' }, rootCause: false, alarmCount: 0 }],
        outputs: [node('o-13', 'output_ts', 'OUT SRT :26013', 'SRT')],
      },
    ],
  })
  path.stages[1] = { ...(path.stages[1] as ServicePath['stages'][number]), index: 2 }
  path.edges.unshift(
    { id: 'd:in-gp>tc-src', fromEntity: 'in-gp', toEntity: 'tc-src', protocol: '', label: '', active: true, health: 'OK', ambiguous: false },
    { id: 'd:tc-src>o-13', fromEntity: 'tc-src', toEntity: 'o-13', protocol: '', label: '', active: true, health: 'OK', ambiguous: false },
    { id: 'x:o-13>x-a', fromEntity: 'o-13', toEntity: 'x-a', protocol: 'SRT', label: ':26013', linkId: 'l-a', active: true, health: 'OK', ambiguous: false },
  )
  const feeds = goldPlazaFeeds(o.nova ?? 'OK')
  const withFeed = (spec: StateSpec | null | undefined, pos: number, feed: LegFeed, extra: StateSpec = {}): StateSpec | null => {
    if (spec === null) return null
    const base = { ...extra, ...spec }
    if (o.noFeed === true) return base
    return { ...base, legs: { ...(base.legs ?? {}), [pos]: { feed, ...(base.legs?.[pos] ?? {}) } } }
  }
  const issue: StateSpec = o.nova === 'WARNING' ? { backupIssue: 'degraded', health: 'WARNING', legs: { 1: { health: 'degraded', reasons: ['Transcode WARNING'] } } } : o.nova === 'ALARM' ? { state: 'redundancy_lost', backupIssue: 'lost', health: 'WARNING', legs: { 1: { health: 'lost', reasons: ['Transcode ALARM'] } } } : {}
  const ts = group(
    {
      id: 'x-a:input_ts',
      level: 'input_ts',
      owner: 'x-a',
      lane: LANE,
      policy: o.tsPolicy ?? { mode: 'Floating', activation: 'Always', delayMainToBackupS: 0, delayBackupToMainS: 10 },
      legs: [
        leg({ entity: 'x-a', role: 'main' }),
        leg({ entity: 'x-b', role: 'backup', parent: 0, upstream: 'external', name: 'Nova Tournament', candidates: [candidate(SRC, 'o-10', 'OUT SRT :26010')] }),
      ],
    },
    withFeed(o.ts, 1, feeds.nova, issue),
  )
  const svc = group(
    {
      id: 'tc:svc_alternate',
      level: 'svc_alternate',
      owner: 'tc',
      lane: LANE,
      policy: { mode: 'Floating', delayMainToBackupS: 5, delayBackupToMainS: 5 },
      legs: [
        leg({ entity: 'x-a', role: 'main', name: 'The Gold Plaza' }),
        leg({ entity: 'x-c', role: 'backup', parent: 0, upstream: 'external', name: 'Jackpot', candidates: [candidate(SRC, 'o-jeo', 'OUT UDP 233.30.1.4:50000')] }),
      ],
    },
    withFeed(o.svc, 1, feeds.jackpot),
  )
  const out = group(
    {
      id: 'o-26007:out_alternate',
      level: 'out_alternate',
      owner: 'o-26007',
      lane: LANE,
      ...(o.outPolicy !== undefined && { policy: o.outPolicy }),
      legs: [
        leg({ entity: 'o-26007', role: 'main', name: 'The Gold Plaza (processed)' }),
        leg({ entity: 'src-soccer', role: 'backup', parent: 0, upstream: 'external', name: 'Soccer pass-through', candidates: [candidate(SRC, 'o-soc', 'OUT SRT :26020')] }),
      ],
    },
    withFeed(o.out, 1, feeds.soccer),
  )
  return withGroups(path, [ts, svc, out])
}

const via = (entityId: string, label: string) => ({ entityId, vdcmId: XC.id, vdcmName: XC.name, label })

/** The relations of The Gold Plaza: Nova Tournament (TS backup), Jackpot (service alternate), Soccer (output alternate). */
export function goldPlazaRelations(o: { active?: Partial<Record<'nova' | 'jeo' | 'soc', boolean>> } = {}): ServiceRelation[] {
  const base = { kind: 'backed_up_by' as const, health: 'OK', alarmCount: 0, index: 1 }
  return [
    { ...base, level: 'ts_backup', legRole: 'backup', serviceId: 'nova', name: 'Nova Tournament', active: o.active?.nova === true, via: via('x-b', 'IN SRT caller :55012') },
    { ...base, level: 'svc_alternate', legRole: 'backup', serviceId: 'jeo', name: 'Jackpot', active: o.active?.jeo === true, via: via('x-c', 'IN UDP 233.30.1.4:50000') },
    { ...base, level: 'out_alternate', legRole: 'backup', serviceId: 'soccer', name: 'Soccer', active: o.active?.soc === true, via: via('src-soccer', 'OUT SRT :26020') },
  ]
}

export function goldPlazaContext(o: Parameters<typeof goldPlazaRelations>[0] = {}): SharedContext {
  return { services: new Map(), main: 'The Gold Plaza', relations: goldPlazaRelations(o) }
}

/** One device, `inputs` into a transcoder, the groups on the first hop; the shape of every small case below. */
function deviceWith(spec: Pick<HopSpec, 'inputs'> & { name?: string; vdcm?: { id: string; name: string }; block?: string }, groups: PathGroup[]): ServicePath {
  const path = singleHop({
    vdcm: spec.vdcm ?? { id: 'v-meg', name: spec.name ?? 'MEG Gridcast' },
    inputs: spec.inputs,
    blocks: [{ id: 'tc', type: 'transcode', label: 'Transcode', detail: { family: 'transcode', name: spec.block ?? 'Evening News' } }],
    outputs: [{ id: 'o-1', label: 'OUT 239.10.1.5:5000', protocol: 'UDP', origin: 'processed', bitrate: 8_000_000 }],
    edges: [...spec.inputs.map((i): [string, string, string] => [i.id, 'tc', LANE]), ['tc', 'o-1', LANE]],
    lanes: [{ id: LANE, kind: 'processed', label: `Transcode · ${spec.block ?? 'Evening News'}`, summary: '1 output', inputs: spec.inputs.map((i) => i.id), blocks: ['tc'], outputs: ['o-1'], packagers: [] }],
  })
  return withGroups(path, groups)
}

const IN_M: SpecInput = { id: 'in-m', label: 'IN SRT :9000', protocol: 'SRT', role: 'main', active: true }
const IN_K: SpecInput = { id: 'in-k', label: 'IN SRT :9001', protocol: 'SRT', role: 'backup', active: false }
const MAIN_BACKUP: SpecInput[] = [IN_M, IN_K]

/** The same-name case: a main and a TS backup of the same programme, both in the service. It stays simple. */
export function sameNameBackup(state?: StateSpec | null, policy: PathGroupPolicy = { mode: 'Revertive', activation: 'Always' }): ServicePath {
  return deviceWith({ inputs: MAIN_BACKUP }, [
    group({ id: 'in-m:input_ts', level: 'input_ts', owner: 'in-m', lane: LANE, policy, legs: [leg({ entity: 'in-m', role: 'main' }), leg({ entity: 'in-k', role: 'backup', parent: 0 })] }, state),
  ])
}

/** MUX 02, an HA backup node with node_active=false: its sources are not evaluated (state n/a), they are not lost. */
export function mux02Idle(): ServicePath {
  return deviceWith({ name: 'MUX 02', inputs: MAIN_BACKUP.map((i) => ({ ...i, active: false })) }, [
    group(
      { id: 'in-m:input_ts', level: 'input_ts', owner: 'in-m', lane: LANE, policy: { mode: 'Revertive', activation: 'Always' }, legs: [leg({ entity: 'in-m', role: 'main', active: false }), leg({ entity: 'in-k', role: 'backup', parent: 0 })] },
      { carrying: [], activeKnown: false, basis: 'inferred', legs: { 0: { health: 'n/a' }, 1: { health: 'n/a' } } },
    ),
  ])
}

/** MEG Gridcast: the SRT backup has activation Auto and receive state Inactive: an idle standby is normal. */
export function megGridcastIdle(): ServicePath {
  return deviceWith({ name: 'MEG Gridcast', inputs: [IN_M, { ...IN_K, label: 'IN SRT caller 203.0.113.105:10004' }] }, [
    group(
      { id: 'in-m:input_ts', level: 'input_ts', owner: 'in-m', lane: LANE, policy: { mode: 'Floating', activation: 'Auto' }, legs: [leg({ entity: 'in-m', role: 'main' }), leg({ entity: 'in-k', role: 'backup', parent: 0 })] },
      { legs: { 1: { idle: true, reasons: ['standby idle (activation Auto)'] } } },
    ),
  ])
}

/** The input TS group with `backups` backups (up to 7 on the device), `carrying` the position that carries. */
export function manyBackups(backups: number, state?: StateSpec | null, policy: PathGroupPolicy = { mode: 'Floating', activation: 'Always' }): ServicePath {
  const inputs = [
    { id: 'in-m', label: 'IN SRT :9000', protocol: 'SRT', role: 'main' as const, active: true },
    ...Array.from({ length: backups }, (_, i) => ({ id: `in-b${String(i + 1)}`, label: `IN SRT :${String(9001 + i)}`, protocol: 'SRT', role: 'backup' as const, active: false })),
  ]
  const legs = [leg({ entity: 'in-m', role: 'main' }), ...Array.from({ length: backups }, (_, i) => leg({ entity: `in-b${String(i + 1)}`, role: 'backup', index: i + 1, parent: 0 }))]
  return deviceWith({ name: 'xCoder 03', inputs }, [group({ id: 'in-m:input_ts', level: 'input_ts', owner: 'in-m', lane: LANE, policy, legs }, state)])
}

/** A program-switching alternate: the main input service has an alternate (Jackpot) and a virtual alternate with no input. */
export function alternates(state?: StateSpec | null): ServicePath {
  const inputs = [
    { id: 'in-m', label: 'IN UDP 239.1.1.1:5000', protocol: 'UDP', role: 'main' as const, active: true },
    { id: 'in-alt', label: 'IN UDP 239.1.1.2:5000', protocol: 'UDP', role: 'alternate' as const, active: false },
  ]
  return deviceWith({ name: 'xCoder 02', inputs }, [
    group(
      {
        id: 'tc:svc_alternate',
        level: 'svc_alternate',
        owner: 'tc',
        lane: LANE,
        policy: {},
        legs: [
          leg({ entity: 'in-m', role: 'main' }),
          leg({ entity: 'in-alt', role: 'alternate', index: 1, name: 'Studio B' }),
          leg({ entity: '', role: 'virtual', index: 2, name: 'virtual alternate', upstream: 'none' }),
        ],
      },
      state,
    ),
  ])
}

/** An output with a splice channel in the state given, on the Gold Plaza-like device with a Floating group that is on its backup. */
export function splicing(sp: Partial<PathSplice>, state?: StateSpec | null): ServicePath {
  const path = sameNameBackup(state ?? { state: 'on_backup', carrying: [1], note: 'Floating: running on backup #1; that is how this mode works.' }, { mode: 'Floating', activation: 'Always' })
  const out = path.stages[0]?.hops[0]?.outputs[0]
  if (!out) throw new Error('fixture')
  out.splice = [{ serviceEntityId: 'svc-out', name: 'Ad break A', mode: 'AdInsertion', state: 'insertion', observedAt: '2026-11-12T09:00:00.000Z', ...sp }]
  return path
}

/** A hitless merge group: both legs carry. */
export function mergeGroup(state?: StateSpec | null): ServicePath {
  return deviceWith({ name: 'xCoder 04', inputs: MAIN_BACKUP.map((i) => ({ ...i, active: true })) }, [
    group(
      { id: 'in-m:input_merge', level: 'input_merge', owner: 'in-m', lane: LANE, selection: 'merge', policy: {}, legs: [leg({ entity: 'in-m', role: 'main' }), leg({ entity: 'in-k', role: 'merged', index: 1, active: true })] },
      state ?? { carrying: [0, 1], basis: 'merge' },
    ),
  ])
}

/** Nested: an alternate (Studio B) of the service, each of the two sources with its own TS backup (the input group of the alternate is not on air). */
export function nestedAlternate(): ServicePath {
  const inputs: SpecInput[] = [
    { id: 'in-a', label: 'IN SRT :9000', protocol: 'SRT', role: 'main', active: true },
    { id: 'in-ab', label: 'IN SRT :9001', protocol: 'SRT', role: 'backup', active: false },
    { id: 'in-s', label: 'IN UDP 239.1.1.2:5000', protocol: 'UDP', role: 'alternate', active: false },
    { id: 'in-sb', label: 'IN UDP 239.2.1.2:5000', protocol: 'UDP', role: 'backup', active: false },
  ]
  return deviceWith({ name: 'xCoder 02', inputs, block: 'Morning Show' }, [
    group({ id: 'in-a:input_ts', level: 'input_ts', owner: 'in-a', lane: LANE, policy: { mode: 'Revertive', activation: 'Always', delayMainToBackupS: 2, delayBackupToMainS: 30 }, legs: [leg({ entity: 'in-a', role: 'main' }), leg({ entity: 'in-ab', role: 'backup', parent: 0 })] }),
    group({ id: 'in-s:input_ts', level: 'input_ts', owner: 'in-s', lane: LANE, policy: { mode: 'Floating', activation: 'Always', delayMainToBackupS: 0, delayBackupToMainS: 10 }, legs: [leg({ entity: 'in-s', role: 'main', active: false }), leg({ entity: 'in-sb', role: 'backup', parent: 0 })] }, { carrying: [], legs: { 0: { health: 'n/a' }, 1: { health: 'n/a' } } }),
    group({ id: 'tc:svc_alternate', level: 'svc_alternate', owner: 'tc', lane: LANE, policy: {}, legs: [leg({ entity: 'in-a', role: 'main', name: 'Morning Show' }), leg({ entity: 'in-s', role: 'alternate', index: 1, name: 'Studio B', active: false })] }, { legs: { 1: { health: 'n/a' } } }),
  ])
}

/** Mixed: the main, a same-programme backup, and two backups that carry other programmes, the last one the fallback; chains of 5 and 2 blocks behind them. */
export function mixedBackups(carrying = 0): ServicePath {
  const S1 = { id: 'v-enc7', name: 'Encoder 7' }
  const S2 = { id: 'v-slate', name: 'Slate server' }
  const inputs: SpecInput[] = [
    { id: 'in-m', label: 'IN SRT :9000', protocol: 'SRT', role: 'main', active: true },
    { id: 'in-1', label: 'IN SRT :9001', protocol: 'SRT', role: 'backup', active: false },
    { id: 'in-2', label: 'IN UDP 239.7.7.1:5000', protocol: 'UDP', role: 'backup', active: false },
    { id: 'in-3', label: 'IN UDP 239.7.7.9:5000', protocol: 'UDP', role: 'backup', active: false },
  ]
  return deviceWith({ name: 'xCoder 03', inputs }, [
    group(
      {
        id: 'in-m:input_ts',
        level: 'input_ts',
        owner: 'in-m',
        lane: LANE,
        policy: { mode: 'Mixed', activation: 'Always', delayMainToBackupS: 0, delayBackupToMainS: 10 },
        legs: [
          leg({ entity: 'in-m', role: 'main' }),
          leg({ entity: 'in-1', role: 'backup', index: 1, parent: 0 }),
          leg({ entity: 'in-2', role: 'backup', index: 2, parent: 0, upstream: 'external', name: 'Evening News (clean feed)', candidates: [candidate(S1, 'o-7', 'OUT UDP 239.7.7.1:5000')] }),
          leg({ entity: 'in-3', role: 'backup', index: 3, parent: 0, upstream: 'external', name: 'Technical difficulties slate', candidates: [candidate(S2, 'o-9', 'OUT UDP 239.7.7.9:5000')] }),
        ],
      },
      {
        carrying: [carrying],
        state: carrying === 0 ? 'ok' : 'on_backup',
        ...(carrying === 3 ? { fallback: true, health: 'WARNING' } : {}),
        legs: {
          2: { feed: feedOf([feedNode(S1, 'input', 'IN SDI 1', 'SDI'), feedNode(S1, 'block', 'Transcode', 'Clean feed'), feedNode(S1, 'block', 'Overlay', 'Logo'), feedNode(S1, 'block', 'Audio', 'Loudness'), feedNode(S1, 'output', 'OUT UDP 239.7.7.1:5000', 'UDP')]) },
          3: { feed: feedOf([feedNode(S2, 'input', 'IN FILE', 'TSFILE'), feedNode(S2, 'output', 'OUT UDP 239.7.7.9:5000', 'UDP')]) },
        },
      },
    ),
  ])
}

/** Dual-path hitless merge, each leg from another router; `lost`: the second leg has no signal. */
export function mergeDual(lost?: 1): ServicePath {
  const inputs: SpecInput[] = [
    { id: 'in-a', label: 'IN SRT :9000 (path A)', protocol: 'SRT', role: 'main', active: true },
    { id: 'in-b', label: 'IN SRT :9100 (path B)', protocol: 'SRT', role: 'backup', active: true },
  ]
  return deviceWith({ name: 'xCoder 04', inputs }, [
    group(
      {
        id: 'in-a:input_merge',
        level: 'input_merge',
        owner: 'in-a',
        lane: LANE,
        selection: 'merge',
        policy: {},
        legs: [
          leg({ entity: 'in-a', role: 'main', upstream: 'external', name: 'Evening News', candidates: [candidate({ id: 'v-r1', name: 'Router 1' }, 'o-r1', 'OUT SRT :9000')] }),
          leg({ entity: 'in-b', role: 'merged', index: 1, active: true, upstream: 'external', name: 'Evening News', candidates: [candidate({ id: 'v-r2', name: 'Router 2' }, 'o-r2', 'OUT SRT :9100')] }),
        ],
      },
      lost ? { state: 'redundancy_lost', carrying: [0, 1], basis: 'merge', legs: { 1: { health: 'lost' } } } : { carrying: [0, 1], basis: 'merge' },
    ),
  ])
}

/**
 * A MUX of the lab (MUX 01 / MUX 02 of HD MPEG4 02): no blocks, a pass-through output, and one OUTPUT alternate group whose legs are two plain inputs,
 * A the main (IN 233.32.1.8:50000) and B the backup (IN 233.33.1.2:50000), NonRevertive.
 */
export function muxOutputAlternate(state?: StateSpec | null): ServicePath {
  const lane = 'lane:passthrough'
  const path = singleHop({
    vdcm: { id: 'v-mux1', name: 'MUX 01' },
    inputs: [
      { id: 'mux-a', label: 'IN 233.32.1.8:50000', protocol: 'UDP', role: 'main', active: true },
      { id: 'mux-b', label: 'IN 233.33.1.2:50000', protocol: 'UDP', role: 'backup', active: false },
    ],
    outputs: [{ id: 'mux-out', label: 'OUT 235.10.1.1:50000', protocol: 'UDP', origin: 'passthrough', lane }],
    edges: [['mux-a', 'mux-out', lane], ['mux-b', 'mux-out', lane]],
    lanes: [{ id: lane, kind: 'passthrough', label: 'Pass-through', summary: '1 output', inputs: ['mux-a', 'mux-b'], blocks: [], outputs: ['mux-out'], packagers: [] }],
  })
  return withGroups(path, [
    group(
      { id: 'mux-out:out_alternate', level: 'out_alternate', owner: 'mux-out', lane, policy: { mode: 'NonRevertive', activation: 'Always', delayMainToBackupS: 0, delayBackupToMainS: 10 }, legs: [leg({ entity: 'mux-a', role: 'main' }), leg({ entity: 'mux-b', role: 'backup', parent: 0 })] },
      state,
    ),
  ])
}

/**
 * MUX 02 of HD MPEG4 02 as the server sends it since 2026-11-22: the same output alternate on the inactive (standby) node of the HA pair.
 * The device's own selector uses `selected` (lab: the main, Active, Output_InBackup 0); every leg is `n/a`, nothing carries, and each leg says
 * `nodeStandby`. `selected` -1: the device says nothing (no leg is marked selected).
 */
export function mux02StandbyDevice(selected = 0): ServicePath {
  const standbyLeg = (pos: number) => ({ health: 'n/a' as const, carrying: false, nodeStandby: true, ...(pos === selected && { selected: true }), reasons: ['device is an inactive HA node'] })
  return muxOutputAlternate({ carrying: selected >= 0 ? [selected] : [], activeKnown: selected >= 0, basis: selected >= 0 ? 'rest' : 'inferred', onBackup: false, legs: { 0: standbyLeg(0), 1: standbyLeg(1) } })
}

/** The `sub` of the URL legs of an ABR2TS HTTP source, in the order the server lists them. The last two are backup CDNs. */
const URL_SUBS = ['url:main', 'url:backup', 'url:secondary_main', 'url:secondary_backup'] as const

/**
 * The `input_url` group of an ABR2TS source as the server sends it: one leg per configured URL (the first is the main, the others
 * backups), the name of each the MASKED URL, every leg `active: false` and no group state: the device never says which URL is in use.
 */
export function urlGroup(owner: string, urls = 4, lane: string = LANE): PathGroup {
  const legs = URL_SUBS.slice(0, urls).map((sub, i) =>
    leg({ entity: owner, role: i === 0 ? 'main' : 'backup', index: i, sub, active: false, ...(i > 0 && { parent: 0 }), name: `https://cdn${String(i + 1)}.example.com/live/${sub.slice(4)}/index.m3u8?token=***` }),
  )
  return group({ id: `${owner}:input_url`, level: 'input_url', owner, lane, policy: {}, legs }, null)
}

const ABR_IN: SpecInput = { id: 'in-abr', label: 'IN HTTP cdn1.example.com', protocol: 'HTTP', role: 'main', active: true }

/** An ABR2TS source with `urls` URLs (1 to 4) into a transcoder, and nothing else: no switch the device reports. */
export function inputUrl(urls = 4): ServicePath {
  return deviceWith({ name: 'xCoder 05', inputs: [ABR_IN] }, [urlGroup('in-abr', urls)])
}

/** The same source with a TS backup on top of its URLs (a reported switch): the URL group lists, only the TS group switches. */
export function inputUrlWithTs(urls = 4): ServicePath {
  return deviceWith({ name: 'xCoder 05', inputs: [ABR_IN, IN_K] }, [
    urlGroup('in-abr', urls),
    group({ id: 'in-abr:input_ts', level: 'input_ts', owner: 'in-abr', lane: LANE, policy: { mode: 'Floating', activation: 'Always' }, legs: [leg({ entity: 'in-abr', role: 'main' }), leg({ entity: 'in-k', role: 'backup', parent: 0 })] }),
  ])
}

/**
 * The lab's Jackpot (2026-11-13): the device Source runs two chains (IN TSFILE > Transcode > OUT UDP), the main programme FIESTA into
 * input 233.30.1.3 of xCoder 01 and the TS backup Jackpot into input 233.30.1.4, and xCoder 01 has an input TS group (Floating) over the
 * two. `stored` is what the stored version flags as carrying, which lags a switch: `main` (written before it), or `both` (a version
 * written while both chains ran). The group state is the live one: `state` is a StateSpec as everywhere, the default has the main carry.
 */
export function twoChains(state?: StateSpec | null, stored: 'main' | 'both' = 'main'): ServicePath {
  const path = deviceWith(
    {
      vdcm: XC,
      inputs: [
        { id: 'x-m', label: 'IN UDP 233.30.1.3:50000', protocol: 'UDP', role: 'main', active: true },
        { id: 'x-b', label: 'IN UDP 233.30.1.4:50000', protocol: 'UDP', role: 'backup', active: stored === 'both' },
      ],
      block: 'FIESTA',
    },
    [
      group(
        {
          id: 'x-m:input_ts',
          level: 'input_ts',
          owner: 'x-m',
          lane: LANE,
          policy: { mode: 'Floating', activation: 'Always', delayMainToBackupS: 0, delayBackupToMainS: 10 },
          legs: [leg({ entity: 'x-m', role: 'main' }), leg({ entity: 'x-b', role: 'backup', parent: 0, upstream: 'external', name: 'Jackpot', candidates: [candidate(SRC, 'o-4', 'OUT UDP 233.30.1.4:50000')] })],
        },
        state,
      ),
    ],
  )
  const chain = (n: string, port: string, programme: string, url: string) => ({
    inputs: [{ entity: { entityId: `in-${n}`, vdcmId: SRC.id, vdcmName: SRC.name, kind: 'source', label: `IN TSFILE :${port}`, protocol: 'TSFILE' }, health: 'OK', role: 'main' as const, active: true, rootCause: false, alarmCount: 0 }],
    block: { id: `tc-${n}`, type: 'transcode' as const, label: 'Transcode', health: 'OK', detail: { family: 'transcode', name: programme }, rootCause: false, alarmCount: 0, lane: `lane:proc:tc-${n}` },
    output: { entity: { entityId: `o-${n}`, vdcmId: SRC.id, vdcmName: SRC.name, kind: 'output_ts', label: `OUT UDP ${url}`, protocol: 'UDP' }, health: 'OK', role: 'main' as const, active: true, rootCause: false, alarmCount: 0 },
    lane: { id: `lane:proc:tc-${n}`, kind: 'processed' as const, label: `Transcode · ${programme}`, summary: '1 output', inputs: [`in-${n}`], blocks: [`tc-${n}`], outputs: [`o-${n}`], packagers: [] },
  })
  const fiesta = chain('3', '25031', 'FIESTA', '233.30.1.3:50000')
  const jeo = chain('4', '25003', 'Jackpot', '233.30.1.4:50000')
  path.stages.unshift({
    index: 1,
    redundancy: 'none',
    hops: [
      {
        vdcm: { ...SRC, reachable: true },
        leg: 'main',
        active: true,
        health: 'OK',
        inputs: [...jeo.inputs, ...fiesta.inputs],
        blocks: [jeo.block, fiesta.block],
        outputs: [jeo.output, fiesta.output],
        lanes: [jeo.lane, fiesta.lane],
      },
    ],
  })
  path.stages[1] = { ...(path.stages[1] as ServicePath['stages'][number]), index: 2 }
  const d = (n: string): ServicePath['edges'] => [
    { id: `d:in-${n}>tc-${n}`, fromEntity: `in-${n}`, toEntity: `tc-${n}`, protocol: '', label: '', active: true, health: 'OK', ambiguous: false, lane: `lane:proc:tc-${n}` },
    { id: `d:tc-${n}>o-${n}`, fromEntity: `tc-${n}`, toEntity: `o-${n}`, protocol: '', label: '', active: true, health: 'OK', ambiguous: false, lane: `lane:proc:tc-${n}` },
  ]
  path.edges.unshift(
    ...d('4'),
    ...d('3'),
    { id: 'x:o-3>x-m', fromEntity: 'o-3', toEntity: 'x-m', protocol: 'UDP', label: ':50000', linkId: 'l-m', active: true, health: 'OK', ambiguous: false },
    { id: 'x:o-4>x-b', fromEntity: 'o-4', toEntity: 'x-b', protocol: 'UDP', label: ':50000', linkId: 'l-b', active: stored === 'both', health: 'OK', ambiguous: false },
  )
  return path
}
