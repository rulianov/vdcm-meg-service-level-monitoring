import type { NavPath } from '@/app/nav'

/*
 * The places the trail knows, by path. The old /vdcms paths, the login page, the component catalogue and anything unknown
 * are not places: they are never recorded and never restored from storage.
 */

export type PlaceKind =
  | 'overview'
  | 'services'
  | 'service'
  | 'alarms'
  | 'devices'
  | 'device'
  | 'device-audit'
  | 'alarm-audit'
  | 'reports'
  | 'notifications'
  | 'admin'

export interface PlaceRoute {
  kind: PlaceKind
  /** The rail page the route belongs to; its minimum role (app/nav.ts ROUTE_MIN_ROLE) decides who may see the place. */
  nav: NavPath
  /** `$id` of the detail routes (decoded). */
  id?: string
}

const normalize = (pathname: string): string => (pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname)

/** The route of a path, or undefined when it is not a place worth returning to. */
export function matchPlace(pathname: string): PlaceRoute | undefined {
  const path = normalize(pathname)
  const parts = path.split('/').slice(1)
  const [head, id, sub, ...rest] = parts
  const decode = (s: string): string | undefined => {
    try {
      return decodeURIComponent(s)
    } catch {
      return undefined
    }
  }
  if (path === '/') return { kind: 'overview', nav: '/' }
  if (rest.length > 0 || head === undefined) return undefined
  const fixed: Record<string, PlaceRoute> = {
    alarms: { kind: 'alarms', nav: '/alarms' },
    reports: { kind: 'reports', nav: '/reports' },
    notifications: { kind: 'notifications', nav: '/notifications' },
    admin: { kind: 'admin', nav: '/admin' },
    'alarm-audit': { kind: 'alarm-audit', nav: '/alarm-audit' },
  }
  if (id === undefined) {
    if (head === 'services') return { kind: 'services', nav: '/services' }
    if (head === 'devices') return { kind: 'devices', nav: '/devices' }
    return Object.hasOwn(fixed, head) ? fixed[head] : undefined
  }
  const decoded = id === '' ? undefined : decode(id)
  if (decoded === undefined) return undefined
  if (head === 'services' && sub === undefined) return { kind: 'service', nav: '/services', id: decoded }
  if (head === 'devices' && sub === undefined) return { kind: 'device', nav: '/devices', id: decoded }
  if (head === 'devices' && sub === 'alarm-audit') return { kind: 'device-audit', nav: '/devices', id: decoded }
  return undefined
}

/** Values of the mode keys that are the page's default; `?tab=issues` and no `tab` are the same place. */
const DEFAULT_MODE = new Set(['issues', 'overview', 'rules', 'system', 'availability'])

const text = (v: unknown): string => (typeof v === 'string' ? v.trim() : typeof v === 'number' ? String(v) : '')

/**
 * What makes one place different from another: the path, and the tab (or, on Alarms, the view; on Reports, the report).
 * Everything else in the search (filters, window, tags, selection) is the place's saved state, refreshed on every visit.
 */
export function placeKey(pathname: string, search: Record<string, unknown>): string {
  const mode = text(search.tab) || text(search.view) || text(search.report)
  return `${normalize(pathname)}${mode === '' || DEFAULT_MODE.has(mode) ? '' : `?${mode}`}`
}
