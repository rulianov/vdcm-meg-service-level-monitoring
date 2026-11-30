import type { AlarmApplicability, AlarmTimelineResponse, AuditNote, TimelineInterval, VdcmAudit } from '@/api/alarmTimeline'
import { alarmColour, alarmShape, type Shape } from './alarmColour'
import { buildLanes, clippedSeconds, countAlarms, overlayLanes, unionSeconds, type AlarmCounts, type Bar, type Lane, toBar } from './model'

/*
 * Model of the P1/P2/P3 graph. Which alarm is in which group comes from the server (`etr290` in the
 * response, derived from the monitor's alarm classification and the audit baseline); nothing here decides
 * it. An alarm is a "chip": the alarm type, summed over every block and vDCM of the subject. The unit of every
 * number is one alarm row of the server (raise to clear); a PID is an attribute of the alarm, never a series.
 */

export const ETR_KEYS = ['p1', 'p2', 'p3'] as const
export type EtrKey = (typeof ETR_KEYS)[number]

export const isEtrKey = (k: string | undefined): k is EtrKey => k === 'p1' || k === 'p2' || k === 'p3'

/** CSS colour of a group: tokens that are not severity colours. Used for the group's header only; alarms have their own colours. */
export const etrColour = (key: EtrKey): string => `var(--etr-${key})`

export interface EtrChip {
  /** Stable id of the alarm type: `t<alarm id>`, or `n<name>` for an alarm without an id. */
  key: string
  name: string
  group: EtrKey
  /** Alarms in the range (all of them, whether or not the chip is on). One alarm row = one alarm, whatever its PIDs. */
  count: number
  /** Of `count`: the alarms that ended inside their raise soak (brief), and the rest (sustained). */
  sustained: number
  brief: number
  /** Alarm-seconds in the range. */
  seconds: number
  /** The audit baseline requires this alarm (it is one of the ten). */
  required: boolean
  /** The alarm id on the vDCM, when known. */
  alarmId?: number
  /** The alarm type's own colour (`var(--alarm-N)`) and marker shape: the same in chips, chart, lanes and tooltip. */
  colour: string
  shape: Shape
  /** Where the alarm can occur in the subject, when the server says it depends (PTS Discontinuity). */
  applicability?: AlarmApplicability
}

export interface EtrGroupView {
  key: EtrKey
  title: string
  description: string
  chips: EtrChip[]
  /** One lane per alarm type of the chips that are on, in the order of the chips; a required type with no alarm has an empty lane. */
  typeLanes: Lane[]
  /** Alarms of the chips that are on (`counts.total`), and how many of them are sustained and brief. */
  count: number
  counts: AlarmCounts
  /** Seconds in the range with at least one alarm of the chips that are on. */
  seconds: number
}

export const chipKeyOf = (a: Pick<TimelineInterval, 'typeId' | 'name'>): string => (a.typeId !== undefined ? `t${String(a.typeId)}` : `n${a.name}`)

/**
 * The three groups of the graph for a response: chips (every required alarm, plus any other alarm of the
 * group that occurred), the lanes of the chips that are on, and their totals. `hidden` holds chip keys.
 */
export function buildEtr(
  response: Pick<AlarmTimelineResponse, 'etr290' | 'intervals'> & { applicability?: AlarmTimelineResponse['applicability'] },
  hidden: ReadonlySet<string>,
  win: { from: number; to: number },
  now: number,
): EtrGroupView[] {
  const views: EtrGroupView[] = []
  for (const group of response.etr290) {
    if (!isEtrKey(group.key)) continue
    const chips = new Map<string, EtrChip>()
    const applicabilityOf = (alarmId: number | undefined) => (alarmId === undefined ? undefined : response.applicability?.find((x) => x.alarmId === alarmId))
    const addChip = (c: Omit<EtrChip, 'colour' | 'shape' | 'applicability'>): EtrChip => {
      const applicability = applicabilityOf(c.alarmId)
      const chip: EtrChip = { ...c, colour: alarmColour(c.alarmId, c.name), shape: alarmShape(c.alarmId, c.name), ...(applicability && { applicability }) }
      chips.set(c.key, chip)
      return chip
    }
    for (const a of group.alarms) {
      addChip({ key: `t${String(a.alarmId)}`, name: a.name, group: group.key, count: 0, sustained: 0, brief: 0, seconds: 0, required: a.required !== false, alarmId: a.alarmId })
    }
    const own = response.intervals.filter((i) => i.priority === group.key)
    for (const i of own) {
      const key = chipKeyOf(i)
      let chip = chips.get(key)
      chip ??= addChip({ key, name: i.name, group: group.key, count: 0, sustained: 0, brief: 0, seconds: 0, required: false, ...(i.typeId !== undefined && { alarmId: i.typeId }) })
      chip.count += 1
      if (i.suppressed === true) chip.brief += 1
      else chip.sustained += 1
      chip.seconds += clippedSeconds(toBar(i), win, now)
    }
    const on = own.filter((i) => !hidden.has(chipKeyOf(i)))
    const ordered = [...chips.values()].sort((a, b) => Number(b.required) - Number(a.required) || (a.alarmId ?? 1e9) - (b.alarmId ?? 1e9) || a.name.localeCompare(b.name))
    const bars = on.map(toBar)
    const counts = countAlarms(on)
    views.push({
      key: group.key,
      title: group.title,
      description: group.description,
      chips: ordered,
      typeLanes: typeLanes(ordered, on, hidden),
      count: counts.total,
      counts,
      seconds: unionSeconds(bars, win, now),
    })
  }
  return views
}

