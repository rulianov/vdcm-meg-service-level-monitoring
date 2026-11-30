import type {
  BulkResult,
  EnableRequest,
  Readiness,
  ReadinessItem,
  ReadinessItemState,
  ReadinessState,
  RunItem,
  RunItemStatus,
  RunResult,
} from '@/api/readiness'
import { ITEM_LABEL, READINESS_ITEMS } from '@/api/readiness'
import type { Role } from '@/domain/roles'

/*
 * Monitoring-readiness part of the fake monitor API (tests only): `GET /vdcms/{id}/readiness`, `POST .../readiness/check`,
 * `POST .../readiness/enable` and `POST /vdcms/readiness/enable`. It mirrors internal/readiness/http.go: viewers get the
 * summary, engineers the details and the switch-on of thumbnails and metrics, alarms need an administrator (except for a
 * dry run), the reason is 3..500 characters, confirm is required unless it is a dry run, a refusal is a 409 with the code
 * in `errors[0].code`. A real run flips the item to `ok`, a check only reports `planned`.
 */

const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export interface FakeReadinessOptions {
  /** Item states by vDCM id. A vDCM that is not listed has everything on. */
  states?: Record<string, Partial<Record<ReadinessItem, ReadinessState>>>
  /** vDCM ids that cannot be switched on, with the reason code (`vdcm_disabled`, `rest_down`, `no_privileged_credential`, `busy`). */
  cannotEnable?: Record<string, string>
  /** Status a real run reports for an item that was off, by `vdcmId/item`; default `done`. */
  statuses?: Record<string, RunItemStatus>
  /** Answer the readiness read with this status. */
  failReadWith?: number
  /** Answer a check with this status. */
  failCheckWith?: number
  /** Answer a switch-on with this problem status. */
  failRunWith?: number
}

export interface RecordedRun {
  vdcmIds: string[]
  body: EnableRequest
}

const REASONS: Record<ReadinessItem, string> = {
  alarms: '5 of 10 required alarms are off or not sent northbound, so the monitor never sees them.',
  thumbnails: 'The thumbnail service is switched off on the device, so the monitor can show no pictures of its streams.',
  metrics: 'The REST metric calls (/metrics/system, /metrics/application) answer 409 while ApiMetricsMode is Disabled.',
}

const CHANGES: Record<ReadinessItem, string> = {
  alarms: 'alarm settings: set enable and enableNorthbound on 5 alarm(s) (PATCH /api/v2/AlarmSettings/...)',
  thumbnails: 'PATCH /api/v2/AppSettings/Node/Configuration/Thumbnail {"thumbnail":{"enable":true}}',
  metrics: 'PATCH /api/RestConfig {"ApiMetricsMode":"DataPreloadAndParse"}',
}

