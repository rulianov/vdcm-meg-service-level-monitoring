import { HEALTH_STATES } from '@/domain/health'
import { validFocusId } from '@/features/metrics/chartFocus/validate'
import { matchModeOf } from '@/lib/matchMode'
import { validAt } from '@/lib/timeWindow/windowAround'

/** URL state of the service list (UI_DESIGN §1.7). */
export interface ServicesSearch {
  state?: string[]
  q?: string
  /** How `q` is matched (lib/matchMode.ts). */
  qWord?: true
  qRegex?: true
  vdcmId?: string
  function?: string[]
  /** `unreliable`: only the services whose identity confidence is below 0.70. */
  identity?: 'unreliable'
}

const text = (v: unknown): string | undefined =>
  typeof v === 'string' && v.trim() !== '' ? v.trim() : typeof v === 'number' ? String(v) : undefined

const list = (v: unknown): string[] =>
  (Array.isArray(v) ? v : [v]).map(text).filter((x): x is string => x !== undefined)

export function validateServicesSearch(search: Record<string, unknown>): ServicesSearch {
  const state = list(search.state).filter((s) => (HEALTH_STATES as readonly string[]).includes(s))
  const fn = list(search.function)
  const q = text(search.q)
  const vdcmId = text(search.vdcmId)
  const identity = text(search.identity) === 'unreliable' ? ('unreliable' as const) : undefined
  return {
    ...(state.length > 0 && { state }),
    ...(q !== undefined && { q, ...matchModeOf(search) }),
    ...(vdcmId !== undefined && { vdcmId }),
    ...(fn.length > 0 && { function: fn }),
    ...(identity && { identity }),
  }
}

export const SERVICE_TABS = [
  { id: 'issues', label: 'Issues' },
  { id: 'alarms', label: 'Alarms' },
  { id: 'members', label: 'Members' },
  { id: 'path', label: 'Path' },
  { id: 'thumbnails', label: 'Thumbnails' },
  { id: 'metrics', label: 'Metrics' },
  { id: 'history', label: 'History' },
] as const
export type ServiceTab = (typeof SERVICE_TABS)[number]['id']

export interface ServiceDetailSearch {
  tab?: ServiceTab
  /** Metrics tab (features/metrics/explorer): a deep link to one chart (`m` the metric, `dev` the block), the search text, the section. */
  m?: string
  dev?: string
  q?: string
  sec?: string
  /** "Jump to this alarm's time" (features/alarms): the instant to mark on the charts (RFC 3339 UTC) and the alarm it belongs to. */
  at?: string
  alarm?: string
  /** The chart shown in the focus view over the tab (features/metrics/chartFocus): the browser's Back button closes it. */
  focus?: string
}

const metricsText = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' && v.length <= 200 ? v.trim() : undefined)

export function validateServiceDetailSearch(search: Record<string, unknown>): ServiceDetailSearch {
  const tab = SERVICE_TABS.find((t) => t.id === search.tab)
  if (!tab || tab.id === 'issues') return {}
  const focus = validFocusId(search.focus)
  // The History tab has one chart with a focus view (the health band), the Metrics tab all the others.
  if (tab.id === 'history') return { tab: tab.id, ...(focus && { focus }) }
  if (tab.id !== 'metrics') return { tab: tab.id }
  const [m, dev, q, sec, alarm] = [search.m, search.dev, search.q, search.sec, search.alarm].map(metricsText)
  const at = validAt(search.at)
  return { tab: tab.id, ...(m && { m }), ...(dev && { dev }), ...(q && { q }), ...(sec && { sec }), ...(at && { at }), ...(alarm && { alarm }), ...(focus && { focus }) }
}
