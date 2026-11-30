import type { CustomMetric, CustomMetricsSetting, FamilyEntry, FamiliesResponse, ScopeEntry } from '@/api/customMetrics'
import type { Role } from '@/domain/roles'

/*
 * Custom metrics part of the fake monitor API (tests only): `GET|PUT /settings/metrics`, `GET /settings/metrics/families`,
 * `POST /settings/metrics/preview`. It follows internal/metrics/custom_http.go: engineers read, an administrator writes, a part
 * of the PUT body that is left out keeps its stored value, If-Match is checked, a duplicate id is a 422 with the field named.
 */

const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export const FAKE_SCOPES: ScopeEntry[] = [
  { id: 'device', title: 'Device', sections: [{ id: 'host-cpu', title: 'CPU and load', protocol: 'host' }] },
  { id: 'input_ts', title: 'Input TS', sections: [{ id: 'dejitter', title: 'Input Dejittering', protocol: 'ts' }, { id: 'srt-in', title: 'SRT Input Stats', protocol: 'srt' }] },
]

export function familyFixture(name: string, patch: Partial<FamilyEntry> = {}): FamilyEntry {
  return { name, type: 'gauge', sources: ['svc'], labels: [], dashboards: ['basic'], join: 'vdcm', stored: true, scopes: ['device'], selectable: true, ...patch }
}

export const FAKE_FAMILIES: FamilyEntry[] = [
  familyFixture('vdcm_dvbs2_cn_gauge', { labels: ['Frequency', 'PortName'], unit: 'dB', dashboards: ['satellite'] }),
  familyFixture('vdcm_dpi_counter_total', { type: 'counter', labels: ['Channel'], draw: 'events', dashboards: ['dpi'] }),
  familyFixture('node_disk_read_bytes_total', { type: 'counter', sources: ['host'], labels: ['device'], draw: 'rate', unit: 'bytes/s', dashboards: ['disk'] }),
  familyFixture('node_disk_reads_completed_total', { type: 'counter', sources: ['host'], labels: ['device'], draw: 'rate', dashboards: ['disk'] }),
  familyFixture('vdcm_performance_total', { type: 'counter', labels: ['type'], stored: false, dashboards: ['performance-overview'] }),
  familyFixture('vdcm_dejitter_stats', { labels: ['type'], join: 'ts', scopes: ['input_ts'], dashboards: ['basic'], builtIn: ['input.dejitter_beta'] }),
  familyFixture('vdcm_srt_rtt_gauge', { join: 'ts', scopes: [], selectable: false, reason: 'already built in', dashboards: ['srt'], builtIn: ['srt.rtt'] }),
  familyFixture('download_bytes_sum', { type: 'unknown', sources: undefined, scopes: [], selectable: false, reason: 'not in the captures yet, so its type is not known', dashboards: ['local-origin-server'] }),
  familyFixture('alarms_active_gauge', { scopes: [], selectable: false, reason: 'alarms have their own pages', dashboards: ['alarms-summary'] }),
]

export interface FakeCustomMetricsOptions {
  metrics?: CustomMetric[]
  defaultHidden?: string[]
  families?: FamilyEntry[]
  scopes?: ScopeEntry[]
  /** Rows the monitor skips: it lists them and keeps the rest. */
  skipped?: CustomMetricsSetting['skipped']
  /** Series the preview and the save see for a metric (default 3). */
  previewSeries?: number
  /** The GET fails with this status. */
  failGet?: number
}

export function createCustomMetricsApi(options: FakeCustomMetricsOptions = {}, env: { role: Role }) {
  const state = {
    metrics: options.metrics ?? [],
    defaultHidden: options.defaultHidden ?? [],
    version: 1,
    puts: [] as { metrics?: CustomMetric[]; defaultHidden?: string[]; ifMatch: string | null }[],
  }
  const limits = { metrics: 50, matchers: 5, labels: 6, seriesPerSubject: 200, defaultHidden: 500 }
  const etag = () => `"v${String(state.version)}"`
  const body = (): CustomMetricsSetting => ({
    version: 1,
    metrics: state.metrics,
    defaultHidden: state.defaultHidden,
    skipped: options.skipped ?? [],
    etag: etag(),
    updatedAt: state.version > 1 ? '2026-11-07T10:00:00.000Z' : null,
    limits,
  })

  function handle(method: string, path: string, req: unknown, ifMatch: string | null): Response | null {
    if (!path.startsWith('/settings/metrics')) return null
    const engineer = env.role === 'engineer' || env.role === 'admin'
    if (!engineer) return problem(403, 'engineer or admin only')
    if (path === '/settings/metrics/families' && method === 'GET') {
      const out: FamiliesResponse = { families: options.families ?? FAKE_FAMILIES, scopes: options.scopes ?? FAKE_SCOPES, limits }
      return Response.json(out)
    }
    if (path === '/settings/metrics/preview' && method === 'POST') {
      if (env.role !== 'admin') return problem(403, 'admin only')
      const n = options.previewSeries ?? 3
      return Response.json({ series: n, known: true, limit: 200, ok: n <= 200 })
    }
    if (path !== '/settings/metrics') return null
    if (method === 'GET') return options.failGet ? problem(options.failGet, 'could not read the settings') : Response.json(body(), { headers: { ETag: etag() } })
    if (method === 'PUT') {
      if (env.role !== 'admin') return problem(403, 'admin only')
      const b = req as { metrics?: CustomMetric[]; defaultHidden?: string[] }
      state.puts.push({ ...b, ifMatch })
      if (ifMatch !== null && ifMatch !== etag()) return problem(412, 'the custom metrics changed since you read them')
      if (b.metrics) {
        const seen = new Set<string>()
        for (const [i, m] of b.metrics.entries()) {
          if (seen.has(m.id)) return problem(422, 'some custom metrics are not valid', [{ field: `metrics[${String(i)}].id`, code: 'invalid', message: 'this id is used twice' }])
          seen.add(m.id)
          if (m.family === 'alarms_active_gauge') return problem(422, 'some custom metrics are not valid', [{ field: `metrics[${String(i)}].family`, code: 'invalid', message: 'this family cannot be used: alarms have their own pages' }])
          if ((options.previewSeries ?? 3) > 200) return problem(422, 'a custom metric returns too many series', [{ field: `metrics[${String(i)}].labels`, code: 'invalid', message: 'this metric would return 201 series for one block; the limit is 200.' }])
        }
        state.metrics = b.metrics
      }
      if (b.defaultHidden) state.defaultHidden = b.defaultHidden
      state.version++
      return Response.json(body(), { headers: { ETag: etag() } })
    }
    return null
  }

  return { handle, state }
}

export type FakeCustomMetricsApi = ReturnType<typeof createCustomMetricsApi>
