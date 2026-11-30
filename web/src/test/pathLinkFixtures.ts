import type { PathEdge, PathHop, PathNode, PathStage, ServicePath } from '@/api/path'

/*
 * Paths for the link-routing tests and for looking at the diagram by eye. They are separate from
 * pathFixtures.ts (the Go builder's goldens) on purpose: these are the shapes that crowd the gaps between cards.
 */

/**
 * Service "HD MPEG4 02" of the lab, as the path builder stored it (version 611, read from service_path):
 * a Source with two outputs feeding MUX 01 (MAIN) and MUX 02 (BACKUP), each with input A (233.32.1.8:50000,
 * active) and input B (233.33.1.2:50000, backup). Four links, two of them standby, 15 edges. Its lines
 * used to share one vertical channel and their labels overlapped.
 */
const HD_MPEG4_02 = "{\"edges\":[{\"active\":false,\"ambiguous\":false,\"fromEntity\":\"23f29166-9e0b-4463-b313-0353b682dc30\",\"health\":\"WARNING\",\"id\":\"d:23f29166-9e0b-4463-b313-0353b682dc30>blk:passthrough:23f29166-9e0b-4463-b313-0353b682dc30\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"UDP\",\"toEntity\":\"blk:passthrough:23f29166-9e0b-4463-b313-0353b682dc30\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"79742d2e-1552-468a-a45a-cf01c3a7470a\",\"health\":\"OK\",\"id\":\"d:79742d2e-1552-468a-a45a-cf01c3a7470a>blk:passthrough:23f29166-9e0b-4463-b313-0353b682dc30\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"UDP\",\"toEntity\":\"blk:passthrough:23f29166-9e0b-4463-b313-0353b682dc30\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"86cd0e2f-2a57-4c71-9be3-50ab65f9d7c1\",\"health\":\"OK\",\"id\":\"d:86cd0e2f-2a57-4c71-9be3-50ab65f9d7c1>blk:passthrough:159756a1-5040-4137-8073-67d2f8be20c0\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"UDP\",\"toEntity\":\"blk:passthrough:159756a1-5040-4137-8073-67d2f8be20c0\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"91f4f1c6-0964-451e-b41e-488c1df6f28a\",\"health\":\"WARNING\",\"id\":\"d:91f4f1c6-0964-451e-b41e-488c1df6f28a>blk:passthrough:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"TSFILE\",\"toEntity\":\"blk:passthrough:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"9cddd5fe-871b-45fa-828b-8901b938baf3\",\"health\":\"WARNING\",\"id\":\"d:9cddd5fe-871b-45fa-828b-8901b938baf3>blk:passthrough:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"TSFILE\",\"toEntity\":\"blk:passthrough:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"blk:passthrough:159756a1-5040-4137-8073-67d2f8be20c0\",\"health\":\"OK\",\"id\":\"d:blk:passthrough:159756a1-5040-4137-8073-67d2f8be20c0>159756a1-5040-4137-8073-67d2f8be20c0\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"UDP\",\"toEntity\":\"159756a1-5040-4137-8073-67d2f8be20c0\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"blk:passthrough:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\",\"health\":\"WARNING\",\"id\":\"d:blk:passthrough:1d5f60cc-1b4d-4473-b44c-57bf9ea97153>blk:protocol_conversion:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"\",\"toEntity\":\"blk:protocol_conversion:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"blk:passthrough:23f29166-9e0b-4463-b313-0353b682dc30\",\"health\":\"OK\",\"id\":\"d:blk:passthrough:23f29166-9e0b-4463-b313-0353b682dc30>b19586e4-819e-4f9b-8751-6b42edb5a260\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"UDP\",\"toEntity\":\"b19586e4-819e-4f9b-8751-6b42edb5a260\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"blk:protocol_conversion:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\",\"health\":\"WARNING\",\"id\":\"d:blk:protocol_conversion:1d5f60cc-1b4d-4473-b44c-57bf9ea97153>61e4d35e-f808-42c9-be1a-dde31573210a\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"UDP\",\"toEntity\":\"61e4d35e-f808-42c9-be1a-dde31573210a\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"blk:protocol_conversion:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\",\"health\":\"WARNING\",\"id\":\"d:blk:protocol_conversion:1d5f60cc-1b4d-4473-b44c-57bf9ea97153>f85da055-9ddd-488c-a7ca-3e9b0066f8e5\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"UDP\",\"toEntity\":\"f85da055-9ddd-488c-a7ca-3e9b0066f8e5\"},{\"active\":false,\"ambiguous\":false,\"fromEntity\":\"d58f8603-05ea-4ea6-92e5-e34b7ae4b723\",\"health\":\"WARNING\",\"id\":\"d:d58f8603-05ea-4ea6-92e5-e34b7ae4b723>blk:passthrough:159756a1-5040-4137-8073-67d2f8be20c0\",\"label\":\"\",\"lane\":\"lane:passthrough\",\"origin\":\"passthrough\",\"protocol\":\"UDP\",\"toEntity\":\"blk:passthrough:159756a1-5040-4137-8073-67d2f8be20c0\"},{\"active\":false,\"ambiguous\":false,\"fromEntity\":\"61e4d35e-f808-42c9-be1a-dde31573210a\",\"health\":\"WARNING\",\"id\":\"x:61e4d35e-f808-42c9-be1a-dde31573210a>23f29166-9e0b-4463-b313-0353b682dc30\",\"label\":\"233.33.1.2:50000\",\"linkId\":\"c9c9cb82-83b9-4a26-9084-03872f5dd2ab\",\"protocol\":\"UDP\",\"toEntity\":\"23f29166-9e0b-4463-b313-0353b682dc30\"},{\"active\":false,\"ambiguous\":false,\"fromEntity\":\"61e4d35e-f808-42c9-be1a-dde31573210a\",\"health\":\"WARNING\",\"id\":\"x:61e4d35e-f808-42c9-be1a-dde31573210a>d58f8603-05ea-4ea6-92e5-e34b7ae4b723\",\"label\":\"233.33.1.2:50000\",\"linkId\":\"9a72658c-7e6a-45bb-bc3a-81ef781eed37\",\"protocol\":\"UDP\",\"toEntity\":\"d58f8603-05ea-4ea6-92e5-e34b7ae4b723\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"f85da055-9ddd-488c-a7ca-3e9b0066f8e5\",\"health\":\"OK\",\"id\":\"x:f85da055-9ddd-488c-a7ca-3e9b0066f8e5>79742d2e-1552-468a-a45a-cf01c3a7470a\",\"label\":\"233.32.1.8:50000\",\"linkId\":\"b8ef4a11-bd06-4e67-b373-62bf4ea4d27e\",\"protocol\":\"UDP\",\"toEntity\":\"79742d2e-1552-468a-a45a-cf01c3a7470a\"},{\"active\":true,\"ambiguous\":false,\"fromEntity\":\"f85da055-9ddd-488c-a7ca-3e9b0066f8e5\",\"health\":\"OK\",\"id\":\"x:f85da055-9ddd-488c-a7ca-3e9b0066f8e5>86cd0e2f-2a57-4c71-9be3-50ab65f9d7c1\",\"label\":\"233.32.1.8:50000\",\"linkId\":\"d04c25c8-a305-49f5-b74e-b2d06a9f9522\",\"protocol\":\"UDP\",\"toEntity\":\"86cd0e2f-2a57-4c71-9be3-50ab65f9d7c1\"}],\"stages\":[{\"hops\":[{\"active\":true,\"blocks\":[{\"alarmCount\":0,\"detail\":{},\"health\":\"WARNING\",\"id\":\"blk:passthrough:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\",\"label\":\"Passthrough\",\"lane\":\"lane:passthrough\",\"rootCause\":false,\"type\":\"passthrough\"},{\"alarmCount\":0,\"detail\":{\"from\":[\"TSFILE\"],\"to\":[\"UDP\"]},\"health\":\"WARNING\",\"id\":\"blk:protocol_conversion:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\",\"label\":\"Protocol conversion TSFILE \\u2192 UDP\",\"lane\":\"lane:passthrough\",\"rootCause\":false,\"type\":\"protocol_conversion\"}],\"health\":\"WARNING\",\"inputs\":[{\"active\":true,\"alarmCount\":0,\"entity\":{\"entityId\":\"91f4f1c6-0964-451e-b41e-488c1df6f28a\",\"kind\":\"source\",\"label\":\"IN TSFILE :25013\",\"protocol\":\"TSFILE\",\"vdcmId\":\"52380700-96c5-42b7-8884-2c189084316d\",\"vdcmName\":\"Source\"},\"health\":\"OK\",\"role\":\"main\",\"rootCause\":false},{\"active\":true,\"alarmCount\":1,\"entity\":{\"entityId\":\"9cddd5fe-871b-45fa-828b-8901b938baf3\",\"kind\":\"source\",\"label\":\"IN TSFILE :25016\",\"protocol\":\"TSFILE\",\"vdcmId\":\"52380700-96c5-42b7-8884-2c189084316d\",\"vdcmName\":\"Source\"},\"health\":\"WARNING\",\"role\":\"main\",\"rootCause\":false}],\"lanes\":[{\"blocks\":[\"blk:passthrough:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\",\"blk:protocol_conversion:1d5f60cc-1b4d-4473-b44c-57bf9ea97153\"],\"id\":\"lane:passthrough\",\"inputs\":[\"91f4f1c6-0964-451e-b41e-488c1df6f28a\",\"9cddd5fe-871b-45fa-828b-8901b938baf3\"],\"kind\":\"passthrough\",\"label\":\"Pass-through\",\"outputs\":[\"61e4d35e-f808-42c9-be1a-dde31573210a\",\"f85da055-9ddd-488c-a7ca-3e9b0066f8e5\"],\"packagers\":[],\"summary\":\"2 outputs \\u00b7 protocol conversion\"}],\"leg\":\"main\",\"outputs\":[{\"active\":true,\"alarmCount\":0,\"entity\":{\"entityId\":\"61e4d35e-f808-42c9-be1a-dde31573210a\",\"kind\":\"output_ts\",\"label\":\"OUT 233.33.1.2:50000\",\"protocol\":\"UDP\",\"vdcmId\":\"52380700-96c5-42b7-8884-2c189084316d\",\"vdcmName\":\"Source\"},\"health\":\"OK\",\"origin\":{\"converted\":true,\"kind\":\"passthrough\",\"lane\":\"lane:passthrough\"},\"role\":\"main\",\"rootCause\":false},{\"active\":true,\"alarmCount\":0,\"entity\":{\"entityId\":\"f85da055-9ddd-488c-a7ca-3e9b0066f8e5\",\"kind\":\"output_ts\",\"label\":\"OUT 233.32.1.8:50000\",\"protocol\":\"UDP\",\"vdcmId\":\"52380700-96c5-42b7-8884-2c189084316d\",\"vdcmName\":\"Source\"},\"health\":\"OK\",\"origin\":{\"converted\":true,\"kind\":\"passthrough\",\"lane\":\"lane:passthrough\"},\"role\":\"main\",\"rootCause\":false}],\"vdcm\":{\"id\":\"52380700-96c5-42b7-8884-2c189084316d\",\"name\":\"Source\",\"reachable\":true}}],\"index\":1,\"redundancy\":\"none\"},{\"hops\":[{\"active\":true,\"blocks\":[{\"alarmCount\":0,\"detail\":{},\"health\":\"OK\",\"id\":\"blk:passthrough:23f29166-9e0b-4463-b313-0353b682dc30\",\"label\":\"Passthrough\",\"lane\":\"lane:passthrough\",\"rootCause\":false,\"type\":\"passthrough\"}],\"health\":\"WARNING\",\"inputs\":[{\"active\":true,\"alarmCount\":0,\"entity\":{\"entityId\":\"79742d2e-1552-468a-a45a-cf01c3a7470a\",\"kind\":\"source\",\"label\":\"IN 233.32.1.8:50000\",\"protocol\":\"UDP\",\"vdcmId\":\"b2ed8b30-667d-4e03-8fda-5efe9518896f\",\"vdcmName\":\"MUX 01\"},\"health\":\"OK\",\"role\":\"main\",\"rootCause\":false},{\"active\":false,\"alarmCount\":1,\"entity\":{\"entityId\":\"23f29166-9e0b-4463-b313-0353b682dc30\",\"kind\":\"source\",\"label\":\"IN 233.33.1.2:50000\",\"protocol\":\"UDP\",\"vdcmId\":\"b2ed8b30-667d-4e03-8fda-5efe9518896f\",\"vdcmName\":\"MUX 01\"},\"health\":\"WARNING\",\"role\":\"backup\",\"rootCause\":false}],\"lanes\":[{\"blocks\":[\"blk:passthrough:23f29166-9e0b-4463-b313-0353b682dc30\"],\"id\":\"lane:passthrough\",\"inputs\":[\"79742d2e-1552-468a-a45a-cf01c3a7470a\",\"23f29166-9e0b-4463-b313-0353b682dc30\"],\"kind\":\"passthrough\",\"label\":\"Pass-through\",\"outputs\":[\"b19586e4-819e-4f9b-8751-6b42edb5a260\"],\"packagers\":[],\"summary\":\"1 output\"}],\"leg\":\"main\",\"outputs\":[{\"active\":true,\"alarmCount\":0,\"entity\":{\"entityId\":\"b19586e4-819e-4f9b-8751-6b42edb5a260\",\"kind\":\"output_ts\",\"label\":\"OUT 235.10.1.1:50000\",\"protocol\":\"UDP\",\"vdcmId\":\"b2ed8b30-667d-4e03-8fda-5efe9518896f\",\"vdcmName\":\"MUX 01\"},\"health\":\"OK\",\"origin\":{\"alternates\":1,\"kind\":\"passthrough\",\"lane\":\"lane:passthrough\"},\"role\":\"main\",\"rootCause\":false}],\"vdcm\":{\"id\":\"b2ed8b30-667d-4e03-8fda-5efe9518896f\",\"name\":\"MUX 01\",\"reachable\":true}},{\"active\":true,\"blocks\":[{\"alarmCount\":0,\"detail\":{},\"health\":\"OK\",\"id\":\"blk:passthrough:159756a1-5040-4137-8073-67d2f8be20c0\",\"label\":\"Passthrough\",\"lane\":\"lane:passthrough\",\"rootCause\":false,\"type\":\"passthrough\"}],\"health\":\"WARNING\",\"inputs\":[{\"active\":true,\"alarmCount\":0,\"entity\":{\"entityId\":\"86cd0e2f-2a57-4c71-9be3-50ab65f9d7c1\",\"kind\":\"source\",\"label\":\"IN 233.32.1.8:50000\",\"protocol\":\"UDP\",\"vdcmId\":\"6fd56631-68fd-4717-82ef-004eb20c046f\",\"vdcmName\":\"MUX 02\"},\"health\":\"OK\",\"role\":\"main\",\"rootCause\":false},{\"active\":false,\"alarmCount\":1,\"entity\":{\"entityId\":\"d58f8603-05ea-4ea6-92e5-e34b7ae4b723\",\"kind\":\"source\",\"label\":\"IN 233.33.1.2:50000\",\"protocol\":\"UDP\",\"vdcmId\":\"6fd56631-68fd-4717-82ef-004eb20c046f\",\"vdcmName\":\"MUX 02\"},\"health\":\"WARNING\",\"role\":\"backup\",\"rootCause\":false}],\"lanes\":[{\"blocks\":[\"blk:passthrough:159756a1-5040-4137-8073-67d2f8be20c0\"],\"id\":\"lane:passthrough\",\"inputs\":[\"86cd0e2f-2a57-4c71-9be3-50ab65f9d7c1\",\"d58f8603-05ea-4ea6-92e5-e34b7ae4b723\"],\"kind\":\"passthrough\",\"label\":\"Pass-through\",\"outputs\":[\"159756a1-5040-4137-8073-67d2f8be20c0\"],\"packagers\":[],\"summary\":\"1 output\"}],\"leg\":\"backup\",\"outputs\":[{\"active\":true,\"alarmCount\":0,\"entity\":{\"entityId\":\"159756a1-5040-4137-8073-67d2f8be20c0\",\"kind\":\"output_ts\",\"label\":\"OUT 235.10.1.1:50000\",\"protocol\":\"UDP\",\"vdcmId\":\"6fd56631-68fd-4717-82ef-004eb20c046f\",\"vdcmName\":\"MUX 02\"},\"health\":\"OK\",\"origin\":{\"alternates\":1,\"kind\":\"passthrough\",\"lane\":\"lane:passthrough\"},\"role\":\"main\",\"rootCause\":false}],\"vdcm\":{\"id\":\"6fd56631-68fd-4717-82ef-004eb20c046f\",\"name\":\"MUX 02\",\"reachable\":true}}],\"index\":2,\"redundancy\":\"none\"}],\"unresolved\":[]}"

