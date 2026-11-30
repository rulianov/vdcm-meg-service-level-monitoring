import { createQueryClient } from '@/api/queryClient'
import { createAppRouter } from '@/app/router'
import { NAV_ITEMS } from '@/app/nav'
import { ADMIN_SECTIONS } from '@/features/admin/sections'
import { SERVICE_TABS } from '@/features/services/search'
import { TABS as NOTIFICATION_TABS } from '@/features/notifications/search'
import { DETAIL_TABS } from '@/features/vdcms/search'
import { PAGE_ROWS, dimmedReason, pageTime, timeSupport, windowLimit } from './timeSupport'

const instance = (route: string) => route.replaceAll('$id', 'abc')

describe('timeSupport table', () => {
  it('knows every route the router registers', () => {
    const router = createAppRouter(createQueryClient(() => undefined))
    const routes = Object.keys(router.routesByPath)
    expect(routes.length).toBeGreaterThan(10)
    for (const route of routes) {
      expect(pageTime(instance(route)), `no row for ${route}`).toBeDefined()
    }
    // And no row names a route that does not exist.
    for (const row of PAGE_ROWS) expect(routes, `row for unknown route ${row.route}`).toContain(row.route)
  })

  it('knows every page of the navigation rail', () => {
    for (const item of NAV_ITEMS) expect(pageTime(item.to), item.to).toBeDefined()
  })

  it('covers every tab of the service page, the vDCM page, Notifications and Admin', () => {
    for (const t of SERVICE_TABS) expect(pageTime('/services/s1', t.id), `service tab ${t.id}`).toBeDefined()
    for (const t of DETAIL_TABS) expect(pageTime('/devices/v1', t.id), `vDCM tab ${t.id}`).toBeDefined()
    for (const t of NOTIFICATION_TABS) expect(pageTime('/notifications', t.id), `notifications tab ${t.id}`).toBeDefined()
    for (const s of ADMIN_SECTIONS) expect(pageTime('/admin', s.id), `admin section ${s.id}`).toBeDefined()
  })

  it('the tabs table has no tab the page does not have', () => {
    const known = { '/services/$id': SERVICE_TABS.map((t) => t.id), '/devices/$id': DETAIL_TABS.map((t) => t.id), '/notifications': NOTIFICATION_TABS.map((t) => t.id), '/admin': ADMIN_SECTIONS.map((s) => s.id) } as Record<string, string[]>
    for (const row of PAGE_ROWS) {
      if (!row.tabs) continue
      expect(Object.keys(row.tabs.byTab).sort(), row.route).toEqual([...(known[row.route] ?? [])].sort())
      expect(row.tabs.byTab[row.tabs.first], `${row.route} first tab`).toBeDefined()
    }
  })

  it.each([
    ['/', undefined, 'now'],
    ['/services', undefined, 'now'],
    ['/services/s1', undefined, 'now'], // Issues is the default tab
    ['/services/s1', 'issues', 'now'],
    ['/services/s1', 'alarms', 'window'],
    ['/services/s1', 'members', 'none'],
    ['/services/s1', 'path', 'now'],
    ['/services/s1', 'thumbnails', 'now'],
    ['/services/s1', 'metrics', 'window'],
    ['/services/s1', 'history', 'window'],
    ['/services/s1', 'bogus', 'now'],
    ['/alarms', undefined, 'window'],
    ['/devices', undefined, 'now'],
    ['/devices/v1', undefined, 'now'],
    ['/devices/v1', 'alarms', 'window'],
    ['/devices/v1', 'metrics', 'window'],
    ['/devices/v1', 'health', 'now'],
    ['/devices/v1/alarm-audit', undefined, 'none'],
    ['/alarm-audit', undefined, 'none'],
    ['/reports', undefined, 'window'],
    ['/notifications', undefined, 'none'],
    ['/notifications', 'deliveries', 'window'],
    ['/notifications', 'channels', 'none'],
    ['/admin', undefined, 'now'],
    ['/admin', 'audit-log', 'window'],
    ['/admin', 'users', 'none'],
    ['/services/', undefined, 'now'],
    ['/nowhere', undefined, 'none'],
  ])('%s tab=%s -> %s', (path, tab, expected) => {
    expect(timeSupport(path, tab)).toBe(expected)
  })

  it('states the longest range of the pages that have one', () => {
    expect(windowLimit('/services/s1', 'metrics')).toBe(31 * 86_400)
    expect(windowLimit('/devices/v1', 'metrics')).toBe(31 * 86_400)
    expect(windowLimit('/services/s1', 'history')).toBe(400 * 86_400)
    expect(windowLimit('/reports')).toBe(400 * 86_400)
    expect(windowLimit('/alarms')).toBe(366 * 86_400)
    expect(windowLimit('/admin', 'audit-log')).toBeUndefined()
  })

  it('has every window page adopted, the Metrics tabs of a service and of a vDCM included', () => {
    expect(pageTime('/services/s1', 'metrics')).toMatchObject({ support: 'window', adopted: true, maxSeconds: 31 * 86_400 })
    expect(pageTime('/devices/v1', 'metrics')).toMatchObject({ support: 'window', adopted: true, maxSeconds: 31 * 86_400 })
    for (const row of PAGE_ROWS) {
      const pages = row.page ? [row.page] : Object.values(row.tabs?.byTab ?? {})
      for (const p of pages) if (p.support === 'window') expect(p.adopted, row.route).toBe(true)
    }
  })

  it('every window page names its default for the dimmed pill, and the reasons differ for now and none', () => {
    for (const row of PAGE_ROWS) {
      const pages = row.page ? [row.page] : Object.values(row.tabs?.byTab ?? {})
      for (const p of pages) expect(p.defaultLabel).not.toBe('')
    }
    expect(dimmedReason('now')).toMatch(/current state/)
    expect(dimmedReason('none')).toMatch(/no time range/)
  })
})
