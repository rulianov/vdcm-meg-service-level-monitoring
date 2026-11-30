import type { Channel, NotificationRule, NotifySeverity, RuleIn, RuleMatch } from '@/api/notifications'
import { SEVERITIES } from '@/api/notifications'
import type { FormErrors } from './channelForm'

/** The alarm categories a rule can select, with the P1/P2/P3 names the NOC uses for ETR 290 first. */
export const CATEGORY_OPTIONS = [
  { value: 'etr290_p1', label: 'P1 (ETR 290 priority 1)' },
  { value: 'etr290_p2', label: 'P2 (ETR 290 priority 2)' },
  { value: 'etr290_p3', label: 'P3 (ETR 290 priority 3)' },
  { value: 'loss', label: 'Signal loss' },
  { value: 'av', label: 'Audio / video' },
  { value: 'redundancy', label: 'Redundancy' },
  { value: 'equipment', label: 'Equipment' },
  { value: 'ca', label: 'Conditional access' },
  { value: 'packager', label: 'Packager' },
  { value: 'timing', label: 'Timing' },
  { value: 'licence', label: 'Licence' },
  { value: 'system', label: 'Monitor system (disk space)' },
  { value: 'other', label: 'Other' },
] as const

export const categoryName = (value: string): string => CATEGORY_OPTIONS.find((c) => c.value === value)?.label.split(' (')[0] ?? value

export interface RuleForm {
  name: string
  enabled: boolean
  minSeverity: '' | NotifySeverity
  onOpen: boolean
  onFlapping: boolean
  notifyOnResolve: boolean
  categories: string[]
  serviceTags: string[]
  vdcmIds: string[]
  haGroupIds: string[]
  pattern: string
  scheduleOn: boolean
  tz: string
  days: number[]
  from: string
  to: string
  channelIds: string[]
  groupWait: string
  repeatMinutes: string
  stopOnMatch: boolean
}

export const browserZone = (): string => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone
  } catch {
    return 'UTC'
  }
}

export const emptyRuleForm = (): RuleForm => ({
  name: '',
  enabled: true,
  minSeverity: '',
  onOpen: true,
  onFlapping: false,
  notifyOnResolve: true,
  categories: [],
  serviceTags: [],
  vdcmIds: [],
  haGroupIds: [],
  pattern: '',
  scheduleOn: false,
  tz: browserZone(),
  days: [],
  from: '00:00',
  to: '24:00',
  channelIds: [],
  groupWait: '30',
  repeatMinutes: '60',
  stopOnMatch: false,
})

export function formFromRule(r: NotificationRule): RuleForm {
  const m = r.match
  const events = m.events ?? ['open']
  return {
    name: r.name,
    enabled: r.enabled,
    minSeverity: m.minSeverity ?? '',
    onOpen: events.length === 0 || events.includes('open'),
    onFlapping: events.includes('flapping'),
    notifyOnResolve: r.notifyOnResolve || events.includes('cleared'),
    categories: m.categories ?? [],
    serviceTags: m.serviceTags ?? [],
    vdcmIds: m.vdcmIds ?? [],
    haGroupIds: m.haGroupIds ?? [],
    pattern: m.alarmNamePattern ?? '',
    scheduleOn: m.schedule !== undefined,
    tz: m.schedule?.tz ?? browserZone(),
    days: m.schedule?.days ?? [],
    from: m.schedule?.from ?? '00:00',
    to: m.schedule?.to ?? '24:00',
    channelIds: r.channelIds,
    groupWait: String(r.groupWaitSeconds),
    repeatMinutes: String(Math.round(r.repeatSeconds / 60)),
    stopOnMatch: r.stopOnMatch,
  }
}

const CLOCK = /^([01]\d|2[0-3]):[0-5]\d$|^24:00$/

