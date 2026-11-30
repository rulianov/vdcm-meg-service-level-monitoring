import type { MetricsSeries, ServiceMetricsCatalogue } from '@/api/metrics'
import type { PathHop, PathNode, ServicePath } from '@/api/path'
import { entryFixture, hopFixture, type FakeMetricsOptions, type MetricsQuery } from './fakeMetricsApi'

/*
 * A service whose Metrics tab has something to overlay: four hops, two inputs, three outputs.
 *
 *   stage 0  Source-01   main, carrying    input i1 (SRT), output o1
 *   stage 1  xCoder-03   main, carrying    input i2 (UDP), output o2, processing p2
 *   stage 1  xCoder-04   backup, standby   output o3
 *   stage 2  MUX-01      main, carrying    packager k4
 *
 * The main and the backup xCoder are in one stage, so they share a hue on the overview charts and differ in line
 * style. Used with the fake monitor API: `overviewBackendOptions()` gives the `path` and `metrics` options.
 */

export const OVERVIEW_SERVICE = 's1'

const VDCM = {
  v1: { id: 'v1', name: 'Source-01' },
  v2: { id: 'v2', name: 'xCoder-03' },
  v3: { id: 'v3', name: 'xCoder-04' },
  v4: { id: 'v4', name: 'MUX-01' },
}

const node = (entityId: string, vdcm: { id: string; name: string }, kind: string, label: string, active: boolean, role: PathNode['role'] = 'main'): PathNode => ({
  entity: { entityId, vdcmId: vdcm.id, vdcmName: vdcm.name, kind, label },
  health: 'OK',
  role,
  active,
  rootCause: false,
  alarmCount: 0,
})

const hop = (vdcm: { id: string; name: string }, leg: PathHop['leg'], active: boolean, inputs: PathNode[], outputs: PathNode[], blocks: PathHop['blocks'] = []): PathHop => ({
  vdcm: { ...vdcm, reachable: true },
  leg,
  active,
  health: 'OK',
  inputs,
  blocks,
  outputs,
})

export function overviewPath(serviceId = OVERVIEW_SERVICE): ServicePath {
  return {
    serviceId,
    version: 3,
    computedAt: '2026-11-05T21:03:00.000Z',
    stages: [
      { index: 0, redundancy: 'none', hops: [hop(VDCM.v1, 'main', true, [node('i1', VDCM.v1, 'source', 'SRT :25004', true)], [node('o1', VDCM.v1, 'output_ts', 'UDP 233.31.1.11:50000', true)])] },
      {
        index: 1,
        redundancy: 'pair',
        hops: [
          hop(VDCM.v2, 'main', true, [node('i2', VDCM.v2, 'source', 'UDP 233.31.1.11:50000', true)], [node('o2', VDCM.v2, 'output_ts', 'UDP 235.1.1.1:50000', true)], [
            { id: 'p2', type: 'transcode', label: 'Transcode HEVC to AVC', health: 'OK', detail: {}, rootCause: false, alarmCount: 0 },
          ]),
          hop(VDCM.v3, 'backup', false, [], [node('o3', VDCM.v3, 'output_ts', 'UDP 235.2.1.1:50000', false, 'backup')]),
        ],
      },
      {
        index: 2,
        redundancy: 'none',
        hops: [hop(VDCM.v4, 'main', true, [], [], [{ id: 'k4', type: 'packager', label: 'HLS packager', health: 'OK', detail: {}, rootCause: false, alarmCount: 0 }])],
      },
    ],
    edges: [],
    unresolved: [],
  }
}

export function overviewCatalogue(serviceId = OVERVIEW_SERVICE): ServiceMetricsCatalogue {
  const bitrate = (key: 'input.ts_bitrate' | 'output.ts_bitrate') => entryFixture(key, { title: 'TS bitrate' })
  const cc = entryFixture('input.cc_errors', { title: 'Continuity counter errors', unit: 'CC errors', kind: 'events' })
  const dropped = entryFixture('output.dropped_packets', { title: 'Dropped packets', unit: 'packets/s', kind: 'rate' })
  return {
    serviceId,
    name: 'AP-Bot',
    partial: false,
    hops: [
      hopFixture('i1', 'SRT :25004', 'source', [bitrate('input.ts_bitrate'), cc, entryFixture('srt.rtt', { title: 'Round-trip time', unit: 'ms' })], VDCM.v1),
      hopFixture('o1', 'UDP 233.31.1.11:50000', 'output_ts', [bitrate('output.ts_bitrate'), dropped], VDCM.v1),
      hopFixture(
        'i2',
        'UDP 233.31.1.11:50000',
        'source',
        [
          bitrate('input.ts_bitrate'),
          cc,
          entryFixture('fec.missing_pre', { title: 'Missing packets before FEC', unit: 'packets/s', kind: 'rate' }),
          entryFixture('fec.missing_post', { title: 'Missing packets after FEC', unit: 'packets/s', kind: 'rate' }),
        ],
        VDCM.v2,
      ),
      hopFixture('p2', 'Transcode HEVC to AVC', 'processing_service', [entryFixture('processing.throttle', { title: 'Throttle', unit: '%' })], VDCM.v2),
      hopFixture('o2', 'UDP 235.1.1.1:50000', 'output_ts', [bitrate('output.ts_bitrate'), dropped], VDCM.v2),
      hopFixture('o3', 'UDP 235.2.1.1:50000', 'output_ts', [bitrate('output.ts_bitrate')], VDCM.v3),
      hopFixture('k4', 'HLS packager', 'packager', [entryFixture('packager.frames', { title: 'Frames', unit: 'frames/s', kind: 'rate' })], VDCM.v4),
    ],
  }
}

