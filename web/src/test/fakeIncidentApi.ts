import type { AlarmItem, CommentItem } from '@/api/alarms'
import type { Incident, IncidentDetail } from '@/api/incidents'
import { hasRole, type Role } from '@/domain/roles'
import { textFilter } from './textFilter'

/*
 * Incident part of the fake monitor API (tests only): `/incidents`, and acknowledge and comments on alarms
 * (internal/query/incidents.go). Acknowledging changes the shared alarm objects, so that every view that shows
 * the same alarm agrees afterwards, as it does with the real server.
 */

const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

const SEVERITY_RANK: Record<string, number> = { critical: 0, major: 1, minor: 2, warning: 3, info: 4 }

export interface FakeIncidentOptions {
  /** Bulk acknowledge requests that succeed before one answers 500 (to test a batch that is cut off). */
  failBulkAfter?: number
  /** Most items an acknowledge-by-filter may touch, like the server's limit (default 1000). */
  matchLimit?: number
  /** Incidents with everything the detail shows; the list is derived from them. */
  incidents?: IncidentDetail[]
  /** Comments on alarms, by alarm id. */
  alarmComments?: Record<string, CommentItem[]>
  /** Answer every `DELETE /alarms/{id}` of an existing alarm with this error (to test the failure path). */
  failDelete?: { status: number; detail: string }
  /** Bulk delete requests (`POST /alarms/delete`) that succeed before one answers this error (to test a batch that is cut off). */
  failBulkDeleteAfter?: number
  /** Answer the bulk delete of these alarm ids with `status: "error"` and this message, leaving the alarm in place. */
  failBulkDeleteIds?: Record<string, string>
}

