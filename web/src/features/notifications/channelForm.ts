import type {
  Channel, ChannelConfig, ChannelIn, ChannelSecretsIn, ChannelType, EmailImportance, EmailLayout, EmailSubjectStyle, EmailTransport,
  GraphCloud, SmtpAuthMechanism, SmtpSecurity,
} from '@/api/notifications'

/** The editor's state. Numbers stay text until they are checked. Secrets are only ever what the user typed. */
export interface ChannelForm {
  name: string
  type: ChannelType
  enabled: boolean
  rateLimit: string
  // email
  host: string
  port: string
  security: SmtpSecurity
  username: string
  from: string
  to: string[]
  subjectPrefix: string
  tlsSkipVerify: boolean
  password: string
  /** SMTP server or Microsoft 365 / Exchange Online (Graph). Existing channels without the key are SMTP. */
  transport: EmailTransport
  /** Empty is 'auto'. Kept as stored so that a channel that says 'auto' keeps saying it. */
  authMechanism: SmtpAuthMechanism | ''
  heloName: string
  /** Extra trusted CA certificates (PEM). Public data, not a secret, so an existing value is shown. */
  tlsCaPem: string
  returnPath: string
  tenantId: string
  clientId: string
  cloud: GraphCloud
  /** The Entra client secret, only what was typed. */
  clientSecret: string
  cc: string[]
  bcc: string[]
  replyTo: string
  /** Empty is what is stored for a channel from before the field existed; the form shows it as Compact. */
  layout: EmailLayout | ''
  subjectStyle: EmailSubjectStyle | ''
  importance: EmailImportance | ''
  timeZone: string
  /** The day the password or client secret expires (YYYY-MM-DD); shown as a date, informational. */
  expiresOn: string
  // slack, teams
  webhookUrl: string
  // telegram
  botToken: string
  chatId: string
  // webhook
  url: string
  format: 'json' | 'alertmanager'
  hmacSecret: string
  /** Replace the stored custom headers with `headers`. Off keeps them. */
  replaceHeaders: boolean
  headers: { name: string; value: string }[]
}

export const emptyChannelForm = (type: ChannelType = 'slack'): ChannelForm => ({
  name: '',
  type,
  enabled: true,
  rateLimit: '',
  host: '',
  port: '587',
  security: 'starttls',
  username: '',
  from: '',
  to: [],
  subjectPrefix: '',
  tlsSkipVerify: false,
  password: '',
  transport: 'smtp',
  authMechanism: '',
  heloName: '',
  tlsCaPem: '',
  returnPath: '',
  tenantId: '',
  clientId: '',
  cloud: 'global',
  clientSecret: '',
  cc: [],
  bcc: [],
  replyTo: '',
  // A new channel gets the wide layout; an existing one keeps what is stored (formFromChannel).
  layout: 'wide',
  subjectStyle: '',
  importance: '',
  timeZone: '',
  expiresOn: '',
  webhookUrl: '',
  botToken: '',
  chatId: '',
  url: '',
  format: 'json',
  hmacSecret: '',
  replaceHeaders: false,
  headers: [],
})

export function formFromChannel(c: Channel): ChannelForm {
  const cfg = c.config
  return {
    ...emptyChannelForm(c.type),
    name: c.name,
    enabled: c.enabled,
    rateLimit: cfg.rateLimitPerMinute ? String(cfg.rateLimitPerMinute) : '',
    host: cfg.host ?? '',
    port: cfg.port ? String(cfg.port) : '587',
    security: cfg.security ?? 'starttls',
    username: cfg.username ?? '',
    from: cfg.from ?? '',
    to: cfg.to ?? [],
    subjectPrefix: cfg.subjectPrefix ?? '',
    tlsSkipVerify: cfg.tlsSkipVerify ?? false,
    transport: cfg.transport ?? 'smtp',
    authMechanism: cfg.authMechanism ?? '',
    heloName: cfg.heloName ?? '',
    tlsCaPem: cfg.tlsCaPem ?? '',
    returnPath: cfg.returnPath ?? '',
    tenantId: cfg.tenantId ?? '',
    clientId: cfg.clientId ?? '',
    cloud: cfg.cloud ?? 'global',
    cc: cfg.cc ?? [],
    bcc: cfg.bcc ?? [],
    replyTo: cfg.replyTo ?? '',
    layout: cfg.layout ?? '',
    subjectStyle: cfg.subjectStyle ?? '',
    importance: cfg.importance ?? '',
    timeZone: cfg.timeZone ?? '',
    expiresOn: cfg.secretExpiresAt ?? '',
    chatId: cfg.chatId ?? '',
    url: cfg.url ?? '',
    format: cfg.format ?? 'json',
  }
}

