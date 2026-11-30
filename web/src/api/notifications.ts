import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'
import { queryString, type Page } from './readApi'

/*
 * Notifications API (API_SPEC §3.9): channels, rules, delivery log, maintenance windows and silences. Shapes follow
 * internal/notify/http.go and internal/maintenance/window.go, which are the source of truth until api/openapi.yaml
 * exists. Operators read everything and manage maintenance windows and silences; engineers manage channels and rules.
 *
 * Secrets are write-only: a channel response only says which secrets are set (`secretsSet`).
 */

const POLL_MS = 15_000

export const CHANNEL_TYPES = ['email', 'slack', 'teams', 'telegram', 'webhook'] as const
export type ChannelType = (typeof CHANNEL_TYPES)[number]

export const CHANNEL_TYPE_LABEL: Record<ChannelType, string> = {
  email: 'Email (SMTP server, also Exchange on-premises)',
  slack: 'Slack',
  teams: 'MS Teams',
  telegram: 'Telegram',
  webhook: 'Webhook',
}

export type SmtpSecurity = 'none' | 'starttls' | 'tls'
export type EmailTransport = 'smtp' | 'graph'
export type SmtpAuthMechanism = 'auto' | 'plain' | 'login'
export type GraphCloud = 'global' | 'usgov' | 'china'
export type EmailLayout = 'compact' | 'wide'
export type EmailSubjectStyle = 'status' | 'thread'
export type EmailImportance = 'auto' | 'normal'

/** The non-secret settings of a channel. Each type uses its own fields. */
export interface ChannelConfig {
  host?: string
  port?: number
  security?: SmtpSecurity
  username?: string
  from?: string
  to?: string[]
  subjectPrefix?: string
  tlsSkipVerify?: boolean
  /** Email transport: absent or 'smtp' is an SMTP server, 'graph' is Microsoft 365 / Exchange Online. */
  transport?: EmailTransport
  /** SMTP sign-in mechanism; absent is 'auto'. ('xoauth2' is not supported yet.) */
  authMechanism?: SmtpAuthMechanism
  heloName?: string
  /** Extra trusted CA certificates (PEM); public data, not a secret. */
  tlsCaPem?: string
  returnPath?: string
  /** Graph: the tenant's directory ID or domain, and the application (client) ID; identifiers, not secrets. */
  tenantId?: string
  clientId?: string
  cloud?: GraphCloud
  cc?: string[]
  bcc?: string[]
  replyTo?: string
  /** Absent is 'compact' (every channel stored before the field existed). */
  layout?: EmailLayout
  subjectStyle?: EmailSubjectStyle
  importance?: EmailImportance
  /** IANA time zone name; absent is UTC. */
  timeZone?: string
  /** The day (YYYY-MM-DD) the password or client secret expires; informational. */
  secretExpiresAt?: string
  chatId?: string
  url?: string
  format?: 'json' | 'alertmanager'
  /** Names of the custom headers; their values are secret. */
  headerNames?: string[]
  rateLimitPerMinute?: number
}

/** Which secrets exist. The values are never returned. */
export type SecretsSet = Partial<
  Record<'password' | 'clientSecret' | 'webhookUrl' | 'botToken' | 'hmacSecret' | 'headers' | 'unreadable', boolean>
>

export interface Channel {
  id: string
  name: string
  type: ChannelType
  enabled: boolean
  config: ChannelConfig
  secretsSet: SecretsSet
  createdAt: string
  updatedAt: string
}

/** Secrets to set; an omitted secret keeps its stored value. */
export interface ChannelSecretsIn {
  password?: string
  /** Graph: the Entra application's client secret (the Value, not the Secret ID). */
  clientSecret?: string
  webhookUrl?: string
  botToken?: string
  hmacSecret?: string
  headers?: Record<string, string>
}

export interface ChannelIn {
  name: string
  type: ChannelType
  enabled: boolean
  config: ChannelConfig
  secrets?: ChannelSecretsIn
}

/** One step of a send (connect, starttls, auth, rcpt, data ...) with the time it took. */
export interface SendStep {
  name: string
  ok: boolean
  ms: number
  note?: string
}

/** What the sender learned about the exchange; absent when it reported nothing. Never contains a secret. */
export interface TestDetail {
  /** The server's final answer, e.g. '250 2.6.0 Queued mail for delivery'. */
  reply?: string
  steps?: SendStep[]
  warnings?: string[]
}

export interface TestResult {
  channelId: string
  channelName: string
  ok: boolean
  error?: string
  httpStatus?: number
  durationMs: number
  deliveryId?: string
  detail?: TestDetail
}

export const SEVERITIES = ['info', 'warning', 'minor', 'major', 'critical'] as const
export type NotifySeverity = (typeof SEVERITIES)[number]

export const RULE_EVENTS = ['open', 'flapping', 'cleared'] as const
export type RuleEvent = (typeof RULE_EVENTS)[number]

