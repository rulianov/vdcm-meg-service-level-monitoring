import type { ServiceRelation } from '@/api/relations'
import { HEALTH_META, asHealth, type HealthState } from '@/domain/health'
import { alarmName } from '@/features/alarms/parts'

/** Worst first. */
const RANK: readonly HealthState[] = ['ALARM', 'WARNING', 'UNKNOWN', 'MAINTENANCE', 'OK']

/** The services the service is backed up by (it is the main; the relation describes the backup). */
export const backedUpBy = (relations: readonly ServiceRelation[] | undefined): ServiceRelation[] =>
  (relations ?? []).filter((r) => r.kind === 'backed_up_by')

/** The services the service is the backup of (the relation describes the main). */
export const backupOf = (relations: readonly ServiceRelation[] | undefined): ServiceRelation[] =>
  (relations ?? []).filter((r) => r.kind === 'backup_of')

export const healthWord = (health: string): string => HEALTH_META[asHealth(health)].label

/** The worst of the healths, or undefined for none. */
export function worstHealth(relations: readonly ServiceRelation[]): HealthState | undefined {
  const states = relations.map((r) => asHealth(r.health))
  return RANK.find((h) => states.includes(h))
}

/** A backup that has a problem of its own: a triangle and its word, in the list chip and the banner. */
export const hasIssue = (health: string): boolean => {
  const h = asHealth(health)
  return h === 'WARNING' || h === 'ALARM'
}

const plural = (n: number, one: string, many: string) => (n === 1 ? one : many)

/** The name of the one service, or "2 services". */
const namesOrCount = (rs: readonly ServiceRelation[]) => (rs.length === 1 ? (rs[0] as ServiceRelation).name : `${String(rs.length)} services`)

export interface BackupChipModel {
  /** The visible words, e.g. `Backup: Jackpot`, `Backup active`, `On air as backup for FIESTA`. */
  text: string
  /** The health of the backup service(s) when it is not OK: the chip adds its word (and a triangle for WARNING and ALARM). */
  health?: HealthState
  /** Names, health and state of every relation: the tooltip, and the text for screen readers. */
  lines: string[]
  /** The other service when there is exactly one relation (the chip links to it). */
  linkTo?: string
  /** On air now: the chip has the warning tone. */
  active: boolean
}

function lineOfBackup(r: ServiceRelation): string {
  const issue = r.worstIssue ? `, worst issue: ${alarmName(r.worstIssue.name)}` : ''
  const alarms = r.alarmCount > 0 ? `, ${String(r.alarmCount)} open ${plural(r.alarmCount, 'alarm', 'alarms')}` : ''
  return `Backup service ${r.name}: ${healthWord(r.health)}${alarms}${issue}, ${r.active ? 'on air' : 'standby'}`
}

function lineOfMain(r: ServiceRelation): string {
  return `Backup for ${r.name} (${healthWord(r.health)}): ${r.active ? 'on air now' : 'standby'}`
}

/**
 * What the one chip of a list row says, or undefined for a service without relations. It is its own shape and word and
 * never part of the health badge: the state filter, the sort and the badge stay on the service's own health.
 */
export function backupChipModel(relations: readonly ServiceRelation[] | undefined): BackupChipModel | undefined {
  const by = backedUpBy(relations)
  const of = backupOf(relations)
  if (by.length === 0 && of.length === 0) return undefined
  const parts: string[] = []
  if (by.length > 0) {
    parts.push(by.some((r) => r.active) ? 'Backup active' : `Backup: ${namesOrCount(by)}`)
  }
  if (of.length > 0) {
    const live = of.filter((r) => r.active)
    parts.push(live.length > 0 ? `On air as backup for ${namesOrCount(live)}` : `Backup for ${namesOrCount(of)}`)
  }
  // Only the backup's health is shown; the health of a main is its own row's business.
  const worst = worstHealth(by)
  const lines = [...by.map(lineOfBackup), ...of.map(lineOfMain)]
  if (by.some((r) => !r.active && hasIssue(r.health))) lines.push('The main service is not affected while the backup is on standby')
  const all = [...by, ...of]
  return {
    text: parts.join(' · '),
    ...(worst !== undefined && worst !== 'OK' && { health: worst }),
    lines,
    ...(all.length === 1 && { linkTo: (all[0] as ServiceRelation).serviceId }),
    active: all.some((r) => r.active),
  }
}