const EMAIL = /^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$/
const ADDRESS = /^(?:[^<>]*<)?([^\s@<>]+@[^\s@<>]+\.[^\s@<>]+)>?$/
const HOST_NAME = /^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$/
const GUID = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/
const ZONE_NAME = /^[A-Za-z0-9_+\-/]{1,64}$/
const MAX_RECIPIENTS = 50
const MAX_PEM_BYTES = 32 * 1024
const HEADER_NAME = /^[A-Za-z0-9-]{1,64}$/
const RESERVED = new Set(['host', 'content-length', 'content-type', 'transfer-encoding', 'connection', 'user-agent', 'x-vdcm-signature', 'x-vdcm-timestamp', 'x-vdcm-delivery', 'x-vdcm-event'])

/** What is wrong with pasted CA certificate text, mirroring the server: certificates only, balanced, at most 32 KB. */
export function pemProblem(pem: string): string | undefined {
  if (new TextEncoder().encode(pem).length > MAX_PEM_BYTES) return 'At most 32 KB'
  const begins = [...pem.matchAll(/-----BEGIN ([A-Z0-9 ]+)-----/g)].map((m) => m[1])
  const ends = [...pem.matchAll(/-----END ([A-Z0-9 ]+)-----/g)].map((m) => m[1])
  if ([...begins, ...ends].some((kind) => kind !== 'CERTIFICATE')) return 'Only certificates are allowed here. Never paste a private key'
  if (begins.length === 0 || ends.length !== begins.length) return 'Paste PEM text from -----BEGIN CERTIFICATE----- to -----END CERTIFICATE-----'
  return undefined
}

/** A YYYY-MM-DD calendar date, at most five years ahead (as the server accepts it). */
function dateProblem(value: string, now: Date): string | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value)
  if (m === null) return 'A date as YYYY-MM-DD'
  const [y, mo, d] = [Number(m[1]), Number(m[2]), Number(m[3])]
  const t = new Date(Date.UTC(y, mo - 1, d))
  if (t.getUTCFullYear() !== y || t.getUTCMonth() !== mo - 1 || t.getUTCDate() !== d) return 'Not a real calendar date'
  const limit = new Date(Date.UTC(now.getUTCFullYear() + 5, now.getUTCMonth(), now.getUTCDate() + 1))
  if (t.getTime() > limit.getTime()) return 'Not more than 5 years ahead'
  return undefined
}

function zoneProblem(zone: string): string | undefined {
  const bad = 'An IANA time zone name such as Europe/Berlin or UTC'
  if (!ZONE_NAME.test(zone) || zone.toLowerCase() === 'local') return bad
  try {
    new Intl.DateTimeFormat('en', { timeZone: zone })
  } catch {
    return 'Unknown time zone. Use an IANA name such as Europe/Berlin or UTC'
  }
  return undefined
}

/** The mailbox part of "Name <address>", or undefined when it is not an address. */
const addressOf = (value: string): string | undefined => ADDRESS.exec(value.trim())?.[1]

/** Does the channel being edited hold the secret? Typed text counts as holding it. */
const holds = (typed: string, stored: boolean | undefined) => typed !== '' || stored === true

export type FormErrors = Record<string, string>

