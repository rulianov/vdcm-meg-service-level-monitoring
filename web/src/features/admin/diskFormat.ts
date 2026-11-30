import type { Disk, DiskLevel, Thresholds } from '@/api/storage'

const GIB = 1024 ** 3

/** The free-space share (percent) at which the disk reaches a level: the larger of the percentage and the bytes. */
export function levelAtPercent(disk: Pick<Disk, 'totalBytes'>, percent: number, gib: number): number {
  if (disk.totalBytes <= 0) return percent
  return Math.max(percent, ((gib * GIB) / disk.totalBytes) * 100)
}

/** Where the warning and the critical marks sit on a gauge that fills with used space, in percent of the bar. */
export function gaugeMarks(disk: Pick<Disk, 'totalBytes'>, t: Thresholds): { warnAt: number; criticalAt: number } {
  const warnFree = Math.min(100, levelAtPercent(disk, t.warnPercentFree, t.warnFreeGiB))
  const critFree = Math.min(100, levelAtPercent(disk, t.criticalPercentFree, t.criticalFreeGiB))
  return { warnAt: 100 - warnFree, criticalAt: 100 - critFree }
}

/** "12 %" for 12.2; one decimal below 10 so that 9.6 does not read as 10. */
export function formatFree(percent: number): string {
  return `${percent < 10 ? percent.toFixed(1) : Math.round(percent)} %`
}

/** An estimate in words: "about 7 days", "about 14 hours", "more than a year". Null: no estimate. */
export function formatEta(days: number | null | undefined): string {
  if (days === null || days === undefined || !Number.isFinite(days)) return 'no estimate'
  if (days < 1 / 24) return 'less than an hour'
  if (days < 1) return `about ${Math.max(1, Math.round(days * 24))} ${Math.round(days * 24) === 1 ? 'hour' : 'hours'}`
  if (days < 60) return `about ${Math.round(days)} ${Math.round(days) === 1 ? 'day' : 'days'}`
  if (days < 365) return `about ${Math.round(days / 30)} months`
  return 'more than a year'
}

/** Bytes per day as a signed rate: "+1.5 GiB a day" shrinking, "–" growing is shown as "gaining". */
export function formatRate(bytesPerDay: number): string {
  const abs = Math.abs(bytesPerDay)
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  let v = abs
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${i === 0 ? Math.round(v) : v.toFixed(1)} ${units[i]} a day`
}

export const LEVEL_LABEL: Record<DiskLevel, string> = { ok: 'Enough space', low: 'Space is running low', critical: 'Almost full' }

export const COMPONENT_LABEL: Record<string, string> = { postgres: 'PostgreSQL', victoriametrics: 'VictoriaMetrics', other: 'Everything else' }

export const STAGE_STATUS_LABEL: Record<string, string> = { running: 'Running', ok: 'Done', error: 'Failed', skipped: 'Nothing left to do' }

export function volumesLabel(volumes: string[]): string {
  const names = volumes.map((v) => COMPONENT_LABEL[v] ?? v)
  return names.length > 1 ? `shared by ${names.join(' and ')}` : names.join('')
}
