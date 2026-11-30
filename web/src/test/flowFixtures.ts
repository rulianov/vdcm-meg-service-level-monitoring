import type { PathBlock, PathBlockType, PathEdge, PathLane, PathNode, PathOriginKind, PathRole, ServicePath, SharedPath } from '@/api/path'
import type { NetEndpoint } from '@/domain/netEndpoint'
import type { SharedContext } from '@/features/path/model'
import { goldenShared } from './pathFixtures'

/*
 * Paths for the flow view of the Path tab (features/path/flow*). The MEG Gridcast case is the stored whole-input path
 * of the lab (internal/path/testdata/shared_halcyon.golden.json); the others are small, hand-made hops of the same
 * shape the Go builder produces (derived blocks `blk:<type>:<member>`, in-device edges `d:<from>><to>`).
 */

/** The lab case: "Halcyon Channel" read by a decoder (DEC PC) and a loop-through gateway (GW PC) on one HTTP input. */
export function megGridcast(): SharedPath {
  return goldenShared('dec', 'gw')
}

/** The two services of the lab case, as the shared-path banner passes them to the diagram. */
export function megContext(): SharedContext {
  return {
    services: new Map([
      ['dec', { id: 'dec', name: 'Halcyon Channel', functions: 'DEC PC' }],
      ['gw', { id: 'gw', name: 'Halcyon Channel', functions: 'GW PC' }],
    ]),
  }
}

/** The lab case with its first decoder failing: video missing at the decoder's input (own alarms, root cause). */
export function megDecoderFailure(): SharedPath {
  const path = megGridcast()
  const hop = path.stages[0]?.hops[0]
  const decode = hop?.blocks.find((b) => b.id === 'd-proc0')
  if (!hop || !decode) throw new Error('not the MEG fixture')
  decode.health = 'ALARM'
  decode.rootCause = true
  decode.alarmCount = 2
  hop.health = 'ALARM'
  const svc = path.services.find((s) => s.id === 'dec')
  if (svc) svc.health = 'ALARM'
  return path
}

export interface SpecInput {
  id: string
  label: string
  protocol: string
  role?: PathRole
  active?: boolean
  health?: string
  alarmCount?: number
  rootCause?: boolean
  /** The real network port or destination of an SRT or RIST input (test/endpointFixtures). */
  endpoint?: NetEndpoint
}

export interface SpecBlock {
  id: string
  type: PathBlockType
  label: string
  lane?: string
  health?: string
  detail?: Record<string, unknown>
  alarmCount?: number
  rootCause?: boolean
}

export interface SpecOutput {
  id: string
  label: string
  protocol: string
  health?: string
  origin?: PathOriginKind
  /** The lane the output is listed in (default: the first lane). */
  lane?: string
  /** The inputs whose services the output carries, when there are several: a multiplex. */
  feeders?: string[]
  converted?: boolean
  bitrate?: number
  /** The real network port or destination of an SRT or RIST output (test/endpointFixtures). */
  endpoint?: NetEndpoint
}

export interface HopSpec {
  vdcm?: { id: string; name: string }
  inputs: SpecInput[]
  blocks?: SpecBlock[]
  outputs: SpecOutput[]
  /** [from, to] or [from, to, lane]: the stored edges of a hop with lanes name their lane. */
  edges: ([string, string] | [string, string, string])[]
  lanes?: PathLane[]
}

