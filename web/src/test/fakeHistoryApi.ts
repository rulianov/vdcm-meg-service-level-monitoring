import type {
  AvailabilityReport,
  AvailabilityRow,
  FailoversReport,
  GroupBy,
  Offender,
  Timeline,
  TimelineItem,
  TimelineBand,
  TopOffendersReport,
  FailoverService,
  FailoverEvent,
} from '@/api/history'
import { TIMELINE_KINDS } from '@/api/history'

/*
 * History part of the fake monitor API (tests only): `GET /services/{id}/timeline` and
 * `GET /reports/{availability,top-offenders,failovers}`. It mirrors internal/timeline and
 * internal/reports: filters, newest first, cursor paging, 400 for a bad kind or group, 404 for an
 * unknown service.
 */

const problem = (status: number, detail: string) =>
  new Response(JSON.stringify({ title: String(status), status, detail }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export interface FakeServiceHistory {
  items: TimelineItem[]
  bands?: TimelineBand[]
  collectingSince?: string | null
  notes?: string[]
}

export interface FakeHistoryOptions {
  /** Timeline by service id. A service that is not listed answers 404. */
  timelines?: Record<string, FakeServiceHistory>
  availability?: Partial<Record<GroupBy, AvailabilityRow[]>>
  offenders?: Offender[]
  failovers?: { items: FailoverService[]; events: FailoverEvent[] }
  notes?: string[]
  /** Answer the report routes with this status instead of the report. */
  failReportsWith?: number
  /** Never answer the timeline route: the panel stays in its loading state. */
  hangTimeline?: boolean
}

export function createHistoryApi(options: FakeHistoryOptions = {}, env: { unauthorized: () => boolean } = { unauthorized: () => false }) {
  function timeline(id: string, query: URLSearchParams): Response {
    const history = options.timelines?.[id]
    if (!history) return problem(404, 'no such service')
    const kinds = query.getAll('kind').flatMap((k) => k.split(','))
    const bad = kinds.find((k) => !(TIMELINE_KINDS as readonly string[]).includes(k))
    if (bad !== undefined) return problem(400, `unknown kind ${bad}`)
    const sev = query.getAll('severity')
    const q = query.get('q')?.toLowerCase()
    const items = history.items
      .filter(
        (it) =>
          (kinds.length === 0 || kinds.includes(it.kind)) &&
          (sev.length === 0 || (it.severity !== undefined && sev.includes(it.severity))) &&
          (!q || [it.title, it.detail ?? '', it.entity ?? '', it.vdcmName ?? ''].some((t) => t.toLowerCase().includes(q))),
      )
      .sort((a, b) => b.at.localeCompare(a.at) || a.id.localeCompare(b.id))
    const limit = Math.min(Number(query.get('limit')) || 200, 1000)
    const off = Math.max(Number(query.get('cursor')) || 0, 0)
    const slice = items.slice(off, off + limit)
    const body: Timeline = {
      from: query.get('from') ?? '',
      to: query.get('to') ?? '',
      items: slice,
      total: items.length,
      ...(off + slice.length < items.length && { nextCursor: String(off + slice.length) }),
      bands: history.bands ?? [],
      collectingSince: history.collectingSince ?? null,
      notes: history.notes ?? [],
    }
    return Response.json(body)
  }

  function totals(rows: AvailabilityRow[]): AvailabilityRow {
    const sum = (f: (r: AvailabilityRow) => number) => rows.reduce((a, r) => a + f(r), 0)
    const up = sum((r) => r.okSeconds + r.warningSeconds)
    const down = sum((r) => r.alarmSeconds)
    return {
      key: '',
      name: 'All',
      count: rows.length,
      availability: up + down > 0 ? up / (up + down) : null,
      hasData: rows.some((r) => r.hasData),
      collectingSince: null,
      periodSeconds: Math.max(0, ...rows.map((r) => r.periodSeconds)),
      monitoredSeconds: sum((r) => r.monitoredSeconds),
      coverage: 1,
      okSeconds: sum((r) => r.okSeconds),
      warningSeconds: sum((r) => r.warningSeconds),
      alarmSeconds: down,
      unknownSeconds: sum((r) => r.unknownSeconds),
      maintenanceSeconds: sum((r) => r.maintenanceSeconds),
      unmonitoredSeconds: sum((r) => r.unmonitoredSeconds),
      outages: sum((r) => r.outages),
      outageSeconds: down,
      longestOutageSeconds: Math.max(0, ...rows.map((r) => r.longestOutageSeconds)),
      restored: sum((r) => r.restored),
      mttrSeconds: null,
      failovers: sum((r) => r.failovers),
      incidents: sum((r) => r.incidents),
      worstIncidents: [],
      erroredSeconds: null,
    }
  }

  return {
    handle(method: string, path: string, query: URLSearchParams): Response | null {
      const seg = path.split('/').filter(Boolean)
      const isTimeline = seg[0] === 'services' && seg.length === 3 && seg[2] === 'timeline'
      const isReport = seg[0] === 'reports' && seg.length === 2
      if (method !== 'GET' || !(isTimeline || isReport)) return null
      if (env.unauthorized()) return problem(401, 'sign in')
      if (isTimeline)
        return options.hangTimeline ? new Response(new Promise<never>(() => undefined) as never) : timeline(seg[1] ?? '', query)
      if (options.failReportsWith !== undefined) return problem(options.failReportsWith, 'the report could not be built')
      const from = query.get('from') ?? ''
      const to = query.get('to') ?? ''
      const notes = options.notes ?? []
      switch (seg[1]) {
        case 'availability': {
          const by = (query.get('groupBy') ?? 'service') as GroupBy
          if (!['service', 'tag', 'deviceTag', 'haGroup', 'vdcm'].includes(by)) return problem(400, 'groupBy must be service, tag, deviceTag, haGroup or vdcm')
          const q = query.get('q')?.toLowerCase()
          const items = (options.availability?.[by] ?? []).filter((r) => !q || r.name.toLowerCase().includes(q))
          const body: AvailabilityReport = {
            from,
            to,
            groupBy: by,
            policy: {
              includeMaintenance: query.get('includeMaintenance') === 'true',
              unknownAsDown: query.get('unknownAsDown') === 'true',
            },
            items,
            total: items.length,
            totals: totals(items),
            collectingSince: null,
            notes,
          }
          return Response.json(body)
        }
        case 'top-offenders': {
          const by = query.get('by') === 'incidents' ? 'incidents' : 'downtime'
          const items = [...(options.offenders ?? [])].sort((a, b) =>
            by === 'incidents' ? b.incidents - a.incidents : b.downtimeSeconds - a.downtimeSeconds,
          )
          const body: TopOffendersReport = { from, to, by, items, notes }
          return Response.json(body)
        }
        case 'failovers': {
          const body: FailoversReport = { from, to, items: options.failovers?.items ?? [], events: options.failovers?.events ?? [], notes }
          return Response.json(body)
        }
        default:
          return problem(404, 'no such report')
      }
    },
  }
}
