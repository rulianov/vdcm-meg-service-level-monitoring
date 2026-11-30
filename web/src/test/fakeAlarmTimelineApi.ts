import type {
  AlarmApplicability,
  AlarmTimelineResponse,
  EtrGroup,
  TimelineAudit,
  TimelineInterval,
} from '@/api/alarmTimeline'

/*
 * Alarm-timeline part of the fake monitor API (tests only). It mirrors internal/alarmtimeline: viewer reads of
 * `GET /services/{id}/alarm-timeline` and `GET /vdcms/{id}/alarm-timeline`, 400 for a range that is empty or
 * longer than 366 days, and only the intervals that overlap [from, to) (an alarm that ended exactly at `from`
 * is outside, one that started exactly at `to` too).
 */

const problem = (status: number, detail: string) =>
  new Response(JSON.stringify({ title: String(status), status, detail }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

/** The ETR 290 catalogue as the server derives it from internal/alarm and the audit baseline. */
export function etrCatalogue(): EtrGroup[] {
  const alarm = (alarmId: number, name: string, priority: string, required = true) => ({ alarmId, name, priority, required })
  return [
    {
      key: 'p1',
      title: 'P1',
      description: 'ETR 290 priority 1: the stream cannot be decoded reliably',
      alarms: [alarm(2, 'Sync Byte Error', 'p1'), alarm(3, 'CC Error', 'p1'), alarm(9, 'PID Error', 'p1'), alarm(34, 'PAT Error', 'p1'), alarm(35, 'PMT Error', 'p1'), alarm(55, 'TS Loss', 'p1')],
    },
    {
      key: 'p2',
      title: 'P2',
      description: 'ETR 290 priority 2: the stream is decodable but degraded',
      alarms: [alarm(929, 'Transport Error', 'p2'), alarm(933, 'PTS Error', 'p2'), alarm(934, 'CAT Error', 'p2'), alarm(800, 'PTS Discontinuity', 'p2', false)],
    },
    {
      key: 'p3',
      title: 'P3',
      description: 'ETR 290 priority 3: application dependent errors',
      alarms: [alarm(32, 'Unreferenced Pid Error', 'p3')],
    },
  ]
}

const PRIORITY_OF: Record<number, string> = { 2: 'p1', 3: 'p1', 9: 'p1', 34: 'p1', 35: 'p1', 55: 'p1', 929: 'p2', 933: 'p2', 934: 'p2', 800: 'p2', 75: 'p2', 32: 'p3' }

let counter = 0

/** An interval with sensible defaults; `typeId` fills the priority the way the server does. Times are ISO strings or unix seconds. */
export function intervalFixture(
  patch: Partial<Omit<TimelineInterval, 'start' | 'end'>> & { start: string | number; end?: string | number | null },
): TimelineInterval {
  counter += 1
  const iso = (t: string | number) => (typeof t === 'number' ? new Date(t * 1000).toISOString() : t)
  const { start, end, ...rest } = patch
  const typeId = rest.typeId
  const priority = typeId !== undefined ? PRIORITY_OF[typeId] : undefined
  const name = rest.name ?? 'CC Error'
  const vdcmId = rest.vdcmId ?? 'a'
  const entityLabel = rest.entityLabel ?? 'Input A'
  return {
    alarmId: rest.alarmId ?? `al-${String(counter)}`,
    identity: rest.identity ?? `${vdcmId}|${name}|${entityLabel}`,
    name,
    severity: 'major',
    category: priority ? `etr290_${priority}` : 'other',
    vdcmId,
    vdcmName: rest.vdcmName ?? (vdcmId === 'a' ? 'Alpha' : vdcmId === 'b' ? 'Bravo' : vdcmId),
    entityId: 'e1',
    entityKind: 'source',
    entityLabel,
    state: end === null || end === undefined ? 'open' : 'cleared',
    flapCount: 0,
    activeSeconds: 0,
    ...(priority && { priority }),
    ...rest,
    start: iso(start),
    end: end === null || end === undefined ? null : iso(end),
  }
}

/**
 * The lab case from the user's complaint: one CC Error identity with three rows: two 1 s suppressed blips
 * (PIDs [1000] and [1000..1003]) and one 44 s alarm that flapped 12 times (PIDs 1000..1003), 120 s to 76 s before `now`.
 * It is three alarms (1 sustained, 2 brief), never four.
 */
export function labCcError(now: number): TimelineInterval[] {
  const same = { name: 'CC Error', typeId: 3, identity: 'XGRESS|3|1|0|1', vdcmId: 'a', entityLabel: 'Input A' }
  return [
    intervalFixture({ ...same, alarmId: 'blip1', pids: ['1000'], suppressed: true, start: now - 600, end: now - 599 }),
    intervalFixture({ ...same, alarmId: 'blip2', pids: ['1000', '1001', '1002', '1003'], suppressed: true, start: now - 300, end: now - 299 }),
    intervalFixture({ ...same, alarmId: 'long', pids: ['1000', '1001', '1002', '1003'], state: 'flapping', flapCount: 12, start: now - 120, end: now - 76 }),
  ]
}

/** The server's answer about PTS Discontinuity for a service, as `internal/alarmtimeline/applicability.go` words it. */
export function ptsApplicability(applies: AlarmApplicability['applies'], blocks: AlarmApplicability['blocks'] = [], reason?: string): AlarmApplicability {
  const processed = blocks.filter((b) => b.origin === 'processed').map((b) => b.label)
  const passed = blocks.filter((b) => b.origin === 'pass_through').map((b) => b.label)
  const text =
    reason ??
    {
      none: 'PTS Discontinuity applies to transcoded services only: this service is pass-through, so none is expected.',
      applies: `PTS Discontinuity applies to this service: it is transcoded in block ${processed.join(', ')}.`,
      partial: `PTS Discontinuity can only be raised where the service is transcoded (block ${processed.join(', ')}). Pass-through output ${passed.join(', ')} cannot raise it, so a quiet series says nothing about it.`,
      unknown: 'PTS Discontinuity applies to transcoded services only. This graph covers every service of the device, so an empty series says nothing about a pass-through service.',
    }[applies]
  return { alarmId: 800, name: 'PTS Discontinuity', priority: 'p2', rule: 'processed_only', applies, reason: text, blocks }
}

export interface FakeAlarmTimelineOptions {
  /** Applicability answer per subject id (default: none, as for a server that does not know). */
  applicability?: Record<string, AlarmApplicability[]>
  /** Intervals per service id or vDCM id. */
  intervals?: Record<string, TimelineInterval[]>
  /** Names of the services and vDCMs that exist (an id that is not here is a 404). Defaults to the ids in `intervals`. */
  names?: Record<string, string>
  /** Audit answer per subject id. */
  audit?: Record<string, TimelineAudit>
  /** Cut each answer to this many intervals and say so. */
  limit?: number
}

const overlaps = (i: TimelineInterval, from: number, to: number) => {
  const start = Date.parse(i.start) / 1000
  const end = i.end === null ? Infinity : Date.parse(i.end) / 1000
  return start < to && end > from
}

export function createAlarmTimelineApi(options: FakeAlarmTimelineOptions = {}, env: { unauthorized: () => boolean } = { unauthorized: () => false }) {
  const state = {
    /** Status of the endpoints; anything but 200 answers a problem. */
    status: 200,
  }
  const requests: { kind: 'service' | 'vdcm'; id: string; from: number; to: number }[] = []

  function handle(method: string, path: string, query: URLSearchParams): Response | null {
    const seg = path.split('/').filter(Boolean)
    if (seg.length !== 3 || seg[2] !== 'alarm-timeline' || (seg[0] !== 'services' && seg[0] !== 'vdcms') || method !== 'GET') return null
    if (env.unauthorized()) return problem(401, 'sign in')
    if (state.status !== 200) return problem(state.status, 'could not read the alarm timeline')
    const kind = seg[0] === 'services' ? 'service' : 'vdcm'
    const id = seg[1] ?? ''
    const known = options.names ?? Object.fromEntries(Object.keys(options.intervals ?? {}).map((k) => [k, k]))
    const name = known[id]
    const from = Number(query.get('from'))
    const to = Number(query.get('to'))
    if (!(from < to)) return problem(400, 'from must be before to')
    if (to - from > 366 * 24 * 3600) return problem(400, 'the range is limited to 8784h0m0s')
    requests.push({ kind, id, from, to })
    if (name === undefined && options.intervals !== undefined) return problem(404, 'no such service or device')
    const all = (options.intervals?.[id] ?? []).filter((i) => overlaps(i, from, to))
    const shown = options.limit !== undefined ? all.slice(0, options.limit) : all
    const now = Date.now() / 1000
    const withSeconds = shown.map((i) => {
      const s = Math.max(Date.parse(i.start) / 1000, from)
      const e = Math.min(i.end === null ? now : Date.parse(i.end) / 1000, to)
      return { ...i, activeSeconds: Math.max(0, Math.floor(e - s)) }
    })
    const body: AlarmTimelineResponse = {
      scope: { kind, id, name: name ?? id },
      from: new Date(from * 1000).toISOString(),
      to: new Date(to * 1000).toISOString(),
      generatedAt: new Date().toISOString(),
      intervals: withSeconds,
      total: all.length,
      truncated: shown.length < all.length,
      etr290: etrCatalogue(),
      audit: options.audit?.[id] ?? { available: true, profileName: 'ETR 290 baseline', vdcms: [] },
      applicability: options.applicability?.[id] ?? [],
    }
    return Response.json(body)
  }

  return { handle, state, requests }
}

export type FakeAlarmTimeline = ReturnType<typeof createAlarmTimelineApi>