/** One device with the given inputs, blocks, outputs and in-device edges. */
export function singleHop(spec: HopSpec, serviceId = 's1'): ServicePath {
  const vdcm = spec.vdcm ?? { id: 'v-1', name: 'MEG Test' }
  const entity = (id: string, kind: string, label: string, protocol: string, endpoint?: NetEndpoint) => ({ entityId: id, vdcmId: vdcm.id, vdcmName: vdcm.name, kind, label, protocol, ...(endpoint && { endpoint }) })
  const inputs: PathNode[] = spec.inputs.map((i) => ({
    entity: entity(i.id, 'source', i.label, i.protocol, i.endpoint),
    health: i.health ?? 'OK',
    role: i.role ?? 'main',
    active: i.active ?? true,
    rootCause: i.rootCause ?? false,
    alarmCount: i.alarmCount ?? 0,
  }))
  const blocks: PathBlock[] = (spec.blocks ?? []).map((b) => ({
    id: b.id,
    type: b.type,
    label: b.label,
    health: b.health ?? 'OK',
    detail: b.detail ?? {},
    rootCause: b.rootCause ?? false,
    alarmCount: b.alarmCount ?? 0,
    ...(b.lane && { lane: b.lane }),
  }))
  const outputs: PathNode[] = spec.outputs.map((o) => ({
    entity: entity(o.id, 'output_ts', o.label, o.protocol, o.endpoint),
    health: o.health ?? 'OK',
    role: 'main',
    active: true,
    rootCause: false,
    alarmCount: 0,
    ...(o.bitrate !== undefined && { bitrate: o.bitrate }),
    ...(o.origin && {
      origin: {
        kind: o.origin,
        lane: o.lane ?? spec.lanes?.[0]?.id ?? 'lane:passthrough',
        ...(o.converted && { converted: true }),
        ...(o.feeders && { feeders: o.feeders }),
      },
    }),
  }))
  const active = new Map<string, boolean>([...inputs.map((n): [string, boolean] => [n.entity.entityId, n.active]), ...blocks.map((b): [string, boolean] => [b.id, true]), ...outputs.map((n): [string, boolean] => [n.entity.entityId, true])])
  const edges: PathEdge[] = spec.edges.map(([from, to, lane]) => ({
    id: `d:${from}>${to}`,
    fromEntity: from,
    toEntity: to,
    protocol: '',
    label: '',
    active: (active.get(from) ?? true) && (active.get(to) ?? true),
    health: 'OK',
    ambiguous: false,
    ...(lane && { lane }),
  }))
  const worst = ['ALARM', 'WARNING', 'UNKNOWN', 'OK'].find((h) => [...inputs, ...outputs].some((n) => n.health === h) || blocks.some((b) => b.health === h)) ?? 'OK'
  return {
    serviceId,
    version: 3,
    computedAt: '2026-11-09T10:00:00.000Z',
    stages: [
      {
        index: 1,
        redundancy: 'none',
        hops: [{ vdcm: { ...vdcm, reachable: true }, leg: 'main', active: true, health: worst, inputs, blocks, outputs, ...(spec.lanes && { lanes: spec.lanes }) }],
      },
    ],
    edges,
    unresolved: [],
  }
}

/** One service on one device with its main SRT input carrying and the backup SRT input in standby, into a transcoder. */
export function mainBackupInput(): ServicePath {
  return singleHop({
    vdcm: { id: 'v-2', name: 'MEG Contribution 2' },
    inputs: [
      { id: 'in-m', label: 'IN SRT :9000', protocol: 'SRT', role: 'main', active: true },
      { id: 'in-k', label: 'IN SRT :9001', protocol: 'SRT', role: 'backup', active: false },
    ],
    blocks: [{ id: 'tc', type: 'transcode', label: 'Transcode', detail: { family: 'transcode', name: 'Evening News' } }],
    outputs: [{ id: 'o-1', label: 'OUT 239.10.1.5:5000', protocol: 'UDP', origin: 'processed', bitrate: 8_000_000 }],
    edges: [
      ['in-m', 'tc'],
      ['in-k', 'tc'],
      ['tc', 'o-1'],
    ],
    lanes: [
      { id: 'lane:proc:tc', kind: 'processed', label: 'Transcode · Evening News', summary: '1 output', inputs: ['in-m', 'in-k'], blocks: ['tc'], outputs: ['o-1'], packagers: [] },
    ],
  })
}

