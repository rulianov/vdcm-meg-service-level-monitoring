import { SERVICE_TABS } from '@/features/services/search'
import { DETAIL_TABS } from '@/features/vdcms/search'
import { pageTime } from '@/features/timeWindow/timeSupport'
import { TABS as NOTIFICATION_TABS } from '@/features/notifications/search'
import { REPORTS } from '@/features/reports/search'
import { parseTags, titleScope, listSelection } from '@/lib/deviceTags/filter'
import type { TimeZoneMode } from '@/lib/format'
import { describeWindow } from '@/lib/timeWindow/display'
import { parseWindow } from '@/lib/timeWindow/spec'
import { matchPlace, placeKey, type PlaceRoute } from './routes'

/*
 * The human name of a place: what a chip says ("Services · tag lab · state ALARM", "Halcyon Channel › Metrics · last 6 h")
 * and the longer list of filters for its tooltip. Pure: names of services and devices come from `lookups`, which the
 * caller fills from the query cache; a name that is not loaded yet falls back to a short id.
 */

export interface PlaceLocation {
  pathname: string
  /** The parsed search (strings, numbers, arrays). */
  search: Record<string, unknown>
}

export interface PlaceLookups {
  serviceName?: (id: string) => string | undefined
  deviceName?: (id: string) => string | undefined
  /** For absolute windows; the top-bar toggle. Defaults to UTC. */
  zone?: TimeZoneMode
  nowMs?: number
}

export interface PlaceDescription {
  /** Identity of the place: path plus tab (placeKey). */
  key: string
  route: PlaceRoute
  title: string
  /** One filter per line ("State: ALARM"); empty when the place has no filters. */
  summary: string
}

const ADMIN_LABELS: Record<string, string> = {
  system: 'System health',
  users: 'Users',
  'password-policy': 'Password policy',
  masks: 'Alarm masks',
  'alarm-policy': 'Alarm policy',
  services: 'Service grouping',
  identity: 'Service identity',
  programmes: 'Programme overrides',
  'backup-rule': 'Backup rule',
  thumbnails: 'Thumbnails',
  data: 'Data and retention',
  rebuild: 'Rebuild',
  'audit-log': 'Audit log',
  metrics: 'Metrics',
}

const text = (v: unknown): string => (typeof v === 'string' ? v.trim() : typeof v === 'number' ? String(v) : '')
const list = (v: unknown): string[] => (Array.isArray(v) ? v : [v]).map(text).filter((x) => x !== '')

/** A long id cut to what a person can tell apart. */
export function shortId(id: string): string {
  return id.length > 12 ? `${id.slice(0, 8)}…` : id
}

const quoted = (value: string, max = 24): string => `“${value.length > max ? `${value.slice(0, max - 1)}…` : value}”`

/** `text` cut in the middle to at most `max` characters, so that both the page and the last filter stay visible. */
export function shortenMiddle(value: string, max: number): string {
  if (value.length <= max || max < 5) return value
  const keep = max - 1
  const head = Math.ceil(keep * 0.6)
  return `${value.slice(0, head).trimEnd()}…${value.slice(value.length - (keep - head)).trimStart()}`
}

interface Part {
  /** In the chip title; omitted when the fact is only worth a line of the tooltip. */
  title?: string
  line: string
}

/** Which pages the tag filter narrows (docs/UI_DESIGN.md "Device tags"); the others only carry it in the URL. */
const TAGGED = new Set(['overview', 'services', 'alarms', 'reports'])

function tabLabel(labels: readonly { id: string; label: string }[], tab: string, fallback: string): string {
  return labels.find((t) => t.id === tab)?.label ?? fallback
}

function metricsParts(search: Record<string, unknown>, lookups: PlaceLookups): Part[] {
  const parts: Part[] = []
  const m = text(search.m)
  const sec = text(search.sec)
  const dev = text(search.dev)
  const q = text(search.q)
  if (m) parts.push({ title: m, line: `Metric: ${m}` })
  if (sec) parts.push({ ...(m === '' && { title: sec }), line: `Section: ${sec}` })
  if (dev) parts.push({ line: `Block: ${lookups.deviceName?.(dev) ?? shortId(dev)}` })
  if (q) parts.push({ line: `Search: ${quoted(q)}` })
  if (text(search.at)) parts.push({ line: 'Alarm time marked' })
  return parts
}

