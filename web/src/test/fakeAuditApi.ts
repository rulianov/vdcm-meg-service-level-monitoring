import type {
  Applied,
  AuditProfile,
  AuditSetting,
  AuditSummary,
  Change,
  Failed,
  Finding,
  ItemRef,
  RemediateRequest,
  RemediateResponse,
  Skipped,
  SummaryRow,
  VdcmAudit,
} from '@/api/alarmAudit'
import type { Role } from '@/domain/roles'
import type { Vdcm } from '@/api/vdcms'

/*
 * Alarm-settings audit part of the fake monitor API (tests only). It mirrors internal/auditcfg/http.go:
 * roles (viewer reads, engineer runs, admin remediates), `{}` is a dry run, `confirm` must equal the vDCM's name,
 * 409 without a privileged credential, 207 when some change fails, and the response of an applied remediation
 * carries the re-read audit.
 */

/** A stored result: what the server keeps. The fake adds `vdcm` and `profile` when it answers. */
export type AuditResultFixture = Omit<VdcmAudit, 'vdcm' | 'profile'>

const ON: AuditSetting = { enable: true, enableNorthbound: true }

/** A compliant alarm finding. */
export function findingFixture(patch: Partial<Finding> & { name: string; alarmId: number }): Finding {
  return {
    scope: 'xgress',
    status: 'compliant',
    problems: [],
    expected: { ...ON },
    actual: { ...ON, severity: 'Major' },
    remediable: false,
    ...patch,
  }
}

/** An alarm that is off on the device and can be switched on. */
export function driftedFixture(patch: Partial<Finding> & { name: string; alarmId: number }): Finding {
  return findingFixture({
    status: 'disabled',
    problems: ['disabled', 'northbound_off'],
    actual: { enable: false, enableNorthbound: false, severity: 'Major' },
    remediable: true,
    ...patch,
  })
}

function counts(findings: Finding[]) {
  return {
    required: findings.length,
    compliant: findings.filter((f) => f.status === 'compliant').length,
    unknown: findings.filter((f) => f.status === 'unknown').length,
    drifted: findings.filter((f) => f.status !== 'compliant' && f.status !== 'unknown').length,
  }
}

/** A stored result with the counts derived from the findings. */
export function auditFixture(
  patch: Partial<AuditResultFixture> & { vdcmId: string; findings: Finding[] },
): AuditResultFixture {
  return {
    profileId: 'p1',
    profileName: 'ETR 290 baseline',
    status: 'ok',
    checkedAt: '2026-11-06T09:00:00.000Z',
    attemptedAt: '2026-11-06T09:00:00.000Z',
    trigger: 'schedule',
    facts: {},
    ...counts(patch.findings),
    ...patch,
  }
}

export const defaultProfile = (patch: Partial<AuditProfile> = {}): AuditProfile => ({
  id: 'p1',
  name: 'ETR 290 baseline',
  description: 'The ten alarms the monitor relies on',
  isDefault: true,
  items: Array.from({ length: 10 }, (_, i) => ({ alarmId: i })),
  options: {},
  updatedAt: '2026-11-01T08:00:00.000Z',
  ...patch,
})

export interface FakeAuditOptions {
  profiles?: AuditProfile[]
  /** Stored results by vDCM id; a vDCM without one has never been audited. */
  results?: Record<string, AuditResultFixture>
  /** What a run reads from the device, by vDCM id: replaces the stored result. Without one the stored result is kept. */
  afterRun?: Record<string, AuditResultFixture>
}

interface Env {
  vdcms: readonly Vdcm[]
  role: Role
  unauthorized: () => boolean
}

const RANK: Record<Role, number> = { viewer: 0, operator: 1, engineer: 2, admin: 3 }
const NOW = '2026-11-06T10:00:00.000Z'

const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

const keyOf = (r: ItemRef) => `${r.scope}:${r.alarmId}`
const SCOPES = ['node', 'xgress', 'vmfp', 'thumbnail']

