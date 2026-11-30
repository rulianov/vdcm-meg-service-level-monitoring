/** Service health states (docs/UI_DESIGN.md §3.2). Values match API_SPEC §1. */
export const HEALTH_STATES = ['ALARM', 'WARNING', 'OK', 'UNKNOWN', 'MAINTENANCE'] as const
export type HealthState = (typeof HEALTH_STATES)[number]

export type HealthIconName = 'octagon-x' | 'triangle-alert' | 'circle-check' | 'circle-help' | 'wrench'

export interface HealthMeta {
  /** Short label shown next to the icon. */
  label: string
  /** Full name for tooltips and assistive technology. */
  meaning: string
  icon: HealthIconName
  /** Utility class that sets the --tone variable (index.css). */
  tone: string
}

export const HEALTH_META: Record<HealthState, HealthMeta> = {
  ALARM: {
    label: 'ALARM',
    meaning: 'Service is impacted now',
    icon: 'octagon-x',
    tone: 'tone-alarm',
  },
  WARNING: {
    label: 'WARNING',
    meaning: 'Service is on air but degraded or at risk',
    icon: 'triangle-alert',
    tone: 'tone-warning',
  },
  OK: { label: 'OK', meaning: 'No open issue', icon: 'circle-check', tone: 'tone-ok' },
  UNKNOWN: {
    label: 'UNKNOWN',
    meaning: 'The monitor cannot tell the state of the service',
    icon: 'circle-help',
    tone: 'tone-unknown',
  },
  MAINTENANCE: {
    label: 'MAINT',
    meaning: 'Inside a maintenance window',
    icon: 'wrench',
    tone: 'tone-maintenance',
  },
}

/** The API is trusted, but one unexpected value must not break a whole table: unknown states read as UNKNOWN. */
export function asHealth(value: string): HealthState {
  return (HEALTH_STATES as readonly string[]).includes(value) ? (value as HealthState) : 'UNKNOWN'
}