/**
 * A real multiplex, in the stored pattern that means one: an output TS with three services, each routed from a different
 * input. The path stores one pass-through lane with the three inputs and the one output, and the output's origin names the
 * three inputs that feed it (`origin.feeders`). Without `feeders`, three inputs into one output are only alternate legs.
 */
export function threeInputsToMux(): ServicePath {
  return singleHop({
    vdcm: { id: 'v-3', name: 'MEG Playout 1' },
    inputs: [
      { id: 'in-a', label: 'IN SRT :9101', protocol: 'SRT' },
      { id: 'in-b', label: 'IN UDP 239.1.1.2:5000', protocol: 'UDP', health: 'WARNING', alarmCount: 1 },
      { id: 'in-c', label: 'IN ASI ASI_P1', protocol: 'ASI' },
    ],
    blocks: [{ id: 'blk:passthrough:mx', type: 'passthrough', label: 'Passthrough', health: 'WARNING', lane: 'lane:passthrough' }],
    outputs: [{ id: 'o-mx', label: 'OUT 239.9.9.9:6000', protocol: 'UDP', origin: 'passthrough', feeders: ['in-a', 'in-b', 'in-c'] }],
    edges: [
      ['in-a', 'blk:passthrough:mx', 'lane:passthrough'],
      ['in-b', 'blk:passthrough:mx', 'lane:passthrough'],
      ['in-c', 'blk:passthrough:mx', 'lane:passthrough'],
      ['blk:passthrough:mx', 'o-mx', 'lane:passthrough'],
    ],
    lanes: [
      { id: 'lane:passthrough', kind: 'passthrough', label: 'Pass-through', summary: '1 output', inputs: ['in-a', 'in-b', 'in-c'], blocks: ['blk:passthrough:mx'], outputs: ['o-mx'], packagers: [] },
    ],
  })
}

/**
 * Three inputs into one output that carry no `feeders`: the output is fed from one input and the others are alternate legs
 * of it (a failover), which is not a multiplex. Stored shape of an output with alternates.
 */
export function threeAlternateInputs(): ServicePath {
  const path = threeInputsToMux()
  const out = path.stages[0]?.hops[0]?.outputs[0]
  if (!out?.origin) throw new Error('fixture')
  delete out.origin.feeders
  out.origin.alternates = 2
  return path
}

const SRC_DEV = { id: 'v-src', name: 'Source' }
const SRC_INPUTS: SpecInput[] = [
  { id: 'f-25013', label: 'IN TSFILE :25013', protocol: 'TSFILE' },
  { id: 'f-25016', label: 'IN TSFILE :25016', protocol: 'TSFILE', health: 'WARNING', alarmCount: 1 },
]

/**
 * The lab device "Source" of service "HD MPEG4 02" as it was stored before the engine paired pass-through outputs (version
 * 1348): a vDCM Source application that plays two TS files to two UDP outputs. ONE pass-through lane holds both inputs and
 * both outputs, with the shared Passthrough and Protocol conversion blocks, and every input is wired to the block and the
 * block to every output. The path does not say which file feeds which output.
 */
export function sourceTwoFilesStored(): ServicePath {
  const lane = 'lane:passthrough'
  return singleHop({
    vdcm: SRC_DEV,
    inputs: SRC_INPUTS,
    blocks: [
      { id: 'blk:passthrough:src', type: 'passthrough', label: 'Passthrough', health: 'WARNING', lane },
      { id: 'blk:protocol_conversion:src', type: 'protocol_conversion', label: 'Protocol conversion TSFILE → UDP', health: 'WARNING', detail: { from: ['TSFILE'], to: ['UDP'] }, lane },
    ],
    outputs: [
      { id: 'o-233-33', label: 'OUT 233.33.1.2:50000', protocol: 'UDP', origin: 'passthrough', converted: true },
      { id: 'o-233-32', label: 'OUT 233.32.1.8:50000', protocol: 'UDP', origin: 'passthrough', converted: true },
    ],
    edges: [
      ['f-25013', 'blk:passthrough:src', lane],
      ['f-25016', 'blk:passthrough:src', lane],
      ['blk:passthrough:src', 'blk:protocol_conversion:src', lane],
      ['blk:protocol_conversion:src', 'o-233-33', lane],
      ['blk:protocol_conversion:src', 'o-233-32', lane],
    ],
    lanes: [
      { id: lane, kind: 'passthrough', label: 'Pass-through', summary: '2 outputs · protocol conversion', inputs: ['f-25013', 'f-25016'], blocks: ['blk:passthrough:src', 'blk:protocol_conversion:src'], outputs: ['o-233-33', 'o-233-32'], packagers: [] },
    ],
  })
}

