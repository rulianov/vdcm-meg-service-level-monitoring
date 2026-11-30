import type {
  AdminUser,
  AuditEntry,
  HealthSummary,
  LoopReport,
  SystemReport,
  VdcmPollReport,
} from '@/api/admin'
import type { PasswordPolicy, PasswordPolicyResponse } from '@/api/settings'
import { checkPassword } from '@/features/admin/passwordPolicy'
import type { CleanupAction, Disk, StageInfo, StorageReport, StorageSettings } from '@/api/storage'
import type { Role } from '@/domain/roles'

/*
 * Admin part of the fake monitor API (tests only). It mirrors the rules of the Go handlers:
 * users and the audit log are admin-only, system health needs an engineer, the health summary any signed-in user;
 * a password is at least 12 characters and is never returned; an administrator cannot demote, disable or delete
 * themselves, nor the last enabled administrator; deleting needs the user name as `confirm`.
 */

const RANK: Record<Role, number> = { viewer: 0, operator: 1, engineer: 2, admin: 3 }
const NOW = '2026-11-06T10:00:00.000Z'

/** The default policy (internal/auth.DefaultPasswordPolicy). */
export function defaultPasswordPolicy(): PasswordPolicy {
  return {
    minLength: 12,
    maxLength: 256,
    minClasses: 3,
    skipClassesFrom: 20,
    requireLowercase: false,
    requireUppercase: false,
    requireDigit: false,
    requireSymbol: false,
    rejectCommon: true,
    rejectUsernameInPassword: true,
    rejectRepeatedChar: true,
  }
}

/** The "simple" preset (internal/auth.SimplePasswordPolicy). */
export function simplePasswordPolicy(): PasswordPolicy {
  return { ...defaultPasswordPolicy(), minLength: 1, minClasses: 0, skipClassesFrom: 0, rejectCommon: false, rejectRepeatedChar: false }
}

export function userFixture(patch: Partial<AdminUser> & { id: string; username: string }): AdminUser {
  return {
    displayName: '',
    email: '',
    role: 'viewer',
    disabled: false,
    locked: false,
    createdAt: '2026-10-01T08:00:00.000Z',
    lastLoginAt: '2026-11-06T09:30:00.000Z',
    passwordChangedAt: null,
    ...patch,
  }
}

export function auditEntryFixture(patch: Partial<AuditEntry> & { id: string }): AuditEntry {
  const action = patch.action ?? 'vdcm.update'
  return {
    at: '2026-11-06T09:00:00.000Z',
    actor: 'alice',
    ip: '10.0.0.5',
    category: action.split('.')[0] ?? action,
    action,
    target: '192.0.2.103',
    hasBefore: false,
    hasAfter: false,
    ...patch,
  }
}

export function loopFixture(patch: Partial<LoopReport> & { name: string }): LoopReport {
  return {
    kind: 'collector',
    critical: true,
    intervalSeconds: 10,
    staleAfterSeconds: 180,
    status: 'ok',
    lastRunAt: '2026-11-06T09:59:55.000Z',
    lastSuccessAt: '2026-11-06T09:59:55.000Z',
    lastDurationMs: 42,
    lagSeconds: 5,
    runs: 1200,
    errors: 3,
    lastErrorAt: null,
    ...patch,
  }
}

export function vdcmPollFixture(patch: Partial<VdcmPollReport> & { id: string }): VdcmPollReport {
  return {
    errorRate: 0,
    runs: 60,
    breakerOpen: false,
    lastActivity: '2026-11-06T09:59:58.000Z',
    polls: {
      liveness: { runs: 60, errors: 0, avgMs: 38, p95Ms: 61, lastMs: 40, lastOk: true },
      svc_metrics: { runs: 40, errors: 0, avgMs: 210, p95Ms: 340, lastMs: 190, lastOk: true },
      host_metrics: { runs: 20, errors: 0, avgMs: 95, p95Ms: 130, lastMs: 90, lastOk: true },
    },
    ...patch,
  }
}

