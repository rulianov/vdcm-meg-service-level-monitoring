import type { QueryClient, QueryKey } from '@tanstack/react-query'
import { coveredByEvents } from './invalidation'
import { getLiveStatus } from './liveStatus'

/** While the live feed is healthy the lists only poll as a safety net (events refresh them sooner). */
export const SAFETY_NET_MS = 60_000

/** Intervals under this are job or progress polling (a discovery, a purge) that no event announces. */
const BACKGROUND_REFRESH_MIN_MS = 10_000

/** The interval to use now for a query that asked for `ms`. */
export function effectiveInterval(ms: number | false | undefined, key: QueryKey): number | false | undefined {
  if (typeof ms !== 'number' || getLiveStatus() !== 'live') return ms
  if (ms < BACKGROUND_REFRESH_MIN_MS || ms >= SAFETY_NET_MS || !coveredByEvents(key)) return ms
  return SAFETY_NET_MS
}

/**
 * Makes every query that polls (`refetchInterval`) follow the live status, without touching the query
 * definitions: with a healthy feed the ones events cover wait SAFETY_NET_MS, otherwise they poll as asked. The
 * interval is evaluated again after each fetch, and useLiveFeed refetches the active ones when the feed drops,
 * so the fast polling returns at once.
 */
export function followLiveStatus(client: QueryClient): QueryClient {
  type Interval = number | false | undefined
  type Options = { refetchInterval?: Interval | ((query: { queryKey: QueryKey }) => Interval) }
  const defaulted = client.defaultQueryOptions.bind(client) as unknown as (options: Options) => Options
  client.defaultQueryOptions = ((options: Options) => {
    const o = defaulted(options)
    const ri = o.refetchInterval
    if (ri === undefined || ri === false) return o
    return {
      ...o,
      refetchInterval: (query: { queryKey: QueryKey }) => effectiveInterval(typeof ri === 'function' ? ri(query) : ri, query.queryKey),
    }
  }) as unknown as typeof client.defaultQueryOptions
  return client
}
