import type {
  Annotation,
  CatalogueGroup,
  Hop,
  MetricEntry,
  MetricsResponse,
  MetricsSeries,
  ServiceMetricsCatalogue,
  VdcmMetricsCatalogue,
} from '@/api/metrics'

/*
 * Metrics part of the fake monitor API (tests only). It mirrors internal/metrics/http.go: viewer reads,
 * `GET|POST /metrics/query` with 400 problems for an empty or too long metric list (40), a range over 31 days
 * or a start after the end, steps raised to the 15 s minimum, from/to aligned to the step, and the newest
 * ~30 s missing from the points (VictoriaMetrics hides them).
 */

const problem = (status: number, detail: string) =>
  new Response(JSON.stringify({ title: String(status), status, detail }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export function entryFixture(key: string, patch: Partial<MetricEntry> = {}): MetricEntry {
  const [group = 'input', short = key] = key.split('.')
  return { key, group, title: short.replaceAll('_', ' '), unit: 'bit/s', kind: 'gauge', scope: 'entity', available: true, ...patch }
}

export function hopFixture(entityId: string, label: string, kind: string, metrics: MetricEntry[], vdcm = { id: 'a', name: 'Alpha' }): Hop {
  return { entity: { entityId, vdcmId: vdcm.id, vdcmName: vdcm.name, kind, label }, metrics }
}

export interface MetricsQuery {
  subject: { serviceId?: string; entityId?: string; vdcmId?: string }
  metrics: string[]
  from: number
  to: number
  step: number
}

export interface FakeMetricsOptions {
  /** `GET /metrics/catalogue`: group titles. */
  groups?: { key: string; title: string }[]
  /** `GET /services/{id}/metrics`, by service id. */
  services?: Record<string, ServiceMetricsCatalogue>
  /** `GET /vdcms/{id}/metrics`, by vDCM id. */
  vdcms?: Record<string, VdcmMetricsCatalogue>
  /** Series for a query; `fallback()` is the default: one rising line per metric and block with a hole in it. */
  series?: (query: MetricsQuery, fallback: () => MetricsSeries[]) => MetricsSeries[]
  annotations?: Annotation[]
}

const parseTime = (v: string | null): number => {
  if (v === null) return NaN
  return /^\d+$/.test(v) ? Number(v) : Math.floor(Date.parse(v) / 1000)
}

export function createMetricsApi(options: FakeMetricsOptions = {}, env: { unauthorized: () => boolean; defaultHidden?: () => string[] } = { unauthorized: () => false }) {
  const state = {
    /** Status of `/metrics/query`; anything but 200 answers a problem. */
    queryStatus: 200,
    /** Make the answers partial with this warning. */
    warning: undefined as string | undefined,
    /** Metric keys whose query is refused as if the store failed on them: the response is partial and holds no series. */
    failing: new Set<string>(),
  }
  const queries: MetricsQuery[] = []

  function known(key: string): MetricEntry | undefined {
    for (const c of Object.values(options.services ?? {})) for (const h of c.hops) for (const m of h.metrics) if (m.key === key) return m
    for (const c of Object.values(options.vdcms ?? {})) for (const g of c.groups) for (const m of g.metrics) if (m.key === key) return m
    return undefined
  }

  function defaultSeries(q: MetricsQuery): MetricsSeries[] {
    const out: MetricsSeries[] = []
    const last = q.to - 30 // the newest 30 s are not served
    const points = (base: number) => {
      const pts: [number, number | null][] = []
      for (let t = q.from, i = 0; t <= last; t += q.step, i++) pts.push([t, i % 7 === 3 ? null : base + i])
      return pts
    }
    for (const key of q.metrics) {
      const entry = known(key)
      if (!entry || state.failing.has(key)) continue
      if (q.subject.vdcmId) {
        const v = options.vdcms?.[q.subject.vdcmId]?.vdcm
        out.push({ metric: key, unit: entry.unit, kind: entry.kind, vdcm: v, labels: {}, points: points(10) })
        continue
      }
      const catalogue = options.services?.[q.subject.serviceId ?? '']
      for (const hop of catalogue?.hops ?? []) {
        if (q.subject.entityId && hop.entity.entityId !== q.subject.entityId) continue
        if (!hop.metrics.some((m) => m.key === key)) continue
        out.push({ metric: key, unit: entry.unit, kind: entry.kind, entity: hop.entity, labels: {}, points: points(1_000_000) })
      }
    }
    return out
  }

  function answer(q: MetricsQuery): Response {
    if (state.queryStatus !== 200) return problem(state.queryStatus, 'could not read metrics')
    if (q.metrics.length === 0) return problem(400, 'name at least one metric')
    if (q.metrics.length > 40) return problem(400, 'at most 40 metrics per request')
    if (!(q.from < q.to)) return problem(400, 'from must be before to')
    if (q.to - q.from > 31 * 24 * 3600) return problem(400, 'the range is limited to 744h0m0s')
    const step = Math.max(q.step, 15)
    const aligned = { ...q, step, from: Math.floor(q.from / step) * step, to: Math.floor(q.to / step) * step }
    const body: MetricsResponse = {
      from: new Date(aligned.from * 1000).toISOString(),
      to: new Date(aligned.to * 1000).toISOString(),
      step,
      series: options.series ? options.series(aligned, () => defaultSeries(aligned)) : defaultSeries(aligned),
      annotations: options.annotations ?? [],
      partial: state.warning !== undefined || state.failing.size > 0,
      ...(state.warning !== undefined && { warnings: [state.warning] }),
    }
    if (state.failing.size > 0) {
      body.warnings = [...state.failing].filter((k) => q.metrics.includes(k)).map((k) => `${k} on Alpha: the metrics store did not answer`)
    }
    return Response.json(body)
  }

  function handle(method: string, path: string, query: URLSearchParams, body: unknown): Response | null {
    const seg = path.split('/').filter(Boolean)
    const isQuery = seg[0] === 'metrics' && (seg[1] === 'query' || seg[1] === 'catalogue')
    const isService = seg[0] === 'services' && seg[2] === 'metrics'
    const isVdcm = seg[0] === 'vdcms' && seg[2] === 'metrics'
    if (!isQuery && !isService && !isVdcm) return null
    if (env.unauthorized()) return problem(401, 'sign in')

    if (seg[1] === 'catalogue') {
      const groups: CatalogueGroup[] = (options.groups ?? []).map((g) => ({ ...g, metrics: [] }))
      // The real endpoint lists every section and panel; here those of the services and vDCMs of the fake.
      const catalogues = [...Object.values(options.services ?? {}), ...Object.values(options.vdcms ?? {})]
      const sections = [...new Map(catalogues.flatMap((c) => c.sections ?? []).map((s) => [s.id, s])).values()].sort((a, b) => a.order - b.order)
      const panels = [...new Map(catalogues.flatMap((c) => c.panels ?? []).map((p) => [p.id, p])).values()]
      return Response.json({ groups, sections, panels, defaultHidden: env.defaultHidden?.() ?? [] })
    }
    if (seg[1] === 'query') {
      let q: MetricsQuery
      if (method === 'POST') {
        const b = (body ?? {}) as { subject?: MetricsQuery['subject']; metrics?: string[]; from?: string; to?: string; step?: number }
        q = { subject: b.subject ?? {}, metrics: b.metrics ?? [], from: parseTime(b.from ?? null), to: parseTime(b.to ?? null), step: b.step ?? 60 }
      } else {
        q = {
          subject: {
            ...(query.get('serviceId') && { serviceId: query.get('serviceId') ?? '' }),
            ...(query.get('entityId') && { entityId: query.get('entityId') ?? '' }),
            ...(query.get('vdcmId') && { vdcmId: query.get('vdcmId') ?? '' }),
          },
          metrics: query.getAll('metric').flatMap((m) => m.split(',')).filter((m) => m !== ''),
          from: parseTime(query.get('from')),
          to: parseTime(query.get('to')),
          step: Number(query.get('step')) || 60,
        }
      }
      queries.push(q)
      return answer(q)
    }
    if (isService) {
      const c = options.services?.[seg[1] ?? '']
      return c ? Response.json(c) : problem(404, 'no such service, entity or device')
    }
    const c = options.vdcms?.[seg[1] ?? '']
    return c ? Response.json(c) : problem(404, 'no such service, entity or device')
  }

  return { handle, state, queries }
}

export type FakeMetrics = ReturnType<typeof createMetricsApi>
