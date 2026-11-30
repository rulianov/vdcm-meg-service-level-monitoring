import type { PolicyBody, PolicyBounds, PolicyEntry, PolicyField, PolicyList, PolicyOverride, PolicyValues } from '@/api/alarmPolicy'
import type { Role } from '@/domain/roles'

/*
 * Alarm policy part of the fake monitor API (tests only): `/alarm-policy/alarms` (internal/alarmpolicy). It mirrors
 * the server's rules: engineers and above, If-Match required (428) and compared with the entry's ETag (412), the
 * same bounds (422 with `errors[]`), PUT replaces the override, DELETE resets, and the effective values and their
 * sources follow from the default and the override. Saving counts the entry's open alarms as reclassified.
 */

const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

const RANK: Record<Role, number> = { viewer: 1, operator: 2, engineer: 3, admin: 4 }

export const POLICY_BOUNDS: PolicyBounds = {
  raiseSoakS: { min: 0, max: 600 },
  clearSoakS: { min: 0, max: 3600 },
  flapCount: { min: 2, max: 100 },
  flapWindowS: { min: 10, max: 86400 },
  flapHoldS: { min: 10, max: 86400 },
  noteLength: 500,
}

const CATEGORIES = ['loss', 'etr290_p1', 'etr290_p2', 'etr290_p3', 'av', 'redundancy', 'equipment', 'ca', 'packager', 'timing', 'licence', 'other']
const SEVERITIES = ['critical', 'major', 'minor', 'warning', 'info']
const SERVICE_AFFECTING = new Set(['loss', 'etr290_p1', 'av', 'equipment', 'packager', 'timing'])

const FIELDS: PolicyField[] = ['category', 'severity', 'serviceAffecting', 'raiseSoakS', 'clearSoakS', 'flapCount', 'flapWindowS', 'flapHoldS']

export function defaultValues(patch: Partial<PolicyValues> = {}): PolicyValues {
  const v: PolicyValues = {
    category: 'etr290_p2',
    severity: 'minor',
    serviceAffecting: false,
    raiseSoakS: 15,
    clearSoakS: 15,
    flapCount: 5,
    flapWindowS: 600,
    flapHoldS: 300,
    ...patch,
  }
  return { ...v, serviceAffecting: SERVICE_AFFECTING.has(v.category) }
}

/** Fills in the derived members: the effective values and their sources come from the default and the override. */
export function policyEntryFixture(patch: Partial<PolicyEntry> & { name: string }): PolicyEntry {
  const typeId = patch.typeId
  const entry: PolicyEntry = {
    key: typeId !== undefined ? `id:${typeId}` : `name:${btoa(patch.name).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '')}`,
    mapped: typeId !== undefined,
    default: defaultValues(),
    override: null,
    effective: defaultValues(),
    sources: Object.fromEntries(FIELDS.map((f) => [f, 'default'])) as Record<PolicyField, 'default' | 'override'>,
    etag: '"r0"',
    ...patch,
  }
  return derive(entry)
}

function derive(entry: PolicyEntry): PolicyEntry {
  const o = entry.override
  const eff: PolicyValues = { ...entry.default }
  const sources = Object.fromEntries(FIELDS.map((f) => [f, 'default'])) as Record<PolicyField, 'default' | 'override'>
  if (o?.enabled) {
    for (const k of ['severity', 'category', 'raiseSoakS', 'clearSoakS', 'flapCount', 'flapWindowS', 'flapHoldS'] as const) {
      const v = o[k]
      if (v !== null) {
        ;(eff as unknown as Record<string, unknown>)[k] = v
        sources[k] = 'override'
      }
    }
    eff.serviceAffecting = SERVICE_AFFECTING.has(eff.category)
    if (o.category !== null) sources.serviceAffecting = 'override'
  }
  return { ...entry, effective: eff, sources }
}

export interface FakePolicyOptions {
  entries?: PolicyEntry[]
  /** The next write answers 412, as if somebody saved first (the entry changes underneath). */
  conflictOnce?: boolean
}