/** Bit rate of each block (bit/s): the outputs of the xCoders are lower than the input of the first one on purpose. */
const BITRATE: Record<string, number> = { i1: 8e6, o1: 8e6, i2: 8e6, o2: 4e6, o3: 4e6 }

/** A flat series over the window the query asked for, ending 30 s early like the store. */
function flat(q: MetricsQuery, value: number | ((i: number) => number)): [number, number | null][] {
  const out: [number, number | null][] = []
  for (let t = q.from, i = 0; t <= q.to - 30; t += q.step, i++) out.push([t, typeof value === 'function' ? value(i) : value])
  return out
}

/** Series for the overview and the per-block queries. `patch` can replace what a (metric, entity) pair answers. */
export function overviewSeries(q: MetricsQuery, catalogue: ServiceMetricsCatalogue, patch: (metric: string, entityId: string, q: MetricsQuery) => MetricsSeries['points'] | undefined = () => undefined): MetricsSeries[] {
  const out: MetricsSeries[] = []
  for (const key of q.metrics) {
    for (const h of catalogue.hops) {
      if (q.subject.entityId && h.entity.entityId !== q.subject.entityId) continue
      const entry = h.metrics.find((m) => m.key === key)
      if (!entry) continue
      const base = { metric: key, unit: entry.unit, kind: entry.kind, entity: h.entity }
      const id = h.entity.entityId
      const custom = patch(key, id, q)
      if (custom) {
        out.push({ ...base, labels: {}, points: custom })
      } else if (key === 'input.cc_errors') {
        // Two PIDs per input; PID 481 has the bigger count at one step.
        out.push({ ...base, labels: { pid: '256' }, points: flat(q, (i) => (i === 3 ? 1 : 0)) })
        out.push({ ...base, labels: { pid: '481' }, points: flat(q, (i) => (i === 3 ? 4 : i === 6 ? 1 : 0)) })
      } else if (key.endsWith('ts_bitrate')) {
        out.push({ ...base, labels: {}, points: flat(q, (BITRATE[id] ?? 1e6) + 0) })
      } else if (key === 'srt.rtt') {
        out.push({ ...base, labels: {}, points: flat(q, 42) })
      } else if (key.startsWith('fec.missing')) {
        out.push({ ...base, labels: {}, points: flat(q, key.endsWith('pre') ? 12 : 1) })
      } else {
        out.push({ ...base, labels: {}, points: flat(q, 5) })
      }
    }
  }
  return out
}

export function overviewMetricsOptions(patch: (metric: string, entityId: string, q: MetricsQuery) => MetricsSeries['points'] | undefined = () => undefined, catalogue = overviewCatalogue()): FakeMetricsOptions {
  return {
    groups: [
      { key: 'input', title: 'Input' },
      { key: 'output', title: 'Output' },
      { key: 'fec', title: 'FEC' },
      { key: 'srt', title: 'SRT' },
      { key: 'processing', title: 'Processing' },
      { key: 'packager', title: 'Packager' },
    ],
    services: { [OVERVIEW_SERVICE]: catalogue },
    series: (q) => overviewSeries(q, catalogue, patch),
  }
}

/**
 * Four hops with five outputs each (20 lines on the TS bitrate chart), bit rates from 40 kb/s to 12 Mb/s: more
 * lines than the overview draws unfolded, and a spread of more than 20 times. Output `sXoK` is the K-th of stage X;
 * K picks the rate, so the strongest line of every hop is the same 12 Mb/s.
 */
export function crowdedOverview(serviceId = OVERVIEW_SERVICE) {
  const hops = []
  const stages: ServicePath['stages'] = []
  for (let s = 0; s < 4; s++) {
    const v = { id: `m${String(s)}`, name: `Node-${String(s)}` }
    const outputs: PathNode[] = []
    for (let k = 0; k < 5; k++) {
      const id = `s${String(s)}o${String(k)}`
      hops.push(hopFixture(id, `OUT ${String(s)}.${String(k)}`, 'output_ts', [entryFixture('output.ts_bitrate', { title: 'TS bitrate' })], v))
      outputs.push(node(id, v, 'output_ts', `OUT ${String(s)}.${String(k)}`, true))
    }
    stages.push({ index: s, redundancy: 'none', hops: [hop(v, 'main', true, [], outputs)] })
  }
  const catalogue: ServiceMetricsCatalogue = { serviceId, name: 'Crowded', partial: false, hops }
  const path: ServicePath = { serviceId, version: 1, computedAt: '2026-11-05T21:03:00.000Z', stages, edges: [], unresolved: [] }
  const rates = [12e6, 4e6, 1.2e6, 3e5, 4e4]
  const options = overviewMetricsOptions((_metric, id, q) => flat(q, rates[Number(id.slice(-1))] ?? 1e6), catalogue)
  return { catalogue, path, options }
}