export function hdMpeg402(serviceId = 's1'): ServicePath {
  const graph = JSON.parse(HD_MPEG4_02) as Pick<ServicePath, 'stages' | 'edges' | 'unresolved'>
  return { serviceId, version: 611, computedAt: '2026-11-08T17:16:46.341Z', ...graph }
}

/* ---- synthetic paths ---- */

interface Port {
  /** Entity ID, unique in the path. */
  id: string
  label: string
  protocol?: string
  health?: string
  /** Inputs: the role. */
  role?: PathNode['role']
  active?: boolean
}

interface Device {
  id: string
  name: string
  leg?: PathHop['leg']
  active?: boolean
  inputs?: Port[]
  outputs?: Port[]
}

const node = (d: Device, p: Port, kind: string): PathNode => ({
  entity: { entityId: p.id, vdcmId: d.id, vdcmName: d.name, kind, label: p.label, protocol: p.protocol ?? 'UDP' },
  health: p.health ?? 'OK',
  role: p.role ?? 'main',
  active: p.active ?? d.active ?? true,
  rootCause: false,
  alarmCount: 0,
})

function hopOf(d: Device): PathHop {
  return {
    vdcm: { id: d.id, name: d.name, reachable: true },
    leg: d.leg ?? 'main',
    active: d.active ?? true,
    health: 'OK',
    inputs: (d.inputs ?? []).map((p) => node(d, p, 'source')),
    blocks: [],
    outputs: (d.outputs ?? []).map((p) => node(d, p, 'output_ts')),
  }
}

