import { keepPreviousData, queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Metrics API (API_SPEC §3.8). Shapes follow internal/metrics (http.go, service.go, subjects.go), which is the
 * source of truth until api/openapi.yaml exists.
 *
 * TODO(M1-12 follow-up): replace these hand-written types with the generated client.
 */

/** Limits the backend enforces (internal/metrics Limits defaults); the UI keeps requests inside them. */
export const METRICS_MAX_RANGE_S = 31 * 24 * 3600
export const METRICS_MIN_STEP_S = 15
export const METRICS_MAX_METRICS = 40

/** Charts that end "now" refetch this often. */
export const METRICS_REFETCH_MS = 30_000

/**
 * One catalogue row as the API serves it. `kind` is `gauge`, `rate` (a counter as a per-second rate), `events` (a counter of
 * occurrences as the number in each step; `unit` is what is counted) or `ratio`.
 */
export interface MetricEntry {
  key: string
  group: string
  title: string
  unit: string
  kind: string
  scope: 'entity' | 'vdcm'
  entityKinds?: string[]
  /** The store holds data for it from the last hour; absent when that could not be checked. */
  available?: boolean
  /** Defined by an administrator (Admin, Metrics), not built in. */
  custom?: boolean
}

export interface CatalogueGroup {
  key: string
  title: string
  metrics: MetricEntry[]
}

export interface MetricsEntity {
  entityId: string
  vdcmId: string
  vdcmName: string
  kind: string
  label: string
  protocol?: string
}

/** How a panel is drawn (internal/metrics/panels.go, docs/API_SPEC.md §3.8 "Sections and panels"). */
export type PanelView = 'line' | 'events' | 'state' | 'bar' | 'share'

/** A section of the Metrics tab: a Grafana row for one protocol and direction, or a family of vDCM host charts. */
export interface MetricSection {
  id: string
  title: string
  /** The chip the UI filters by: ts, fec, srt, rist, zixi, rtmp, abr2ts, packager, processing, scramble, status, smpte2022, smpte2110, tsohttp, realignment, host, app. */
  protocol: string
  /** Absent for the vDCM sections. */
  direction?: 'in' | 'out' | 'both'
  scope: 'entity' | 'vdcm'
  kinds?: string[]
  /**
   * Transports a block must have for the section to make sense (`srt`, `udp`, `abr2ts`, ...; internal/metrics/relevance.go).
   * Absent: a generic section (TS & CC, outputs, status ...), relevant to every block of its kinds.
   */
  requires?: string[]
  order: number
  grafana?: string[]
}

export interface PanelThreshold {
  value: number
  colour: 'red' | 'amber' | 'green'
}

export interface PanelOverlay {
  /** Catalogue key, one of the panel's `parts`. */
  part: string
  draw: 'line' | 'points'
  axis: 'right'
  axisLabel: string
  /** The part's catalogue unit; differs from the panel's. */
  unit: string
}

/** One chart (or, for `share`, one donut) of a section. */
export interface MetricPanel {
  id: string
  section: string
  title: string
  /** Catalogue keys drawn in the chart, in legend order. */
  parts: string[]
  view: PanelView
  unit: string
  /** Lower end of the axis; absent is automatic. */
  min?: number
  /** Upper end of the axis; absent is automatic (Grafana "max": 100 for a percentage). */
  max?: number
  /** Marks on the axis from `value` upwards (Grafana threshold steps above the base): a quiet band and line, never a change of the data. */
  thresholds?: PanelThreshold[]
  /** What the quantity means (the Grafana panel description): the chart's help text. */
  description?: string
  /** Title of the main axis (Grafana "Axis label"). */
  axisLabel?: string
  /**
   * Parts drawn on a second axis on the right in a unit of their own, the one exception to "a chart never mixes units".
   * Each `part` is one of `parts`.
   */
  overlays?: PanelOverlay[]
  /** Parts drawn as stacked areas, one above the other (CPU cores in use by mode); the top of the stack is their sum. */
  stack?: string[]
  /** Parts drawn as a thin dashed line to read the others against (the number of CPU cores). */
  reference?: string[]
  tier: 'key' | 'more'
  order: number
  /** `points`: a line panel Grafana draws as dots. */
  draw?: string
  /** `share` panels: the events panel they total, and how slices are named (`entity` or series label names). */
  of?: string
  by?: string[]
  shares?: string[]
  extra?: boolean
  note?: string
  /** The chart of a custom metric (Admin, Metrics). */
  custom?: boolean
}

/** One block of a service with the metrics that can be asked of it. */
export interface Hop {
  entity: MetricsEntity
  metrics: MetricEntry[]
  /** Panels this block offers, in section and Grafana order. Absent in answers of a monitor without panel descriptors. */
  panelIds?: string[]
  /** What the block is on the wire (`srt`, `udp`, `abr2ts` ...); absent when the monitor cannot tell. */
  transport?: string
  /**
   * The `panelIds` whose section makes sense for the block's transport. Absent in answers of a monitor that does not say
   * (then every panel counts as relevant).
   */
  relevantPanelIds?: string[]
}

/** `GET /services/{id}/metrics`: hops in display (path) order. */
export interface ServiceMetricsCatalogue {
  serviceId: string
  name: string
  hops: Hop[]
  /** The sections and panels the hops refer to, in display order. */
  sections?: MetricSection[]
  panels?: MetricPanel[]
  partial: boolean
  warnings?: string[]
}

/** `GET /vdcms/{id}/metrics`. */
export interface VdcmMetricsCatalogue {
  vdcm: { vdcmId: string; vdcmName: string }
  groups: CatalogueGroup[]
  /** The vDCM-scope sections and panels. */
  sections?: MetricSection[]
  panels?: MetricPanel[]
  partial: boolean
  warnings?: string[]
}

export interface MetricsSubject {
  serviceId?: string
  entityId?: string
  vdcmId?: string
}

/** [unix seconds, value]; the value is null where the store has no finite number. */
export type MetricPoint = readonly [number, number | null]

export interface MetricsSeries {
  metric: string
  unit: string
  kind: string
  entity?: MetricsEntity
  vdcm?: { vdcmId: string; vdcmName: string }
  labels: Record<string, string>
  points: MetricPoint[]
}

export interface Annotation {
  from: string
  /** null while the incident is open. */
  to: string | null
  incidentId: string
  severity: string
  title: string
  state: string
}

export interface MetricsRequest {
  subject: MetricsSubject
  metrics: string[]
  from?: string
  to?: string
  step?: number
  maxPoints?: number
  raw?: boolean
}

/** `GET|POST /metrics/query`. `from`/`to` are aligned to `step` by the server. */
export interface MetricsResponse {
  from: string
  to: string
  step: number
  series: MetricsSeries[]
  annotations: Annotation[]
  partial: boolean
  warnings?: string[]
}

/** A response with the window the UI asked for (unix seconds): the x axis spans it even if the newest samples are not there yet. */
export interface MetricsResult extends MetricsResponse {
  window: { from: number; to: number }
}

/** The time range of a chart page: a preset that ends now, or a fixed window (unix seconds). */
export type MetricsRange = { kind: 'preset'; id: string; seconds: number } | { kind: 'custom'; from: number; to: number }

export function rangeKey(range: MetricsRange): string {
  return range.kind === 'preset' ? `preset:${range.id}` : `custom:${range.from}-${range.to}`
}

/** Window of a range at `nowMs`: presets end now. */
export function resolveWindow(range: MetricsRange, nowMs: number): { from: number; to: number } {
  if (range.kind === 'custom') return { from: range.from, to: range.to }
  const to = Math.floor(nowMs / 1000)
  return { from: to - range.seconds, to }
}

/** Steps the backend picks automatically (internal/metrics niceSteps): charts of one range share a grid. */
const NICE_STEPS_S = [15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 14400, 21600, 43200, 86400]

/** The smallest nice step that keeps a range at or under `points` points per series, never below the backend minimum. */
export function autoStep(spanSeconds: number, points = 600): number {
  const want = Math.max(spanSeconds / points, METRICS_MIN_STEP_S)
  return NICE_STEPS_S.find((s) => s >= want) ?? Math.ceil(want / 86400) * 86400
}

export const metricsKeys = {
  all: ['metrics'] as const,
  catalogue: () => ['metrics', 'catalogue'] as const,
  service: (id: string) => ['metrics', 'service', id] as const,
  vdcm: (id: string) => ['metrics', 'vdcm', id] as const,
  query: (subject: MetricsSubject, metrics: readonly string[], range: MetricsRange) =>
    ['metrics', 'query', subject, metrics, rangeKey(range)] as const,
}

/** `GET /metrics/catalogue`. `defaultHidden` is what an administrator hides for everyone who has not chosen for himself. */
export interface MetricsCatalogue {
  groups: CatalogueGroup[]
  sections?: MetricSection[]
  panels?: MetricPanel[]
  defaultHidden?: string[]
}

/** All groups, for their titles, and every section and panel (the display preferences list them). */
export const metricsCatalogueQuery = () =>
  queryOptions({
    queryKey: metricsKeys.catalogue(),
    queryFn: ({ signal }) => apiFetch<MetricsCatalogue>('/metrics/catalogue', { signal }),
    staleTime: 10 * 60_000,
  })

export const serviceMetricsQuery = (serviceId: string) =>
  queryOptions({
    queryKey: metricsKeys.service(serviceId),
    queryFn: ({ signal }) => apiFetch<ServiceMetricsCatalogue>(`/services/${encodeURIComponent(serviceId)}/metrics`, { signal }),
    staleTime: 60_000,
  })

export const vdcmMetricsQuery = (vdcmId: string) =>
  queryOptions({
    queryKey: metricsKeys.vdcm(vdcmId),
    queryFn: ({ signal }) => apiFetch<VdcmMetricsCatalogue>(`/vdcms/${encodeURIComponent(vdcmId)}/metrics`, { signal }),
    staleTime: 60_000,
  })

/** Splits metric keys into requests of at most 40, the backend limit. */
export function chunkMetrics(keys: readonly string[], size = METRICS_MAX_METRICS): string[][] {
  const out: string[][] = []
  for (let i = 0; i < keys.length; i += size) out.push(keys.slice(i, i + size))
  return out
}

/**
 * Range query for one subject. The window is computed when the request is made, so a preset that ends
 * now keeps moving while the query key (the preset) stays the same; it refetches every 30 s. A fixed
 * window does not poll. The previous result stays on screen while the next range loads.
 */
export const metricsRangeQuery = (subject: MetricsSubject, metrics: readonly string[], range: MetricsRange) =>
  queryOptions({
    queryKey: metricsKeys.query(subject, metrics, range),
    queryFn: async ({ signal }): Promise<MetricsResult> => {
      const window = resolveWindow(range, Date.now())
      // GET, not POST: the read query needs no CSRF token (the POST form is for non-browser clients) and
      // the UI always asks about one subject (internal/metrics/http.go queryGet).
      const params = new URLSearchParams()
      for (const name of ['serviceId', 'entityId', 'vdcmId'] as const) {
        const id = subject[name]
        if (id) params.set(name, id)
      }
      params.set('metric', metrics.join(','))
      params.set('from', String(window.from))
      params.set('to', String(window.to))
      params.set('step', String(autoStep(window.to - window.from)))
      const response = await apiFetch<MetricsResponse>(`/metrics/query?${params.toString()}`, { signal })
      return { ...response, window }
    },
    refetchInterval: range.kind === 'preset' ? METRICS_REFETCH_MS : false,
    placeholderData: keepPreviousData,
    enabled: metrics.length > 0,
  })
