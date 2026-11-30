/** Alarm severities, ITU-T X.733 order (docs/UI_DESIGN.md §3.3). */
export const SEVERITIES = ['critical', 'major', 'minor', 'warning', 'info'] as const
export type Severity = (typeof SEVERITIES)[number]

export type SeverityIconName = 'octagon' | 'triangle' | 'diamond' | 'circle-alert' | 'circle-info'

export interface SeverityMeta {
  label: string
  icon: SeverityIconName
  tone: string
}

export const SEVERITY_META: Record<Severity, SeverityMeta> = {
  critical: { label: 'Critical', icon: 'octagon', tone: 'tone-critical' },
  major: { label: 'Major', icon: 'triangle', tone: 'tone-major' },
  minor: { label: 'Minor', icon: 'diamond', tone: 'tone-minor' },
  warning: { label: 'Warning', icon: 'circle-alert', tone: 'tone-sev-warning' },
  info: { label: 'Info', icon: 'circle-info', tone: 'tone-info' },
}

/** Unexpected severities read as info instead of breaking the table. */
export function asSeverity(value: string): Severity {
  return (SEVERITIES as readonly string[]).includes(value) ? (value as Severity) : 'info'
}

/** Rank for sorting: critical first (matches the server order). */
export function severityRank(value: string): number {
  return SEVERITIES.indexOf(asSeverity(value))
}
