import { useRouterState } from '@tanstack/react-router'
import { useEffect } from 'react'
import { PRODUCT_NAME } from '@/domain/brand'
import { useTagFilter } from '@/features/deviceTags'
import { titleScope } from '@/lib/deviceTags/filter'
import { NAV_ITEMS } from './nav'

/** Label of the nav item whose path is the longest prefix of `pathname`; undefined when none matches. */
export function pageLabel(pathname: string): string | undefined {
  // The page of one chart (features/metrics/chartFocus) is no rail page; its tab says what it is.
  if (pathname.startsWith('/chart/')) return 'Chart'
  let best: { to: string; label: string } | undefined
  for (const item of NAV_ITEMS) {
    const hit = item.to === '/' ? pathname === '/' : pathname === item.to || pathname.startsWith(`${item.to}/`)
    if (hit && (!best || item.to.length > best.to.length)) best = item
  }
  return best?.label
}

/** "<page> · <tags> · Service Health Monitor"; `tags` is the tag filter applied to the page, if any ("Lab, Dallas +1"). */
export function documentTitle(pathname: string, tags?: string): string {
  const label = pageLabel(pathname)
  if (!label) return PRODUCT_NAME
  return tags ? `${label} · ${tags} · ${PRODUCT_NAME}` : `${label} · ${PRODUCT_NAME}`
}

/** Sets document.title from the current route's nav label and the tag filter the page applies. */
export function useDocumentTitle(): void {
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const filter = useTagFilter()
  const tags = filter.applied ? titleScope(filter.tags) : undefined
  useEffect(() => {
    document.title = documentTitle(pathname, tags)
  }, [pathname, tags])
}