function servicesParts(search: Record<string, unknown>, lookups: PlaceLookups): Part[] {
  const parts: Part[] = []
  const state = list(search.state)
  if (state.length > 0) parts.push({ title: `state ${state.join(', ')}`, line: `State: ${state.join(', ')}` })
  const fn = list(search.function)
  if (fn.length > 0) parts.push({ title: `function ${fn.join(', ')}`, line: `Function: ${fn.join(', ')}` })
  const vdcmId = text(search.vdcmId)
  if (vdcmId) {
    const name = lookups.deviceName?.(vdcmId) ?? shortId(vdcmId)
    parts.push({ title: `device ${name}`, line: `Device: ${name}` })
  }
  const q = text(search.q)
  if (q) parts.push({ title: quoted(q), line: `Search: ${quoted(q, 60)}` })
  return parts
}

function alarmsParts(search: Record<string, unknown>, lookups: PlaceLookups, windowed: boolean): Part[] {
  const parts: Part[] = []
  const state = text(search.state)
  if (state) parts.push({ title: `state ${state}`, line: `State: ${state}` })
  else if (windowed) parts.push({ title: 'all states', line: 'State: all (a time window is set)' })
  else parts.push({ title: 'open now', line: 'State: open now' })
  const severity = list(search.severity)
  if (severity.length > 0) parts.push({ title: `severity ${severity.join(', ')}`, line: `Severity: ${severity.join(', ')}` })
  const bound = text(search.bound)
  if (bound) parts.push({ title: `bound ${bound}`, line: `Bound: ${bound}` })
  const vdcmId = text(search.vdcmId)
  if (vdcmId) {
    const name = lookups.deviceName?.(vdcmId) ?? shortId(vdcmId)
    parts.push({ title: `device ${name}`, line: `Device: ${name}` })
  }
  const serviceId = text(search.serviceId)
  if (serviceId) {
    const name = lookups.serviceName?.(serviceId) ?? shortId(serviceId)
    parts.push({ title: `service ${name}`, line: `Service: ${name}` })
  }
  if (search.unacked === true || search.unacked === 'true') parts.push({ title: 'unacknowledged', line: 'Only unacknowledged incidents' })
  const q = text(search.q)
  if (q) parts.push({ title: quoted(q), line: `Search: ${quoted(q, 60)}` })
  const incident = text(search.incident)
  if (incident) parts.push({ title: `incident ${shortId(incident)}`, line: `Open incident: ${incident}` })
  const alarm = text(search.alarm)
  if (alarm) parts.push({ title: `alarm ${shortId(alarm)}`, line: `Open alarm: ${alarm}` })
  return parts
}

function devicesParts(search: Record<string, unknown>): Part[] {
  const parts: Part[] = []
  const health = list(search.health)
  if (health.length > 0) parts.push({ title: `health ${health.join(', ')}`, line: `Health: ${health.join(', ')}` })
  const product = list(search.product)
  if (product.length > 0) parts.push({ title: product.join(', '), line: `Type: ${product.join(', ')}` })
  const tag = list(search.tag)
  if (tag.length > 0) parts.push({ title: `tag ${tag.join(', ')}`, line: `Device tag: ${tag.join(', ')}` })
  const q = text(search.q)
  if (q) parts.push({ title: quoted(q), line: `Search: ${quoted(q, 60)}` })
  return parts
}

function reportsParts(search: Record<string, unknown>): Part[] {
  const parts: Part[] = []
  const groupBy = text(search.groupBy)
  if (groupBy) parts.push({ title: `by ${groupBy}`, line: `Grouped by: ${groupBy}` })
  if (search.by === 'incidents') parts.push({ title: 'by incidents', line: 'Counted by incidents' })
  const tag = text(search.tag)
  if (tag) parts.push({ title: `tag ${tag}`, line: `Report tag: ${tag}` })
  const q = text(search.q)
  if (q) parts.push({ title: quoted(q), line: `Search: ${quoted(q, 60)}` })
  if (search.maint === 'on') parts.push({ line: 'Maintenance counted as available' })
  if (search.unk === 'on') parts.push({ line: 'Unknown counted as downtime' })
  return parts
}

function notificationsParts(search: Record<string, unknown>): Part[] {
  const parts: Part[] = []
  const status = text(search.status)
  if (status) parts.push({ title: `status ${status}`, line: `Delivery status: ${status}` })
  const channel = text(search.channel)
  if (channel) parts.push({ title: `channel ${channel}`, line: `Channel: ${channel}` })
  const q = text(search.q)
  if (q) parts.push({ title: quoted(q), line: `Search: ${quoted(q, 60)}` })
  return parts
}