export interface Link {
  from: string
  to: string
  protocol?: string
  health?: string
  active?: boolean
  ambiguous?: boolean
  bitrate?: number
}

/** A path from devices grouped by stage and the links between their ports. */
export function syntheticPath(stages: Device[][], links: Link[], serviceId = 's1'): ServicePath {
  const label = new Map<string, string>()
  for (const d of stages.flat()) for (const p of [...(d.inputs ?? []), ...(d.outputs ?? [])]) label.set(p.id, p.label.replace(/^(IN|OUT) /, ''))
  const out: PathStage[] = stages.map((devices, i) => ({
    index: i + 1,
    redundancy: devices.length > 1 ? 'pair' : 'none',
    hops: devices.map(hopOf),
  }))
  const edges: PathEdge[] = links.map((l, i) => ({
    id: `x:${l.from}>${l.to}`,
    fromEntity: l.from,
    toEntity: l.to,
    protocol: l.protocol ?? 'UDP',
    label: label.get(l.from) ?? '',
    active: l.active ?? true,
    health: l.health ?? 'OK',
    linkId: `l${String(i)}`,
    ambiguous: l.ambiguous ?? false,
    ...(l.bitrate !== undefined && { bitrate: l.bitrate }),
  }))
  return { serviceId, version: 1, computedAt: '2026-11-08T12:00:00.000Z', stages: out, edges, unresolved: [] }
}