export interface Schedule {
  tz: string
  /** ISO weekdays, 1 = Monday .. 7 = Sunday; empty: every day. */
  days: number[]
  from: string
  to: string
}

export interface RuleMatch {
  minSeverity?: NotifySeverity
  events?: RuleEvent[]
  categories?: string[]
  serviceTags?: string[]
  vdcmIds?: string[]
  haGroupIds?: string[]
  alarmNamePattern?: string
  schedule?: Schedule
}

export interface NotificationRule {
  id: string
  position: number
  name: string
  enabled: boolean
  match: RuleMatch
  channelIds: string[]
  groupWaitSeconds: number
  repeatSeconds: number
  stopOnMatch: boolean
  notifyOnResolve: boolean
}

export type RuleIn = Omit<NotificationRule, 'id' | 'position'>

export const DELIVERY_STATUSES = ['queued', 'sending', 'sent', 'failed', 'dead', 'suppressed'] as const
export type DeliveryStatus = (typeof DELIVERY_STATUSES)[number]

export interface Delivery {
  id: string
  createdAt: string
  channelId: string
  channelName: string
  ruleId?: string
  ruleName?: string
  event: string
  status: DeliveryStatus
  attempts: number
  nextAttemptAt?: string
  lastError?: string
  note?: string
  sentAt?: string
  alarmCount: number
  title: string
  alarms: string[]
}

export interface DeliveryAttempt {
  at: string
  ok: boolean
  error?: string
  httpStatus?: number
  durationMs: number
}

export interface DeliveryDetail {
  delivery: Delivery
  attempts: DeliveryAttempt[]
}

export interface DeliveryFilter {
  status?: readonly string[]
  channelId?: string
  event?: string
  q?: string
  from?: string
  /** Exclusive on the server (`created_at < to`); the UI sends the end of its inclusive window plus 1 ms. */
  to?: string
}

export interface Scope {
  serviceIds: string[]
  vdcmIds: string[]
  haGroupIds: string[]
  tags: string[]
}

export interface Recurrence {
  freq: 'daily' | 'weekly'
  days?: number[]
  until?: string
}

export interface Interval {
  from: string
  to: string
}

export type WindowState = 'active' | 'upcoming' | 'ended'

export interface MaintenanceWindow {
  id: string
  scope: Scope
  from: string
  to: string
  tz: string
  recurrence?: Recurrence
  reason: string
  createdBy: string
  createdAt: string
  state: WindowState
  nextStart?: string
  /** The occurrences that overlap the range asked for. */
  occurrences: Interval[]
}

export interface WindowIn {
  scope: Scope
  from: string
  to: string
  tz: string
  recurrence?: Recurrence | null
  reason: string
}

/** What the IDs in a scope or matcher are called. */
export type Labels = Record<string, { kind: 'service' | 'vdcm' | 'ha_group'; name: string; /** For a service: how many services the merged service it belongs to has. `name` is then the merged name. */ memberCount?: number }>

export interface WindowList {
  items: MaintenanceWindow[]
  total: number
  from: string
  to: string
  labels: Labels
}

export interface SilenceMatcher {
  alarmId?: string
  alarmName?: string
  entityId?: string
  serviceId?: string
  vdcmId?: string
}

export interface Silence {
  id: string
  matcher: SilenceMatcher
  from: string
  to: string
  reason: string
  createdBy: string
  state: 'active' | 'upcoming' | 'expired'
}

export interface SilenceIn {
  matcher: SilenceMatcher
  durationSeconds?: number
  to?: string
  reason: string
}

export interface SilenceList {
  items: Silence[]
  total: number
  labels: Labels
}

/** A group of vDCMs (GET /ha-groups); only what the pickers need. */
export interface HaGroupRef {
  id: string
  name: string
}

// ---- queries --------------------------------------------------------------------------------

export const notifyKeys = {
  channels: ['notify', 'channels'] as const,
  rules: ['notify', 'rules'] as const,
  deliveries: (filter: DeliveryFilter) => ['notify', 'deliveries', filter] as const,
  delivery: (id: string) => ['notify', 'delivery', id] as const,
  windows: (from: string, to: string) => ['notify', 'windows', from, to] as const,
  allWindows: ['notify', 'windows'] as const,
  silences: (expired: boolean) => ['notify', 'silences', expired] as const,
  allSilences: ['notify', 'silences'] as const,
  haGroups: ['notify', 'ha-groups'] as const,
}

export const channelsQuery = queryOptions({
  queryKey: notifyKeys.channels,
  queryFn: ({ signal }) => apiFetch<{ items: Channel[]; total: number }>('/notification-channels', { signal }),
  refetchInterval: POLL_MS,
})

export const rulesQuery = queryOptions({
  queryKey: notifyKeys.rules,
  queryFn: ({ signal }) => apiFetch<{ items: NotificationRule[]; total: number }>('/notification-rules', { signal }),
  refetchInterval: POLL_MS,
})