/** A healthy monitor: every loop on time, both stores up, nothing queued. */
export function systemFixture(patch: Partial<SystemReport> = {}): SystemReport {
  return {
    status: 'ok',
    checkedAt: NOW,
    issues: [],
    version: '0.9.0',
    buildTag: '20261106-205004',
    goVersion: 'go1.27.3',
    startedAt: '2026-11-06T06:00:00.000Z',
    uptimeSeconds: 14_400,
    roles: ['api', 'collector', 'engine', 'notifier'],
    absentRoles: [],
    database: { ok: true, latencyMs: 2.4, schemaVersion: 12, migrationsPending: false },
    tsdb: {
      configured: true,
      ok: true,
      latencyMs: 6.1,
      writer: {
        queuedBytes: 2048,
        queuedChunks: 2,
        samplesQueued: 100_000,
        samplesSent: 99_500,
        samplesDropped: 0,
        samplesRejected: 0,
        failures: 0,
        consecutiveFailures: 0,
        lastSuccess: '2026-11-06T09:59:59.000Z',
        targets: 1,
      },
    },
    loops: [
      loopFixture({ name: 'liveness', intervalSeconds: 10, targets: 2, failingTargets: 0 }),
      loopFixture({ name: 'inventory', intervalSeconds: 300, staleAfterSeconds: 900, lagSeconds: 120, targets: 2, failingTargets: 0 }),
      loopFixture({ name: 'alarm_audit', intervalSeconds: 60, staleAfterSeconds: 180, critical: false, targets: 2, failingTargets: 0 }),
      loopFixture({ name: 'correlation', kind: 'engine', intervalSeconds: 15, staleAfterSeconds: 45 }),
      loopFixture({ name: 'path', kind: 'engine', intervalSeconds: 30, staleAfterSeconds: 90 }),
    ],
    vdcms: [
      vdcmPollFixture({ id: 'v1', name: 'Alpha' }),
      vdcmPollFixture({ id: 'v2', name: 'Bravo' }),
    ],
    vdcmsPolled: 2,
    vdcmsFailing: 0,
    observedWindow: 60,
    notifications: { available: false },
    alarms: { major: 2, minor: 1 },
    ...patch,
  }
}


// ---- disk space (internal/diskhealth) ---------------------------------------------------------

const GIB = 1024 ** 3

/** The lab shape: PostgreSQL and VictoriaMetrics on one disk, 22 % free. */
export function diskFixture(patch: Partial<Disk> = {}): Disk {
  const total = 87 * GIB
  const free = 19 * GIB
  return {
    id: 'postgres+victoriametrics',
    volumes: ['postgres', 'victoriametrics'],
    method: 'statfs',
    path: '/mnt/pgdata',
    totalBytes: total,
    freeBytes: free,
    usedBytes: total - free,
    percentFree: 21.8,
    components: [
      { component: 'postgres', bytes: 0.34 * GIB },
      { component: 'victoriametrics', bytes: 0.21 * GIB },
      { component: 'other', bytes: total - free - 0.55 * GIB },
    ],
    level: 'ok',
    forecast: {
      windows: [{ window: '24 hours', consumedPerDay: 0.5 * GIB, points: 96, daysUntilFull: 38 }],
      daysUntilFull: 38,
      basis: '24 hours',
      components: { postgres: 0.03 * GIB, victoriametrics: 0.02 * GIB },
      note: 'Estimate at the current rate; real growth changes with the number of devices, services and alarms.',
    },
    ...patch,
  }
}

