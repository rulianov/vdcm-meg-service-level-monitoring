import type { Hop, MetricEntry, MetricPanel, MetricSection, MetricsEntity, ServiceMetricsCatalogue } from '@/api/metrics'
import { EXPLORER_PANELS, EXPLORER_SECTIONS } from './explorerCatalogue'
import { entryFixture, type FakeMetricsOptions } from './fakeMetricsApi'

/*
 * Three services that differ in what they originate on, to test which sections the Metrics tab offers (the server's `requires`,
 * `transport` and `relevantPanelIds`, internal/metrics/relevance.go):
 *
 *   abr  : an ABR2TS input (HTTP source), a UDP output       -> ABR2TS sections first, no FEC, no SRT
 *   srt  : an SRT input, a UDP output                         -> SRT in first, no FEC, no ABR2TS
 *   rtp  : a UDP input (RTP/FEC capable), a UDP output       -> FEC is relevant
 *
 * The sections and panels are the real ones of the explorer fixtures plus two ABR2TS sections, with `requires` as panels.yaml has it.
 */

export type Origin = 'abr' | 'srt' | 'rtp'

const REQUIRES: Record<string, string[]> = { fec: ['udp'], 'srt-in': ['srt'], 'srt-out': ['srt'], 'abr2ts-input': ['abr2ts'], 'abr2ts-metrics': ['abr2ts'] }

const ABR_SECTIONS: MetricSection[] = [
  { id: 'abr2ts-input', title: 'ABR2TS input errors', protocol: 'abr2ts', direction: 'in', scope: 'entity', kinds: ['source'], order: 110, grafana: ['abr2ts'] },
  { id: 'abr2ts-metrics', title: 'ABR2TS Metrics', protocol: 'abr2ts', direction: 'in', scope: 'entity', kinds: ['source'], order: 140, grafana: ['abr2ts'] },
]
const ABR_PANELS: MetricPanel[] = [
  { id: 'abr2ts-download-errors', section: 'abr2ts-input', title: 'Download errors', parts: ['abr2ts.download_errors'], view: 'events', unit: 'download errors', min: 0, tier: 'key', order: 10 },
  { id: 'abr2ts-rtt-avg', section: 'abr2ts-metrics', title: 'Average round-trip time', parts: ['abr2ts.rtt_avg'], view: 'line', unit: 'us', min: 0, tier: 'key', order: 10 },
]

export const RELEVANCE_SECTIONS: MetricSection[] = [...EXPLORER_SECTIONS, ...ABR_SECTIONS]
  .map((s) => (REQUIRES[s.id] ? { ...s, requires: REQUIRES[s.id] } : s))
  .sort((a, b) => a.order - b.order)
export const RELEVANCE_PANELS: MetricPanel[] = [...EXPLORER_PANELS, ...ABR_PANELS]

const sectionOf = (id: string) => RELEVANCE_SECTIONS.find((s) => s.id === id)

function entry(key: string): MetricEntry {
  const panels = RELEVANCE_PANELS.filter((p) => p.parts.includes(key) && p.view !== 'share')
  const events = panels.some((p) => p.view === 'events')
  const unit = events ? (RELEVANCE_PANELS.find((p) => p.view === 'share' && p.parts[0] === key)?.unit ?? panels[0]?.unit ?? 'events') : (panels[0]?.unit ?? '')
  const title = key.split('.')[1]?.replaceAll('_', ' ') ?? key
  return entryFixture(key, { title: title.charAt(0).toUpperCase() + title.slice(1), unit, kind: events ? 'events' : 'gauge', scope: 'entity' })
}

const TS_KEYS = ['input.ts_bitrate', 'input.cc_errors', 'input.pcr_discontinuities', 'input.pcr_resets', 'input.dejitter_beta', 'input.dejitter_gamma', 'input.dejitter_driftadj', 'input.dejitter_minerr', 'fec.fixed', 'fec.missing_pre', 'fec.missing_post', 'fec.out_of_range', 'fec.reordered']
const SRT_IN = ['srt.lost', 'srt.belated', 'srt.loss_rate', 'srt.dropped', 'srt.packets', 'srt.bitrate', 'srt.fec', 'srt.fec_recovered', 'srt.rtt', 'srt.dropped_err_secs', 'srt.packet_delay', 'srt.buffer_level', 'srt.connected', 'srt.uptime']
const ABR_KEYS = ['abr2ts.download_errors', 'abr2ts.rtt_avg']

const V = { id: 'v3', name: 'MEG Gridcast' }
const block = (id: string, kind: string, label: string, protocol: string): MetricsEntity => ({ entityId: id, vdcmId: V.id, vdcmName: V.name, kind, label, protocol })

/** The transport the server tags a block with (relevance.go TransportOf). */
function transportOf(kind: string, protocol: string): string | undefined {
  const p = protocol.toLowerCase()
  if (p === 'http') return kind === 'source' ? 'abr2ts' : 'http'
  return p === '' ? undefined : p
}

function hop(entity: MetricsEntity, keys: string[]): Hop {
  const own = RELEVANCE_SECTIONS.filter((s) => s.scope === 'entity' && (s.kinds ?? []).includes(entity.kind))
  const transport = transportOf(entity.kind, entity.protocol ?? '')
  const panelIds = (secs: MetricSection[]) => RELEVANCE_PANELS.filter((p) => secs.some((s) => s.id === p.section)).map((p) => p.id)
  const fits = own.filter((s) => (s.requires ?? []).length === 0 || (transport !== undefined && (s.requires ?? []).includes(transport)))
  return { entity, metrics: keys.map(entry), panelIds: panelIds(own), relevantPanelIds: panelIds(fits), ...(transport && { transport }) }
}

export function relevanceCatalogue(origin: Origin, serviceId = 's1'): ServiceMetricsCatalogue {
  const source =
    origin === 'abr' ? hop(block('in1', 'source', 'HTTP pylon/lane-a/halcyon.stsp', 'HTTP'), [...TS_KEYS, ...ABR_KEYS])
    : origin === 'srt' ? hop(block('in1', 'source', 'SRT :25005', 'SRT'), [...TS_KEYS, ...SRT_IN])
    : hop(block('in1', 'source', 'UDP 233.31.1.11:50000', 'UDP'), TS_KEYS)
  const out = hop(block('out1', 'output_ts', 'UDP 224.1.1.1:2000', 'UDP'), ['output.ts_bitrate', 'output.dropped_packets'])
  const hops = [source, out]
  const used = new Set(hops.flatMap((h) => h.panelIds ?? []))
  const panels = RELEVANCE_PANELS.filter((p) => used.has(p.id))
  const sectionIds = new Set(panels.map((p) => p.section))
  return { serviceId, name: 'Halcyon Channel', partial: false, hops, sections: RELEVANCE_SECTIONS.filter((s) => sectionIds.has(s.id) && sectionOf(s.id)), panels }
}

export function relevanceMetricsOptions(origin: Origin, patch: Partial<FakeMetricsOptions> = {}): FakeMetricsOptions {
  return {
    groups: [{ key: 'input', title: 'Input' }],
    services: { s1: relevanceCatalogue(origin) },
    vdcms: {},
    ...patch,
  }
}
