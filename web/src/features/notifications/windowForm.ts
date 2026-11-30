import type { Labels, MaintenanceWindow, Recurrence, Scope, WindowIn } from '@/api/notifications'
import type { FormErrors } from './channelForm'
import { browserZone } from './ruleForm'
import { instantToZoned, zonedToInstant } from './zoned'

export interface WindowForm {
  reason: string
  serviceIds: string[]
  vdcmIds: string[]
  haGroupIds: string[]
  tags: string[]
  tz: string
  /** datetime-local values in the zone `tz`. */
  from: string
  to: string
  repeat: 'none' | 'daily' | 'weekly'
  days: number[]
  /** A date (YYYY-MM-DD) after which no occurrence starts; empty: never ends. */
  until: string
}

/** The next full hour in `tz`, for the default start of a new window. */
export function defaultWindowForm(now: Date, tz = browserZone()): WindowForm {
  const start = new Date(Math.ceil(now.getTime() / 3_600_000) * 3_600_000)
  return {
    reason: '', serviceIds: [], vdcmIds: [], haGroupIds: [], tags: [], tz,
    from: instantToZoned(start.toISOString(), tz), to: instantToZoned(new Date(start.getTime() + 2 * 3_600_000).toISOString(), tz),
    repeat: 'none', days: [], until: '',
  }
}

export function formFromWindow(w: MaintenanceWindow): WindowForm {
  return {
    reason: w.reason,
    serviceIds: w.scope.serviceIds, vdcmIds: w.scope.vdcmIds, haGroupIds: w.scope.haGroupIds, tags: w.scope.tags,
    tz: w.tz,
    from: instantToZoned(w.from, w.tz), to: instantToZoned(w.to, w.tz),
    repeat: w.recurrence?.freq ?? 'none',
    days: w.recurrence?.days ?? [],
    until: w.recurrence?.until ? instantToZoned(w.recurrence.until, w.tz).slice(0, 10) : '',
  }
}

const HOUR = 3_600_000

export function validateWindowForm(f: WindowForm): FormErrors {
  const e: FormErrors = {}
  if (f.reason.trim().length < 1 || f.reason.trim().length > 500) e.reason = 'Say why, in at most 500 characters'
  if (f.serviceIds.length + f.vdcmIds.length + f.haGroupIds.length + f.tags.length === 0) e.scope = 'Choose at least one service, device, HA group or tag'
  const from = zonedToInstant(f.from, f.tz)
  const to = zonedToInstant(f.to, f.tz)
  if (!from) e.from = 'Choose a start'
  if (!to) e.to = 'Choose an end'
  if (from && to) {
    const span = to.getTime() - from.getTime()
    if (span <= 0) e.to = 'The end must be after the start'
    else if (span > 31 * 24 * HOUR) e.to = 'A window lasts at most 31 days'
    else if (f.repeat === 'daily' && span > 24 * HOUR) e.to = 'A daily window lasts at most 24 hours'
    else if (f.repeat === 'weekly' && span > 7 * 24 * HOUR) e.to = 'A weekly window lasts at most 7 days'
  }
  if (f.until !== '') {
    const until = zonedToInstant(`${f.until}T23:59`, f.tz)
    if (!until) e.until = 'Choose a date'
    else if (from && until.getTime() <= from.getTime()) e.until = 'The series must end after it starts'
  }
  return e
}

export function windowPayload(f: WindowForm): WindowIn {
  const scope: Scope = { serviceIds: f.serviceIds, vdcmIds: f.vdcmIds, haGroupIds: f.haGroupIds, tags: f.tags }
  let recurrence: Recurrence | null = null
  if (f.repeat !== 'none') {
    recurrence = { freq: f.repeat }
    if (f.repeat === 'weekly' && f.days.length > 0) recurrence.days = f.days
    const until = f.until === '' ? null : zonedToInstant(`${f.until}T23:59`, f.tz)
    if (until) recurrence.until = until.toISOString()
  }
  return {
    scope,
    from: zonedToInstant(f.from, f.tz)?.toISOString() ?? '',
    to: zonedToInstant(f.to, f.tz)?.toISOString() ?? '',
    tz: f.tz,
    recurrence,
    reason: f.reason.trim(),
  }
}

export function recurrenceText(r: Recurrence | undefined): string {
  if (!r) return 'Once'
  const until = r.until ? `, until ${r.until.slice(0, 10)}` : ''
  if (r.freq === 'daily') return `Every day${until}`
  const names = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']
  return `Every week on ${r.days?.length ? r.days.map((d) => names[d - 1] ?? d).join(', ') : 'the start day'}${until}`
}

export type { Labels }