export function storageFixture(patch: Partial<StorageReport> = {}): StorageReport {
  return {
    checkedAt: NOW,
    source: 'sampler',
    level: 'ok',
    disks: [diskFixture()],
    postgres: {
      reachable: true,
      databaseBytes: 121 * 1024 ** 2,
      clusterBytes: 241 * 1024 ** 2,
      walBytes: 80 * 1024 ** 2,
      walKnown: true,
      topTables: [
        { name: 'alarm', bytes: 56 * 1024 ** 2, rows: 27_670 },
        { name: 'service_path', bytes: 18 * 1024 ** 2, rows: 8_706 },
        { name: 'alarm_event', bytes: 15 * 1024 ** 2, rows: 58_355 },
      ],
    },
    victoriametrics: {
      reachable: true,
      dataBytes: 224 * 1024 ** 2,
      series: 21_322,
      retention: '90d',
      retentionDays: 90,
      freeLimitBytes: 100_000_000,
      readOnly: false,
      oldestSample: '2026-11-03T08:00:00.000Z',
    },
    unmeasured: [],
    thresholds: { warnPercentFree: 20, warnFreeGiB: 10, criticalPercentFree: 10, criticalFreeGiB: 5 },
    clearMarginPercent: 3,
    alarms: [],
    issues: [],
    sampleSeconds: 60,
    cleanup: { enabled: true, dryRun: false, last: null },
    notices: [],
    ...patch,
  }
}

export function storageSettingsFixture(patch: Partial<StorageSettings> = {}): StorageSettings {
  return {
    thresholds: { warnPercentFree: 20, warnFreeGiB: 10, criticalPercentFree: 10, criticalFreeGiB: 5 },
    unknownMinutes: 10,
    cleanup: {
      enabled: true,
      dryRun: false,
      minMinutesBetweenStages: 30,
      stages: { retention_now: true, path_versions: true, logs: true, history: false, vacuum: false },
      pathKeepDays: 14,
      pathKeepVersions: 20,
      logsDays: 30,
      historyDays: 60,
      vacuumMaxTableMiB: 512,
    },
    ...patch,
  }
}

export const STAGE_FIXTURES: Omit<StageInfo, 'enabled'>[] = [
  { id: 'retention_now', title: 'Apply the retention periods now', description: 'Runs the regular data retention immediately.', keeps: 'Anything newer than the retention periods.', effect: 'Dropped partitions free disk space at once.', defaultOn: true },
  { id: 'path_versions', title: 'Trim superseded service path versions', description: 'Deletes old versions of service paths.', keeps: 'The current path of every service.', effect: 'Rows are reused by new data.', defaultOn: true },
  { id: 'logs', title: 'Trim delivery logs and mask counters', description: 'Deletes finished notification deliveries older than the days set below.', keeps: 'The audit log, always.', effect: 'Rows are reused by new data.', defaultOn: true },
  { id: 'history', title: 'Trim old alarm and incident history', description: 'Deletes cleared alarms older than the days set below.', keeps: 'Every open alarm.', effect: 'Empty partitions are dropped.', defaultOn: false },
  { id: 'vacuum', title: 'Return space from small tables (vacuum full)', description: 'Rewrites small tables.', keeps: 'Large tables.', effect: 'Returns disk space.', defaultOn: false },
]

export function cleanupActionFixture(patch: Partial<CleanupAction> & { id: number }): CleanupAction {
  return {
    startedAt: '2026-11-06T09:30:00.000Z',
    finishedAt: '2026-11-06T09:30:04.000Z',
    trigger: 'auto',
    actor: 'system',
    stage: 'retention_now',
    dryRun: false,
    status: 'ok',
    rows: 120,
    reason: 'Disk 8 % free (6.9 GiB of 87 GiB): PostgreSQL 0.6 GiB',
    freeBeforeBytes: 6.9 * GIB,
    result: { rows: 120, tables: { alarm_history: 120 }, notes: [] },
    ...patch,
  }
}

