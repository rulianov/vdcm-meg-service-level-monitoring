import type { InfiniteData } from '@tanstack/react-query'
import type { NetEndpoint } from '@/domain/netEndpoint'

/*
 * Shapes shared by the read API (internal/query/http.go; API_SPEC §3.2-§3.4).
 *
 * TODO(M1-12 follow-up): replace the hand-written types in api/ with the generated client.
 */

/** Poll interval until the WebSocket feed exists. */
export const READ_REFETCH_MS = 15_000

/**
 * Pages of an infinite list that are refreshed by polling. A refresh of an infinite query reloads every page it holds,
 * one after the other: with a long list scrolled through that is hundreds of requests every 15 s, so the polling stops
 * beyond this many pages and the list offers a reload from the top instead (components/ui/useLoadMoreList).
 */
export const MAX_POLLED_PAGES = 5

/** `refetchInterval` of a paged list: poll while few pages are loaded. */
export function pollWhileShallow(query: { state: { data?: { pages: readonly unknown[] } | undefined } }): number | false {
  return (query.state.data?.pages.length ?? 0) > MAX_POLLED_PAGES ? false : READ_REFETCH_MS
}

/** Offset-style cursor list: `nextCursor` is absent on the last page. */
export interface Page<T> {
  items: T[]
  total: number
  nextCursor?: string
}

export type Pages<T> = InfiniteData<Page<T>, string | undefined>

/** All items of the pages loaded so far. */
export function flatten<T>(data: { pages: Page<T>[] } | undefined): T[] {
  return data?.pages.flatMap((p) => p.items) ?? []
}

export function queryString(params: Record<string, string | readonly string[] | undefined>): string {
  const out = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined) continue
    for (const v of typeof value === 'string' ? [value] : value) if (v !== '') out.append(key, v)
  }
  const text = out.toString()
  return text === '' ? '' : `?${text}`
}

/** Where something is: vDCM, entity kind and label. */
export interface EntityRef {
  entityId?: string
  vdcmId: string
  vdcmName: string
  kind?: string
  label: string
  protocol?: string
  /** The real network port or destination of an SRT, RIST or Zixi stream (domain/netEndpoint); absent for any other entity and from an older server. */
  endpoint?: NetEndpoint
}
