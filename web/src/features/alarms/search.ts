import { ALARM_BOUND, ALARM_RANGES, type AlarmBound, type AlarmRange } from '@/api/alarms'
import { SEVERITIES } from '@/domain/severity'
import { matchModeOf } from '@/lib/matchMode'
import { formatWindow, parseWindow, specFromLegacyRange } from '@/lib/timeWindow/spec'

/** URL state of the alarm list: shareable filters and the open alarm (UI_DESIGN §1.7). */
export interface AlarmsSearch {
  /**
   * Absent means open, or all while a time window is set (the page decides). `open` is kept so that "open, within this
   * window" can be asked for. Anything else goes to the server, which answers an unknown value with a 400.
   */
  state?: string
  severity?: string[]
  bound?: AlarmBound
  vdcmId?: string
  /** Only alarms that touch this service ("Alarms in this window" on a chart, the service Alarms tab). */
  serviceId?: string
  /**
   * Legacy: the time range of old links, `range=24h`. The time filter is the shared window (`from` / `to`, owned by the
   * router and read by `useTimeWindow`); the route turns this into `from=now-24h` before the page renders (alarmsRoute).
   */
  range?: AlarmRange
  /** Free-text filter of the list (alarms and incidents): the top-bar search on this page writes it. */
  q?: string
  /** How `q` is matched (lib/matchMode.ts): as whole words, or as a regular expression. */
  qWord?: true
  qRegex?: true
  /** The incident shown in the drawer (Incidents mode). */
  incident?: string
  /** Incidents mode only: leave out the incidents somebody has acknowledged. */
  unacked?: true
  /** The mode of the page: absent is the raw alarm list. */
  view?: 'incidents'
  /** The alarm shown in the drawer. */
  alarm?: string
}

const text = (v: unknown): string | undefined =>
  typeof v === 'string' && v.trim() !== '' ? v.trim() : typeof v === 'number' ? String(v) : undefined

export function validateAlarmsSearch(search: Record<string, unknown>): AlarmsSearch {
  const state = text(search.state)
  const severity = (Array.isArray(search.severity) ? search.severity : [search.severity])
    .map(text)
    .filter((v): v is string => v !== undefined && (SEVERITIES as readonly string[]).includes(v))
  const bound = (ALARM_BOUND as readonly string[]).includes(String(search.bound)) ? (String(search.bound) as AlarmBound) : undefined
  const range = typeof search.range === 'string' && Object.hasOwn(ALARM_RANGES, search.range) ? (search.range as AlarmRange) : undefined
  const q = text(search.q)?.slice(0, 120)
  const vdcmId = text(search.vdcmId)
  const serviceId = text(search.serviceId)
  const alarm = text(search.alarm)
  const incident = text(search.incident)
  const view = search.view === 'incidents' ? ('incidents' as const) : undefined
  const unacked = search.unacked === true || search.unacked === 'true'
  return {
    ...(view !== undefined && { view }),
    ...(incident !== undefined && { incident }),
    ...(unacked && { unacked: true as const }),
    ...(state !== undefined && { state }),
    ...(severity.length > 0 && { severity }),
    ...(bound !== undefined && { bound }),
    ...(vdcmId !== undefined && { vdcmId }),
    ...(serviceId !== undefined && { serviceId }),
    ...(range !== undefined && { range }),
    ...(q !== undefined && { q, ...matchModeOf(search) }),
    ...(alarm !== undefined && { alarm }),
  }
}

/**
 * The search an old link (`/alarms?range=24h`) should be redirected to, or undefined when it has no `range`. The range
 * becomes the shared window (`from=now-24h`); a window the link carries as well wins, and the old key goes either way.
 * Old absolute links (`from=2026-11-05T19:05:00Z&to=...`) already are shared windows and need no rewrite.
 */
export function legacyRangeRedirect(search: Record<string, unknown>): Record<string, unknown> | undefined {
  if (search.range === undefined) return undefined
  const { range, ...rest } = search
  if (parseWindow({ from: rest.from, to: rest.to }) !== undefined) return rest
  const spec = specFromLegacyRange(range)
  return spec === undefined ? rest : { ...rest, ...formatWindow(spec) }
}
