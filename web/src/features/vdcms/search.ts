import { HEALTH_STATES } from '@/domain/health'
import { PRODUCTS } from '@/domain/vdcm'
import { validFocusId } from '@/features/metrics/chartFocus/validate'
import { matchModeOf } from '@/lib/matchMode'
import { validAt } from '@/lib/timeWindow/windowAround'

/** URL state of the device list: shareable filters (UI_DESIGN §1.7). */
export interface VdcmsSearch {
  q?: string
  /** How `q` is matched (lib/matchMode.ts). */
  qWord?: true
  qRegex?: true
  health?: string[]
  /** This page's own tag filter, independent of the global tag switcher (never pre-filled from it). */
  tag?: string[]
  /** Device type: `vdcm`, `meg`. */
  product?: string[]
}

function strings(value: unknown): string[] | undefined {
  const list = (Array.isArray(value) ? value : [value]).filter(
    (v): v is string | number => typeof v === 'string' || typeof v === 'number',
  )
  const texts = list.map(String).filter((v) => v !== '')
  return texts.length > 0 ? texts : undefined
}

/** Router `validateSearch`: unknown or malformed parts are dropped rather than rejected. */
export function validateVdcmsSearch(search: Record<string, unknown>): VdcmsSearch {
  const q = typeof search.q === 'number' ? String(search.q) : typeof search.q === 'string' ? search.q.trim() : ''
  const health = strings(search.health)?.filter((h) => (HEALTH_STATES as readonly string[]).includes(h))
  const tag = strings(search.tag)
  const product = strings(search.product)?.filter((p) => (PRODUCTS as readonly string[]).includes(p))
  return {
    ...(q !== '' && { q, ...matchModeOf(search) }),
    ...(health !== undefined && health.length > 0 && { health }),
    ...(tag !== undefined && { tag }),
    ...(product !== undefined && product.length > 0 && { product }),
  }
}

export const DETAIL_TABS = [
  { id: 'overview', label: 'Overview' },
  { id: 'health', label: 'Health' },
  { id: 'services', label: 'Services' },
  { id: 'alarms', label: 'Alarms' },
  { id: 'metrics', label: 'Metrics' },
  { id: 'interfaces', label: 'Interfaces' },
  { id: 'processes', label: 'Processes' },
  { id: 'licences', label: 'Licences' },
  { id: 'upgrade', label: 'Upgrade' },
] as const
export type DetailTab = (typeof DETAIL_TABS)[number]['id']

export interface VdcmDetailSearch {
  tab?: DetailTab
  /** Metrics tab (features/metrics/explorer): a deep link to one chart, the search text, the section. */
  m?: string
  q?: string
  sec?: string
  /** "Jump to this alarm's time" (features/alarms): the instant to mark on the charts (RFC 3339 UTC) and the alarm it belongs to. */
  at?: string
  alarm?: string
  /** The chart shown in the focus view over the tab (features/metrics/chartFocus): the browser's Back button closes it. */
  focus?: string
}

const metricsText = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' && v.length <= 200 ? v.trim() : undefined)

export function validateDetailSearch(search: Record<string, unknown>): VdcmDetailSearch {
  const tab = DETAIL_TABS.find((t) => t.id === search.tab)
  // Charts with a focus view sit on the Overview (CPU), Health (CPU and History) and Metrics tabs.
  const focus = validFocusId(search.focus)
  if (!tab || tab.id === 'overview') return focus ? { focus } : {}
  if (tab.id === 'health') return { tab: tab.id, ...(focus && { focus }) }
  if (tab.id !== 'metrics') return { tab: tab.id }
  const [m, q, sec, alarm] = [search.m, search.q, search.sec, search.alarm].map(metricsText)
  const at = validAt(search.at)
  return { tab: tab.id, ...(m && { m }), ...(q && { q }), ...(sec && { sec }), ...(at && { at }), ...(alarm && { alarm }), ...(focus && { focus }) }
}