const ports = (prefix: string, kind: 'IN' | 'OUT', n: number, base = 1): Port[] =>
  Array.from({ length: n }, (_, i) => ({ id: `${prefix}${String(i + 1)}`, label: `${kind} 233.${String(base)}.${String(i + 1)}.1:50000` }))

/**
 * Six links between two cards, all of them overlapping vertically: output i feeds input (i + 2) mod 6.
 * Six outputs of one card each start a bus, so the gap needs six tracks.
 */
export function sixLinks(): ServicePath {
  const outs = ports('o', 'OUT', 6)
  const ins = ports('i', 'IN', 6, 40)
  return syntheticPath(
    [
      [{ id: 'dev-a', name: 'Encoder', outputs: outs }],
      [{ id: 'dev-b', name: 'Mux', inputs: ins }],
    ],
    outs.map((o, i) => ({ from: o.id, to: `i${String(((i + 2) % 6) + 1)}`, ...(i === 3 && { health: 'WARNING' }) })),
  )
}

/**
 * 14 links across six devices: a Source whose first output fans out to four inputs (one of them two stages
 * on), a MAIN/BACKUP pair of processors, a MAIN/BACKUP pair of packagers and a delivery device that takes
 * a link that skips a stage. The backup legs are standby.
 */
export function fourteenLinks(): ServicePath {
  const link = (from: string, to: string, extra: Partial<Link> = {}): Link => ({ from, to, ...extra })
  return syntheticPath(
    [
      [{ id: 'src', name: 'Source', outputs: [{ id: 's1', label: 'OUT 233.1.1.1:50000' }, { id: 's2', label: 'OUT 233.1.2.1:50000' }] }],
      [
        {
          id: 'm1', name: 'Proc 1', leg: 'main',
          inputs: [{ id: 'm1a', label: 'IN 233.1.1.1:50000' }, { id: 'm1b', label: 'IN 233.1.2.1:50000', role: 'backup', active: false }],
          outputs: [{ id: 'm1o', label: 'OUT 234.1.1.1:50000' }, { id: 'm1p', label: 'OUT 234.1.2.1:50000' }],
        },
        {
          id: 'm2', name: 'Proc 2', leg: 'backup', active: false,
          inputs: [{ id: 'm2a', label: 'IN 233.1.1.1:50000' }, { id: 'm2b', label: 'IN 233.1.2.1:50000', role: 'backup', active: false }],
          outputs: [{ id: 'm2o', label: 'OUT 234.2.1.1:50000', active: false }],
        },
      ],
      [
        {
          id: 't1', name: 'Pack 1', leg: 'main',
          inputs: [{ id: 't1a', label: 'IN 234.1.1.1:50000' }, { id: 't1b', label: 'IN 234.2.1.1:50000', role: 'backup', active: false }, { id: 't1c', label: 'IN 233.1.1.1:50000' }],
          outputs: [{ id: 't1o', label: 'OUT 235.1.1.1:50000' }],
        },
        {
          id: 't2', name: 'Pack 2', leg: 'backup', active: false,
          inputs: [{ id: 't2a', label: 'IN 234.1.1.1:50000' }, { id: 't2b', label: 'IN 234.2.1.1:50000', role: 'backup', active: false }, { id: 't2c', label: 'IN 233.1.1.1:50000' }],
          outputs: [{ id: 't2o', label: 'OUT 235.2.1.1:50000', active: false }],
        },
      ],
      [
        {
          id: 'dlv', name: 'Delivery',
          inputs: [
            { id: 'da', label: 'IN 235.1.1.1:50000' },
            { id: 'db', label: 'IN 235.1.1.1:50000', role: 'backup', active: false },
            { id: 'dc', label: 'IN 235.2.1.1:50000', role: 'backup', active: false },
            { id: 'dd', label: 'IN 234.1.2.1:50000' },
          ],
        },
      ],
    ],
    [
      link('s1', 'm1a'), link('s1', 'm2a', { active: false }), link('s1', 't1c'), link('s1', 't2c', { active: false }),
      link('s2', 'm1b', { active: false, health: 'WARNING' }), link('s2', 'm2b', { active: false }),
      link('m1o', 't1a'), link('m1o', 't2a', { active: false }),
      link('m2o', 't1b', { active: false }), link('m2o', 't2b', { active: false }),
      link('t1o', 'da'), link('t1o', 'db', { active: false }), link('t2o', 'dc', { active: false, health: 'ALARM' }),
      link('m1p', 'dd', { protocol: 'SRT', health: 'WARNING' }),
    ],
  )
}

/** 24 links: a card with 12 outputs feeds two cards (MAIN and BACKUP) with 12 inputs each, output i to input i. */
export function twentyFourLinks(): ServicePath {
  const outs = ports('o', 'OUT', 12)
  const insA = ports('a', 'IN', 12, 40).map((p, i) => ({ ...p, id: `a${String(i + 1)}` }))
  const insB = ports('b', 'IN', 12, 40).map((p) => ({ ...p, active: false }))
  return syntheticPath(
    [
      [{ id: 'dev-a', name: 'Encoder', outputs: outs }],
      [
        { id: 'dev-b', name: 'Mux A', leg: 'main', inputs: insA },
        { id: 'dev-c', name: 'Mux B', leg: 'backup', active: false, inputs: insB },
      ],
    ],
    [
      ...outs.map((o, i) => ({ from: o.id, to: `a${String(i + 1)}`, ...(i === 5 && { health: 'ALARM' }) })),
      ...outs.map((o, i) => ({ from: o.id, to: `b${String(i + 1)}`, active: false })),
    ],
  )
}
