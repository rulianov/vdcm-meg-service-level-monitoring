import type { MetricPoint, MetricsEntity, MetricsSeries } from '@/api/metrics'

/*
 * Series of SRT connections as the metrics API serves them (docs/API_SPEC.md §3.8): one `entity` per block, labels
 * `direction`, `srt_config`, `client_ip`, `client_name` and the lab's literal `channel_id: content_name`. Tests of the
 * metrics explorer pieces (context line, roster, share chart, legend names) all build on these.
 */

export const T0 = 1_700_000_000
export const STEP = 60

export const XCODER_03: MetricsEntity = { entityId: 'e-in-3', vdcmId: 'v-x3', vdcmName: 'xCoder-03', kind: 'source', label: 'Input', protocol: 'SRT' }
export const XCODER_04: MetricsEntity = { entityId: 'e-in-4', vdcmId: 'v-x4', vdcmName: 'xCoder-04', kind: 'source', label: 'Input', protocol: 'SRT' }
export const MUX_01: MetricsEntity = { entityId: 'e-out-1', vdcmId: 'v-m1', vdcmName: 'MUX 01', kind: 'output_ts', label: 'Output A', protocol: 'SRT' }

/** `n` samples from T0, one per STEP, from a function of the index. */
export function points(n: number, f: (i: number) => number | null): MetricPoint[] {
  return Array.from({ length: n }, (_, i) => [T0 + i * STEP, f(i)] as const)
}

export interface ConnectionSeriesInput {
  metric: string
  entity: MetricsEntity
  labels: Record<string, string>
  points: MetricPoint[]
  kind?: string
  unit?: string
}

export function connectionSeries({ metric, entity, labels, points: pts, kind = 'gauge', unit = '' }: ConnectionSeriesInput): MetricsSeries {
  return { metric, unit, kind, entity, labels: { channel_id: 'content_name', ...labels }, points: pts }
}

/** The labels of a caller that feeds an input: the far end is the caller's address. */
export const caller = (ip: string, config = `caller ${ip}:34001`, extra: Record<string, string> = {}): Record<string, string> => ({
  direction: 'input',
  srt_config: config,
  client_ip: ip,
  ...extra,
})

/** A client of an output listener. */
export const client = (ip: string, name: string, extra: Record<string, string> = {}): Record<string, string> => ({
  direction: 'output',
  srt_config: 'listener :25005',
  client_ip: ip,
  client_name: name,
  ...extra,
})
