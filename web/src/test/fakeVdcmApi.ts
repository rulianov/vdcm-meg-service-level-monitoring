import type { AlarmEvent, AlarmItem } from '@/api/alarms'
import type { ActivityItem } from '@/api/overview'
import type { Session } from '@/api/session'
import type { ServiceMember, ServiceSummary } from '@/api/services'
import type { TestResult, Vdcm } from '@/api/vdcms'
import type { Role } from '@/domain/roles'
import { createActionsApi, type FakeActionsOptions } from './fakeActionsApi'
import { createReadinessApi, type FakeReadinessOptions } from './fakeReadinessApi'
import { createUpgradeApi, type FakeUpgradeOptions } from './fakeUpgradeApi'
import { createThumbnailApi, type FakeThumbnailOptions } from './fakeThumbnailApi'
import { createAdminApi, type FakeAdminOptions } from './fakeAdminApi'
import { createAuditApi, type FakeAuditOptions } from './fakeAuditApi'
import { createMetricsApi, type FakeMetricsOptions } from './fakeMetricsApi'
import { createCustomMetricsApi, type FakeCustomMetricsOptions } from './fakeCustomMetricsApi'
import { createHistoryApi, type FakeHistoryOptions } from './fakeHistoryApi'
import { createPathApi, type FakePathOptions } from './fakePathApi'
import { createAlarmTimelineApi, type FakeAlarmTimelineOptions } from './fakeAlarmTimelineApi'
import { createIncidentApi, type FakeIncidentOptions } from './fakeIncidentApi'
import { createMaskApi, type FakeMaskOptions } from './fakeMaskApi'
import { createAlarmPolicyApi, type FakePolicyOptions } from './fakeAlarmPolicyApi'
import { createHealthApi, type FakeHealthOptions } from './fakeHealthApi'
import { createHaGroupsApi } from './fakeHaGroupsApi'
import type { HaGroup, HaSuggestion } from '@/api/haGroups'
import { createNotifyApi, type FakeNotifyOptions } from './fakeNotifyApi'
import { overviewGroups } from './fakeOverviewGroups'
import { createSearchApi, type FakeSearchOptions } from './fakeSearchApi'
import { textFilter } from './textFilter'
import { createVdcmImportApi, type FakeVdcmImportOptions } from './fakeVdcmImportApi'
import { createDeviceTagsApi, normalizeTags, tagsProblem } from './fakeDeviceTagsApi'
import { createServiceTagsApi, hasServiceTag } from './fakeServiceTagsApi'

/*
 * In-memory stand-in for the monitor API, used by tests only (never imported by production code).
 * It mirrors the behaviour of internal/registry/http.go that the UI depends on: field validation
 * with problem+json `errors[]`, 409 for a duplicate address, write-only secrets, TOFU pinning.
 */

export const FP_A = 'a1b2c3d4e5f60718293a4b5c6d7e8f90112233445566778899aabbccddeeff00'
export const FP_B = '00ffeeddccbbaa99887766554433221100f9e8d7c6b5a49382716052413a2b1c'

export const urlOf = (input: RequestInfo | URL): string =>
  typeof input === 'string' ? input : input instanceof URL ? input.href : input.url

export interface RecordedRequest {
  method: string
  path: string
  query: URLSearchParams
  body: unknown
  csrf: string | null
}

export function vdcmFixture(patch: Partial<Vdcm> & { id: string }): Vdcm {
  return {
    name: `vdcm-${patch.id}`,
    mgmtHost: `10.0.0.${patch.id.replace(/\D/g, '') || '1'}`,
    restPort: 8443,
    metricsServicePort: 9123,
    metricsHostPort: 9103,
    tls: { mode: 'pinned', fingerprint: FP_A },
    credentials: { read: { username: 'guest', passwordSet: true } },
    ha: { groupId: null, role: 'standalone' },
    health: 'OK',
    reachability: { rest: 'up', serviceMetrics: 'up', hostMetrics: 'up' },
    tags: [],
    product: 'vdcm',
    enabled: true,
    createdAt: '2026-11-01T08:00:00.000Z',
    ...patch,
  }
}

export function okTestResult(overrides: Partial<TestResult> = {}): TestResult {
  return {
    ok: true,
    steps: [
      { name: 'certificate', ok: true, detail: 'certificate read', durationMs: 12 },
      { name: 'tls', ok: true, detail: 'handshake ok', durationMs: 20 },
      { name: 'state', ok: true, detail: 'application running', durationMs: 8 },
      { name: 'login', ok: true, detail: 'logged in as guest', durationMs: 40 },
      { name: 'device', ok: true, detail: 'device information read', durationMs: 31 },
      { name: 'service_metrics', ok: true, detail: ':9123 answers', durationMs: 15 },
      { name: 'host_metrics', ok: true, detail: ':9103 answers', durationMs: 14 },
    ],
    fingerprint: FP_B,
    deviceName: 'xcoder-03',
    version: '26.1.2-93',
    haRole: 'standalone',
    ...overrides,
  }
}

