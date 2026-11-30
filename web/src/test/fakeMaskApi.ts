import type { DryRunResult, Mask, MaskInput, MaskPatch } from '@/api/masks'
import type {
  PurgeJob,
  PurgePlan,
  PurgeRequest,
  RetentionChange,
  RetentionResponse,
  RetentionRun,
  RetentionSetting,
} from '@/api/retention'
import type { Role } from '@/domain/roles'

/*
 * Alarm masks, retention and purge part of the fake monitor API (tests only). It mirrors internal/mask and
 * internal/retention: roles (engineer for masks, admin for retention and purge), validation of the same
 * fields, If-Match on the retention PUT (412 when stale), a purge that is a dry run unless `dryRun` is false,
 * and a typed confirmation that must equal the server's `confirmWith`.
 */

export function maskFixture(patch: Partial<Mask> & { id: string }): Mask {
  return {
    selector: { alarmId: 9, name: 'PID Error' },
    scope: { kind: 'vdcm', vdcmId: 'v1' },
    reason: 'known test feed',
    createdBy: 'alice',
    createdAt: '2026-11-05T10:00:00.000Z',
    updatedAt: '2026-11-05T10:00:00.000Z',
    expiresAt: null,
    enabled: true,
    hits: 0,
    lastHitAt: null,
    status: 'active',
    scopeRefs: { vdcmName: 'Edge 1' },
    ...patch,
  }
}

export function dryRunFixture(patch: Partial<DryRunResult> = {}): DryRunResult {
  return {
    scope: { kind: 'vdcm', entityCount: 4, vdcms: [{ id: 'v1', name: 'Edge 1', entities: 4, alarms: 2 }] },
    openAlarms: 2,
    alarms: [],
    entities: [{ entityId: 'e1', name: 'Source 25004', kind: 'source', vdcmId: 'v1', vdcmName: 'Edge 1', alarms: 2 }],
    ...patch,
  }
}

export function settingFixture(patch: Partial<RetentionSetting> & { key: string }): RetentionSetting {
  return {
    title: patch.key,
    description: `Data of ${patch.key}.`,
    group: 'alarms',
    days: 395,
    defaultDays: 395,
    minDays: 7,
    custom: false,
    updatedAt: null,
    ...patch,
  }
}

export interface FakeMaskOptions {
  masks?: Mask[]
  /** What the preview answers; a function sees the request. */
  dryRun?: DryRunResult | ((body: MaskInput) => DryRunResult)
  retention?: Partial<RetentionResponse> & { items?: RetentionSetting[] }
  /** The plan a purge dry run answers with, by scope kind; a default is built from `tables` when absent. */
  purgePlan?: (req: PurgeRequest) => PurgePlan
  /** Services a purge scope can name (the fake does not look at the services list). */
  purgeServices?: { id: string; name: string }[]
  /**
   * Merged services a purge can name: the id the request carries, the merged name, and every service of it. The server
   * purges all of them: the plan lists them all and the confirmation counts them.
   */
  purgeGroups?: Record<string, { name: string; members: { id: string; name: string }[] }>
}

interface Env {
  role: Role
  unauthorized: () => boolean
  /** The If-Match header of the request being handled. */
  ifMatch: () => string | null
}

const RANK: Record<Role, number> = { viewer: 0, operator: 1, engineer: 2, admin: 3 }

const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

function etagOf(items: RetentionSetting[]): string {
  return `"${items.map((i) => `${i.key}=${i.days}`).sort().join(',')}"`
}

