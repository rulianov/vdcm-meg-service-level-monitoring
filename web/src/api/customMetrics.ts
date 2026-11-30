import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Custom metrics and the charts hidden by default (API_SPEC §8.4, internal/metrics/custom.go): what an administrator adds to
 * the Explorer on top of the built-in catalogue. Engineers read the setting, an administrator changes it.
 */

export type CustomKind = 'gauge' | 'counter' | 'ratio'
export type CustomMode = 'rate' | 'events'
export type CustomChart = 'line' | 'events' | 'state'
export type CustomScope = 'device' | 'input_ts' | 'output_ts' | 'input_service' | 'output_service' | 'processing_service' | 'packager'

/** One custom metric as stored. `id` is the identifier part of the key (`custom.<id>`); it never changes. */
export interface CustomMetric {
  id: string
  title: string
  family: string
  source?: 'svc' | 'host'
  kind: CustomKind
  mode?: CustomMode
  denominator?: string
  unit: string
  scale?: number
  agg?: 'avg' | 'max' | 'min'
  scope: CustomScope
  match?: Record<string, string>
  labels?: string[]
  chart: CustomChart
  /** An Explorer section id, or `custom`. */
  section: string
  tier: 'key' | 'more'
}

export interface CustomLimits {
  metrics: number
  matchers: number
  labels: number
  seriesPerSubject: number
  defaultHidden: number
}

/** A stored row that does not validate any more: it is not in the Explorer until fixed or removed. */
export interface SkippedMetric {
  index: number
  id?: string
  field: string
  message: string
}

export interface CustomMetricsSetting {
  version: number
  metrics: CustomMetric[]
  /** Chart ids hidden for everyone who has not chosen for himself. */
  defaultHidden: string[]
  skipped: SkippedMetric[]
  etag: string
  updatedAt: string | null
  updatedBy?: string
  limits: CustomLimits
}

export interface FamilyEntry {
  name: string
  type: string
  sources?: ('svc' | 'host')[]
  /** Labels a metric may return or match on. */
  labels?: string[]
  /** The unit the form offers. */
  unit?: string
  /** Counters: how the Grafana dashboards draw it. */
  draw?: 'events' | 'rate'
  dashboards: string[]
  /** How its series are tied to a block: `ts`, `ts_service`, `usertag`, `group` or `vdcm`. */
  join: string
  /** False for a family the monitor drops at scrape time (it is stored while a custom metric reads it). */
  stored: boolean
  scopes: CustomScope[]
  selectable: boolean
  reason?: string
  builtIn?: string[]
}

export interface SectionRef {
  id: string
  title: string
  protocol: string
}

export interface ScopeEntry {
  id: CustomScope
  title: string
  /** The built-in sections a chart of this scope can join (besides "Custom"). */
  sections: SectionRef[]
}

export interface FamiliesResponse {
  families: FamilyEntry[]
  scopes: ScopeEntry[]
  limits: CustomLimits
}

export interface PreviewResponse {
  /** The most series one block (or device) gets from the metric. */
  series: number
  /** False when the metrics store could not say. */
  known: boolean
  limit: number
  ok: boolean
}

export const customMetricsKeys = {
  setting: ['settings', 'metrics'] as const,
  families: ['settings', 'metrics', 'families'] as const,
}

export const customMetricsQuery = () =>
  queryOptions({
    queryKey: customMetricsKeys.setting,
    queryFn: ({ signal }) => apiFetch<CustomMetricsSetting>('/settings/metrics', { signal }),
    staleTime: 30_000,
  })

export const metricFamiliesQuery = (enabled: boolean) =>
  queryOptions({
    queryKey: customMetricsKeys.families,
    queryFn: ({ signal }) => apiFetch<FamiliesResponse>('/settings/metrics/families', { signal }),
    staleTime: 10 * 60_000,
    enabled,
  })

/** Replaces the parts that are given; a part left out keeps its stored value. */
export const saveCustomMetrics = (body: { metrics?: CustomMetric[]; defaultHidden?: string[] }, etag: string, csrfToken: string) =>
  apiFetch<CustomMetricsSetting>('/settings/metrics', { method: 'PUT', body, ifMatch: etag, csrfToken })

export const previewCustomMetric = (metric: CustomMetric, csrfToken: string) =>
  apiFetch<PreviewResponse>('/settings/metrics/preview', { method: 'POST', body: metric, csrfToken })