const HEALTH_RANK: Record<string, number> = { ALARM: 0, WARNING: 1, UNKNOWN: 2, MAINTENANCE: 3, OK: 4 }
const SEVERITY_RANK: Record<string, number> = { critical: 0, major: 1, minor: 2, warning: 3, info: 4 }

export function serviceFixture(patch: Partial<ServiceSummary> & { id: string }): ServiceSummary {
  return {
    name: `Service ${patch.id}`,
    health: 'OK',
    healthSince: '2026-11-05T20:00:00.000Z',
    protected: false,
    functions: ['passthrough'],
    vdcms: [{ id: 'a', name: 'Alpha' }],
    alarmCount: 0,
    tags: [],
    memberCount: 1,
    members: [],
    names: [],
    healthCounts: {},
    ...patch,
  }
}

export function alarmFixture(patch: Partial<AlarmItem> & { id: string }): AlarmItem {
  return {
    origin: 'vdcm',
    name: `Alarm ${patch.id}`,
    severity: 'major',
    category: 'loss',
    state: 'open',
    impact: 'service',
    role: 'root',
    subject: { entityId: `e-${patch.id}`, vdcmId: 'a', vdcmName: 'Alpha', kind: 'source', label: 'Source 1' },
    detail: null,
    openedAt: '2026-11-05T20:30:00.000Z',
    flapCount: 0,
    ...patch,
  }
}

/** A member of a service as `GET /services/{id}` lists it; the `endpoint` is the network port or destination of an SRT or RIST stream (test/endpointFixtures). */
export function memberFixture(patch: Partial<ServiceMember> & { entityId: string }): ServiceMember {
  return { vdcmId: 'a', vdcmName: 'Alpha', role: 'output', kind: 'output_ts', label: `OUT ${patch.entityId}`, ...patch }
}

export interface FakeOptions {
  /** `GET /settings/services`: what the Services list groups by and calls a group. */
  servicesSetting?: { groupBy?: string; nameFrom?: string }
  /** `GET /settings/redundancy-model`: the model in force (the default is groups, never saved). */
  redundancyModel?: { model?: string; custom?: boolean; updatedBy?: string; updatedAt?: string | null; fail?: boolean }
  /** `GET /settings/protection`: the rule that says when a service counts as running on its backup. */
  protectionSetting?: { mode?: string; custom?: boolean; updatedBy?: string; updatedAt?: string | null }
  services?: ServiceSummary[]
  /** Services that were merged into another and retired: the old id, the id of the survivor and the retired name (`forwardedFrom` of `GET /services/{id}`). */
  forwards?: Record<string, { to: string; name: string }>
  /** Service ids the server answers as retired (`retiredAt`) without forwarding them. */
  retired?: Record<string, string>
  /** Retired ids the server answers with a `successor` (the service id and name). */
  successors?: Record<string, { id: string; name: string }>
  members?: Record<string, ServiceMember[]>
  alarms?: AlarmItem[]
  /** Event timeline per alarm id. */
  events?: Record<string, AlarmEvent[]>
  /** Alarm id -> services it affects (the list and the single-alarm response carry them). */
  alarmServices?: Record<string, { id: string; name: string; health: string }[]>
  /** Alarm id -> service ids the alarm belongs to (for `/alarms?serviceId=` and `/services/{id}/issues`). */
  alarmsOfService?: Record<string, string[]>
  activity?: ActivityItem[]
  role?: Role
  vdcms?: Vdcm[]
  /** Result of POST /vdcms/test and /vdcms/{id}/test. */
  testResult?: TestResult
  /** Status of POST /vdcms/{id}/discover. */
  discoverStatus?: 202 | 503
  /** Alarm-settings audit: profiles and the stored results (a vDCM without one has never been audited). */
  audit?: FakeAuditOptions
  /** Metrics catalogues and range queries (`/metrics/*`, `/services/{id}/metrics`, `/vdcms/{id}/metrics`). */
  metrics?: FakeMetricsOptions
  /** `/settings/metrics*`: the custom metrics and the charts hidden by default (Admin, Metrics). */
  customMetrics?: FakeCustomMetricsOptions
  /** `GET /services/{id}/path`. */
  path?: FakePathOptions
  /** `GET /services/{id}/actions` and `POST /services/{id}/actions/{actionId}` (redundancy actions). */
  actions?: FakeActionsOptions
  /** `GET /services/{id}/thumbnails`, the image route and `/settings/thumbnails` (live thumbnails). */
  thumbnails?: FakeThumbnailOptions
  /** `GET /vdcms/{id}/readiness`, its `check` and `enable` routes and `POST /vdcms/readiness/enable` (monitoring readiness). */
  readiness?: FakeReadinessOptions
  /** `/upgrade/*` and `/vdcms/{id}/backups` (device software upgrade). */
  upgrade?: FakeUpgradeOptions
  /** Users, audit log, system health (`/users`, `/audit-log`, `/admin/system`, `/health-summary`). */
  admin?: FakeAdminOptions
  /** `GET /services/{id}/alarm-timeline` and `GET /vdcms/{id}/alarm-timeline`. */
  alarmTimeline?: FakeAlarmTimelineOptions
  /** `/incidents`, and acknowledge and comments on alarms. */
  incidents?: FakeIncidentOptions
  /** `/alarm-policy/alarms`: the editable alarm policy overrides. */
  alarmPolicy?: FakePolicyOptions
  /** False: `/overview` answers like a server that has no `unhealthy.groups`. */
  overviewGrouping?: boolean
  /** Alarm masks (`/alarm-masks`), retention and purge (`/admin/retention`, `/admin/purge`). */
  masks?: FakeMaskOptions
  /** `GET /vdcms/{id}/health|interfaces|processes|licences|application` (host and application health). */
  health?: FakeHealthOptions
  /** `GET /services/{id}/timeline` (the History tab) and `GET /reports/*`. */
  history?: FakeHistoryOptions
  /** Notification channels, rules, delivery log, maintenance windows and silences (`/notification-*`, `/notifications/*`, `/maintenance-windows`, `/silences`). */
  notify?: FakeNotifyOptions
  /** `GET /search` (the top-bar search). */
  search?: FakeSearchOptions
  /** `GET|POST /ha-groups` and `PATCH /ha-groups/{id}`; without it `/ha-groups` is the notification pickers' list. */
  haGroups?: HaGroup[]
  /** `GET /ha-groups/suggestions` and `POST /ha-groups/suggestions/{id}/confirm` (the pairs and pools the monitor detected). */
  haSuggestions?: HaSuggestion[]
  /** `GET /vdcms/export.xlsx`, `GET /vdcms/import-template.xlsx` and `POST /vdcms/import`. */
  vdcmImport?: FakeVdcmImportOptions
}