// ---- the required alarms that are not enabled northbound ---------------------------------------

export interface AuditLine {
  vdcmId: string
  vdcmName: string
  alarmId: number
  alarmName: string
  priority: string
  status: string
  text: string
}

const WHY: Record<string, string> = {
  disabled: 'is disabled',
  northbound_off: 'is not sent northbound',
  missing: 'does not exist',
  unknown: 'could not be checked',
}

/** One sentence per required alarm that cannot reach the monitor from a vDCM. */
export function auditLines(vdcms: readonly VdcmAudit[]): AuditLine[] {
  const lines: AuditLine[] = []
  for (const v of vdcms) {
    for (const n of v.notes) lines.push(lineOf(v, n))
  }
  return lines
}

function lineOf(v: VdcmAudit, n: AuditNote): AuditLine {
  const why = WHY[n.status] ?? n.status.replaceAll('_', ' ')
  const text =
    n.status === 'unknown'
      ? `${n.priority.toUpperCase()} alarm ${n.name} ${why} on device ${v.vdcmName}, so its absence here proves nothing.`
      : `${n.priority.toUpperCase()} alarm ${n.name} ${why} on device ${v.vdcmName}, so it cannot appear here.`
  return { vdcmId: v.vdcmId, vdcmName: v.vdcmName, alarmId: n.alarmId, alarmName: n.name, priority: n.priority, status: n.status, text }
}

/** vDCMs whose alarm settings were never read, or could not be read last time. */
export function unauditedVdcms(vdcms: readonly VdcmAudit[]): VdcmAudit[] {
  return vdcms.filter((v) => v.status === 'never' || v.status === 'error' || v.status === 'unavailable')
}

// ---- one row per alarm type ---------------------------------------------------------------------

const noBars: Bar[] = []

/**
 * The rows of a group's graph: one lane per alarm type, in the order of the chips, holding every alarm of the
 * type on any block or vDCM as one bar each. A required alarm that did not occur still has its (empty) row, so
 * "none in range" is on screen; an alarm that is not required (PTS Discontinuity) has a row only when it occurred.
 */
function typeLanes(chips: readonly EtrChip[], on: readonly TimelineInterval[], hidden: ReadonlySet<string>): Lane[] {
  const out: Lane[] = []
  for (const chip of chips) {
    if (hidden.has(chip.key)) continue
    const own = on.filter((i) => chipKeyOf(i) === chip.key)
    if (own.length > 0) {
      out.push(overlayLanes(`type:${chip.key}`, chip.name, buildLanes(own), chip.alarmId !== undefined ? { typeId: chip.alarmId } : {}))
    } else if (chip.required) {
      out.push({
        key: `type:${chip.key}`, label: chip.name, detail: 'none in range', grouped: true, bars: noBars, severity: 'info', category: '', vdcmId: '', vdcmName: '',
        name: chip.name, open: false, flapping: false, lastActive: -Infinity, ...(chip.alarmId !== undefined && { typeId: chip.alarmId }),
      })
    }
  }
  return out
}

/** The notes to print under a group's graph: the applicability of the group's alarms that is not simply "applies everywhere". */
export function groupNotes(group: Pick<EtrGroupView, 'key' | 'chips'>, applicability: readonly AlarmApplicability[] | undefined): AlarmApplicability[] {
  return (applicability ?? []).filter((a) => a.priority === group.key && group.chips.some((c) => c.alarmId === a.alarmId))
}

/** True when an empty series of this alarm must not be read as "checked and healthy". */
export const quietIsNotHealth = (a: AlarmApplicability | undefined): boolean => a !== undefined && a.applies !== 'applies'