export function createMaskApi(options: FakeMaskOptions | undefined, env: Env) {
  const masks: Mask[] = structuredClone(options?.masks ?? [])
  const state = {
    /** Open alarms a created or re-enabled mask closes (the fake has no alarm table of its own). */
    closes: 0,
    runs: 0,
    /** Polls of a purge job before it reports done. */
    jobPolls: 2,
    /** Make the next retention PUT answer 412, as if someone else saved first. */
    stale: false,
  }
  let items: RetentionSetting[] = structuredClone(options?.retention?.items ?? [])
  let lastRun: RetentionRun | null = options?.retention?.lastRun ?? null
  let running = options?.retention?.running ?? false
  let seq = 1
  const jobs = new Map<string, { polls: number; req: PurgeRequest; plan: PurgePlan }>()

  const vm = options?.retention?.victoriaMetrics ?? {
    configured: true,
    reachable: true,
    retention: '90d',
    days: 90,
    flag: '-retentionPeriod',
    deployVariable: 'VM_RETENTION',
    explanation: 'Metrics are kept by VictoriaMetrics, which drops data older than its -retentionPeriod.',
  }

  const retentionBody = (): RetentionResponse => ({
    items: structuredClone(items),
    etag: etagOf(items),
    lastRun,
    running,
    runs: lastRun ? [lastRun] : [],
    victoriaMetrics: vm,
    scheduleEveryHours: 24,
  })

  function defaultPlan(req: PurgeRequest): PurgePlan {
    const named = req.scope.kind === 'all' ? [] : (options?.purgeServices ?? []).filter((s) => req.scope.kind !== 'services' || req.scope.serviceIds?.includes(s.id))
    // A service of a merged service stands for all of its services, as the server expands it.
    const groups = options?.purgeGroups ?? {}
    const ids = req.scope.serviceIds ?? []
    const members = ids.flatMap((id) => groups[id]?.members ?? named.filter((s) => s.id === id))
    const services = req.scope.kind === 'services' ? [...new Map(members.map((s) => [s.id, s])).values()] : named
    const requested =
      req.scope.kind === 'services'
        ? ids.map((id) => ({ id, name: groups[id]?.name ?? named.find((s) => s.id === id)?.name ?? id, serviceCount: groups[id]?.members.length ?? 1 }))
        : []
    const confirmWith = req.scope.kind === 'all' ? 'purge all data' : services.length === 1 ? (services[0]?.name ?? '') : `purge ${services.length} services`
    return {
      scope: {
        kind: req.scope.kind,
        services,
        requested,
        serviceCount: req.scope.kind === 'all' ? 12 : services.length,
        digest: `digest:${services.map((s) => s.id).sort().join(',')}`,
      },
      confirmWith,
      tables: [
        { key: 'alarm', title: 'Alarms (open and cleared)', rows: 40 },
        { key: 'alarm_event', title: 'Alarm events', rows: 120 },
        { key: 'service_path', title: 'Service path versions (all but the current)', rows: 6 },
        { key: 'kpi_daily', title: 'Daily KPIs', rows: 0 },
      ],
      totalRows: 166,
      metrics: req.includeMetrics
        ? { enabled: true, selectors: ['{vdcm_id="v1",TS=~":25004",service_id=""}'], series: 77 }
        : { enabled: false, selectors: [], series: null },
    }
  }

  function handle(method: string, path: string, _query: URLSearchParams, body: unknown): Response | null {
    const seg = path.split('/').filter(Boolean)

    // ---- masks (engineer)
    if (seg[0] === 'alarm-masks') {
      if (env.unauthorized()) return problem(401, 'sign in')
      if (RANK[env.role] < RANK.engineer) return problem(403, 'requires the engineer role')
      if (method === 'GET' && seg.length === 1) return Response.json({ items: structuredClone(masks), total: masks.length })
      if (method === 'POST' && seg[1] === 'dry-run') {
        const b = body as MaskInput
        if (b.selector.alarmId === undefined && !b.selector.name) return problem(422, 'invalid alarm mask', [{ field: 'selector', code: 'invalid', message: 'give the alarm ID or the alarm name' }])
        const d = options?.dryRun
        return Response.json(typeof d === 'function' ? d(b) : (d ?? dryRunFixture()))
      }
      if (method === 'POST' && seg.length === 1) {
        const b = body as MaskInput
        const errors: { field: string; code: string; message: string }[] = []
        if (!b.reason?.trim()) errors.push({ field: 'reason', code: 'invalid', message: 'say why the alarm is masked' })
        if (b.selector.alarmId === undefined && !b.selector.name) errors.push({ field: 'selector', code: 'invalid', message: 'give the alarm ID or the alarm name' })
        if (errors.length > 0) return problem(422, 'invalid alarm mask', errors)
        const m = maskFixture({
          id: `m${++seq}`,
          selector: b.selector,
          scope: b.scope,
          reason: b.reason ?? '',
          expiresAt: b.expiresAt ?? null,
          createdBy: 'alice',
          scopeRefs: { vdcmName: 'Edge 1' },
        })
        masks.unshift(m)
        return Response.json({ mask: m, closedAlarms: state.closes }, { status: 201 })
      }
      const m = masks.find((x) => x.id === seg[1])
      if (!m) return problem(404, 'no such alarm mask')
      if (method === 'PATCH') {
        const p = body as MaskPatch
        if (p.enabled !== undefined) {
          m.enabled = p.enabled
          m.status = p.enabled ? 'active' : 'disabled'
        }
        if (p.selector !== undefined) m.selector = p.selector
        if (p.scope !== undefined) m.scope = p.scope
        if (p.reason !== undefined) m.reason = p.reason
        if (p.expiresAt !== undefined) m.expiresAt = p.expiresAt
        return Response.json({ mask: m, closedAlarms: p.enabled === true ? state.closes : 0 })
      }
      if (method === 'DELETE') {
        masks.splice(masks.indexOf(m), 1)
        return new Response(null, { status: 204 })
      }
      return problem(405, 'method not allowed')
    }

    // ---- retention and purge (admin)
    if (seg[0] !== 'admin' || (seg[1] !== 'retention' && seg[1] !== 'purge')) return null
    if (env.unauthorized()) return problem(401, 'sign in')
    if (RANK[env.role] < RANK.admin) return problem(403, 'requires the admin role')

    if (seg[1] === 'retention') {
      if (method === 'GET' && seg.length === 2) return Response.json(retentionBody(), { headers: { ETag: etagOf(items) } })
      if (method === 'PUT') {
        const match = env.ifMatch()
        if (match === null) return problem(428, 'If-Match is required')
        if (state.stale || match !== etagOf(items)) {
          state.stale = false
          return problem(412, 'the retention settings changed since you read them')
        }
        const changes = (body as { items: RetentionChange[] }).items
        const errors: { field: string; code: string; message: string }[] = []
        changes.forEach((c, i) => {
          const s = items.find((x) => x.key === c.key)
          if (!s) errors.push({ field: `items[${i}].key`, code: 'unknown', message: `no such retention policy: ${c.key}` })
          else if (c.days !== 0 && c.days < s.minDays) errors.push({ field: `items[${i}].days`, code: 'range', message: `kept at least ${s.minDays} days` })
        })
        if (errors.length > 0) return problem(422, 'invalid request', errors)
        items = items.map((s) => {
          const c = changes.find((x) => x.key === s.key)
          return c ? { ...s, days: c.days, custom: c.days !== s.defaultDays, updatedAt: '2026-11-06T10:00:00.000Z', updatedBy: 'alice' } : s
        })
        return Response.json(retentionBody(), { headers: { ETag: etagOf(items) } })
      }
      if (method === 'POST' && seg[2] === 'run') {
        if (running) return problem(409, 'a retention run is already in progress')
        state.runs++
        running = true
        return Response.json({ runId: state.runs }, { status: 202 })
      }
      return problem(404, 'not found')
    }

    // purge
    if (method === 'POST' && seg.length === 2) {
      const req = body as PurgeRequest
      const plan = options?.purgePlan ? options.purgePlan(req) : defaultPlan(req)
      if (req.scope.kind === 'services' && (req.scope.serviceIds ?? []).length === 0) {
        return problem(422, 'invalid request', [{ field: 'scope.serviceIds', code: 'invalid', message: 'name at least one service' }])
      }
      if (req.dryRun) return Response.json({ dryRun: true, plan })
      // Like the server: a purge that is carried out must send the digest of the plan that was reviewed, and is refused when the services changed.
      if (req.scope.kind !== 'all') {
        if (!req.scope.expectDigest) return problem(422, 'preview the purge first', [{ field: 'scope.expectDigest', code: 'required', message: 'the digest of the plan that was reviewed' }])
        if (req.scope.expectDigest !== plan.scope.digest) {
          return problem(409, 'the services this purge covers changed since the preview; nothing was removed. Review the new plan and confirm again', [
            { field: 'scope.expectDigest', code: 'stale', message: 'the services of the purge are not the ones that were previewed' },
          ])
        }
      }
      if (req.confirm !== plan.confirmWith) {
        return problem(422, 'confirmation does not match', [{ field: 'confirm', code: 'mismatch', message: `type exactly: ${plan.confirmWith}` }])
      }
      const jobId = `job${++seq}`
      jobs.set(jobId, { polls: 0, req, plan })
      return Response.json({ dryRun: false, jobId, state: 'running', scope: plan.scope }, { status: 202 })
    }
    if (method === 'GET' && seg.length === 3) {
      const j = jobs.get(seg[2] ?? '')
      if (!j) return problem(404, 'no such purge job')
      j.polls++
      const done = j.polls >= state.jobPolls
      const job: PurgeJob = {
        jobId: seg[2] ?? '',
        state: done ? 'done' : 'running',
        startedAt: '2026-11-06T10:00:00.000Z',
        finishedAt: done ? '2026-11-06T10:00:05.000Z' : null,
        by: 'alice',
        scope: j.plan.scope,
        outcome: done
          ? {
              tables: j.plan.tables.map((t) => ({ key: t.key, title: t.title, deleted: t.rows })),
              metrics: j.req.includeMetrics ? { attempted: true, deleted: true } : { attempted: false, deleted: false },
              failed: false,
            }
          : null,
      }
      return Response.json(job)
    }
    return problem(404, 'not found')
  }

  return {
    handle,
    masks,
    state,
    /** The retention document as the server holds it now. */
    retention: retentionBody,
    finishRun(run: RetentionRun) {
      running = false
      lastRun = run
    },
  }
}

export type FakeMaskApi = ReturnType<typeof createMaskApi>