/** Checks what the server would reject, so that most mistakes are caught before the request. `existing` is the channel being edited. */
export function validateChannelForm(f: ChannelForm, existing?: Channel, now: Date = new Date()): FormErrors {
  const e: FormErrors = {}
  const set = existing?.secretsSet ?? {}
  const required = (key: string, value: string, message = 'Required') => {
    if (value.trim() === '') e[key] = message
  }
  if (f.name.trim().length < 1 || f.name.trim().length > 100) e.name = 'Between 1 and 100 characters'
  if (f.rateLimit.trim() !== '' && !(/^\d+$/.test(f.rateLimit.trim()) && Number(f.rateLimit) <= 6000)) e.rateLimit = 'A whole number up to 6000, or empty for the default of 30'
  const url = (key: string, value: string) => {
    if (value.trim() === '') return void (e[key] = 'Required')
    try {
      const u = new URL(value.trim())
      if (u.protocol !== 'http:' && u.protocol !== 'https:') e[key] = 'Must start with http:// or https://'
      else if (u.username !== '' || u.password !== '') e[key] = 'Must not contain a user name or password'
    } catch {
      e[key] = 'Not a valid URL'
    }
  }
  switch (f.type) {
    case 'email': {
      const graph = f.transport === 'graph'
      if (graph) {
        if (set.password === true) e.transport = 'This channel stores an SMTP password that cannot be removed. Create a new channel for Microsoft 365.'
        if (f.tenantId.trim() === '') e.tenantId = 'Required'
        else if (!GUID.test(f.tenantId.trim()) && !HOST_NAME.test(f.tenantId.trim())) e.tenantId = 'The directory (tenant) ID, a GUID, or the tenant’s domain name'
        if (f.clientId.trim() === '') e.clientId = 'Required'
        else if (!GUID.test(f.clientId.trim())) e.clientId = 'The application (client) ID, a GUID such as 11111111-2222-3333-4444-555555555555'
        if (!holds(f.clientSecret, set.clientSecret)) e.clientSecret = 'Required'
        const mailbox = addressOf(f.from)
        if (f.from.trim() === '') e.from = 'Required: the mailbox that sends'
        else if (mailbox === undefined) e.from = 'An e-mail address, optionally "Name <address>"'
        else if (/[/?#%\\\s]/.test(mailbox)) e.from = 'The mailbox must not contain / ? # % \\ or spaces'
      } else {
        if (set.clientSecret === true) e.transport = 'This channel stores a Microsoft 365 client secret that cannot be removed. Create a new channel for SMTP.'
        required('host', f.host)
        if (!/^\d+$/.test(f.port) || Number(f.port) < 1 || Number(f.port) > 65535) e.port = 'A port between 1 and 65535'
        if (!ADDRESS.test(f.from.trim())) e.from = 'An e-mail address, optionally "Name <address>"'
        const hasUser = f.username.trim() !== ''
        const hasPassword = holds(f.password, set.password)
        if (hasUser && !hasPassword) e.password = 'A user name needs a password'
        if (!hasUser && f.password !== '') e.username = 'A password needs a user name'
        if (hasUser && f.security === 'none') e.security = 'Sign-in needs STARTTLS or TLS: the password would cross the network in clear'
        if (f.heloName.trim() !== '' && !HOST_NAME.test(f.heloName.trim())) e.heloName = 'A host name such as monitor.example.com'
        if (f.tlsCaPem.trim() !== '') {
          const problem = pemProblem(f.tlsCaPem)
          if (problem !== undefined) e.tlsCaPem = problem
        }
        if (f.returnPath.trim() !== '' && !ADDRESS.test(f.returnPath.trim())) e.returnPath = 'One e-mail address'
        if (f.expiresOn.trim() !== '' && !(hasUser && hasPassword)) e.secretExpiresAt = 'Only applies to a channel that signs in with a password'
      }
      if (f.expiresOn.trim() !== '' && e.secretExpiresAt === undefined) {
        const problem = dateProblem(f.expiresOn.trim(), now)
        if (problem !== undefined) e.secretExpiresAt = problem
      }
      if (f.to.length === 0) e.to = 'At least one recipient'
      else if (f.to.some((t) => !EMAIL.test(t))) e.to = 'Every recipient must be an e-mail address'
      if (f.cc.some((t) => !EMAIL.test(t))) e.cc = 'Every Cc address must be an e-mail address'
      if (f.bcc.some((t) => !EMAIL.test(t))) e.bcc = 'Every Bcc address must be an e-mail address'
      const distinct = new Set([...f.to, ...f.cc, ...f.bcc].map((a) => a.trim().toLowerCase()))
      if (e.to === undefined && distinct.size > MAX_RECIPIENTS) e.to = `At most ${MAX_RECIPIENTS} recipients in total (Recipients, Cc and Bcc; each address counted once)`
      if (f.replyTo.trim() !== '' && !ADDRESS.test(f.replyTo.trim())) e.replyTo = 'One e-mail address'
      if (/[\r\n]/.test(f.subjectPrefix) || f.subjectPrefix.length > 100) e.subjectPrefix = 'At most 100 characters, one line'
      if (f.timeZone.trim() !== '') {
        const problem = zoneProblem(f.timeZone.trim())
        if (problem !== undefined) e.timeZone = problem
      }
      break
    }
    case 'slack':
    case 'teams':
      if (f.webhookUrl.trim() === '' && set.webhookUrl !== true) e.webhookUrl = 'Required'
      else if (f.webhookUrl.trim() !== '') url('webhookUrl', f.webhookUrl)
      break
    case 'telegram':
      if (f.botToken.trim() === '' && set.botToken !== true) e.botToken = 'Required'
      else if (f.botToken.trim() !== '' && !/^\d{3,20}:[A-Za-z0-9_-]{20,100}$/.test(f.botToken.trim())) e.botToken = 'Does not look like a bot token (123456:ABC…)'
      if (!/^(-?\d{1,20}|@[A-Za-z0-9_]{4,64})$/.test(f.chatId.trim())) e.chatId = 'A numeric chat ID or @channelname'
      break
    case 'webhook':
      url('url', f.url)
      if (f.replaceHeaders) {
        const seen = new Set<string>()
        for (const h of f.headers) {
          const key = h.name.trim().toLowerCase()
          if (!HEADER_NAME.test(h.name.trim())) {
            e.headers = `Header name “${h.name}” is not valid`
            break
          }
          if (RESERVED.has(key)) {
            e.headers = `Header ${h.name} is set by the monitor`
            break
          }
          if (seen.has(key)) {
            e.headers = `Header ${h.name} appears twice`
            break
          }
          seen.add(key)
          if (h.value === '' || /[\r\n]/.test(h.value)) {
            e.headers = `Give header ${h.name} a one-line value`
            break
          }
        }
      }
      break
  }
  return e
}

/** The request body. A secret that was not typed is left out, so the stored one is kept. */
export function channelPayload(f: ChannelForm): ChannelIn {
  const config: ChannelConfig = {}
  const secrets: ChannelSecretsIn = {}
  if (f.rateLimit.trim() !== '') config.rateLimitPerMinute = Number(f.rateLimit)
  switch (f.type) {
    case 'email': {
      const graph = f.transport === 'graph'
      if (graph) {
        Object.assign(config, { transport: 'graph', tenantId: f.tenantId.trim(), clientId: f.clientId.trim(), cloud: f.cloud, from: f.from.trim() })
        if (f.clientSecret !== '') secrets.clientSecret = f.clientSecret
      } else {
        // Exactly what the form always sent; the keys below are added only when they were set, so a channel stored before they
        // existed is saved with the body it always had.
        Object.assign(config, { host: f.host.trim(), port: Number(f.port), security: f.security, username: f.username.trim(), from: f.from.trim() })
        if (f.authMechanism !== '') config.authMechanism = f.authMechanism
        if (f.heloName.trim() !== '') config.heloName = f.heloName.trim()
        if (f.tlsCaPem.trim() !== '') config.tlsCaPem = f.tlsCaPem
        if (f.returnPath.trim() !== '') config.returnPath = f.returnPath.trim()
        if (f.password !== '') secrets.password = f.password
      }
      config.to = f.to
      if (f.cc.length > 0) config.cc = f.cc
      if (f.bcc.length > 0) config.bcc = f.bcc
      if (f.replyTo.trim() !== '') config.replyTo = f.replyTo.trim()
      config.subjectPrefix = f.subjectPrefix.trim()
      if (!graph) config.tlsSkipVerify = f.tlsSkipVerify
      if (f.layout !== '') config.layout = f.layout
      if (f.subjectStyle !== '') config.subjectStyle = f.subjectStyle
      if (f.importance !== '') config.importance = f.importance
      if (f.timeZone.trim() !== '') config.timeZone = f.timeZone.trim()
      if (f.expiresOn.trim() !== '') config.secretExpiresAt = f.expiresOn.trim()
      break
    }
    case 'slack':
    case 'teams':
      if (f.webhookUrl.trim() !== '') secrets.webhookUrl = f.webhookUrl.trim()
      break
    case 'telegram':
      config.chatId = f.chatId.trim()
      if (f.botToken.trim() !== '') secrets.botToken = f.botToken.trim()
      break
    case 'webhook':
      config.url = f.url.trim()
      config.format = f.format
      if (f.hmacSecret !== '') secrets.hmacSecret = f.hmacSecret
      if (f.replaceHeaders) secrets.headers = Object.fromEntries(f.headers.map((h) => [h.name.trim(), h.value]))
      break
  }
  return { name: f.name.trim(), type: f.type, enabled: f.enabled, config, secrets }
}
