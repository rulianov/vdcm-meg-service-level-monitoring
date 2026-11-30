import type { Hop, MetricEntry, MetricsEntity, MetricsSeries, ServiceMetricsCatalogue, VdcmMetricsCatalogue } from '@/api/metrics'
import { EXPLORER_PANELS, EXPLORER_SECTIONS } from './explorerCatalogue'
import { entryFixture, type FakeMetricsOptions, type MetricsQuery } from './fakeMetricsApi'

/*
 * A big multi-device service for the Metrics tab explorer: eight blocks on three devices (four SRT inputs, a UDP input,
 * two SRT outputs with three clients between them, a UDP output), with the sections and panels the backend sends
 * (the real panels.yaml for TS & CC, FEC, SRT in and out, dejitter, packager and the vDCM host sections).
 *
 *   xCoder-03 (v3)  i1 SRT :25005 <- caller 192.0.2.16   (losses)      o1 SRT :26001 -> cam-1, cam-2 (cam-2 loses)
 *                   i2 SRT :25006 <- caller 192.0.2.17
 *   xCoder-04 (v4)  i3 SRT :25005 <- caller 192.0.2.6     (belated)    o2 SRT :26002 -> cam-3
 *   MUX-01    (v5)  i4 UDP 233.31.1.11:50000 (CC errors)  i5 SRT :25007 <- caller 192.0.2.7      o3 UDP 235.1.1.1:50000
 *
 * Used by the explorer tests and, with the fake monitor API, by the throwaway demo page.
 */

export const EXPLORER_SERVICE = 's1'

const DEVICE = {
  v3: { id: 'v3', name: 'xCoder-03' },
  v4: { id: 'v4', name: 'xCoder-04' },
  v5: { id: 'v5', name: 'MUX-01' },
}

interface BlockSpec {
  id: string
  device: (typeof DEVICE)[keyof typeof DEVICE]
  kind: 'source' | 'output_ts'
  label: string
  srt?: { config?: string; clients?: { ip: string; name: string }[] }
}

export const BLOCKS: BlockSpec[] = [
  { id: 'i1', device: DEVICE.v3, kind: 'source', label: 'SRT :25005', srt: { config: 'caller 192.0.2.16:34001' } },
  { id: 'i2', device: DEVICE.v3, kind: 'source', label: 'SRT :25006', srt: { config: 'caller 192.0.2.17:34002' } },
  { id: 'i3', device: DEVICE.v4, kind: 'source', label: 'SRT :25005', srt: { config: 'caller 192.0.2.6:40000' } },
  { id: 'i4', device: DEVICE.v5, kind: 'source', label: 'UDP 233.31.1.11:50000' },
  { id: 'i5', device: DEVICE.v5, kind: 'source', label: 'SRT :25007', srt: { config: 'caller 192.0.2.7:40100' } },
  { id: 'o1', device: DEVICE.v3, kind: 'output_ts', label: 'SRT :26001', srt: { clients: [{ ip: '10.9.1.1', name: 'cam-1' }, { ip: '10.9.1.2', name: 'cam-2' }] } },
  { id: 'o2', device: DEVICE.v4, kind: 'output_ts', label: 'SRT :26002', srt: { clients: [{ ip: '10.9.1.3', name: 'cam-3' }] } },
  { id: 'o3', device: DEVICE.v5, kind: 'output_ts', label: 'UDP 235.1.1.1:50000' },
]

const entity = (b: BlockSpec): MetricsEntity => ({ entityId: b.id, vdcmId: b.device.id, vdcmName: b.device.name, kind: b.kind, label: b.label, ...(b.srt && { protocol: 'srt' }) })

/** Catalogue row of a key: events when an events panel draws it, unit and title from the panel. */
function entryOf(key: string): MetricEntry {
  const panels = EXPLORER_PANELS.filter((p) => p.parts.includes(key) && p.view !== 'share')
  const events = panels.some((p) => p.view === 'events')
  const unit = events ? (EXPLORER_PANELS.find((p) => p.view === 'share' && p.parts[0] === key)?.unit ?? 'events') : (panels[0]?.unit ?? '')
  const title = key.split('.')[1]?.replaceAll('_', ' ') ?? key
  return entryFixture(key, { title: title.charAt(0).toUpperCase() + title.slice(1), unit, kind: events ? 'events' : 'gauge', scope: key.startsWith('host.') || key.startsWith('app.') || key.startsWith('process.') ? 'vdcm' : 'entity' })
}