export function createReadinessApi(
  options: FakeReadinessOptions = {},
  env: { role: Role; unauthorized: () => boolean; vdcm: (id: string) => { id: string; name: string; mgmtHost: string; enabled: boolean } | undefined },
) {
  const states = new Map<string, Record<ReadinessItem, ReadinessState>>()
  const stateOf = (id: string) => {
    let s = states.get(id)
    if (!s) {
      s = { alarms: 'ok', thumbnails: 'ok', metrics: 'ok', ...options.states?.[id] }
      states.set(id, s)
    }
    return s
  }
  const runs: RecordedRun[] = []
  const checks: string[] = []
  const isEngineer = env.role === 'engineer' || env.role === 'admin'

  function readiness(id: string, detailed: boolean): Readiness | undefined {
    const v = env.vdcm(id)
    if (!v) return undefined
    const s = stateOf(id)
    const refusal = options.cannotEnable?.[id]
    const items: ReadinessItemState[] = READINESS_ITEMS.map((item) => ({
      item,
      label: ITEM_LABEL[item],
      state: s[item],
      ...(detailed && s[item] === 'needs_enable' && { reasonCode: `${item}_off`, reason: REASONS[item], change: CHANGES[item], current: item === 'metrics' ? 'ApiMetricsMode = Disabled' : 'off' }),
      ...(detailed && s[item] === 'unknown' && { reasonCode: 'never_checked', reason: `The ${item} setting has not been read yet. Use Check now.` }),
      source: s[item] === 'unknown' ? 'none' : 'audit',
      checkedAt: s[item] === 'unknown' ? null : '2026-11-06T11:00:00.000Z',
    }))
    const overall: ReadinessState = items.some((i) => i.state === 'needs_enable') ? 'needs_enable' : items.some((i) => i.state === 'unknown') ? 'unknown' : 'ok'
    return {
      vdcm: { ...v, ...(detailed && { hasPrivilegedCredential: refusal !== 'no_privileged_credential' }) },
      overall,
      canEnable: detailed && refusal === undefined,
      ...(detailed && refusal !== undefined && { canEnableCode: refusal, canEnableReason: `cannot enable: ${refusal}` }),
      items,
      checked: false,
    }
  }

  function run(id: string, body: EnableRequest): RunResult {
    const v = env.vdcm(id)
    const ref = { id, name: v?.name ?? '', mgmtHost: v?.mgmtHost ?? '', enabled: v?.enabled ?? false }
    if (!v) return { vdcm: ref, dryRun: body.dryRun === true, status: 'refused', refused: { code: 'not_found', message: 'No such device.' }, items: [] }
    const refusal = options.cannotEnable?.[id]
    if (refusal !== undefined) {
      return { vdcm: ref, dryRun: body.dryRun === true, status: 'refused', refused: { code: refusal, message: `cannot enable: ${refusal}` }, items: [] }
    }
    const dry = body.dryRun === true
    const s = stateOf(id)
    const items: RunItem[] = READINESS_ITEMS.filter((i) => body.items.includes(i)).map((item) => {
      if (s[item] !== 'needs_enable') {
        return { item, label: ITEM_LABEL[item], status: 'unchanged', message: `${ITEM_LABEL[item]} is already on.`, before: 'on', after: 'on' }
      }
      const status: RunItemStatus = dry ? 'planned' : (options.statuses?.[`${id}/${item}`] ?? 'done')
      if (status === 'done') s[item] = 'ok'
      return {
        item,
        label: ITEM_LABEL[item],
        status,
        message: dry ? `Would switch ${item} on.` : status === 'done' ? `${ITEM_LABEL[item]} switched on and confirmed by reading it back.` : status === 'unverified' ? 'The device accepted the write but did not show the new value when read back.' : 'Not switched on: the device answered HTTP 403.',
        before: 'off',
        after: status === 'done' ? 'on' : 'off',
        ...(item === 'alarms' && { changes: [{ scope: 'xgress', name: 'TS Loss', before: 'off', after: status === 'done' ? 'enabled and sent northbound' : 'off' }] }),
      }
    })
    const rank = (x: RunItemStatus) => (x === 'failed' ? 4 : x === 'unverified' ? 3 : x === 'done' || x === 'planned' ? 2 : 1)
    const status = items.reduce<RunItemStatus>((w, i) => (rank(i.status) > rank(w) ? i.status : w), 'unchanged')
    return { vdcm: ref, dryRun: dry, status, items, ...(!dry && { readiness: readiness(id, true) }) }
  }

  function validate(body: Partial<EnableRequest>, mine: Role): Response | undefined {
    const reason = (body.reason ?? '').trim()
    const items = body.items ?? []
    if (items.length === 0) return problem(422, 'invalid request', [{ field: 'items', code: 'invalid', message: 'choose at least one of alarms, thumbnails, metrics' }])
    if (reason.length < 3) return problem(422, 'invalid request', [{ field: 'reason', code: 'invalid', message: 'give the reason (at least 3 characters); it goes to the audit log' }])
    if (body.dryRun !== true && body.confirm !== true) return problem(422, 'invalid request', [{ field: 'confirm', code: 'invalid', message: 'send confirm: true to switch the settings on' }])
    if (items.includes('alarms') && body.dryRun !== true && mine !== 'admin') {
      return problem(403, 'switching alarm settings on needs the administrator role', [{ field: 'items', code: 'admin_required', message: 'needs the administrator role' }])
    }
    return undefined
  }

  return {
    /** Every accepted switch-on or check only, in order. */
    get runs() {
      return runs
    },
    /** vDCM ids a live check was made for. */
    get checks() {
      return checks
    },
    stateOf: (id: string) => ({ ...stateOf(id) }),
    handle(method: string, path: string, _query: URLSearchParams, body: unknown): Response | null {
      const seg = path.split('/').filter(Boolean)
      if (seg[0] !== 'vdcms') return null
      if (method === 'POST' && seg.length === 3 && seg[1] === 'readiness' && seg[2] === 'enable') {
        if (env.unauthorized()) return problem(401, 'sign in')
        if (!isEngineer) return problem(403, 'engineer role required')
        const req = (body ?? {}) as Partial<EnableRequest> & { vdcmIds?: string[] }
        const bad = validate(req, env.role)
        if (bad) return bad
        const ids = req.vdcmIds ?? []
        if (ids.length === 0 || ids.length > 50) return problem(422, 'invalid request', [{ field: 'vdcmIds', code: 'invalid', message: 'choose between 1 and 50 devices' }])
        if (options.failRunWith !== undefined) return problem(options.failRunWith, 'the call could not be run')
        runs.push({ vdcmIds: ids, body: req as EnableRequest })
        const results = ids.map((id) => run(id, req as EnableRequest))
        const totals = { vdcms: results.length, done: 0, unchanged: 0, planned: 0, failed: 0, unverified: 0, refused: 0 }
        for (const r of results) totals[r.status === 'refused' ? 'refused' : r.status] += 1
        const out: BulkResult = { dryRun: req.dryRun === true, items: req.items ?? [], results, totals }
        return Response.json(out, { status: totals.failed + totals.unverified > 0 ? 207 : 200 })
      }
      if (seg[2] !== 'readiness' || seg[1] === undefined) return null
      const id = decodeURIComponent(seg[1])
      if (env.unauthorized()) return problem(401, 'sign in')
      if (method === 'GET' && seg.length === 3) {
        if (options.failReadWith !== undefined) return problem(options.failReadWith, 'could not read the readiness of the device')
        const r = readiness(id, isEngineer)
        return r ? Response.json(r) : problem(404, 'no such device')
      }
      if (method === 'POST' && seg.length === 4 && seg[3] === 'check') {
        if (!isEngineer) return problem(403, 'engineer role required')
        if (options.failCheckWith !== undefined) return problem(options.failCheckWith, 'the device cannot be reached')
        const r = readiness(id, true)
        if (!r) return problem(404, 'no such device')
        checks.push(id)
        return Response.json({ ...r, checked: true, items: r.items.map((i) => ({ ...i, source: i.source === 'none' ? 'none' : 'live' })) })
      }
      if (method === 'POST' && seg.length === 4 && seg[3] === 'enable') {
        if (!isEngineer) return problem(403, 'engineer role required')
        const req = (body ?? {}) as Partial<EnableRequest>
        const bad = validate(req, env.role)
        if (bad) return bad
        if (!env.vdcm(id)) return problem(404, 'no such device')
        if (options.failRunWith !== undefined) return problem(options.failRunWith, 'another switch-on or audit of this device is running')
        const refusal = options.cannotEnable?.[id]
        if (refusal !== undefined) return problem(409, `cannot enable: ${refusal}`, [{ field: 'vdcm', code: refusal, message: `cannot enable: ${refusal}` }])
        runs.push({ vdcmIds: [id], body: req as EnableRequest })
        const result = run(id, req as EnableRequest)
        return Response.json(result, { status: result.status === 'failed' || result.status === 'unverified' ? 207 : 200 })
      }
      return null
    },
  }
}