export const deliveriesQuery = (filter: DeliveryFilter) =>
  infiniteQueryOptions({
    queryKey: notifyKeys.deliveries(filter),
    queryFn: ({ pageParam, signal }) =>
      apiFetch<Page<Delivery>>(
        `/notifications/deliveries${queryString({
          status: filter.status,
          channelId: filter.channelId,
          event: filter.event,
          q: filter.q,
          from: filter.from,
          to: filter.to,
          limit: '50',
          cursor: pageParam,
        })}`,
        { signal },
      ),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor,
    refetchInterval: POLL_MS,
  })

export const deliveryQuery = (id: string) =>
  queryOptions({
    queryKey: notifyKeys.delivery(id),
    queryFn: ({ signal }) => apiFetch<DeliveryDetail>(`/notifications/deliveries/${encodeURIComponent(id)}`, { signal }),
  })

export const windowsQuery = (from: string, to: string) =>
  queryOptions({
    queryKey: notifyKeys.windows(from, to),
    queryFn: ({ signal }) => apiFetch<WindowList>(`/maintenance-windows${queryString({ from, to })}`, { signal }),
    refetchInterval: POLL_MS,
  })

export const silencesQuery = (includeExpired: boolean) =>
  queryOptions({
    queryKey: notifyKeys.silences(includeExpired),
    queryFn: ({ signal }) =>
      apiFetch<SilenceList>(`/silences${queryString({ include: includeExpired ? 'expired' : undefined })}`, { signal }),
    refetchInterval: POLL_MS,
  })

export const haGroupsQuery = queryOptions({
  queryKey: notifyKeys.haGroups,
  queryFn: ({ signal }) => apiFetch<{ items: HaGroupRef[]; total: number }>('/ha-groups', { signal }),
  staleTime: 60_000,
})

// ---- mutations (every one needs the CSRF token) -------------------------------------------------

const enc = encodeURIComponent

export const createChannel = (body: ChannelIn, csrfToken: string) =>
  apiFetch<Channel>('/notification-channels', { method: 'POST', body, csrfToken })
export const updateChannel = (id: string, body: Partial<ChannelIn>, csrfToken: string) =>
  apiFetch<Channel>(`/notification-channels/${enc(id)}`, { method: 'PATCH', body, csrfToken })
export const deleteChannel = (id: string, csrfToken: string) =>
  apiFetch<undefined>(`/notification-channels/${enc(id)}`, { method: 'DELETE', csrfToken })
export const testChannel = (id: string, csrfToken: string) =>
  apiFetch<TestResult>(`/notification-channels/${enc(id)}/test`, { method: 'POST', csrfToken })

export const createRule = (body: RuleIn, csrfToken: string) =>
  apiFetch<NotificationRule>('/notification-rules', { method: 'POST', body, csrfToken })
export const updateRule = (id: string, body: Partial<RuleIn>, csrfToken: string) =>
  apiFetch<NotificationRule>(`/notification-rules/${enc(id)}`, { method: 'PATCH', body, csrfToken })
export const deleteRule = (id: string, csrfToken: string) =>
  apiFetch<undefined>(`/notification-rules/${enc(id)}`, { method: 'DELETE', csrfToken })
export const orderRules = (ids: string[], csrfToken: string) =>
  apiFetch<{ items: NotificationRule[] }>('/notification-rules/order', { method: 'PUT', body: { ids }, csrfToken })
export const testRule = (id: string, csrfToken: string) =>
  apiFetch<{ results: TestResult[] }>(`/notification-rules/${enc(id)}/test`, { method: 'POST', csrfToken })

export const createWindow = (body: WindowIn, csrfToken: string) =>
  apiFetch<MaintenanceWindow>('/maintenance-windows', { method: 'POST', body, csrfToken })
export const updateWindow = (id: string, body: Partial<WindowIn>, csrfToken: string) =>
  apiFetch<MaintenanceWindow>(`/maintenance-windows/${enc(id)}`, { method: 'PATCH', body, csrfToken })
export const deleteWindow = (id: string, csrfToken: string) =>
  apiFetch<undefined>(`/maintenance-windows/${enc(id)}`, { method: 'DELETE', csrfToken })

export const createSilence = (body: SilenceIn, csrfToken: string) =>
  apiFetch<Silence>('/silences', { method: 'POST', body, csrfToken })
/** Whatever is left out stays as it is; a matcher replaces the whole matcher; `to` is the new end. */
export interface SilencePatch {
  matcher?: SilenceMatcher
  to?: string
  reason?: string
}
export const patchSilence = (id: string, body: SilencePatch, csrfToken: string) =>
  apiFetch<Silence>(`/silences/${enc(id)}`, { method: 'PATCH', body, csrfToken })
export const endSilence = (id: string, csrfToken: string) =>
  apiFetch<undefined>(`/silences/${enc(id)}`, { method: 'DELETE', csrfToken })