export interface FakeAdminOptions {
  users?: AdminUser[]
  /** Newest first, as the server returns them. */
  audit?: AuditEntry[]
  system?: SystemReport
  /** The id of the signed-in user (the fake session's `user.id`). */
  selfId?: string
  /** Answer GET /admin/system with this status instead of the report. */
  systemStatus?: number
  /** Disk space: GET /system/storage, the settings and the cleanup (internal/diskhealth). */
  storage?: StorageReport
  storageSettings?: StorageSettings
  /** Newest first. */
  cleanupActions?: CleanupAction[]
  /** What a preview of each stage finds: rows per table. */
  cleanupPreview?: Record<string, Record<string, number>>
  /** The password policy in force (GET/PUT /settings/password-policy); the default policy when omitted. */
  passwordPolicy?: Partial<PasswordPolicy>
  /** Answer GET /settings/password-policy with this status instead of the policy. */
  passwordPolicyStatus?: number
}

interface Env {
  role: Role
  unauthorized: () => boolean
}

interface UserBody {
  username?: string
  displayName?: string
  email?: string
  role?: string
  password?: unknown
  disabled?: boolean
  confirm?: string
}

const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

const json = (body: unknown, status = 200) => Response.json(body, { status })

export function summaryOf(report: SystemReport): HealthSummary {
  return { status: report.status, checkedAt: report.checkedAt, issues: report.issues }
}

