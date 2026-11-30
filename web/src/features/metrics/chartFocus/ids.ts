import { isEtrKey, type EtrKey } from '@/features/alarmTimeline/etr'
import { overviewId } from '../explorer/summary'
export { validFocusId } from './validate'

/*
 * What names a chart in the focus view (docs/DESIGN_CHART_FOCUS_2026-11-17.md). The id is in the URL twice: `?focus=<id>` for
 * the overlay on the page, and the last segment of `/chart/<kind>/<subject>/<id>` for the page of its own. It must therefore
 * be enough to find the chart again from the subject and the time window alone: a panel of the catalogue, a metric of the
 * catalogue, an overview family, one ETR 290 group, the alarm timeline, or the health band of a service.
 */

/** Whose chart it is: a service, or a device (a vDCM). The same words as the paths `/services/$id` and `/devices/$id`. */
export interface FocusSubject {
  kind: 'service' | 'device'
  id: string
}

export const FOCUS_KINDS: readonly FocusSubject['kind'][] = ['service', 'device']
export const isFocusKind = (v: string | undefined): v is FocusSubject['kind'] => v === 'service' || v === 'device'

export const ALARM_TIMELINE_ID = 'alarm-timeline'
/** The health band of the History tab of a service. */
export const HEALTH_BAND_ID = 'health-band'
export const etrFocusId = (group: EtrKey): string => `etr:${group}`
export const panelFocusId = (panelId: string): string => `panel:${panelId}`
export const metricFocusId = (key: string): string => `metric:${key}`
export const overviewFocusId = overviewId

export type ParsedChartId =
  | { kind: 'alarm-timeline' }
  | { kind: 'health-band' }
  | { kind: 'etr'; group: EtrKey }
  | { kind: 'overview'; family: string }
  | { kind: 'panel'; panelId: string }
  | { kind: 'metric'; key: string }

/** What a chart id stands for, or undefined for text that is none of the forms above. */
export function parseChartId(id: string): ParsedChartId | undefined {
  if (id === ALARM_TIMELINE_ID) return { kind: 'alarm-timeline' }
  if (id === HEALTH_BAND_ID) return { kind: 'health-band' }
  const colon = id.indexOf(':')
  if (colon < 0) return undefined
  const head = id.slice(0, colon)
  const rest = id.slice(colon + 1)
  if (rest === '') return undefined
  if (head === 'etr') return isEtrKey(rest) ? { kind: 'etr', group: rest } : undefined
  if (head === 'overview') return { kind: 'overview', family: rest }
  if (head === 'panel') return { kind: 'panel', panelId: rest }
  if (head === 'metric') return { kind: 'metric', key: rest }
  return undefined
}
