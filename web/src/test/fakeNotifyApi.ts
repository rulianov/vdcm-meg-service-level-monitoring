import type {
  Channel,
  ChannelIn,
  Delivery,
  DeliveryAttempt,
  HaGroupRef,
  Interval,
  Labels,
  MaintenanceWindow,
  NotificationRule,
  RuleIn,
  Silence,
  SilenceMatcher,
  SecretsSet,
  TestResult,
  WindowIn,
} from '@/api/notifications'
import type { Role } from '@/domain/roles'

/*
 * Notifications part of the fake monitor API (tests only). It mirrors internal/notify/http.go: operators read and
 * manage windows and silences, engineers manage channels and rules, secrets are write-only (only `secretsSet`
 * comes back), validation answers 422 with field errors, and a test send reports the outcome it is told to.
 */

export interface FakeNotifyOptions {
  channels?: Channel[]
  rules?: NotificationRule[]
  windows?: MaintenanceWindow[]
  silences?: Silence[]
  deliveries?: Delivery[]
  attempts?: Record<string, DeliveryAttempt[]>
  haGroups?: HaGroupRef[]
  /** Names for the IDs in scopes and matchers. */
  labels?: Labels
  /** Channel id -> the error its test send fails with. */
  testFailures?: Record<string, string>
  /** Channel id -> fields merged into its test answer (for example `detail`, which may be of any shape). */
  testAnswers?: Record<string, Record<string, unknown>>
  /** Answer reads of the delivery log with 500 until `state.failDeliveries` is cleared. */
  failDeliveries?: boolean
}

interface Env {
  role: Role
  unauthorized: () => boolean
}

const RANK: Record<Role, number> = { viewer: 0, operator: 1, engineer: 2, admin: 3 }
const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })
const json = (body: unknown, status = 200) => Response.json(body, { status })
const issue = (field: string, message: string) => ({ field, code: 'invalid', message })

export const channelFixture = (patch: Partial<Channel> & { id: string }): Channel => ({
  name: 'NOC Slack',
  type: 'slack',
  enabled: true,
  config: {},
  secretsSet: { webhookUrl: true },
  createdAt: '2026-11-01T08:00:00.000Z',
  updatedAt: '2026-11-01T08:00:00.000Z',
  ...patch,
})

export const ruleFixture = (patch: Partial<NotificationRule> & { id: string }): NotificationRule => ({
  position: 0,
  name: 'Critical to NOC',
  enabled: true,
  match: { minSeverity: 'major', events: ['open'] },
  channelIds: [],
  groupWaitSeconds: 30,
  repeatSeconds: 3600,
  stopOnMatch: false,
  notifyOnResolve: true,
  ...patch,
})

export const deliveryFixture = (patch: Partial<Delivery> & { id: string }): Delivery => ({
  createdAt: '2026-11-06T09:55:00.000Z',
  channelId: 'c1',
  channelName: 'NOC Slack',
  ruleId: 'r1',
  ruleName: 'Critical to NOC',
  event: 'open',
  status: 'sent',
  attempts: 1,
  sentAt: '2026-11-06T09:55:01.000Z',
  alarmCount: 1,
  title: '[MAJOR] Alarm opened: SRT input link lost',
  alarms: ['SRT input link lost'],
  ...patch,
})

export const windowFixture = (patch: Partial<MaintenanceWindow> & { id: string }): MaintenanceWindow => ({
  scope: { serviceIds: [], vdcmIds: [], haGroupIds: [], tags: ['lab'] },
  from: '2026-11-07T22:00:00.000Z',
  to: '2026-11-08T02:00:00.000Z',
  tz: 'UTC',
  reason: 'Core switch upgrade',
  createdBy: 'alice',
  createdAt: '2026-11-05T09:00:00.000Z',
  state: 'upcoming',
  occurrences: [{ from: '2026-11-07T22:00:00.000Z', to: '2026-11-08T02:00:00.000Z' }],
  ...patch,
})

export const silenceFixture = (patch: Partial<Silence> & { id: string }): Silence => ({
  matcher: { alarmName: 'SRT*' },
  from: '2026-11-06T09:00:00.000Z',
  to: '2026-11-06T11:00:00.000Z',
  reason: 'Known issue',
  createdBy: 'alice',
  state: 'active',
  ...patch,
})