const TS_KEYS = ['input.ts_bitrate', 'input.cc_errors', 'input.pcr_discontinuities', 'input.pcr_resets', 'input.dejitter_beta', 'input.dejitter_gamma', 'input.dejitter_driftadj', 'input.dejitter_minerr', 'fec.fixed', 'fec.missing_pre', 'fec.missing_post', 'fec.out_of_range', 'fec.reordered']
const SRT_IN = ['srt.lost', 'srt.belated', 'srt.loss_rate', 'srt.dropped', 'srt.packets', 'srt.bitrate', 'srt.fec', 'srt.fec_recovered', 'srt.rtt', 'srt.dropped_err_secs', 'srt.packet_delay', 'srt.buffer_level', 'srt.connected', 'srt.uptime']
const SRT_OUT = ['srt.lost', 'srt.retransmitted', 'srt.loss_rate', 'srt.fec', 'srt.packets', 'srt.uptime', 'srt.bitrate', 'srt.connected', 'srt.rtt', 'srt.clients', 'srt.packet_delay', 'srt.buffer_level', 'srt.dropped', 'srt.retransmit_rate']

function keysOf(b: BlockSpec): string[] {
  if (b.kind === 'source') return [...TS_KEYS, ...(b.srt ? SRT_IN : [])]
  return ['output.ts_bitrate', 'output.dropped_packets', ...(b.srt ? SRT_OUT : [])]
}

export function explorerServiceCatalogue(serviceId = EXPLORER_SERVICE): ServiceMetricsCatalogue {
  const hops: Hop[] = BLOCKS.map((b) => {
    const metrics = keysOf(b).map(entryOf)
    const sections = EXPLORER_SECTIONS.filter((s) => s.scope === 'entity' && (s.kinds ?? []).includes(b.kind)).map((s) => s.id)
    return { entity: entity(b), metrics, panelIds: EXPLORER_PANELS.filter((p) => sections.includes(p.section)).map((p) => p.id) }
  })
  const used = new Set(hops.flatMap((h) => h.panelIds ?? []))
  const panels = EXPLORER_PANELS.filter((p) => used.has(p.id))
  const sectionIds = new Set(panels.map((p) => p.section))
  return { serviceId, name: 'AP-Bot', partial: false, hops, sections: EXPLORER_SECTIONS.filter((s) => sectionIds.has(s.id)), panels }
}

export function explorerVdcmCatalogue(vdcmId = 'a'): VdcmMetricsCatalogue {
  const panels = EXPLORER_PANELS.filter((p) => p.section.startsWith('host-'))
  const keys = [...new Set(panels.flatMap((p) => p.parts))]
  const groups = [{ key: 'host', title: 'Host', metrics: keys.map(entryOf) }]
  return { vdcm: { vdcmId, vdcmName: DEVICE.v3.name }, groups, partial: false, sections: EXPLORER_SECTIONS.filter((s) => s.scope === 'vdcm'), panels }
}

/* ---- series ---- */

const hash = (text: string): number => {
  let h = 2166136261
  for (let i = 0; i < text.length; i++) {
    h ^= text.charCodeAt(i)
    h = Math.imul(h, 16777619)
  }
  return h >>> 0
}

/** Steps (by index from the start of the window) in which a connection has events, and how many: the story of the lab. */
function burst(block: string, client: string, metric: string): Map<number, number> {
  const story: Record<string, number[]> = {
    'i1|srt.lost': [30, 31, 90],
    'i2|srt.lost': [],
    'i3|srt.belated': [60],
    'o1|cam-2|srt.lost': [45, 46],
    'o1|cam-2|srt.retransmitted': [45, 46, 47],
    'i4|input.cc_errors': [20, 120],
    'i1|input.cc_errors': [75],
  }
  const at = story[`${block}|${client}|${metric}`] ?? story[`${block}|${metric}`] ?? []
  return new Map(at.map((i) => [i, 2 + (hash(`${block}${client}${metric}${String(i)}`) % 38)]))
}