/**
 * The same device as the path engine now stores it: the inventory says which input service is routed to which output
 * service, so there is one pass-through lane per file, each with its own blocks, and no wire joins the two chains.
 */
export function sourceTwoFilesPaired(): ServicePath {
  const a = 'lane:passthrough:f-25013'
  const b = 'lane:passthrough:f-25016'
  return singleHop({
    vdcm: SRC_DEV,
    inputs: SRC_INPUTS,
    blocks: [
      { id: 'blk:passthrough:src:f-25013', type: 'passthrough', label: 'Passthrough', lane: a },
      { id: 'blk:protocol_conversion:src:f-25013', type: 'protocol_conversion', label: 'Protocol conversion TSFILE → UDP', detail: { from: ['TSFILE'], to: ['UDP'] }, lane: a },
      { id: 'blk:passthrough:src:f-25016', type: 'passthrough', label: 'Passthrough', health: 'WARNING', lane: b },
      { id: 'blk:protocol_conversion:src:f-25016', type: 'protocol_conversion', label: 'Protocol conversion TSFILE → UDP', health: 'WARNING', detail: { from: ['TSFILE'], to: ['UDP'] }, lane: b },
    ],
    outputs: [
      { id: 'o-233-32', label: 'OUT 233.32.1.8:50000', protocol: 'UDP', origin: 'passthrough', lane: a, converted: true },
      { id: 'o-233-33', label: 'OUT 233.33.1.2:50000', protocol: 'UDP', origin: 'passthrough', lane: b, converted: true },
    ],
    edges: [
      ['f-25013', 'blk:passthrough:src:f-25013', a],
      ['f-25016', 'blk:passthrough:src:f-25016', b],
      ['blk:passthrough:src:f-25013', 'blk:protocol_conversion:src:f-25013', a],
      ['blk:passthrough:src:f-25016', 'blk:protocol_conversion:src:f-25016', b],
      ['blk:protocol_conversion:src:f-25013', 'o-233-32', a],
      ['blk:protocol_conversion:src:f-25016', 'o-233-33', b],
    ],
    lanes: [
      { id: a, kind: 'passthrough', label: 'Pass-through', summary: '1 output · protocol conversion', inputs: ['f-25013'], blocks: ['blk:passthrough:src:f-25013', 'blk:protocol_conversion:src:f-25013'], outputs: ['o-233-32'], packagers: [] },
      { id: b, kind: 'passthrough', label: 'Pass-through', summary: '1 output · protocol conversion', inputs: ['f-25016'], blocks: ['blk:passthrough:src:f-25016', 'blk:protocol_conversion:src:f-25016'], outputs: ['o-233-33'], packagers: [] },
    ],
  })
}

export interface LinkSpec {
  from: string
  to: string
  protocol?: string
  label?: string
  bitrate?: number
  health?: string
  active?: boolean
  ambiguous?: boolean
  /** Whole-input path: the services that own the link. */
  services?: string[]
}

export interface DevicePart {
  spec: HopSpec
  stage: number
  leg?: 'main' | 'backup' | 'pool'
  active?: boolean
}