export function createIncidentApi(
  options: FakeIncidentOptions = {},
  env: {
    role: Role
    alarms: () => AlarmItem[]
    alarmsOfService?: () => Record<string, string[]> | undefined
    unauthorized: () => boolean
    user?: string
    now?: () => string
  },
) {
  const incidents = options.incidents ?? []
  const comments = new Map<string, CommentItem[]>(Object.entries(structuredClone(options.alarmComments ?? {})))
  let nextComment = 1
  const user = env.user ?? 'alice'
  const now = env.now ?? (() => '2026-11-05T21:10:00.000Z')

  const summary = (d: IncidentDetail): Incident => ({ ...d.incident, affectedServices: { count: d.services.length, items: d.services.slice(0, 5) } })
  const find = (id: string) => incidents.find((d) => d.incident.id === id)
  const activeAlarms = (d: IncidentDetail) => [d.rootAlarm, ...d.consequential.flatMap((g) => g.alarms)].filter((a): a is AlarmItem => a !== null)
  const setAck = (d: IncidentDetail, ack: Incident['ack']) => {
    d.incident.ack = ack
    d.incident.state = ack ? 'acknowledged' : 'open'
    // The same alarms are in the alarm list: change those objects too.
    for (const member of activeAlarms(d)) {
      const shared = env.alarms().find((a) => a.id === member.id)
      for (const a of [member, shared]) {
        if (!a) continue
        if (ack) a.ack = { by: ack.by, at: ack.at, ...(ack.comment && { comment: ack.comment }), stale: false }
        else delete a.ack
      }
    }
  }

  let bulkRequests = 0
  let bulkDeleteRequests = 0
  type BulkStatus = 'acknowledged' | 'already_acknowledged' | 'ended' | 'not_found'
  const bulkAnswer = (items: { id: string; status: BulkStatus; message?: string }[], extra: object = {}) =>
    Response.json({
      results: items,
      counts: {
        requested: items.length,
        acknowledged: items.filter((i) => i.status === 'acknowledged').length,
        alreadyAcknowledged: items.filter((i) => i.status === 'already_acknowledged').length,
        ended: items.filter((i) => i.status === 'ended').length,
        notFound: items.filter((i) => i.status === 'not_found').length,
      },
      acknowledged: items.filter((i) => i.status === 'acknowledged').map((i) => i.id),
      alreadyAcknowledged: items.filter((i) => i.status === 'already_acknowledged').map((i) => i.id),
      skipped: items.filter((i) => i.status === 'ended' || i.status === 'not_found').map((i) => i.id),
      ...extra,
    })
  const ackIncidentIds = (ids: string[], comment: string | undefined) =>
    [...new Set(ids)].map((id) => {
      const d = find(id)
      if (!d) return { id, status: 'not_found' as const, message: 'no such incident' }
      if (d.incident.state === 'resolved') return { id, status: 'ended' as const, message: 'the incident is resolved' }
      if (d.incident.state === 'acknowledged' && !d.incident.ack?.stale) return { id, status: 'already_acknowledged' as const }
      setAck(d, { by: user, at: now(), ...(comment && { comment }), stale: false })
      return { id, status: 'acknowledged' as const }
    })
  const ackAlarmIds = (ids: string[], comment: string | undefined) =>
    [...new Set(ids)].map((id) => {
      const a = env.alarms().find((x) => x.id === id)
      if (!a) return { id, status: 'not_found' as const, message: 'no such alarm' }
      if (a.state === 'cleared') return { id, status: 'ended' as const, message: 'the alarm has cleared' }
      if (a.ack) return { id, status: 'already_acknowledged' as const }
      a.ack = { by: user, at: now(), ...(comment && { comment }), stale: false }
      return { id, status: 'acknowledged' as const }
    })
  /** Open incidents / alarms an acknowledge-by-filter would touch now. */
  const matchingIncidents = (f: Record<string, string[]>) =>
    incidents.filter((d) => {
      const i = d.incident
      const st = f.state?.[0] ?? 'open'
      return (
        (i.state === 'open' || (i.state === 'acknowledged' && i.ack?.stale === true)) &&
        (st === 'all' || st === 'open' || i.state === st) &&
        (!f.severity?.length || f.severity.includes(i.severity)) &&
        (!f.vdcmId?.[0] || i.root.subject.vdcmId === f.vdcmId[0]) &&
        (!f.serviceId?.[0] || d.services.some((s) => s.serviceId === f.serviceId?.[0])) &&
        (f.acknowledged?.[0] === undefined || (f.acknowledged[0] === 'true') === (i.ack !== undefined))
      )
    })
  const matchingAlarms = (f: Record<string, string[]>) => {
    const st = f.state?.[0] ?? 'open'
    return env.alarms().filter(
      (a) =>
        a.state !== 'cleared' &&
        !a.ack &&
        (st === 'all' || (st === 'open' ? a.state !== 'soaking' : a.state === st)) &&
        (!f.severity?.length || f.severity.includes(a.severity)) &&
        (!f.vdcmId?.[0] || a.subject.vdcmId === f.vdcmId[0]) &&
        (!f.serviceId?.[0] || env.alarmsOfService?.()?.[a.id]?.includes(f.serviceId[0])) &&
        (f.bound?.[0] === undefined || (f.bound[0] === 'true') === Boolean(a.subject.entityId)) &&
        (!f.to?.[0] || Date.parse(a.openedAt) <= Date.parse(f.to[0])) &&
        (!f.from?.[0] || a.clearedAt === undefined || Date.parse(a.clearedAt) >= Date.parse(f.from[0])) &&
        (f.q?.[0] === undefined || `${a.name} ${a.subject.label} ${a.subject.vdcmName}`.toLowerCase().includes(f.q[0].toLowerCase())),
    )
  }
  const matchingKnown = ['state', 'severity', 'vdcmId', 'serviceId', 'acknowledged', 'bound', 'from', 'to', 'q']
  const limit = options.matchLimit ?? 1000

  return {
    alarmComments: (alarmId: string) => comments.get(alarmId) ?? [],
    handle(method: string, path: string, query: URLSearchParams, body: unknown): Response | null {
      const seg = path.split('/').filter(Boolean)
      const isIncidents = seg[0] === 'incidents'
      const isAlarmAction = seg[0] === 'alarms' && seg.length === 3 && (seg[2] === 'ack' || seg[2] === 'comments')
      const isAlarmBulk = seg[0] === 'alarms' && seg.length === 2 && (seg[1] === 'ack' || seg[1] === 'ack-matching') && method === 'POST'
      const isAlarmDelete = seg[0] === 'alarms' && seg.length === 2 && method === 'DELETE'
      const isAlarmBulkDelete = seg[0] === 'alarms' && seg.length === 2 && seg[1] === 'delete' && method === 'POST'
      if (!isIncidents && !isAlarmAction && !isAlarmBulk && !isAlarmDelete && !isAlarmBulkDelete) return null
      if (env.unauthorized()) return problem(401, 'sign in')
      if (isAlarmBulkDelete) {
        // `POST /alarms/delete` {ids, reraise?}: engineer and above, 1 to 200 ids, every id answered on its own.
        if (!hasRole(env.role, 'engineer')) return problem(403, 'forbidden')
        const b = (body ?? {}) as { ids?: string[]; reraise?: string }
        const ids = b.ids ?? []
        if (ids.length < 1 || ids.length > 200) return problem(422, 'ids must hold between 1 and 200', [{ field: 'ids', code: 'invalid', message: '1 to 200 IDs' }])
        const reraise = b.reraise ?? 'hold'
        if (reraise !== 'hold' && reraise !== 'allow') return problem(422, 'reraise must be hold or allow', [{ field: 'reraise', code: 'invalid', message: 'hold or allow' }])
        if (options.failBulkDeleteAfter !== undefined && bulkDeleteRequests >= options.failBulkDeleteAfter) return problem(500, 'could not delete the alarms')
        bulkDeleteRequests += 1
        const list = env.alarms()
        const results = [...new Set(ids)].map((id) => {
          const at = list.findIndex((a) => a.id === id)
          const alarm = list[at]
          if (!alarm) return { id, status: 'notFound' as const }
          const failure = options.failBulkDeleteIds?.[id]
          if (failure !== undefined) return { id, status: 'error' as const, wasState: alarm.state, message: failure }
          list.splice(at, 1)
          comments.delete(id)
          return { id, status: 'deleted' as const, wasState: alarm.state, held: ['open', 'soaking', 'flapping'].includes(alarm.state) && reraise === 'hold' }
        })
        return Response.json({
          results,
          counts: {
            requested: results.length,
            deleted: results.filter((r) => r.status === 'deleted').length,
            notFound: results.filter((r) => r.status === 'notFound').length,
            errors: results.filter((r) => r.status === 'error').length,
            held: results.filter((r) => 'held' in r && r.held).length,
          },
        })
      }
      if (isAlarmDelete) {
        // `DELETE /alarms/{id}?reraise=hold|allow`: engineer and above, any state. The alarm is removed from the shared list.
        if (!hasRole(env.role, 'engineer')) return problem(403, 'forbidden')
        const reraise = query.get('reraise') ?? 'hold'
        if (reraise !== 'hold' && reraise !== 'allow') return problem(422, 'reraise must be hold or allow', [{ field: 'reraise', code: 'invalid', message: 'hold or allow' }])
        const list = env.alarms()
        const at = list.findIndex((a) => a.id === seg[1])
        const alarm = list[at]
        if (!alarm) return problem(404, 'no such alarm')
        if (options.failDelete !== undefined) return problem(options.failDelete.status, options.failDelete.detail)
        list.splice(at, 1)
        comments.delete(alarm.id)
        return Response.json({
          id: alarm.id,
          deleted: true,
          held: alarm.state === 'open' && reraise === 'hold',
          wasState: alarm.state,
          incidentId: alarm.incidentId ?? null,
        })
      }
      const operator = hasRole(env.role, 'operator')

      if (isAlarmBulk || (isIncidents && seg.length === 2 && method === 'POST' && (seg[1] === 'ack' || seg[1] === 'ack-matching'))) {
        const kind = isAlarmBulk ? 'alarm' : 'incident'
        if (!operator) return problem(403, 'forbidden')
        const b = (body ?? {}) as {
          ids?: string[]
          comment?: string
          filter?: Record<string, string[]>
          dryRun?: boolean
          expectedCount?: number
          confirm?: string
        }
        if (seg[1] === 'ack') {
          const ids = b.ids ?? []
          if (ids.length < 1 || ids.length > 200) return problem(422, 'ids must hold between 1 and 200', [{ field: 'ids', code: 'invalid', message: '1 to 200 IDs' }])
          if (options.failBulkAfter !== undefined && bulkRequests >= options.failBulkAfter) return problem(500, 'could not acknowledge')
          bulkRequests += 1
          return bulkAnswer(kind === 'alarm' ? ackAlarmIds(ids, b.comment) : ackIncidentIds(ids, b.comment))
        }
        // ack-matching
        const filter = b.filter ?? {}
        const unknown = Object.keys(filter).find((k) => !matchingKnown.includes(k))
        if (unknown) return problem(422, `unknown filter ${unknown}`)
        const hits = kind === 'alarm' ? matchingAlarms(filter).map((a) => ({ id: a.id, title: a.name })) : matchingIncidents(filter).map((d) => ({ id: d.incident.id, title: d.incident.title }))
        if (b.dryRun) {
          return Response.json({ matching: hits.length, limit, tooMany: hits.length > limit, confirmPhrase: `ACK ${hits.length}`, sample: hits.slice(0, 5) })
        }
        if (b.expectedCount === undefined || b.expectedCount < 1) return problem(422, 'expectedCount is required')
        if (b.confirm !== `ACK ${b.expectedCount}`) return problem(422, `confirm must be exactly "ACK ${b.expectedCount}"`)
        if (hits.length > limit) return problem(422, `more than ${limit} match: narrow the filters`)
        if (hits.length !== b.expectedCount) {
          return new Response(JSON.stringify({ title: 'Conflict', status: 409, detail: `the filter matches ${hits.length} ${kind}s now, not ${b.expectedCount}: look at the preview again`, matching: hits.length }), {
            status: 409,
            headers: { 'Content-Type': 'application/problem+json' },
          })
        }
        const ids = hits.map((h) => h.id)
        return bulkAnswer(kind === 'alarm' ? ackAlarmIds(ids, b.comment) : ackIncidentIds(ids, b.comment), { matching: hits.length })
      }

      if (isAlarmAction) {
        const alarm = env.alarms().find((a) => a.id === seg[1])
        if (!alarm) return problem(404, 'no such alarm')
        if (seg[2] === 'comments') {
          if (method === 'GET') return Response.json({ items: comments.get(alarm.id) ?? [], total: (comments.get(alarm.id) ?? []).length })
          if (!operator) return problem(403, 'forbidden')
          const text = ((body as { text?: string } | undefined)?.text ?? '').trim()
          if (text === '') return problem(422, 'the comment is empty', [{ field: 'text', code: 'required', message: 'write something' }])
          const c: CommentItem = { id: `c${nextComment++}`, author: user, text, at: now(), alarmId: alarm.id }
          comments.set(alarm.id, [...(comments.get(alarm.id) ?? []), c])
          return Response.json(c, { status: 201 })
        }
        if (!operator) return problem(403, 'forbidden')
        if (alarm.state === 'cleared') return problem(409, 'the alarm has cleared')
        if (method === 'POST') {
          const comment = (body as { comment?: string } | undefined)?.comment
          alarm.ack = { by: user, at: now(), ...(comment && { comment }), stale: false }
          return Response.json(alarm)
        }
        if (method === 'DELETE') {
          if (!alarm.ack) return problem(409, 'the alarm is not acknowledged')
          delete alarm.ack
          return Response.json(alarm)
        }
        return problem(405, 'method not allowed')
      }

      // /incidents
      if (seg.length === 1 && method === 'GET') {
        const st = query.get('state') ?? 'open'
        if (!['open', 'acknowledged', 'resolved', 'all'].includes(st)) return problem(400, 'state must be open, acknowledged, resolved or all')
        const sev = query.getAll('severity')
        const from = query.get('from')
        const to = query.get('to')
        for (const [name, v] of [['from', from], ['to', to]] as const) {
          if (v !== null && Number.isNaN(Date.parse(v))) return problem(400, `${name} must be an RFC 3339 time`)
        }
        if (from !== null && to !== null && Date.parse(from) > Date.parse(to)) return problem(400, 'from must not be after to')
        // Like the server: every word of q has to be found in the title, the root cause, its vDCM or an affected service.
        const text = textFilter(query)
        if (text.problem) return problem(400, text.problem)
        const textOf = (i: Incident) =>
          [i.title, i.root.name, i.root.subject.label, i.root.subject.vdcmName, ...(find(i.id)?.services.map((s) => s.name) ?? [])].join(' ')
        const items = incidents
          .map(summary)
          .filter(
            (i) =>
              // From / to: open at any time in the range (API_SPEC §3.4).
              (to === null || Date.parse(i.openedAt) <= Date.parse(to)) &&
              (from === null || i.resolvedAt === undefined || Date.parse(i.resolvedAt) >= Date.parse(from)) &&
              text.matchesAll(textOf(i)) &&
              text.matchesNames(i.root.name, i.title) &&
              (st === 'all' || (st === 'open' ? i.state !== 'resolved' : i.state === st)) &&
              (sev.length === 0 || sev.includes(i.severity)) &&
              (!query.get('vdcmId') || i.root.subject.vdcmId === query.get('vdcmId')) &&
              (!query.get('serviceId') || find(i.id)?.services.some((s) => s.serviceId === query.get('serviceId'))) &&
              (query.get('acknowledged') === null || (query.get('acknowledged') === 'true') === (i.ack !== undefined)),
          )
          .sort((a, b) => (SEVERITY_RANK[a.severity] ?? 9) - (SEVERITY_RANK[b.severity] ?? 9) || b.openedAt.localeCompare(a.openedAt))
        // Like the server: pages of `limit` (100) from the offset in `cursor`.
        const limit = Math.min(Number(query.get('limit')) || 100, 500)
        const off = Math.max(Number(query.get('cursor')) || 0, 0)
        const slice = items.slice(off, off + limit)
        return Response.json({ items: slice, total: items.length, ...(off + slice.length < items.length && { nextCursor: String(off + slice.length) }) })
      }
      const d = find(seg[1] ?? '')
      if (!d) return problem(404, 'no such incident')
      if (seg.length === 2 && method === 'GET') {
        return Response.json({ ...d, incident: summary(d), services: d.services })
      }
      if (seg.length === 3 && seg[2] === 'services' && method === 'GET') return Response.json({ items: d.services, total: d.services.length })
      if (!operator) return problem(403, 'forbidden')
      if (seg[2] === 'ack' && method === 'POST') {
        if (d.incident.state === 'resolved') return problem(409, 'the incident is resolved')
        const comment = (body as { comment?: string } | undefined)?.comment
        setAck(d, { by: user, at: now(), ...(comment && { comment }), stale: false })
        d.timeline.push({ at: now(), kind: 'ack', text: comment ? `Acknowledged: ${comment}` : 'Acknowledged', actor: user })
        return Response.json(summary(d))
      }
      if (seg[2] === 'ack' && method === 'DELETE') {
        if (d.incident.state !== 'acknowledged') return problem(409, 'the incident is not acknowledged')
        setAck(d, undefined)
        return Response.json(summary(d))
      }
      if (seg[2] === 'comments' && method === 'POST') {
        const text = ((body as { text?: string } | undefined)?.text ?? '').trim()
        if (text === '') return problem(422, 'the comment is empty', [{ field: 'text', code: 'required', message: 'write something' }])
        const c: CommentItem = { id: `ic${nextComment++}`, author: user, text, at: now() }
        d.comments.push(c)
        d.timeline.push({ at: c.at, kind: 'comment', text, actor: user })
        return Response.json(c, { status: 201 })
      }
      return problem(404, 'not found')
    },
  }
}