interface Line {
  labels: Record<string, string>
  client: string
}

function linesOf(b: BlockSpec, metric: string): Line[] {
  if (metric.startsWith('srt.') && b.srt) {
    if (b.srt.config) return [{ labels: { direction: 'input', srt_config: b.srt.config, client_id: '0' }, client: '' }]
    return (b.srt.clients ?? []).map((c, i) => ({ labels: { direction: 'output', client_ip: c.ip, client_name: c.name, client_id: String(i) }, client: c.name }))
  }
  if (metric === 'input.cc_errors') return [{ labels: { pid: '256' }, client: '' }, { labels: { pid: '481' }, client: '' }]
  return [{ labels: {}, client: '' }]
}

function valueAt(metric: string, kind: string, seed: number, i: number, events: Map<number, number>, offset: number): number {
  if (kind === 'events') return events.get(i) ?? 0
  if (metric.endsWith('connected')) return 1
  if (metric.endsWith('uptime')) return 500_000 + seed % 1000
  if (metric.endsWith('bitrate') || metric.endsWith('bytes')) return 8_000_000 + (seed % 500_000) + Math.round(100_000 * Math.sin(i / 7 + offset))
  if (metric.endsWith('rtt')) return 30 + (seed % 20) + Math.round(5 * Math.sin(i / 5 + offset))
  if (metric.endsWith('loss_rate')) return events.size > 0 ? (i % 40 === 0 ? 0.5 : 0) : 0
  if (metric.endsWith('packets') || metric.endsWith('fec') || metric.endsWith('fec_recovered')) return 900 + (seed % 100)
  if (metric.endsWith('clients')) return 2
  if (metric.endsWith('packet_delay') || metric.endsWith('buffer_level')) return 120 + (seed % 30)
  if (metric.startsWith('input.dejitter')) return Math.round(10 * Math.sin(i / 9 + offset))
  return 10 + (seed % 10)
}

export function explorerSeries(q: MetricsQuery): MetricsSeries[] {
  const out: MetricsSeries[] = []
  const last = q.to - 30
  const steps: number[] = []
  for (let t = q.from; t <= last; t += q.step) steps.push(t)
  const catalogue = explorerServiceCatalogue()
  for (const metric of q.metrics) {
    const entry = entryOf(metric)
    if (q.subject.vdcmId) {
      const events = entry.kind === 'events'
      out.push({ metric, unit: entry.unit, kind: entry.kind, vdcm: { vdcmId: q.subject.vdcmId, vdcmName: DEVICE.v3.name }, labels: {}, points: steps.map((t, i) => [t, events ? 0 : 10 + (i % 5)]) })
      continue
    }
    for (const hop of catalogue.hops) {
      if (q.subject.entityId && hop.entity.entityId !== q.subject.entityId) continue
      if (!hop.metrics.some((m) => m.key === metric)) continue
      const b = BLOCKS.find((x) => x.id === hop.entity.entityId)
      if (!b) continue
      for (const line of linesOf(b, metric)) {
        const events = burst(b.id, line.client, metric)
        const seed = hash(`${b.id}${line.client}${metric}`)
        out.push({
          metric,
          unit: entry.unit,
          kind: entry.kind,
          entity: hop.entity,
          labels: line.labels,
          points: steps.map((t, i) => [t, valueAt(metric, entry.kind, seed, i, events, seed % 7)]),
        })
      }
    }
  }
  return out
}

/** Options for `createFakeBackend({ metrics })`. */
export function explorerMetricsOptions(patch: Partial<FakeMetricsOptions> = {}): FakeMetricsOptions {
  return {
    groups: [{ key: 'input', title: 'Input' }, { key: 'srt', title: 'SRT' }, { key: 'host', title: 'Host' }],
    services: { [EXPLORER_SERVICE]: explorerServiceCatalogue() },
    vdcms: { a: explorerVdcmCatalogue('a') },
    series: (q) => explorerSeries(q),
    ...patch,
  }
}