/**
 * Several devices in stages, each from a `HopSpec`, and the links between their blocks: the shape of a path across
 * devices (stored edges with a `linkId` between an output of one hop and an input of the next).
 */
export function chainOf(parts: DevicePart[], links: LinkSpec[], serviceId = 's1'): ServicePath {
  const hops = parts.map((p) => {
    const one = singleHop(p.spec, serviceId)
    const hop = one.stages[0]?.hops[0]
    if (!hop) throw new Error('no hop')
    return { part: p, hop: { ...hop, leg: p.leg ?? 'main', active: p.active ?? true }, edges: one.edges }
  })
  const stages = [...new Set(parts.map((p) => p.stage))].sort((a, b) => a - b).map((index) => {
    const inStage = hops.filter((h) => h.part.stage === index).map((h) => h.hop)
    return { index, redundancy: inStage.length > 1 ? ('pair' as const) : ('none' as const), hops: inStage }
  })
  const edges: PathEdge[] = [
    ...hops.flatMap((h) => h.edges),
    ...links.map((l, i) => ({
      id: `x:${l.from}>${l.to}`,
      fromEntity: l.from,
      toEntity: l.to,
      protocol: l.protocol ?? 'UDP',
      label: l.label ?? '',
      active: l.active ?? true,
      health: l.health ?? 'OK',
      ambiguous: l.ambiguous ?? false,
      linkId: `link-${String(i)}`,
      ...(l.bitrate !== undefined && { bitrate: l.bitrate }),
      ...(l.services && { services: l.services }),
    })),
  ]
  return { serviceId, version: 5, computedAt: '2026-11-09T10:00:00.000Z', stages, edges, unresolved: [] }
}

const dev = (id: string, name: string) => ({ id, name })

/**
 * A contribution path across four stages: a Source with two SRT outputs, MUX 01 (main) and MUX 02 (backup, standby) each
 * receiving one of them, a Gateway whose main input is fed by MUX 01 and whose backup input by MUX 02, and a Decoder.
 * Five links; the two to the standby legs are standby.
 */