export function createAuditApi(options: FakeAuditOptions | undefined, env: Env) {
  const profiles = options?.profiles ?? [defaultProfile()]
  const results = new Map<string, AuditResultFixture>(Object.entries(structuredClone(options?.results ?? {})))
  const state = {
    /** Makes run and remediate fail with this status, as busy (409) or unreadable (502) devices do. */
    failure: null as { status: number; detail: string } | null,
    /** `scope:alarmId` of changes whose write is refused by the device. */
    refuseWrites: new Set<string>(),
  }

  const displayName = (v: Vdcm) => (v.name !== '' ? v.name : (v.deviceName ?? v.mgmtHost))
  const hasPriv = (v: Vdcm) => v.credentials.privileged !== undefined
  const profileOf = (id: string | null) => (id === null || id === '' ? profiles.find((p) => p.isDefault) : profiles.find((p) => p.id === id))

  function bodyFor(v: Vdcm, p: AuditProfile): VdcmAudit {
    const stored = results.get(v.id)
    const ref = { id: v.id, name: displayName(v), mgmtHost: v.mgmtHost, hasPrivilegedCredential: hasPriv(v) }
    const base: AuditResultFixture = stored ?? {
      vdcmId: v.id, profileId: p.id, profileName: p.name, status: 'never', checkedAt: null, attemptedAt: null,
      required: 0, compliant: 0, drifted: 0, unknown: 0, facts: {}, findings: [],
    }
    return structuredClone({ vdcm: ref, profile: { id: p.id, name: p.name }, ...base })
  }

  function summary(p: AuditProfile): AuditSummary {
    const items: SummaryRow[] = env.vdcms.map((v) => {
      const r = results.get(v.id)
      return {
        vdcmId: v.id,
        name: displayName(v),
        mgmtHost: v.mgmtHost,
        enabled: v.enabled,
        hasPrivilegedCredential: hasPriv(v),
        status: r?.status ?? 'never',
        ...(r?.error !== undefined && { error: r.error }),
        checkedAt: r?.checkedAt ?? null,
        attemptedAt: r?.attemptedAt ?? null,
        required: r?.required ?? 0,
        compliant: r?.compliant ?? 0,
        drifted: r?.drifted ?? 0,
        unknown: r?.unknown ?? 0,
      }
    })
    const totals = { vdcms: 0, audited: 0, compliant: 0, drifted: 0, never: 0, errors: 0, driftedAlarms: 0 }
    for (const row of items) {
      totals.vdcms++
      if (row.status === 'never') {
        totals.never++
        continue
      }
      if (row.status === 'error') totals.errors++
      if (row.checkedAt === null) continue
      totals.audited++
      if (row.drifted > 0) {
        totals.drifted++
        totals.driftedAlarms += row.drifted
      } else totals.compliant++
    }
    return { profile: { id: p.id, name: p.name, required: p.items.length }, items, totals }
  }

  function plan(v: Vdcm, only: ItemRef[]) {
    const stored = results.get(v.id)
    const changes: Change[] = []
    const skipped: Skipped[] = []
    const want = new Set(only.map(keyOf))
    for (const f of stored?.findings ?? []) {
      if (f.status === 'compliant' || f.status === 'unknown') continue
      if (want.size > 0 && !want.has(keyOf(f))) continue
      if (!f.remediable || f.actual === null) {
        skipped.push({ scope: f.scope, alarmId: f.alarmId, name: f.name, status: f.status, reason: 'severity is reported, not changed by the monitor' })
        continue
      }
      const thumb = f.scope === 'thumbnail'
      changes.push({
        scope: f.scope,
        alarmId: f.alarmId,
        name: f.name,
        before: thumb ? { thumbnailEnabled: f.actual.thumbnailEnabled } : { enable: f.actual.enable, enableNorthbound: f.actual.enableNorthbound },
        after: thumb ? { thumbnailEnabled: f.expected.thumbnailEnabled } : { enable: f.expected.enable, enableNorthbound: f.expected.enableNorthbound },
      })
    }
    return { changes, skipped }
  }

  function applyChange(v: Vdcm, c: Change) {
    const stored = results.get(v.id)
    const f = stored?.findings.find((x) => keyOf(x) === keyOf(c))
    if (!stored || !f) return
    f.status = 'compliant'
    f.problems = []
    f.actual = { ...(f.actual ?? {}), ...c.after }
    f.remediable = false
    Object.assign(stored, counts(stored.findings), { checkedAt: NOW, attemptedAt: NOW, trigger: 'remediation' })
  }

  function handle(method: string, path: string, query: URLSearchParams, body: unknown): Response | null {
    const seg = path.split('/').filter(Boolean)
    const isFleet = seg[0] === 'alarm-audit'
    const isVdcm = seg[0] === 'vdcms' && seg[2] === 'alarm-audit'
    if (!isFleet && !isVdcm) return null
    if (method === 'GET' && env.unauthorized()) return problem(401, 'sign in')

    if (isFleet) {
      if (seg[1] === 'profiles') return Response.json({ items: profiles, total: profiles.length })
      const p = profileOf(query.get('profileId'))
      if (!p) return problem(404, 'no such audit profile')
      return Response.json(summary(p))
    }

    const v = env.vdcms.find((x) => x.id === seg[1])
    if (!v) return problem(404, 'no such device')
    const sub = seg[3]

    if (method === 'GET') {
      const p = profileOf(query.get('profileId'))
      return p ? Response.json(bodyFor(v, p)) : problem(404, 'no such audit profile')
    }
    const minimum = sub === 'remediate' ? 'admin' : 'engineer'
    if (RANK[env.role] < RANK[minimum]) return problem(403, `requires the ${minimum} role`)

    const req = (body ?? {}) as RemediateRequest
    const p = profileOf(req.profileId ?? null)
    if (!p) return problem(404, 'no such audit profile')

    if (sub === 'run') {
      if (state.failure) return problem(state.failure.status, state.failure.detail)
      const next = options?.afterRun?.[v.id]
      if (next) results.set(v.id, structuredClone({ ...next, trigger: 'api' }))
      return Response.json(bodyFor(v, p))
    }

    // remediate
    for (const it of req.items ?? []) {
      if (!SCOPES.includes(it.scope)) {
        return problem(422, 'invalid items', [{ field: 'items', code: 'invalid', message: 'scope must be node, xgress, vmfp or thumbnail' }])
      }
    }
    const name = displayName(v)
    if (req.apply === true && (req.confirm ?? '').trim() !== name) {
      return problem(422, 'confirmation does not match', [
        { field: 'confirm', code: 'mismatch', message: `type the name of the device to apply: ${name}` },
      ])
    }
    if (req.apply === true && !hasPriv(v)) return problem(409, 'this device has no usable privileged credential')
    if (state.failure) return problem(state.failure.status, state.failure.detail)

    const { changes, skipped } = plan(v, req.items ?? [])
    const out: RemediateResponse = {
      dryRun: req.apply !== true,
      vdcm: bodyFor(v, p).vdcm,
      profile: { id: p.id, name: p.name },
      confirmWith: name,
      canApply: hasPriv(v),
      ...(!hasPriv(v) && { reason: 'this device has no usable privileged credential' }),
      changes,
      skipped,
    }
    if (req.apply !== true) return Response.json(out)

    const applied: Applied[] = []
    const failed: Failed[] = []
    for (const c of changes) {
      if (state.refuseWrites.has(keyOf(c))) {
        failed.push({ ...c, actual: c.before, error: 'the device refused the change' })
      } else {
        applyChange(v, c)
        applied.push({ ...c, actual: c.after, verified: true })
      }
    }
    out.outcome = { applied, failed, skipped: [] }
    out.audit = bodyFor(v, p)
    return Response.json(out, { status: failed.length > 0 ? 207 : 200 })
  }

  return { handle, results, state }
}

export type FakeAudit = ReturnType<typeof createAuditApi>