/** Checks what the server would reject. `known` are the channels that exist. */
export function validateRuleForm(f: RuleForm, known: readonly Channel[]): FormErrors {
  const e: FormErrors = {}
  if (f.name.trim().length < 1 || f.name.trim().length > 100) e.name = 'Between 1 and 100 characters'
  if (!f.onOpen && !f.onFlapping) e.events = 'Choose at least one event to notify about'
  if (f.pattern !== '') {
    try {
      new RegExp(f.pattern, 'i')
    } catch (err) {
      e.pattern = `Not a valid regular expression: ${err instanceof Error ? err.message : 'syntax error'}`
    }
    if (f.pattern.length > 200) e.pattern = 'At most 200 characters'
  }
  if (f.scheduleOn) {
    if (!CLOCK.test(f.from) || f.from === '24:00') e.from = 'A time as HH:MM'
    if (!CLOCK.test(f.to)) e.to = 'A time as HH:MM, or 24:00 for the end of the day'
    if (f.tz.trim() === '') e.tz = 'Choose a time zone'
  }
  if (f.channelIds.length === 0) e.channelIds = 'Choose at least one channel'
  else if (f.channelIds.some((id) => !known.some((c) => c.id === id))) e.channelIds = 'A chosen channel no longer exists'
  if (!/^\d+$/.test(f.groupWait.trim()) || Number(f.groupWait) > 3600) e.groupWait = 'Seconds, 0 to 3600'
  const rep = f.repeatMinutes.trim()
  if (!/^\d+$/.test(rep) || (Number(rep) !== 0 && (Number(rep) < 1 || Number(rep) > 10080))) e.repeatMinutes = 'Minutes, 1 to 10080, or 0 for no reminders'
  return e
}

export function rulePayload(f: RuleForm): RuleIn {
  const match: RuleMatch = {}
  if (f.minSeverity !== '') match.minSeverity = f.minSeverity
  match.events = [...(f.onOpen ? (['open'] as const) : []), ...(f.onFlapping ? (['flapping'] as const) : [])]
  if (f.categories.length > 0) match.categories = f.categories
  if (f.serviceTags.length > 0) match.serviceTags = f.serviceTags
  if (f.vdcmIds.length > 0) match.vdcmIds = f.vdcmIds
  if (f.haGroupIds.length > 0) match.haGroupIds = f.haGroupIds
  if (f.pattern !== '') match.alarmNamePattern = f.pattern
  if (f.scheduleOn) match.schedule = { tz: f.tz, days: f.days, from: f.from, to: f.to }
  return {
    name: f.name.trim(),
    enabled: f.enabled,
    match,
    channelIds: f.channelIds,
    groupWaitSeconds: Number(f.groupWait),
    repeatSeconds: Number(f.repeatMinutes) * 60,
    stopOnMatch: f.stopOnMatch,
    notifyOnResolve: f.notifyOnResolve,
  }
}

/** The conditions of a rule in a sentence, for the list. */
export function describeMatch(r: NotificationRule, names: { vdcm: (id: string) => string; haGroup: (id: string) => string }): string {
  const m = r.match
  const parts: string[] = []
  const events = m.events ?? ['open']
  const what = [events.includes('open') || events.length === 0 ? 'opened' : '', events.includes('flapping') ? 'flapping' : '', r.notifyOnResolve || events.includes('cleared') ? 'resolved' : ''].filter(Boolean)
  parts.push(`When an alarm is ${what.join(', ')}`)
  if (m.minSeverity !== undefined && SEVERITIES.includes(m.minSeverity)) parts.push(`severity ≥ ${m.minSeverity}`)
  if (m.categories?.length) parts.push(`category ${m.categories.map(categoryName).join(' or ')}`)
  if (m.serviceTags?.length) parts.push(`service tag ${m.serviceTags.join(' or ')}`)
  if (m.vdcmIds?.length) parts.push(`device ${m.vdcmIds.map(names.vdcm).join(' or ')}`)
  if (m.haGroupIds?.length) parts.push(`HA group ${m.haGroupIds.map(names.haGroup).join(' or ')}`)
  if (m.alarmNamePattern) parts.push(`name matches /${m.alarmNamePattern}/`)
  if (m.schedule) {
    const days = m.schedule.days.length === 0 || m.schedule.days.length === 7 ? 'every day' : `days ${m.schedule.days.join(',')}`
    parts.push(`${days} ${m.schedule.from}–${m.schedule.to} ${m.schedule.tz}`)
  }
  return parts.join(' · ')
}

export function describeTiming(r: NotificationRule): string {
  const wait = r.groupWaitSeconds === 0 ? 'Sends at once' : `Groups alarms for ${r.groupWaitSeconds} s`
  const repeat =
    r.repeatSeconds === 0
      ? 'no reminders'
      : r.repeatSeconds % 3600 === 0
        ? `reminds every ${r.repeatSeconds / 3600} h while open`
        : `reminds every ${Math.round(r.repeatSeconds / 60)} min while open`
  return `${wait}, ${repeat}`
}