export function createAdminApi(options: FakeAdminOptions | undefined, env: Env) {
  const users: AdminUser[] = structuredClone(options?.users ?? [])
  const audit: AuditEntry[] = structuredClone(options?.audit ?? [])
  const state = { system: structuredClone(options?.system ?? systemFixture()), systemStatus: options?.systemStatus }
  const disk = {
    report: structuredClone(options?.storage ?? storageFixture()),
    settings: structuredClone(options?.storageSettings ?? storageSettingsFixture()),
    actions: structuredClone<CleanupAction[]>(options?.cleanupActions ?? []),
    preview: options?.cleanupPreview ?? {},
    version: 1,
  }
  const diskEtag = () => `"disk-${disk.version}"`
  const pp = {
    policy: { ...defaultPasswordPolicy(), ...options?.passwordPolicy },
    version: 1,
    custom: options?.passwordPolicy !== undefined,
    updatedBy: options?.passwordPolicy !== undefined ? 'erin' : undefined,
    status: options?.passwordPolicyStatus,
  }
  const ppEtag = () => `"pp-${pp.version}"`
  const policyBody = (): PasswordPolicyResponse => ({
    ...pp.policy,
    defaults: defaultPasswordPolicy(),
    simple: simplePasswordPolicy(),
    limits: { minLengthMax: 128, maxLengthMax: 256 },
    custom: pp.custom,
    updatedAt: pp.custom ? NOW : null,
    ...(pp.updatedBy !== undefined && { updatedBy: pp.updatedBy }),
    etag: ppEtag(),
  })
  /** Passwords as the server would hold them: they exist here and nowhere in a response. */
  const passwords = new Map<string, string>()
  const sessionsEnded: string[] = []
  let next = 1
  const selfId = options?.selfId ?? 'u1'

  const enabledAdmins = (except?: string) => users.filter((u) => u.role === 'admin' && !u.disabled && u.id !== except).length
  const need = (min: Role) => RANK[env.role] >= RANK[min]

  /** The server's check of a password being set, against the policy in force (the web mirror of Validate). */
  function passwordProblem(password: unknown, username = '') {
    if (typeof password !== 'string' || password === '') {
      return [{ field: 'password', code: 'invalid', message: 'password must be at least 1 character' }]
    }
    const first = checkPassword(password, username, pp.policy).problems[0]
    return first === undefined ? [] : [{ field: 'password', code: 'invalid', message: `password refused: ${first}` }]
  }

  function handleUsers(method: string, seg: string[], body: unknown): Response {
    if (!need('admin')) return problem(403, 'your role does not allow this action')
    const b = (body ?? {}) as UserBody
    if (seg.length === 1) {
      if (method === 'GET') return json({ items: users })
      if (method === 'POST') {
        const username = (b.username ?? '').trim().toLowerCase()
        const errors = passwordProblem(b.password, username)
        if (!/^[a-z0-9][a-z0-9._-]{2,63}$/.test(username)) errors.push({ field: 'username', code: 'invalid', message: '3-64 characters: lower-case letters, digits, \'.\', \'_\' or \'-\'' })
        if (!['viewer', 'operator', 'engineer', 'admin'].includes(String(b.role))) errors.push({ field: 'role', code: 'invalid', message: 'must be viewer, operator, engineer or admin' })
        if (errors.length > 0) return problem(422, 'invalid user', errors)
        if (users.some((u) => u.username === username)) return problem(409, 'a user with this name already exists')
        const user = userFixture({
          id: `u${100 + next++}`,
          username,
          displayName: b.displayName ?? '',
          email: b.email ?? '',
          role: b.role as Role,
          lastLoginAt: null,
          createdAt: NOW,
        })
        users.push(user)
        passwords.set(user.id, String(b.password))
        return json(user, 201)
      }
    }
    const user = users.find((u) => u.id === seg[1])
    if (!user) return problem(404, 'no such user')
    if (seg.length === 3 && seg[2] === 'reset-password' && method === 'POST') {
      const errors = passwordProblem(b.password, user.username)
      if (errors.length > 0) return problem(422, 'invalid password', errors)
      passwords.set(user.id, String(b.password))
      user.passwordChangedAt = NOW
      if (user.id !== selfId) sessionsEnded.push(user.id)
      return json(user)
    }
    if (seg.length === 2 && method === 'PATCH') {
      const roleChange = b.role !== undefined && b.role !== user.role
      const disabling = b.disabled === true && !user.disabled
      if (user.id === selfId && roleChange) return problem(409, 'you cannot change your own role; ask another administrator')
      if (user.id === selfId && disabling) return problem(409, 'you cannot disable your own account; ask another administrator')
      if (user.role === 'admin' && !user.disabled && (roleChange || disabling) && enabledAdmins(user.id) === 0) {
        return problem(409, 'at least one enabled administrator must remain')
      }
      if (b.role !== undefined) user.role = b.role as Role
      if (b.disabled !== undefined) user.disabled = b.disabled
      if (b.displayName !== undefined) user.displayName = b.displayName
      if (b.email !== undefined) user.email = b.email
      if (roleChange || disabling) sessionsEnded.push(user.id)
      return json(user)
    }
    if (seg.length === 2 && method === 'DELETE') {
      if (user.id === selfId) return problem(409, 'you cannot delete your own account; ask another administrator')
      if (b.confirm !== user.username) {
        return problem(422, 'deleting a user needs a confirmation', [{ field: 'confirm', code: 'mismatch', message: 'send the user name of the account to delete' }])
      }
      if (user.role === 'admin' && !user.disabled && enabledAdmins(user.id) === 0) return problem(409, 'at least one enabled administrator must remain')
      users.splice(users.indexOf(user), 1)
      return new Response(null, { status: 204 })
    }
    return problem(404, 'not found')
  }

  function handleAudit(seg: string[], query: URLSearchParams): Response {
    if (!need('admin')) return problem(403, 'your role does not allow this action')
    if (seg[1] === 'facets') {
      return json({
        actors: [...new Set(audit.map((e) => e.actor))].sort(),
        actions: [...new Set(audit.map((e) => e.action))].sort(),
        categories: [...new Set(audit.map((e) => e.category))].sort(),
      })
    }
    if (seg[1] !== undefined) {
      const entry = audit.find((e) => e.id === seg[1])
      return entry ? json(entry) : problem(404, 'no such audit entry')
    }
    const action = query.get('action') ?? ''
    const text = (v: string | null) => v?.toLowerCase() ?? ''
    const from = query.get('from')
    const to = query.get('to')
    const matches = audit.filter(
      (e) =>
        (!query.get('actor') || e.actor === query.get('actor')) &&
        (!action || (action.endsWith('*') ? e.action.startsWith(action.slice(0, -1)) : e.action === action)) &&
        (!query.get('category') || e.category === query.get('category')) &&
        (!query.get('target') || e.target.toLowerCase().includes(text(query.get('target')))) &&
        (!query.get('q') || [e.actor, e.action, e.target].some((v) => v.toLowerCase().includes(text(query.get('q'))))) &&
        (!from || e.at >= from) &&
        (!to || e.at < to),
    )
    const offset = Number(query.get('cursor') ?? 0)
    const limit = Number(query.get('limit') ?? 50)
    const items = matches.slice(offset, offset + limit).map((e) => {
      const row = { ...e }
      delete row.before // the list says whether values exist; the detail carries them
      delete row.after
      return row
    })
    const nextCursor = offset + limit < matches.length ? String(offset + limit) : undefined
    return json({ items, total: matches.length, totalCapped: false, ...(nextCursor !== undefined && { nextCursor }) })
  }


  function stages(): StageInfo[] {
    return STAGE_FIXTURES.map((st) => ({ ...st, enabled: disk.settings.cleanup.stages[st.id] === true }))
  }

  function settingsBody() {
    return {
      settings: disk.settings,
      meta: { updatedAt: null, custom: disk.version > 1 },
      etag: diskEtag(),
      defaults: storageSettingsFixture(),
      stages: stages(),
      sampleSeconds: 60,
      clearMarginPercent: 3,
    }
  }

  function handleStorage(method: string, seg: string[], ifMatch: string | undefined, body: unknown): Response {
    if (seg[0] === 'system') return json(disk.report) // any signed-in user
    if (!need('engineer')) return problem(403, 'your role does not allow this action')
    if (seg[2] === 'settings') {
      if (method === 'GET') return json(settingsBody())
      if (method === 'PUT') {
        if (!need('admin')) return problem(403, 'your role does not allow this action')
        if (!ifMatch) return problem(428, 'If-Match is required')
        if (ifMatch !== diskEtag()) return problem(412, 'the disk settings changed since you read them')
        const next = body as StorageSettings
        const errors: { field: string; code: string; message: string }[] = []
        if (next.thresholds.criticalPercentFree >= next.thresholds.warnPercentFree) {
          errors.push({ field: 'thresholds.criticalPercentFree', code: 'range', message: 'must be lower than the warning percentage' })
        }
        if (next.thresholds.criticalFreeGiB >= next.thresholds.warnFreeGiB) {
          errors.push({ field: 'thresholds.criticalFreeGiB', code: 'range', message: 'must be lower than the warning size' })
        }
        if (errors.length > 0) return problem(422, 'invalid request', errors)
        disk.settings = structuredClone(next)
        disk.report.thresholds = structuredClone(next.thresholds)
        disk.version += 1
        return json(settingsBody())
      }
    }
    if (seg[2] === 'cleanup') {
      if (method === 'GET') {
        return json({ enabled: disk.settings.cleanup.enabled, dryRun: disk.settings.cleanup.dryRun, stages: stages(), actions: disk.actions })
      }
      if (method === 'POST') {
        const b = (body ?? {}) as { stage?: string; dryRun?: boolean }
        if (!STAGE_FIXTURES.some((st) => st.id === b.stage)) return problem(422, 'invalid request', [{ field: 'stage', code: 'unknown', message: 'no such cleanup stage' }])
        if (typeof b.dryRun !== 'boolean') return problem(422, 'invalid request', [{ field: 'dryRun', code: 'required', message: 'say whether this is a preview (true) or a real run (false)' }])
        if (!b.dryRun && !need('admin')) return problem(403, 'a real cleanup needs the administrator role; a preview is open to engineers')
        const tables = disk.preview[b.stage ?? ''] ?? {}
        const rows = Object.values(tables).reduce((n, v) => n + v, 0)
        const action = cleanupActionFixture({
          id: 100 + disk.actions.length,
          trigger: 'manual',
          actor: 'carol',
          stage: b.stage ?? '',
          dryRun: b.dryRun,
          status: b.dryRun ? 'ok' : 'running',
          finishedAt: b.dryRun ? NOW : null,
          rows,
          result: { rows, tables, notes: [] },
          startedAt: NOW,
        })
        disk.actions.unshift(action)
        return json(action, b.dryRun ? 200 : 202)
      }
    }
    return problem(404, 'not found')
  }

  function handlePasswordPolicy(method: string, ifMatch: string | undefined, body: unknown): Response {
    if (!need('engineer')) return problem(403, 'your role does not allow this action')
    if (method === 'GET') {
      if (pp.status !== undefined) return problem(pp.status, 'the password policy is unavailable')
      return json(policyBody())
    }
    if (method !== 'PUT') return problem(405, 'method not allowed')
    if (!need('admin')) return problem(403, 'your role does not allow this action')
    if (!ifMatch) return problem(428, 'If-Match is required: send the ETag of the policy you edited')
    if (ifMatch !== ppEtag()) return problem(412, 'the password policy changed since you read it')
    const next = body as PasswordPolicy
    const errors: { field: string; code: string; message: string }[] = []
    if (!(next.minLength >= 1 && next.minLength <= 128)) errors.push({ field: 'minLength', code: 'range', message: 'between 1 and 128 characters' })
    if (!(next.maxLength >= 1 && next.maxLength <= 256)) errors.push({ field: 'maxLength', code: 'range', message: 'between 1 and 256 bytes' })
    else if (next.maxLength < next.minLength) errors.push({ field: 'maxLength', code: 'range', message: 'not shorter than the minimum length' })
    if (!(next.minClasses >= 0 && next.minClasses <= 4)) errors.push({ field: 'minClasses', code: 'range', message: 'between 0 and 4' })
    if (errors.length > 0) return problem(422, 'invalid password policy', errors)
    pp.policy = structuredClone(next)
    pp.version += 1
    pp.custom = true
    pp.updatedBy = 'alice'
    return json(policyBody())
  }

  function handle(method: string, path: string, query: URLSearchParams, body: unknown, ifMatch?: string): Response | undefined {
    const seg = path.split('/').filter(Boolean)
    const head = seg[0]
    if (head === 'settings' && seg[1] === 'password-policy') {
      if (env.unauthorized()) return problem(401, 'authentication required')
      return handlePasswordPolicy(method, ifMatch, body)
    }
    if (head !== 'users' && head !== 'audit-log' && head !== 'admin' && head !== 'health-summary' && head !== 'system') return undefined
    const isStorage = (head === 'system' && seg[1] === 'storage') || (head === 'admin' && seg[1] === 'storage')
    if (head === 'system' && !isStorage) return undefined
    if (env.unauthorized()) return problem(401, 'authentication required')
    if (isStorage) return handleStorage(method, seg, ifMatch, body)
    if (head === 'users') return handleUsers(method, seg, body)
    if (head === 'audit-log') return method === 'GET' ? handleAudit(seg, query) : problem(405, 'method not allowed')
    if (head === 'health-summary') return json(summaryOf(state.system))
    if (seg[1] === 'system') {
      if (!need('engineer')) return problem(403, 'your role does not allow this action')
      if (state.systemStatus !== undefined) return problem(state.systemStatus, 'the system report is unavailable')
      return json(state.system)
    }
    return undefined
  }

  return { handle, users, audit, state, disk, passwords, sessionsEnded, policy: pp }
}

export type FakeAdminApi = ReturnType<typeof createAdminApi>
