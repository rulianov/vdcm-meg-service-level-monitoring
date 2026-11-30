import { CheckCircle2, CircleDot, Hourglass, Repeat2, Timer, type LucideIcon } from 'lucide-react'
import type { AlarmEvent, AlarmItem, ClearedBy } from '@/api/alarms'
import { cn } from '@/lib/cn'

const STATE: Record<string, { label: string; Icon: LucideIcon; tone: string; hint?: string }> = {
  soaking: { label: 'Soaking', Icon: Hourglass, tone: 'tone-unknown', hint: 'Raised on the device, not confirmed yet: held for the raise soak. It does not count for service health.' },
  open: { label: 'Open', Icon: CircleDot, tone: 'tone-alarm' },
  flapping: { label: 'Flapping', Icon: Repeat2, tone: 'tone-warning', hint: 'Keeps raising and clearing: one alarm until it has been stable for the hold-down period.' },
  clearing: { label: 'Clearing', Icon: Timer, tone: 'tone-warning', hint: 'Cleared on the device, held for the clear soak in case it comes back. Still counts for service health.' },
  cleared: { label: 'Cleared', Icon: CheckCircle2, tone: 'tone-ok' },
}

/** Alarm state as icon + word. */
export function AlarmStateChip({ alarm }: { alarm: Pick<AlarmItem, 'state' | 'clearInferred'> & Partial<Pick<AlarmItem, 'suppressed'>> }) {
  const meta = STATE[alarm.state] ?? { label: alarm.state, Icon: CircleDot, tone: 'tone-unknown' }
  return (
    <span
      data-state={alarm.state}
      title={
        alarm.clearInferred
          ? 'Cleared: inferred, the device stopped reporting it'
          : alarm.suppressed
            ? 'Ended inside its raise soak: it never became an open alarm'
            : meta.hint
      }
      className={cn('inline-flex items-center gap-1 whitespace-nowrap', meta.tone)}
    >
      <meta.Icon className="tone-fg size-3.5 shrink-0" aria-hidden="true" strokeWidth={2.4} />
      <span className="text-fg">
        {meta.label}
        {alarm.state === 'cleared' && alarm.clearInferred === true ? ' (inferred)' : ''}
        {alarm.state === 'cleared' && alarm.suppressed === true ? ' (blip)' : ''}
      </span>
    </span>
  )
}

export function categoryLabel(category: string): string {
  return category.replaceAll('_', ' ')
}

/** Identifier words that read as a different word in prose: the monitor's own `vdcm_*` alarms are about any device. */
const RENAMED: Record<string, string> = { vdcm: 'device' }
const ACRONYMS: Record<string, string> = { ts: 'TS', pid: 'PID', srt: 'SRT', tls: 'TLS', cc: 'CC', pat: 'PAT', pmt: 'PMT', pts: 'PTS' }

/**
 * Display name of an alarm. The monitor's own alarms are named with identifiers (ts_loss,
 * alarm_settings_drift); device alarm names are already prose and pass through unchanged.
 */
export function alarmName(name: string): string {
  if (!/^[a-z0-9]+(_[a-z0-9]+)*$/.test(name)) return name
  const words = name.split('_').map((raw, i) => {
    const w = RENAMED[raw] ?? raw
    return ACRONYMS[w] ?? (i === 0 ? w.charAt(0).toUpperCase() + w.slice(1) : w)
  })
  return words.join(' ')
}

const PID_RE = /^(?:0[xX][0-9a-fA-F]{1,4}|[0-9]{1,5})$/
const SUBJECT_PID_RE = /\bPID\s+(0[xX][0-9a-fA-F]{1,4}|[0-9]{1,5})\b/gi

/** The measure detail the vDCM sent with an alarm, as the server parsed it: key to list of values. */
function measureDetailOf(detail: unknown): Record<string, string[]> {
  if (typeof detail !== 'object' || detail === null) return {}
  const md = (detail as { measureDetail?: unknown }).measureDetail
  if (typeof md !== 'object' || md === null) return {}
  const out: Record<string, string[]> = {}
  for (const [k, v] of Object.entries(md)) {
    const list = Array.isArray(v) ? v : [v]
    out[k] = list.filter((x): x is string | number => typeof x === 'string' || typeof x === 'number').map(String)
  }
  return out
}

/**
 * The PIDs an alarm is about: the server's `pids`, else the PID of the measure detail, else the PID named in the
 * subject text ("Board 2, Service 153, PID 503"). Sorted, without repeats; empty when the alarm is not about a PID.
 */
export function alarmPids(alarm: Pick<AlarmItem, 'pids' | 'detail' | 'subjectText'>): string[] {
  if (Array.isArray(alarm.pids)) return alarm.pids
  const fromDetail = Object.entries(measureDetailOf(alarm.detail))
    .filter(([k]) => k.toLowerCase() === 'pid')
    .flatMap(([, v]) => v.map((x) => x.trim()))
    .filter((x) => PID_RE.test(x))
  const found = fromDetail.length > 0 ? fromDetail : [...(alarm.subjectText ?? '').matchAll(SUBJECT_PID_RE)].map((m) => m[1] ?? '')
  return [...new Set(found)].sort((a, b) => a.length - b.length || a.localeCompare(b))
}

/** The PID(s) of an alarm as chips; nothing for an alarm that is not about a PID. */
export function PidChips({ pids, className }: { pids: readonly string[]; className?: string }) {
  if (pids.length === 0) return null
  return (
    <span className={cn('inline-flex flex-wrap items-center gap-1', className)}>
      {pids.slice(0, 4).map((p) => (
        <span key={p} className="num rounded-chip border border-line bg-surface px-1.5 py-px whitespace-nowrap" title={`PID ${p}`}>
          PID {p}
        </span>
      ))}
      {pids.length > 4 && <span className="text-fg-2" title={`PID ${pids.join(', ')}`}>+{pids.length - 4}</span>}
    </span>
  )
}