function auditParts(search: Record<string, unknown>): Part[] {
  const parts: Part[] = []
  const status = text(search.status)
  if (status) parts.push({ title: `status ${status}`, line: `Status: ${status}` })
  if (search.drifted === true || search.drifted === 'true' || search.drifted === 1 || search.drifted === '1') {
    parts.push({ title: 'drifted', line: 'Only devices with drifted alarms' })
  }
  const profile = text(search.profile)
  if (profile) parts.push({ title: `profile ${shortId(profile)}`, line: `Profile: ${profile}` })
  return parts
}

/** Names the place, or returns undefined when the path is not one the trail records (login, old /vdcms paths, unknown). */
export function describePlace(location: PlaceLocation, lookups: PlaceLookups = {}): PlaceDescription | undefined {
  const route = matchPlace(location.pathname)
  if (!route) return undefined
  const { search } = location
  const tab = text(search.tab)
  const key = placeKey(location.pathname, search)

  const windowSpec = parseWindow({ from: search.from, to: search.to })
  const windowText = windowSpec && (() => {
    const d = describeWindow(windowSpec, lookups.zone ?? 'utc', lookups.nowMs ?? Date.now()).text
    return d.charAt(0).toLowerCase() + d.slice(1)
  })()
  const supports = pageTime(location.pathname, tab || undefined)?.support === 'window'
  const tags = parseTags(search.tags)

  let head: string
  let specific: Part[] = []
  switch (route.kind) {
    case 'overview':
      head = 'Overview'
      break
    case 'services':
      head = 'Services'
      specific = servicesParts(search, lookups)
      break
    case 'service': {
      const id = route.id ?? ''
      const name = lookups.serviceName?.(id) ?? `Service ${shortId(id)}`
      const current = tabLabel(SERVICE_TABS, tab, 'Issues')
      head = `${name} › ${current}`
      if (tab === 'metrics') specific = metricsParts(search, lookups)
      else if (tab === 'alarms' && text(search.alarm)) specific = [{ title: `alarm ${shortId(text(search.alarm))}`, line: `Open alarm: ${text(search.alarm)}` }]
      break
    }
    case 'alarms':
      head = search.view === 'incidents' ? 'Alarms › Incidents' : 'Alarms'
      specific = alarmsParts(search, lookups, windowText !== undefined)
      break
    case 'devices':
      head = 'Devices'
      specific = devicesParts(search)
      break
    case 'device': {
      const id = route.id ?? ''
      const name = lookups.deviceName?.(id) ?? `Device ${shortId(id)}`
      head = `${name} › ${tabLabel(DETAIL_TABS, tab, 'Overview')}`
      if (tab === 'metrics') specific = metricsParts(search, lookups)
      break
    }
    case 'device-audit': {
      const id = route.id ?? ''
      head = `${lookups.deviceName?.(id) ?? `Device ${shortId(id)}`} › Alarm audit`
      specific = auditParts(search)
      break
    }
    case 'alarm-audit':
      head = 'Alarm audit'
      specific = auditParts(search)
      break
    case 'reports': {
      const report = REPORTS.find((r) => r.id === search.report)
      head = report && report.id !== 'availability' ? `Reports › ${report.label}` : 'Reports'
      specific = reportsParts(search)
      break
    }
    case 'notifications': {
      const known = NOTIFICATION_TABS.find((t) => t.id === tab)
      head = known && known.id !== 'rules' ? `Notifications › ${known.label}` : 'Notifications'
      specific = notificationsParts(search)
      break
    }
    case 'admin':
      head = tab && tab !== 'system' ? `Admin › ${ADMIN_LABELS[tab] ?? tab}` : 'Admin'
      break
  }

  const parts: Part[] = []
  if (tags.length > 0) {
    parts.push({
      ...(TAGGED.has(route.kind) && { title: `${tags.length === 1 ? 'tag' : 'tags'} ${titleScope(tags)}` }),
      line: `Tags: ${listSelection(tags)}`,
    })
  }
  parts.push(...specific)
  if (windowText !== undefined) parts.push({ ...(supports && { title: windowText }), line: `Time window: ${windowText}` })

  const title = [head, ...parts.flatMap((p) => (p.title === undefined ? [] : [p.title]))].join(' · ')
  const summary = parts.map((p) => p.line).join('\n')
  return { key, route, title, summary }
}