const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

const json = (body: unknown, status = 200) => Response.json(body, { status })

const HOST = /^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$/

interface CredBody { username?: string; password?: string }
interface DefinitionBody {
  name?: string
  mgmtHost?: string
  restPort?: number
  metricsServicePort?: number
  metricsHostPort?: number
  tls?: { mode?: string; fingerprint?: string }
  credentials?: { read?: CredBody; privileged?: CredBody }
  removePrivileged?: boolean
  ha?: { role?: string }
  tags?: string[]
  product?: string
  enabled?: boolean
}

export function createFakeBackend(options: FakeOptions = {}) {
  const { role = 'engineer' } = options
  const vdcms: Vdcm[] = structuredClone(options.vdcms ?? [])
  /** Passwords as the server would hold them: they exist here and nowhere in a response. */
  const secrets = new Map<string, { read: string; priv?: string }>()
  const requests: RecordedRequest[] = []
  let next = 1
  const state = {
    testResult: options.testResult ?? okTestResult(),
    discoverStatus: options.discoverStatus ?? 202,
    /** Answer every read route with 401, as an expired session does. */
    readUnauthorized: false,
    session: {
      user: { id: 'u1', username: 'alice', displayName: 'Alice' },
      role,
      csrfToken: 'csrf-1',
    } satisfies Session,
  }

  function validate(body: DefinitionBody, requireRead: boolean) {
    const errors: { field: string; code: string; message: string }[] = []
    if (body.mgmtHost !== undefined && !HOST.test(body.mgmtHost)) {
      errors.push({ field: 'mgmtHost', code: 'invalid', message: 'must be an IP address or host name, without scheme or path' })
    }
    if (requireRead && body.mgmtHost === undefined) errors.push({ field: 'mgmtHost', code: 'invalid', message: 'required' })
    const fp = body.tls?.fingerprint
    if (fp !== undefined && fp !== '' && !/^[0-9a-f]{64}$/.test(fp)) {
      errors.push({ field: 'tls.fingerprint', code: 'invalid', message: 'must be the 64 hex digits of a SHA-256 certificate fingerprint' })
    }
    if (requireRead) {
      const read = body.credentials?.read
      if (!read) errors.push({ field: 'credentials.read', code: 'required', message: 'a read credential is required' })
      else {
        if (!read.username?.trim()) errors.push({ field: 'credentials.read.username', code: 'invalid', message: 'required, at most 256 characters' })
        if (!read.password) errors.push({ field: 'credentials.read.password', code: 'invalid', message: 'required, at most 256 characters' })
      }
    }
    return errors
  }


  const services = options.services ?? []
  const alarms = options.alarms ?? []
  const audit = createAuditApi(options.audit, { vdcms, role, unauthorized: () => state.readUnauthorized })
  const customMetrics = createCustomMetricsApi(options.customMetrics, { role })
  const metrics = createMetricsApi(options.metrics, { unauthorized: () => state.readUnauthorized, defaultHidden: () => customMetrics.state.defaultHidden })
  const paths = createPathApi(options.path, { unauthorized: () => state.readUnauthorized })
  const actionsApi = createActionsApi(options.actions, { role, unauthorized: () => state.readUnauthorized })
  const thumbnailApi = createThumbnailApi(options.thumbnails, { role, unauthorized: () => state.readUnauthorized })
  const upgradeApi = createUpgradeApi(options.upgrade, { role, vdcms })
  const readiness = createReadinessApi(options.readiness, {
    role,
    unauthorized: () => state.readUnauthorized,
    vdcm: (id) => {
      const v = vdcms.find((x) => x.id === id)
      return v && { id, name: v.name, mgmtHost: v.mgmtHost, enabled: v.enabled }
    },
  })
  const history = createHistoryApi(options.history, { unauthorized: () => state.readUnauthorized })
  const haGroupsApi = createHaGroupsApi(options.haGroups, { role, unauthorized: () => state.readUnauthorized, vdcms: () => vdcms }, options.haSuggestions)
  const notify = createNotifyApi(options.notify, { role, unauthorized: () => state.readUnauthorized })
  const serviceTagsApi = createServiceTagsApi({ services: () => services, role, unauthorized: () => state.readUnauthorized })
  const deviceTagsApi = createDeviceTagsApi({ vdcms: () => vdcms, unauthorized: () => state.readUnauthorized })
  const vdcmImportApi = createVdcmImportApi(options.vdcmImport, { role, unauthorized: () => state.readUnauthorized, addVdcm: (v) => vdcms.push(v) })
  const searchApi = createSearchApi(options.search, { unauthorized: () => state.readUnauthorized })
  const admin = createAdminApi({ selfId: 'u1', ...options.admin }, { role, unauthorized: () => state.readUnauthorized })
  const incidentApi = createIncidentApi(options.incidents, { role, alarms: () => alarms, alarmsOfService: () => options.alarmsOfService, unauthorized: () => state.readUnauthorized })
  const alarmPolicy = createAlarmPolicyApi(options.alarmPolicy, { role, unauthorized: () => state.readUnauthorized, ifMatch: () => lastIfMatch })
  const alarmTimeline = createAlarmTimelineApi(options.alarmTimeline, { unauthorized: () => state.readUnauthorized })
  let lastIfMatch: string | null = null // the If-Match of the request being handled
  const masks = createMaskApi(options.masks, { role, unauthorized: () => state.readUnauthorized, ifMatch: () => lastIfMatch })
  const health = createHealthApi(options.health, { unauthorized: () => state.readUnauthorized, vdcmIds: () => vdcms.map((v) => v.id) })

  function page<T>(items: T[], query: URLSearchParams) {
    const limit = Math.min(Number(query.get('limit')) || 100, 500)
    const off = Math.max(Number(query.get('cursor')) || 0, 0)
    const slice = items.slice(off, off + limit)
    return { items: slice, total: items.length, ...(off + slice.length < items.length && { nextCursor: String(off + slice.length) }) }
  }

  function alarmsOf(serviceId: string) {
    return alarms.filter((a) => options.alarmsOfService?.[a.id]?.includes(serviceId))
  }

  function handleRead(path: string, query: URLSearchParams): Response | null {
    const seg = path.split('/').filter(Boolean)
    if (!['overview', 'services', 'alarms'].includes(seg[0] ?? '')) return null
    if (state.readUnauthorized) return problem(401, 'sign in')
    if (seg[0] === 'overview') {
      const counts: Record<string, number> = { total: 0, ALARM: 0, WARNING: 0, OK: 0, UNKNOWN: 0, MAINTENANCE: 0 }
      for (const s of services) {
        counts[s.health] = (counts[s.health] ?? 0) + 1
        counts.total = (counts.total ?? 0) + 1
      }
      const unhealthy = services
        .filter((s) => ['ALARM', 'WARNING', 'UNKNOWN'].includes(s.health))
        .sort((x, y) => (HEALTH_RANK[x.health] ?? 9) - (HEALTH_RANK[y.health] ?? 9) || x.name.localeCompare(y.name))
      const up = vdcms.filter((v) => v.enabled && v.reachability.rest === 'up').length
      return json({
        generatedAt: '2026-11-05T21:04:12.000Z',
        services: counts,
        vdcms: {
          total: vdcms.filter((v) => v.enabled).length,
          up,
          down: vdcms.filter((v) => v.enabled && !['up', 'unknown'].includes(v.reachability.rest)).length,
          degraded: vdcms.filter((v) => v.enabled && v.health === 'WARNING').length,
        },
        alarms: { open: alarms.filter((a) => a.state !== 'cleared').length },
        unhealthy: {
          items: unhealthy.slice(0, 50),
          total: unhealthy.length,
          // Like the server, grouped by the open incident that explains each service (`overviewGrouping: false` is an older server).
          ...(options.overviewGrouping !== false && overviewGroups(unhealthy, options.incidents?.incidents ?? [])),
        },
        activity: options.activity ?? [],
      })
    }
    if (seg[0] === 'services') {
      if (seg.length === 1) {
        const states = query.getAll('state')
        const fns = query.getAll('function')
        const text = textFilter(query)
        if (text.problem) return problem(400, text.problem)
        const items = services
          .filter(
            (s) =>
              (states.length === 0 || states.includes(s.health)) &&
              (fns.length === 0 || s.functions.some((f) => fns.includes(f))) &&
              (!query.get('vdcmId') || s.vdcms.some((v) => v.id === query.get('vdcmId'))) &&
              hasServiceTag(s, query.get('tag')) &&
              (query.get('identity') !== 'unreliable' || (s.identity !== undefined && !s.identity.reliable)) &&
              [s.name, s.channelId ?? '', ...s.members.flatMap((m) => [m.name, m.id])].some((t) => text.matchesPhrase(t)),
          )
          .sort((x, y) => (HEALTH_RANK[x.health] ?? 9) - (HEALTH_RANK[y.health] ?? 9) || x.name.localeCompare(y.name))
        if (query.get('group') === 'channel') {
          // Like the server: one entry per channel (case, spaces and punctuation ignored), worst first.
          const norm = (t: string) => t.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '')
          const keyOf = (s: ServiceSummary) =>
            servicesSetting.groupBy === 'none'
              ? s.id
              : servicesSetting.groupBy === 'name'
                ? norm(s.name) || s.id
                : servicesSetting.groupBy === 'channel_id_only'
                  ? norm(s.channelId ?? '') || s.id
                  : norm(s.channelId || s.name) || s.id
          const groups = new Map<string, ServiceSummary[]>()
          for (const s of items) groups.set(keyOf(s), [...(groups.get(keyOf(s)) ?? []), s])
          const entries = [...groups].map(([key, members]) => {
            const first = members[0] as ServiceSummary
            return {
              key,
              name: servicesSetting.nameFrom === 'channel_id' ? (members.find((m) => m.channelId)?.channelId ?? first.name) : first.name,
              channelId: first.channelId,
              health: first.health,
              healthSince: first.healthSince,
              functions: [...new Set(members.flatMap((m) => m.functions))],
              vdcms: [...new Map(members.flatMap((m) => m.vdcms).map((v) => [v.id, v])).values()],
              worstIssue: members.find((m) => m.worstIssue)?.worstIssue,
              alarmCount: members.reduce((n, m) => n + m.alarmCount, 0),
              count: members.length,
              services: members,
            }
          })
          return json({ ...page(entries, query), grouping: { groupBy: servicesSetting.groupBy, nameFrom: servicesSetting.nameFrom } })
        }
        return json(page(items, query))
      }
      // Like the server, any id of a merged service's members opens the merged service (service.id is the canonical id).
      const forward = options.forwards?.[seg[1] ?? '']
      const svc = services.find((s) => s.id === (forward?.to ?? seg[1]) || s.members.some((m) => m.id === seg[1]))
      if (!svc) return problem(404, 'no such service')
      if (seg[2] === 'issues') {
        const items = [svc.id, ...svc.members.map((m) => m.id)].flatMap((id) => alarmsOf(id)).filter((a) => a.state !== 'cleared')
        return json({ items, total: items.length })
      }
      return json({ service: svc, members: options.members?.[svc.id] ?? [], requestedId: seg[1], ...(options.retired?.[seg[1] ?? ''] !== undefined && { retiredAt: options.retired[seg[1] ?? ''], ...(options.successors?.[seg[1] ?? ''] && { successor: options.successors[seg[1] ?? ''] }) }), ...(forward && { forwardedFrom: { id: seg[1], name: forward.name } }) })
    }
    // alarms
    if (seg.length === 1) {
      const st = query.get('state') ?? 'open'
      if (!['open', 'soaking', 'flapping', 'clearing', 'cleared', 'all'].includes(st)) return problem(400, 'state must be open, soaking, flapping, clearing, cleared or all')
      const from = query.get('from')
      const to = query.get('to')
      if (from !== null && Number.isNaN(Date.parse(from))) return problem(400, 'from must be an RFC 3339 time')
      if (to !== null && Number.isNaN(Date.parse(to))) return problem(400, 'to must be an RFC 3339 time')
      if (from !== null && to !== null && Date.parse(from) > Date.parse(to)) return problem(400, 'from must not be after to')
      // Like the server: every word of q has to be found in the alarm, its vDCM, its entity or its services.
      const text = textFilter(query)
      if (text.problem) return problem(400, text.problem)
      const textOf = (a: AlarmItem) =>
        [a.name, a.subjectText ?? '', a.subject.vdcmName, a.subject.label, ...(a.pids ?? []), ...(options.alarmServices?.[a.id]?.map((s) => s.name) ?? []), JSON.stringify(a.detail ?? '')]
          .join(' ')
      const sev = query.getAll('severity')
      const items = alarms
        .filter(
          (a) =>
            (st === 'all' || (st === 'open' ? a.state !== 'cleared' && a.state !== 'soaking' : a.state === st)) &&
            (sev.length === 0 || sev.includes(a.severity)) &&
            (!query.get('vdcmId') || a.subject.vdcmId === query.get('vdcmId')) &&
            (!query.get('serviceId') || options.alarmsOfService?.[a.id]?.includes(query.get('serviceId') ?? '')) &&
            (query.get('bound') === null || (query.get('bound') === 'true') === Boolean(a.subject.entityId)) &&
            // From / to: open at any time in the range (API_SPEC §3.4).
            (to === null || Date.parse(a.openedAt) <= Date.parse(to)) &&
            (from === null || a.clearedAt === undefined || Date.parse(a.clearedAt) >= Date.parse(from)) &&
            text.matchesAll(textOf(a)) &&
            text.matchesNames(a.name),
        )
        .sort((x, y) => (SEVERITY_RANK[x.severity] ?? 9) - (SEVERITY_RANK[y.severity] ?? 9) || y.openedAt.localeCompare(x.openedAt))
      // Like the server, the list carries the services each alarm affects and omits the member when there is none.
      const withServices = items.map((a) => {
        const affected = options.alarmServices?.[a.id]
        return affected && affected.length > 0 ? { ...a, services: affected } : a
      })
      return json(page(withServices, query))
    }
    const alarm = alarms.find((a) => a.id === seg[1])
    if (!alarm) return problem(404, 'no such alarm')
    const withServices = { ...alarm, services: options.alarmServices?.[alarm.id] }
    return json({ alarm: withServices, events: options.events?.[alarm.id] ?? [], comments: incidentApi.alarmComments(alarm.id) })
  }

  const settingsDefaults = { groupBy: 'channel_id', nameFrom: 'service' }
  let servicesSetting: { groupBy: string; nameFrom: string } & { custom?: boolean; updatedBy?: string; updatedAt?: string | null } = { ...settingsDefaults, ...options.servicesSetting }
  const settingsBody = () => ({ ...settingsDefaults, ...servicesSetting, custom: servicesSetting.custom ?? false, updatedAt: servicesSetting.updatedAt ?? null, defaults: settingsDefaults })

  const protectionDefaults = { mode: 'failover' }
  let protectionSetting: { mode: string; custom?: boolean; updatedBy?: string; updatedAt?: string | null } = { ...protectionDefaults, ...options.protectionSetting }
  const protectionBody = () => ({ ...protectionSetting, custom: protectionSetting.custom ?? false, updatedAt: protectionSetting.updatedAt ?? null, defaults: protectionDefaults })

  function handle(method: string, path: string, query: URLSearchParams, body: unknown): Response {
    if (path === '/settings/redundancy-model' && method === 'GET') {
      if (role !== 'engineer' && role !== 'admin') return problem(403, 'engineer or admin only')
      const m = options.redundancyModel ?? {}
      if (m.fail) return problem(500, 'could not read the settings')
      return json({ model: m.model ?? 'groups', custom: m.custom ?? false, updatedAt: m.updatedAt ?? null, updatedBy: m.updatedBy, defaults: { model: 'groups' } })
    }
    if (path === '/settings/protection') {
      if (method === 'GET') return json(protectionBody())
      if (method === 'PUT') {
        if (role !== 'admin') return problem(403, 'admin only')
        const mode = (body as { mode?: string }).mode
        if (mode !== 'failover' && mode !== 'any_backup' && mode !== 'off') return problem(422, 'mode must be "failover", "any_backup" or "off"')
        protectionSetting = { mode, custom: true, updatedBy: 'admin', updatedAt: '2026-11-07T10:00:00.000Z' }
        return json(protectionBody())
      }
    }
    if (path === '/settings/services') {
      if (method === 'GET') return json(settingsBody())
      if (method === 'PUT') {
        if (role !== 'admin') return problem(403, 'admin only')
        servicesSetting = { ...(body as { groupBy: string; nameFrom: string }), custom: true, updatedBy: 'admin', updatedAt: '2026-11-07T10:00:00.000Z' }
        return json(settingsBody())
      }
    }
    const serviceTagsResponse = serviceTagsApi.handle(method, path, body)
    if (serviceTagsResponse) return serviceTagsResponse
    const deviceTagsResponse = deviceTagsApi.handle(method, path)
    if (deviceTagsResponse) return deviceTagsResponse
    const incidentResponse = incidentApi.handle(method, path, query, body)
    if (incidentResponse) return incidentResponse
    const policyResponse = alarmPolicy.handle(method, path, query, body)
    if (policyResponse) return policyResponse
    const customMetricsResponse = customMetrics.handle(method, path, body, lastIfMatch)
    if (customMetricsResponse) return customMetricsResponse
    const metricsResponse = metrics.handle(method, path, query, body)
    if (metricsResponse) return metricsResponse
    const maskResponse = masks.handle(method, path, query, body)
    if (maskResponse) return maskResponse
    const timelineResponse = alarmTimeline.handle(method, path, query)
    if (timelineResponse) return timelineResponse
    const healthResponse = health.handle(method, path)
    if (healthResponse) return healthResponse
    const haGroupsResponse = haGroupsApi.handle(method, path, body)
    if (haGroupsResponse) return haGroupsResponse
    const notifyResponse = notify.handle(method, path, query, body)
    if (notifyResponse) return notifyResponse
    const importResponse = vdcmImportApi.handle(method, path, query, body)
    if (importResponse) return importResponse
    const searchResponse = searchApi.handle(method, path, query)
    if (searchResponse) return searchResponse
    const adminResponse = admin.handle(method, path, query, body, lastIfMatch ?? undefined)
    if (adminResponse) return adminResponse
    const historyResponse = history.handle(method, path, query)
    if (historyResponse) return historyResponse
    const thumbnailResponse = thumbnailApi.handle(method, path, query, body)
    if (thumbnailResponse) return thumbnailResponse
    const readinessResponse = readiness.handle(method, path, query, body)
    if (readinessResponse) return readinessResponse
    const upgradeResponse = upgradeApi.handle(method, path, query, body)
    if (upgradeResponse) return upgradeResponse
    const actionsResponse = actionsApi.handle(method, path, query, body)
    if (actionsResponse) return actionsResponse
    const pathResponse = paths.handle(method, path, query)
    if (pathResponse) return pathResponse
    const readResponse = handleRead(path, query)
    if (readResponse) return readResponse
    const auditResponse = audit.handle(method, path, query, body)
    if (auditResponse) return auditResponse
    const segments = path.split('/').filter(Boolean) // ['vdcms', id?, action?]
    if (path === '/auth/session') return json(state.session)
    if (segments[0] !== 'vdcms') return problem(404, 'not found')
    const id = segments[1]
    const action = segments[2]

    if (segments.length === 1 && method === 'GET') {
      const text = textFilter(query)
      if (text.problem) return problem(400, text.problem)
      const product = query.get('product')
      if (product !== null && product !== 'vdcm' && product !== 'meg') return problem(400, 'product must be vdcm or meg')
      const items = vdcms.filter(
        (v) =>
          (!query.get('health') || v.health === query.get('health')) &&
          (!query.get('tag') || v.tags.some((t) => t.toLowerCase() === (query.get('tag') ?? '').toLowerCase())) &&
          (product === null || v.product === product) &&
          [v.name, v.deviceName ?? '', v.mgmtHost, ...v.tags].some((t) => text.matchesPhrase(t)),
      )
      return json({ items, total: items.length })
    }

    const mutating = method !== 'GET'
    if (mutating && role !== 'engineer' && role !== 'admin') return problem(403, 'requires the engineer role')

    if (segments.length === 1 && method === 'POST') {
      const b = body as DefinitionBody
      const errors = validate(b, true)
      if (errors.length > 0) return problem(422, 'invalid device', errors)
      const refused = tagsProblem(b.tags)
      if (refused) return refused
      if (b.product !== undefined && b.product !== 'vdcm' && b.product !== 'meg') {
        return problem(422, 'invalid device', [{ field: 'product', code: 'invalid', message: 'must be vdcm or meg' }])
      }
      const host = b.mgmtHost ?? ''
      const port = b.restPort ?? 8443
      if (vdcms.some((v) => v.mgmtHost === host && v.restPort === port)) {
        return problem(409, 'a device with this address and port is already registered')
      }
      const mode = b.tls?.mode === 'verify' || b.tls?.mode === 'insecure' ? b.tls.mode : 'pinned'
      const created = vdcmFixture({
        id: `new${next++}`,
        name: b.name ?? '',
        mgmtHost: host,
        restPort: port,
        metricsServicePort: b.metricsServicePort ?? 9123,
        metricsHostPort: b.metricsHostPort ?? 9103,
        tls: mode === 'pinned' ? { mode, fingerprint: b.tls?.fingerprint || state.testResult.fingerprint } : { mode },
        credentials: {
          read: { username: b.credentials?.read?.username ?? '', passwordSet: true },
          ...(b.credentials?.privileged && { privileged: { username: b.credentials.privileged.username ?? '', passwordSet: true } }),
        },
        ha: { groupId: null, role: (b.ha?.role as Vdcm['ha']['role'] | undefined) ?? 'standalone' },
        tags: normalizeTags(b.tags ?? []),
        product: b.product === 'meg' ? 'meg' : 'vdcm',
        enabled: b.enabled ?? true,
        health: 'UNKNOWN',
        reachability: { rest: 'unknown', serviceMetrics: 'unknown', hostMetrics: 'unknown' },
      })
      vdcms.push(created)
      secrets.set(created.id, { read: b.credentials?.read?.password ?? '', priv: b.credentials?.privileged?.password })
      return json(created, 201)
    }

    if (segments.length === 2 && id === 'test' && method === 'POST') {
      const errors = validate(body as DefinitionBody, true)
      return errors.length > 0 ? problem(422, 'invalid device', errors) : json(state.testResult)
    }

    const current = vdcms.find((v) => v.id === id)
    if (!current) return problem(404, 'no such device')

    if (segments.length === 2 && method === 'GET') return json(current)
    if (segments.length === 2 && method === 'DELETE') {
      vdcms.splice(vdcms.indexOf(current), 1)
      return new Response(null, { status: 204 })
    }
    if (segments.length === 2 && method === 'PATCH') {
      const b = body as DefinitionBody
      const errors = validate(b, false)
      if (errors.length > 0) return problem(422, 'invalid device', errors)
      const refused = tagsProblem(b.tags)
      if (refused) return refused
      if (b.product !== undefined && b.product !== 'vdcm' && b.product !== 'meg') {
        return problem(422, 'invalid device', [{ field: 'product', code: 'invalid', message: 'must be vdcm or meg' }])
      }
      // As the server does (docs/AUDIT_2026-11-13.md S-1): a change of address, port, TLS mode or pinned certificate
      // needs fresh credentials, which replace the stored ones.
      const mode = b.tls?.mode ?? current.tls.mode
      const retargets =
        (b.mgmtHost !== undefined && b.mgmtHost.trim().toLowerCase() !== current.mgmtHost.toLowerCase()) ||
        (b.restPort !== undefined && b.restPort !== current.restPort) ||
        (b.metricsServicePort !== undefined && b.metricsServicePort !== current.metricsServicePort) ||
        (b.metricsHostPort !== undefined && b.metricsHostPort !== current.metricsHostPort) ||
        mode !== current.tls.mode ||
        (mode === 'pinned' && b.tls?.fingerprint !== undefined && b.tls.fingerprint !== (current.tls.fingerprint ?? ''))
      if (retargets) {
        const full = (c?: CredBody) => c?.username !== undefined && c.password !== undefined
        const needPriv = current.credentials.privileged !== undefined && b.removePrivileged !== true
        if (!full(b.credentials?.read) || (needPriv && !full(b.credentials?.privileged))) {
          return problem(422, 'invalid device', [
            {
              field: 'credentials',
              code: 'credentials_required',
              message: 'This change points the stored credentials at a different endpoint, so the stored password is not reused.',
            },
          ])
        }
      }
      if (b.product !== undefined) current.product = b.product
      if (b.name !== undefined) current.name = b.name
      if (b.mgmtHost !== undefined) current.mgmtHost = b.mgmtHost
      if (b.restPort !== undefined) current.restPort = b.restPort
      if (b.metricsServicePort !== undefined) current.metricsServicePort = b.metricsServicePort
      if (b.metricsHostPort !== undefined) current.metricsHostPort = b.metricsHostPort
      if (b.tls?.mode === 'verify' || b.tls?.mode === 'pinned' || b.tls?.mode === 'insecure') current.tls.mode = b.tls.mode
      if (b.tls?.fingerprint !== undefined) current.tls.fingerprint = b.tls.fingerprint
      if (b.credentials?.read?.username !== undefined) current.credentials.read.username = b.credentials.read.username
      const held = secrets.get(current.id) ?? { read: '' }
      if (b.credentials?.read?.password !== undefined) held.read = b.credentials.read.password
      secrets.set(current.id, held)
      if (b.credentials?.privileged?.password !== undefined) held.priv = b.credentials.privileged.password
      if (b.credentials?.privileged?.username !== undefined && current.credentials.privileged !== undefined) {
        current.credentials.privileged.username = b.credentials.privileged.username
      }
      if (b.removePrivileged) delete current.credentials.privileged
      if (b.tags !== undefined) current.tags = normalizeTags(b.tags)
      if (b.enabled !== undefined) current.enabled = b.enabled
      if (b.ha?.role !== undefined) current.ha.role = b.ha.role as Vdcm['ha']['role']
      return json(current)
    }
    if (segments.length === 3 && action === 'test' && method === 'POST') return json(state.testResult)
    if (segments.length === 3 && action === 'discover' && method === 'POST') {
      return state.discoverStatus === 202
        ? json({ status: 'queued' }, 202)
        : problem(503, 'discovery is not running in this process')
    }
    return problem(404, 'not found')
  }

  const fetchMock = vi.fn<typeof fetch>((input, init) => {
    const raw = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    const url = new URL(raw, 'http://localhost')
    const path = url.pathname.replace(/^\/api\/v1/, '')
    const method = init?.method ?? 'GET'
    const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : init?.body instanceof FormData || Object.prototype.toString.call(init?.body) === '[object ArrayBuffer]' ? (init?.body as ArrayBuffer) : undefined
    const headers = new Headers(init?.headers)
    requests.push({ method, path, query: url.searchParams, body, csrf: headers.get('X-CSRF-Token') })
    lastIfMatch = headers.get('If-Match')
    const hold = upgradeApi.gate(method, path, url.searchParams)
    if (hold !== undefined) {
      const signal = init?.signal
      const aborted = new Promise<never>((_, reject) => {
        signal?.addEventListener('abort', () => {
          reject(new DOMException('The operation was aborted.', 'AbortError'))
        })
      })
      return Promise.race([
        // A request dropped by an abort never reaches the monitor.
        hold.then(() => (signal?.aborted === true ? aborted : handle(method, path, url.searchParams, body))),
        aborted,
      ])
    }
    const response = handle(method, path, url.searchParams, body)
    const gate = method === 'PATCH' ? serviceTagsApi.gate() : null
    return gate ? gate.then(() => response) : Promise.resolve(response)
  })

  return {
    fetch: fetchMock,
    vdcms,
    secrets,
    audit,
    admin,
    metrics,
    customMetrics,
    alarmTimeline,
    masks,
    alarmPolicy,
    health,
    notify,
    haGroups: haGroupsApi.groups,
    haSuggestions: haGroupsApi.suggestions,
    haDismissed: haGroupsApi.dismissed,
    searchApi,
    readiness,
    upgrade: upgradeApi,
    vdcmImport: vdcmImportApi,
    deviceTags: deviceTagsApi,
    serviceTags: serviceTagsApi,
    requests,
    state,
    /** Requests other than the session and list polling, i.e. what the user did. */
    writes: () => requests.filter((r) => r.method !== 'GET'),
    find: (method: string, pathPattern: RegExp) => requests.filter((r) => r.method === method && pathPattern.test(r.path)),
  }
}

export type FakeBackend = ReturnType<typeof createFakeBackend>
