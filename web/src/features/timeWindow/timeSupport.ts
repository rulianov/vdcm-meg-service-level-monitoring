/*
 * Which pages use the shared time window. One table, keyed by route and tab, read by the header pill (dimmed on pages that
 * show current state), the strip, the clamp and the tests. When a page adopts the window it sets `adopted: true` here;
 * until then the strip says that the page does not apply it yet.
 */

/** `window`: the page filters by time. `now`: it shows current state. `none`: it has no notion of time. */
export type TimeSupport = 'window' | 'now' | 'none'

export interface PageTime {
  support: TimeSupport
  /** The page reads the shared window. Only meaningful for `window` pages. */
  adopted: boolean
  /** Longest range the page can ask its API for, in seconds. The window is cut to it from the start side. */
  maxSeconds?: number
  /** What the page shows when the URL has no window, for the dimmed pill. */
  defaultLabel: string
}

const DAY = 86_400
const NOW: PageTime = { support: 'now', adopted: false, defaultLabel: 'Current state' }
const NONE: PageTime = { support: 'none', adopted: false, defaultLabel: 'No time range' }
const windowed = (defaultLabel: string, maxSeconds?: number, adopted = false): PageTime => ({
  support: 'window',
  adopted,
  defaultLabel,
  ...(maxSeconds !== undefined && { maxSeconds }),
})

/** The metrics API takes at most 31 days (internal/metrics), the alarm timeline 366. The tab shows both, so the smaller wins. */
const METRICS = windowed('Last 1 h', 31 * DAY, true)
const ALARMS_TAB = windowed('All states', 366 * DAY, true)

/** Tab pages: `tab` search value -> support. The first tab of each page is its default. */
const SERVICE_TABS: Record<string, PageTime> = {
  issues: NOW,
  alarms: ALARMS_TAB,
  members: NONE,
  path: NOW,
  thumbnails: NOW,
  metrics: METRICS,
  history: windowed('Last 24 h', 400 * DAY, true),
}

const VDCM_TABS: Record<string, PageTime> = {
  overview: NOW,
  health: NOW,
  services: NOW,
  alarms: ALARMS_TAB,
  metrics: METRICS,
  interfaces: NOW,
  processes: NOW,
  licences: NOW,
  upgrade: NONE,
}

const NOTIFICATION_TABS: Record<string, PageTime> = {
  rules: NONE,
  channels: NONE,
  maintenance: NONE,
  deliveries: windowed('Last 7 d', undefined, true),
}

const ADMIN_TABS: Record<string, PageTime> = {
  system: NOW,
  users: NONE,
  'password-policy': NONE,
  masks: NONE,
  'alarm-policy': NONE,
  services: NONE,
  identity: NONE,
  programmes: NONE,
  'backup-rule': NONE,
  thumbnails: NONE,
  data: NONE,
  rebuild: NONE,
  'audit-log': windowed('Any time', undefined, true),
  metrics: NONE,
}

interface PageRow {
  /** Route template as registered in the router. */
  route: string
  tabs?: { byTab: Record<string, PageTime>; first: string }
  page?: PageTime
}

/** Every route of the application. The test walks the router's route list against this table. */
export const PAGE_ROWS: readonly PageRow[] = [
  { route: '/', page: NOW },
  { route: '/services', page: NOW },
  { route: '/services/$id', tabs: { byTab: SERVICE_TABS, first: 'issues' } },
  // One chart of a Metrics tab on a page of its own (features/metrics/chartFocus): the window is the tab's, so its default and limit too.
  { route: '/chart/$kind/$id/$chartId', page: METRICS },
  { route: '/alarms', page: windowed('Open now', 366 * DAY, true) },
  { route: '/devices', page: NOW },
  { route: '/devices/$id', tabs: { byTab: VDCM_TABS, first: 'overview' } },
  { route: '/devices/$id/alarm-audit', page: NONE },
  // The old paths only redirect to the three above (app/router.tsx).
  { route: '/vdcms', page: NOW },
  { route: '/vdcms/$id', page: NOW },
  { route: '/vdcms/$id/alarm-audit', page: NONE },
  { route: '/alarm-audit', page: NONE },
  { route: '/reports', page: windowed('Last 30 d', 400 * DAY, true) },
  { route: '/upgrades', page: NONE },
  { route: '/notifications', tabs: { byTab: NOTIFICATION_TABS, first: 'rules' } },
  { route: '/admin', tabs: { byTab: ADMIN_TABS, first: 'system' } },
  { route: '/login', page: NONE },
  { route: '/dev/components', page: NONE },
]

function matches(template: string, pathname: string): boolean {
  const a = template.split('/')
  const b = pathname.split('/')
  return a.length === b.length && a.every((part, i) => part.startsWith('$') || part === b[i])
}

/** The row of a path with the page's time properties, or undefined for a path the table does not know. */
export function pageTime(pathname: string, tab?: string): PageTime | undefined {
  const path = pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname
  const row = PAGE_ROWS.find((r) => matches(r.route, path))
  if (!row) return undefined
  if (row.page) return row.page
  const tabs = row.tabs
  if (!tabs) return undefined
  return tabs.byTab[tab ?? tabs.first] ?? tabs.byTab[tabs.first]
}

/** Whether the page filters by time, shows current state, or has no notion of time. Unknown paths count as `none`. */
export function timeSupport(pathname: string, tab?: string): TimeSupport {
  return pageTime(pathname, tab)?.support ?? 'none'
}

/** Longest window the page can show, in seconds; undefined when it has no limit. */
export function windowLimit(pathname: string, tab?: string): number | undefined {
  return pageTime(pathname, tab)?.maxSeconds
}

/** Tooltip of the dimmed pill. */
export function dimmedReason(support: TimeSupport): string {
  return support === 'now'
    ? 'This page shows current state. Your window is kept for Alarms and Metrics.'
    : 'This page has no time range. Your window is kept for Alarms and Metrics.'
}