/** How an alarm ended, in words (the server's `clearedBy`). */
export const CLEARED_BY_TEXT: Record<ClearedBy, string> = {
  device: 'Cleared message from the device',
  inferred: 'Inferred: the device stopped reporting the alarm in its open set, so this is the time the monitor noticed',
  mask: 'Closed because an operator created or enabled a mask that covers it',
  merged: "Folded into the device's own alarm for the same item",
  monitor: "Cleared by the monitor: the condition it watches is gone",
}

const DETAIL_LABELS: Record<string, string> = { pid: 'PID', ts: 'TS', channel_id: 'Channel id' }
const DETAIL_ORDER = ['pid', 'ts', 'port ip', 'source ip', 'channel_id']

export interface DetailRow {
  label: string
  value: string
}

/**
 * The labelled "Details" of an alarm: its PID(s), the other measure details the vDCM sent (TS, Port IP, Source IP,
 * channel id, ...) and the vDCM identity that its raise and its clear have in common.
 */
export function alarmDetailRows(alarm: Pick<AlarmItem, 'pids' | 'detail' | 'subjectText' | 'identityText' | 'identityKey'>): DetailRow[] {
  const rows: DetailRow[] = []
  const pids = alarmPids(alarm)
  if (pids.length > 0) rows.push({ label: pids.length > 1 ? 'PIDs' : 'PID', value: pids.join(', ') })
  const md = Object.entries(measureDetailOf(alarm.detail)).filter(([k, v]) => k.toLowerCase() !== 'pid' && v.some((x) => x !== ''))
  md.sort(([a], [b]) => {
    const ia = DETAIL_ORDER.indexOf(a.toLowerCase())
    const ib = DETAIL_ORDER.indexOf(b.toLowerCase())
    return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib) || a.localeCompare(b)
  })
  for (const [k, v] of md) rows.push({ label: DETAIL_LABELS[k.toLowerCase()] ?? k, value: v.filter((x) => x !== '').join(', ') })
  if (typeof alarm.detail === 'object' && alarm.detail !== null) {
    const d = alarm.detail as { measureValue?: unknown; measureUnit?: unknown }
    if (typeof d.measureValue === 'number' && d.measureValue !== 0) {
      rows.push({ label: 'Measured', value: `${String(d.measureValue)}${typeof d.measureUnit === 'string' && d.measureUnit !== '' ? ` ${d.measureUnit}` : ''}` })
    }
  }
  if (alarm.identityText) rows.push({ label: 'Device identity', value: alarm.identityText })
  else if (alarm.identityKey) rows.push({ label: 'Device identity', value: alarm.identityKey })
  return rows
}

export interface EventMeta {
  /** What the entry is: raised, cleared, flapping, ... */
  label: string
  /** More on it: the blip that ended inside the soak, an inferred clear, ... */
  note?: string
  Icon: LucideIcon
  tone: string
}

const num = (v: unknown): number | undefined => (typeof v === 'number' && Number.isFinite(v) ? v : undefined)

/** The vDCM message number an event came from (`messageNumber` of its payload), if it has one. */
export function eventMessageNumber(e: AlarmEvent): number | undefined {
  return typeof e.payload === 'object' && e.payload !== null ? num((e.payload as { messageNumber?: unknown }).messageNumber) : undefined
}

/**
 * The entry of the alarm's event history as the operator reads it. A raise and its clear are two entries of one
 * alarm, and each says which it is: "raised" or "cleared"; the soak and the flapping are named for what they are.
 */
export function alarmEventMeta(e: AlarmEvent): EventMeta {
  const p = (typeof e.payload === 'object' && e.payload !== null ? e.payload : {}) as Record<string, unknown>
  switch (e.kind) {
    case 'soaking':
      return { label: 'raised', note: 'on the device, held back by the raise soak', Icon: Hourglass, tone: 'tone-unknown' }
    case 'raised':
      return { label: 'raised', note: p.soaked === true ? 'confirmed: still there after the raise soak' : undefined, Icon: CircleDot, tone: 'tone-alarm' }
    case 'blip':
      return { label: 'cleared', note: 'it ended inside the raise soak and never counted as an open alarm', Icon: CheckCircle2, tone: 'tone-ok' }
    case 'cleared':
      return { label: 'cleared', note: p.inferred === true ? 'inferred from the open set' : undefined, Icon: CheckCircle2, tone: 'tone-ok' }
    case 'flap_start':
      return { label: 'flapping', note: `started${num(p.transitions) !== undefined ? `, ${String(p.transitions)} changes` : ''}`, Icon: Repeat2, tone: 'tone-warning' }
    case 'flap_end':
      return { label: 'flapping', note: 'ended: stable for the hold-down period', Icon: Repeat2, tone: 'tone-warning' }
    case 'flap':
      return { label: p.to === 'on' ? 'raised again' : 'cleared again', note: 'inside the hold: still the same alarm', Icon: Repeat2, tone: 'tone-warning' }
    case 'severity_changed':
      return { label: 'severity changed', note: typeof p.from === 'string' && typeof p.to === 'string' ? `${p.from} → ${p.to}` : undefined, Icon: CircleDot, tone: 'tone-unknown' }
    case 'unack':
      return { label: 'acknowledgement removed', Icon: CircleDot, tone: 'tone-unknown' }
    case 'ack':
      return { label: 'acknowledged', Icon: CheckCircle2, tone: 'tone-unknown' }
    default:
      return { label: e.kind.replaceAll('_', ' '), Icon: CircleDot, tone: 'tone-unknown' }
  }
}