export function createAlarmPolicyApi(options: FakePolicyOptions | undefined, env: { role: Role; unauthorized: () => boolean; ifMatch: () => string | null }) {
  const entries: PolicyEntry[] = structuredClone(options?.entries ?? [])
  let revision = 1
  let conflictOnce = options?.conflictOnce ?? false
  const audit: { action: string; key: string }[] = []

  const validate = (b: PolicyBody) => {
    const errors: { field: string; code: string; message: string }[] = []
    if (b.severity !== null && !SEVERITIES.includes(b.severity)) errors.push({ field: 'severity', code: 'invalid', message: 'critical, major, minor, warning or info' })
    if (b.category !== null && !CATEGORIES.includes(b.category)) errors.push({ field: 'category', code: 'invalid', message: 'not an alarm category' })
    for (const f of ['raiseSoakS', 'clearSoakS', 'flapCount', 'flapWindowS', 'flapHoldS'] as const) {
      const v = b[f]
      if (v !== null && (v < POLICY_BOUNDS[f].min || v > POLICY_BOUNDS[f].max)) errors.push({ field: f, code: 'range', message: `${POLICY_BOUNDS[f].min} to ${POLICY_BOUNDS[f].max}` })
    }
    if ([b.severity, b.category, b.raiseSoakS, b.clearSoakS, b.flapCount, b.flapWindowS, b.flapHoldS].every((v) => v === null)) {
      errors.push({ field: '', code: 'empty', message: 'set at least one value, or reset the override to go back to the defaults' })
    }
    return errors
  }

  return {
    /** What the tests can check without going through HTTP. */
    entries: () => entries,
    audit: () => audit,
    handle(method: string, path: string, _query: URLSearchParams, body: unknown): Response | null {
      const seg = path.split('/').filter(Boolean)
      if (seg[0] !== 'alarm-policy' || seg[1] !== 'alarms') return null
      if (env.unauthorized()) return problem(401, 'sign in')
      if (RANK[env.role] < RANK.engineer) return problem(403, 'requires the engineer role')
      if (seg.length === 2 && method === 'GET') {
        const list: PolicyList = { items: structuredClone(entries), total: entries.length, truncated: false, bounds: POLICY_BOUNDS, categories: CATEGORIES, severities: SEVERITIES }
        return Response.json(list)
      }
      const entry = entries.find((e) => e.key === decodeURIComponent(seg[2] ?? ''))
      if (!entry) return problem(404, 'no such alarm')
      if (method === 'GET') return Response.json({ entry, bounds: POLICY_BOUNDS }, { headers: { ETag: entry.etag } })
      if (method !== 'PUT' && method !== 'DELETE') return problem(405, 'method not allowed')
      const match = env.ifMatch()
      if (!match) return problem(428, 'If-Match is required: send the ETag of the entry you edited')
      if (conflictOnce) {
        conflictOnce = false
        // Somebody else saved: the entry changes underneath the editor.
        const theirs: PolicyOverride = { severity: 'warning', category: null, raiseSoakS: null, clearSoakS: null, flapCount: null, flapWindowS: null, flapHoldS: null, enabled: true, note: 'set by bob', updatedAt: '2026-11-06T08:00:00.000Z', updatedBy: 'bob' }
        Object.assign(entry, derive({ ...entry, override: theirs, etag: `"r${++revision}"` }))
      }
      if (match !== entry.etag) return problem(412, 'the override changed since you read it: reload and apply your change again')
      let changed = true
      if (method === 'PUT') {
        const b = body as PolicyBody
        const errors = validate(b)
        if (errors.length > 0) return problem(422, 'the override is invalid', errors)
        const next: PolicyOverride = { ...b, updatedAt: '2026-11-06T09:00:00.000Z', updatedBy: 'alice' }
        Object.assign(entry, derive({ ...entry, override: next, etag: `"r${++revision}"` }))
        audit.push({ action: 'alarm_policy.override.set', key: entry.key })
      } else if (entry.override) {
        Object.assign(entry, derive({ ...entry, override: null, etag: '"r0"' }))
        audit.push({ action: 'alarm_policy.override.reset', key: entry.key })
      } else changed = false
      return Response.json({ entry, reclassified: entry.seen?.open ?? 0, changed }, { headers: { ETag: entry.etag } })
    },
  }
}