export function createNotifyApi(options: FakeNotifyOptions | undefined, env: Env) {
  const channels = structuredClone(options?.channels ?? [])
  const rules = structuredClone(options?.rules ?? [])
  const windows = structuredClone(options?.windows ?? [])
  const silences = structuredClone(options?.silences ?? [])
  const deliveries = structuredClone(options?.deliveries ?? [])
  const haGroups = options?.haGroups ?? []
  const labels: Labels = { ...options?.labels }
  /** The secrets the server holds: they exist here and in no response. */
  const secrets = new Map<string, Record<string, unknown>>()
  const testFailures = { ...options?.testFailures }
  const testAnswers = { ...options?.testAnswers }
  const state = { failDeliveries: options?.failDeliveries ?? false }
  let next = 100
  const NOW = new Date('2026-11-06T10:00:00.000Z')

  const can = (min: Role) => RANK[env.role] >= RANK[min]
  const idOf = (prefix: string) => `${prefix}${++next}`

  function secretsSetOf(id: string): SecretsSet {
    const held = secrets.get(id) ?? {}
    return {
      password: Boolean(held.password),
      clientSecret: Boolean(held.clientSecret),
      webhookUrl: Boolean(held.webhookUrl),
      botToken: Boolean(held.botToken),
      hmacSecret: Boolean(held.hmacSecret),
      headers: held.headers !== undefined && Object.keys(held.headers as object).length > 0,
    }
  }

  function validateChannel(body: Partial<ChannelIn>, merged: Record<string, unknown>) {
    const errors: { field: string; code: string; message: string }[] = []
    if (!body.name?.trim()) errors.push(issue('name', 'between 1 and 100 characters'))
    const cfg = body.config ?? {}
    switch (body.type) {
      case 'slack':
      case 'teams':
        if (!merged.webhookUrl) errors.push(issue('secrets.webhookUrl', 'required'))
        else if (typeof merged.webhookUrl === 'string' && /127\.0\.0\.1|169\.254\./.test(merged.webhookUrl)) errors.push(issue('secrets.webhookUrl', 'address is not allowed for notifications'))
        break
      case 'telegram':
        if (!merged.botToken) errors.push(issue('secrets.botToken', 'required'))
        if (!cfg.chatId) errors.push(issue('config.chatId', 'a numeric chat ID or @channelname'))
        break
      case 'webhook':
        if (!cfg.url) errors.push(issue('config.url', 'required'))
        break
      case 'email':
        if (cfg.transport === 'graph') {
          if (!cfg.tenantId) errors.push(issue('config.tenantId', 'required'))
          if (!cfg.clientId) errors.push(issue('config.clientId', 'required'))
          if (!merged.clientSecret) errors.push(issue('secrets.clientSecret', 'required'))
        } else if (!cfg.host) errors.push(issue('config.host', 'must be a host name or IP address'))
        if (!cfg.to?.length) errors.push(issue('config.to', 'at least one recipient'))
        break
      default:
        errors.push(issue('type', 'must be email, teams, slack, telegram or webhook'))
    }
    return errors
  }

  function saveChannel(id: string, body: Partial<ChannelIn>, existing?: Channel): Response {
    if (existing && body.type !== undefined && body.type !== existing.type) return problem(422, 'invalid channel', [issue('type', 'the type of a channel cannot change')])
    const held = { ...(secrets.get(id) ?? {}) }
    // A channel that came in as a fixture holds the secrets its `secretsSet` claims; the values are never needed.
    for (const [k, on] of Object.entries(existing?.secretsSet ?? {})) if (on && k !== 'unreadable' && held[k] === undefined) held[k] = '(stored)'
    for (const [k, v] of Object.entries(body.secrets ?? {})) if (v !== undefined && v !== '') held[k] = v
    const merged: Partial<ChannelIn> = { name: existing?.name, type: existing?.type, ...body }
    const errors = validateChannel(merged, held)
    if (errors.length > 0) return problem(422, 'invalid channel', errors)
    if (channels.some((c) => c.name === merged.name && c.id !== id)) return problem(409, 'a channel with this name exists')
    secrets.set(id, held)
    const saved: Channel = {
      id,
      name: merged.name ?? '',
      type: merged.type ?? 'slack',
      enabled: merged.enabled ?? existing?.enabled ?? true,
      config: { ...(existing?.config ?? {}), ...(merged.config ?? {}), ...(body.secrets?.headers ? { headerNames: Object.keys(body.secrets.headers) } : {}) },
      secretsSet: secretsSetOf(id),
      createdAt: existing?.createdAt ?? NOW.toISOString(),
      updatedAt: NOW.toISOString(),
    }
    if (existing) channels.splice(channels.indexOf(existing), 1, saved)
    else channels.push(saved)
    return json(saved, existing ? 200 : 201)
  }

  function validateRule(body: Partial<RuleIn>) {
    const errors: { field: string; code: string; message: string }[] = []
    if (!body.name?.trim()) errors.push(issue('name', 'between 1 and 100 characters'))
    if (!body.channelIds?.length) errors.push(issue('channelIds', 'choose at least one channel'))
    else if (body.channelIds.some((c) => !channels.some((x) => x.id === c))) errors.push(issue('channelIds', 'unknown channel'))
    if (body.match?.alarmNamePattern) {
      try {
        new RegExp(body.match.alarmNamePattern)
      } catch {
        errors.push(issue('match.alarmNamePattern', 'not a valid regular expression'))
      }
    }
    return errors
  }

  const occurrencesOf = (w: { from: string; to: string; recurrence?: WindowIn['recurrence'] }, from: Date, to: Date): Interval[] => {
    const out: Interval[] = []
    const span = new Date(w.to).getTime() - new Date(w.from).getTime()
    const step = w.recurrence ? 86_400_000 : Infinity
    for (let t = new Date(w.from).getTime(); t < to.getTime(); t += step) {
      if (t + span > from.getTime()) out.push({ from: new Date(t).toISOString(), to: new Date(t + span).toISOString() })
      if (!w.recurrence) break
    }
    return out
  }
  const stateOf = (w: { from: string; to: string; recurrence?: unknown }): MaintenanceWindow['state'] =>
    new Date(w.from) <= NOW && NOW < new Date(w.to) ? 'active' : new Date(w.from) > NOW || w.recurrence ? 'upcoming' : 'ended'

  function handle(method: string, path: string, query: URLSearchParams, body: unknown): Response | undefined {
    const seg = path.split('/').filter(Boolean)
    const head = seg[0]
    const mine =
      head === 'notification-channels' || head === 'notification-rules' || (head === 'notifications' && seg[1] === 'deliveries') ||
      head === 'maintenance-windows' || head === 'silences' || head === 'ha-groups'
    if (!mine) return undefined
    if (env.unauthorized()) return problem(401, 'authentication required')
    const write = method !== 'GET'
    const need = (head === 'notification-channels' || head === 'notification-rules') && write ? 'engineer' : 'operator'
    if (!can(need)) return problem(403, 'your role does not allow this action')
    const b = (body ?? {}) as Record<string, unknown>

    if (head === 'ha-groups') return json({ items: haGroups, total: haGroups.length })

    if (head === 'notification-channels') {
      if (seg.length === 1 && method === 'GET') return json({ items: channels, total: channels.length })
      if (seg.length === 1 && method === 'POST') return saveChannel(idOf('c'), { enabled: true, ...(b as Partial<ChannelIn>) })
      const ch = channels.find((c) => c.id === seg[1])
      if (!ch) return problem(404, 'no such channel')
      if (seg.length === 2 && method === 'GET') return json(ch)
      if (seg.length === 2 && method === 'PATCH') return saveChannel(ch.id, b, ch)
      if (seg.length === 2 && method === 'DELETE') {
        channels.splice(channels.indexOf(ch), 1)
        for (const r of rules) r.channelIds = r.channelIds.filter((c) => c !== ch.id)
        return new Response(null, { status: 204 })
      }
      if (seg[2] === 'test' && method === 'POST') {
        const failure = testFailures[ch.id]
        const result: TestResult = { channelId: ch.id, channelName: ch.name, ok: failure === undefined, durationMs: 42, ...(failure === undefined ? { httpStatus: 200 } : { error: failure }) }
        deliveries.unshift(deliveryFixture({ id: idOf('d'), channelId: ch.id, channelName: ch.name, event: 'test', ruleId: undefined, ruleName: undefined, status: failure === undefined ? 'sent' : 'failed', title: '[TEST] Service Health Monitor notification test', lastError: failure, createdAt: NOW.toISOString() }))
        return json({ ...result, ...testAnswers[ch.id] })
      }
    }

    if (head === 'notification-rules') {
      if (seg.length === 1 && method === 'GET') return json({ items: rules, total: rules.length })
      if (seg.length === 1 && method === 'POST') {
        const errors = validateRule(b)
        if (errors.length > 0) return problem(422, 'invalid rule', errors)
        const rule: NotificationRule = { enabled: true, groupWaitSeconds: 30, repeatSeconds: 3600, stopOnMatch: false, notifyOnResolve: false, match: {}, channelIds: [], name: '', ...(b as Partial<RuleIn>), id: idOf('r'), position: rules.length }
        rules.push(rule)
        return json(rule, 201)
      }
      if (seg[1] === 'order' && method === 'PUT') {
        const ids = (b.ids ?? []) as string[]
        if (ids.length !== rules.length || ids.some((id) => !rules.some((r) => r.id === id))) return problem(422, 'the order must list every rule exactly once')
        const sorted = ids.map((id, i) => ({ ...(rules.find((r) => r.id === id) as NotificationRule), position: i }))
        rules.splice(0, rules.length, ...sorted)
        return json({ items: rules, total: rules.length })
      }
      const rule = rules.find((r) => r.id === seg[1])
      if (!rule) return problem(404, 'no such rule')
      if (seg.length === 2 && method === 'GET') return json(rule)
      if (seg.length === 2 && method === 'PATCH') {
        const merged = { ...rule, ...(b as Partial<RuleIn>), match: { ...rule.match, ...((b.match ?? {})) } }
        const errors = validateRule(merged)
        if (errors.length > 0) return problem(422, 'invalid rule', errors)
        rules.splice(rules.indexOf(rule), 1, merged)
        return json(merged)
      }
      if (seg.length === 2 && method === 'DELETE') {
        rules.splice(rules.indexOf(rule), 1)
        return new Response(null, { status: 204 })
      }
      if (seg[2] === 'test' && method === 'POST') {
        const results: TestResult[] = rule.channelIds.map((cid) => {
          const ch = channels.find((c) => c.id === cid)
          const failure = testFailures[cid]
          return { channelId: cid, channelName: ch?.name ?? '', ok: failure === undefined && ch !== undefined, durationMs: 40, ...(failure !== undefined ? { error: failure } : {}) }
        })
        return json({ results })
      }
    }

    if (head === 'notifications') {
      if (state.failDeliveries && method === 'GET') return problem(500, 'the delivery log is unavailable')
      if (seg.length === 2 && method === 'GET') {
        const statuses = query.getAll('status')
        let items = deliveries.filter(
          (d) =>
            (statuses.length === 0 || statuses.includes(d.status)) &&
            (!query.get('channelId') || d.channelId === query.get('channelId')) &&
            (!query.get('q') || `${d.title} ${d.ruleName ?? ''}`.toLowerCase().includes((query.get('q') ?? '').toLowerCase())),
        )
        const total = items.length
        const off = Number(query.get('cursor')) || 0
        const limit = Number(query.get('limit')) || 50
        items = items.slice(off, off + limit)
        return json({ items, total, ...(off + items.length < total && { nextCursor: String(off + items.length) }) })
      }
      const d = deliveries.find((x) => x.id === seg[2])
      if (d && method === 'GET') return json({ delivery: d, attempts: options?.attempts?.[d.id] ?? [] })
      return problem(404, 'no such delivery')
    }

    if (head === 'maintenance-windows') {
      if (seg.length === 1 && method === 'GET') {
        const from = new Date(query.get('from') ?? NOW.toISOString())
        const to = new Date(query.get('to') ?? new Date(NOW.getTime() + 14 * 86_400_000).toISOString())
        const items = windows.map((w) => ({ ...w, state: stateOf(w), occurrences: occurrencesOf(w, from, to) }))
        return json({ items, total: items.length, from, to, labels })
      }
      const validate = (w: Partial<WindowIn>) => {
        const errors: { field: string; code: string; message: string }[] = []
        if (!w.reason?.trim()) errors.push(issue('reason', 'required, at most 500 characters'))
        const s = w.scope
        if (!s || s.serviceIds.length + s.vdcmIds.length + s.haGroupIds.length + s.tags.length === 0) errors.push(issue('scope', 'name at least one service, device, HA group or tag'))
        if (!w.from || !w.to || new Date(w.to) <= new Date(w.from)) errors.push(issue('to', 'must be after from'))
        return errors
      }
      if (seg.length === 1 && method === 'POST') {
        const errors = validate(b)
        if (errors.length > 0) return problem(422, 'invalid maintenance window', errors)
        const input = b as unknown as WindowIn
        const w: MaintenanceWindow = { ...input, recurrence: input.recurrence ?? undefined, id: idOf('w'), createdBy: 'alice', createdAt: NOW.toISOString(), state: 'upcoming', occurrences: [] }
        windows.push(w)
        return json({ ...w, state: stateOf(w), occurrences: occurrencesOf(w, NOW, new Date(NOW.getTime() + 30 * 86_400_000)) }, 201)
      }
      const w = windows.find((x) => x.id === seg[1])
      if (!w) return problem(404, 'no such maintenance window')
      if (seg.length === 2 && method === 'PATCH') {
        const merged = { ...w, ...(b as Partial<WindowIn>), recurrence: 'recurrence' in b ? ((b.recurrence as WindowIn['recurrence']) ?? undefined) : w.recurrence } as MaintenanceWindow
        const errors = validate(merged)
        if (errors.length > 0) return problem(422, 'invalid maintenance window', errors)
        windows.splice(windows.indexOf(w), 1, merged)
        return json(merged)
      }
      if (seg.length === 2 && method === 'DELETE') {
        windows.splice(windows.indexOf(w), 1)
        return new Response(null, { status: 204 })
      }
    }

    if (head === 'silences') {
      if (seg.length === 1 && method === 'GET') {
        const items = silences.filter((s) => query.get('include') === 'expired' || s.state !== 'expired')
        return json({ items, total: items.length, labels })
      }
      if (seg.length === 1 && method === 'POST') {
        const matcher = (typeof b.matcher === 'object' && b.matcher !== null ? b.matcher : {}) as SilenceMatcher
        const reason = typeof b.reason === 'string' ? b.reason : ''
        const seconds = typeof b.durationSeconds === 'number' ? b.durationSeconds : 3600
        const errors: { field: string; code: string; message: string }[] = []
        if (Object.values(matcher).every((v) => !v)) errors.push(issue('matcher', 'name at least one of alarmId, alarmName, entityId, serviceId, vdcmId'))
        if (!reason.trim()) errors.push(issue('reason', 'required, at most 500 characters'))
        if (errors.length > 0) return problem(422, 'invalid silence', errors)
        const s: Silence = { id: idOf('s'), matcher, from: NOW.toISOString(), to: new Date(NOW.getTime() + seconds * 1000).toISOString(), reason, createdBy: 'alice', state: 'active' }
        silences.push(s)
        return json(s, 201)
      }
      const s = silences.find((x) => x.id === seg[1])
      if (!s) return problem(404, 'no such silence')
      if (seg.length === 2 && method === 'PATCH') {
        const errors: { field: string; code: string; message: string }[] = []
        if (typeof b.matcher === 'object' && b.matcher !== null) {
          if (Object.values(b.matcher).every((v) => !v)) errors.push(issue('matcher', 'name at least one of alarmId, alarmName, entityId, serviceId, vdcmId'))
        }
        if (typeof b.reason === 'string' && !b.reason.trim()) errors.push(issue('reason', 'required, at most 500 characters'))
        if (errors.length > 0) return problem(422, 'invalid silence', errors)
        if (typeof b.matcher === 'object' && b.matcher !== null) s.matcher = b.matcher
        if (typeof b.reason === 'string') s.reason = b.reason
        if (typeof b.to === 'string') {
          s.to = b.to
          s.state = 'active'
        }
        return json(s)
      }
      if (seg.length === 2 && method === 'DELETE') {
        if (s.state === 'active') s.state = 'expired'
        else silences.splice(silences.indexOf(s), 1)
        return new Response(null, { status: 204 })
      }
    }
    return problem(404, 'not found')
  }

  return { handle, channels, rules, windows, silences, deliveries, secrets, testFailures, state }
}