export function sourceMuxGatewayDecoder(): ServicePath {
  return chainOf(
    [
      {
        stage: 1,
        spec: {
          vdcm: dev('v-src', 'Source'),
          inputs: [{ id: 'src-in', label: 'IN SDI SDI1', protocol: 'SDI' }],
          blocks: [{ id: 'blk:passthrough:src', type: 'passthrough', label: 'Passthrough' }],
          outputs: [
            { id: 'src-o1', label: 'OUT SRT listener :9001', protocol: 'SRT', origin: 'passthrough' },
            { id: 'src-o2', label: 'OUT SRT listener :9002', protocol: 'SRT', origin: 'passthrough' },
          ],
          edges: [['src-in', 'blk:passthrough:src'], ['blk:passthrough:src', 'src-o1'], ['blk:passthrough:src', 'src-o2']],
        },
      },
      {
        stage: 2,
        spec: {
          vdcm: dev('v-m1', 'MUX 01'),
          inputs: [{ id: 'm1-in', label: 'IN SRT :9001', protocol: 'SRT' }],
          blocks: [{ id: 'blk:passthrough:m1', type: 'passthrough', label: 'Passthrough' }],
          outputs: [{ id: 'm1-out', label: 'OUT 239.2.1.1:6000', protocol: 'UDP', origin: 'passthrough', bitrate: 10_000_000 }],
          edges: [['m1-in', 'blk:passthrough:m1'], ['blk:passthrough:m1', 'm1-out']],
        },
      },
      {
        stage: 2,
        leg: 'backup',
        active: false,
        spec: {
          vdcm: dev('v-m2', 'MUX 02'),
          inputs: [{ id: 'm2-in', label: 'IN SRT :9002', protocol: 'SRT', active: false }],
          blocks: [{ id: 'blk:passthrough:m2', type: 'passthrough', label: 'Passthrough' }],
          outputs: [{ id: 'm2-out', label: 'OUT 239.2.2.1:6000', protocol: 'UDP', origin: 'passthrough', bitrate: 10_000_000 }],
          edges: [['m2-in', 'blk:passthrough:m2'], ['blk:passthrough:m2', 'm2-out']],
        },
      },
      {
        stage: 3,
        spec: {
          vdcm: dev('v-gw', 'Gateway'),
          inputs: [
            { id: 'gw-a', label: 'IN 239.2.1.1:6000', protocol: 'UDP', role: 'main', active: true },
            { id: 'gw-b', label: 'IN 239.2.2.1:6000', protocol: 'UDP', role: 'backup', active: false },
          ],
          blocks: [{ id: 'blk:passthrough:gw', type: 'passthrough', label: 'Passthrough' }],
          outputs: [{ id: 'gw-out', label: 'OUT SRT listener :7000', protocol: 'SRT', origin: 'passthrough', bitrate: 8_000_000 }],
          edges: [['gw-a', 'blk:passthrough:gw'], ['gw-b', 'blk:passthrough:gw'], ['blk:passthrough:gw', 'gw-out']],
        },
      },
      {
        stage: 4,
        spec: {
          vdcm: dev('v-dec', 'Decoder'),
          inputs: [{ id: 'dec-in', label: 'IN SRT :7000', protocol: 'SRT' }],
          blocks: [{ id: 'dec', type: 'decode', label: 'Decode', detail: { family: 'decode', name: 'Evening News' } }],
          outputs: [{ id: 'dec-out', label: 'OUT SDI SDI1', protocol: 'SDI', origin: 'decoded' }],
          edges: [['dec-in', 'dec'], ['dec', 'dec-out']],
        },
      },
    ],
    [
      { from: 'src-o1', to: 'm1-in', protocol: 'SRT', label: '10.1.1.5:9001' },
      { from: 'src-o2', to: 'm2-in', protocol: 'SRT', label: '10.1.1.5:9002', active: false },
      { from: 'm1-out', to: 'gw-a', protocol: 'UDP', label: '239.2.1.1:6000', bitrate: 10_000_000 },
      { from: 'm2-out', to: 'gw-b', protocol: 'UDP', label: '239.2.2.1:6000', bitrate: 10_000_000, active: false },
      { from: 'gw-out', to: 'dec-in', protocol: 'SRT', label: '10.1.4.2:7000', bitrate: 8_000_000, health: 'WARNING' },
    ],
  )
}

/**
 * The lab case (MEG Gridcast, a merged service of DEC PC and GW PC on one input) with a device after it: a Playout
 * receives the gateway's output over a UDP link that only GW PC owns. The decoder's outputs have no link, so no wire.
 */
export function megWithPlayout(): SharedPath {
  const path = megGridcast()
  const playout = singleHop({
    vdcm: dev('v-play', 'Playout 1'),
    inputs: [{ id: 'play-in', label: 'IN 224.223.222.2:2000', protocol: 'UDP' }],
    blocks: [],
    outputs: [{ id: 'play-out', label: 'OUT SDI SDI1', protocol: 'SDI' }],
    edges: [['play-in', 'play-out']],
  })
  const hop = playout.stages[0]?.hops[0]
  if (!hop) throw new Error('no hop')
  const edge = (e: PathEdge) => ({ ...e, services: ['gw'] })
  return {
    ...path,
    stages: [...path.stages, { index: 2, redundancy: 'none', hops: [{ ...hop, services: ['gw'] }] }],
    edges: [
      ...path.edges,
      ...playout.edges.map(edge),
      { id: 'x:lt>play-in', fromEntity: 'lt', toEntity: 'play-in', protocol: 'UDP', label: '224.223.222.2:2000', active: true, health: 'OK', ambiguous: false, linkId: 'link-gw', services: ['gw'], bitrate: 6_000_000 },
    ],
  }
}
