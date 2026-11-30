import type { QueryClient, QueryKey } from '@tanstack/react-query'
import type { LiveEvent } from './liveClient'

/*
 * What a live event makes stale. Events say "this changed", not what the rows look like, so the answer is to
 * refetch the affected queries (by key prefix; only the ones on screen refetch, the rest are marked stale).
 * Bursts are merged: the first event opens a window and everything that arrives during it is refetched once.
 */

const SERVICE_ROWS: QueryKey[] = [['services', 'list'], ['services', 'groups'], ['services', 'detail'], ['services', 'issues'], ['services', 'shared-path']]

/** Query keys an event type invalidates; an unknown type invalidates nothing (a newer server may know more). */
export function keysFor(type: string): QueryKey[] {
  if (type.startsWith('alarm.')) return [['alarms'], ['overview'], ['services', 'issues']]
  if (type.startsWith('incident.')) return [['incidents'], ['alarms'], ['overview'], ['services', 'detail']]
  if (type === 'service.health_changed') return [...SERVICE_ROWS, ['services', 'timeline'], ['overview']]
  if (type === 'service.added' || type === 'service.retired') return [...SERVICE_ROWS, ['overview'], ['search']]
  if (type === 'path.updated') return [['services', 'path'], ['services', 'shared-path']]
  if (type.startsWith('vdcm.')) return [['vdcms'], ['overview']]
  return []
}

/**
 * Whether a query is one the live events keep fresh. Used to slow its polling down while the feed is healthy:
 * charts, health tabs from the scrapes, notification deliveries and the like are not announced, so they keep
 * their own interval.
 */
export function coveredByEvents(key: QueryKey): boolean {
  const [root, second] = key
  if (root === 'alarms' || root === 'incidents' || root === 'vdcms' || root === 'overview') return true
  return root === 'services' && (second === 'list' || second === 'groups' || second === 'detail' || second === 'issues' || second === 'path' || second === 'shared-path')
}

export interface Invalidator {
  handle: (event: LiveEvent) => void
  /** The server could not replay what was missed. */
  invalidateAll: () => void
  /** The feed dropped: refetch what is on screen now, which also restores the fast polling interval. */
  refreshActive: () => void
  dispose: () => void
}

export function createInvalidator(queryClient: QueryClient, debounceMs = 250): Invalidator {
  const pending = new Map<string, QueryKey>()
  let timer: ReturnType<typeof setTimeout> | undefined

  const flush = () => {
    timer = undefined
    const keys = [...pending.values()]
    pending.clear()
    for (const queryKey of keys) void queryClient.invalidateQueries({ queryKey })
  }

  return {
    handle(event) {
      const keys = keysFor(event.type)
      if (keys.length === 0) return
      for (const k of keys) pending.set(JSON.stringify(k), k)
      timer ??= setTimeout(flush, debounceMs)
    },
    invalidateAll() {
      clearTimeout(timer)
      timer = undefined
      pending.clear()
      // The session is not data the feed changes; refetching it would only flicker the shell.
      void queryClient.invalidateQueries({ predicate: (q) => q.queryKey[0] !== 'auth' })
    },
    refreshActive() {
      void queryClient.refetchQueries({ type: 'active', predicate: (q) => coveredByEvents(q.queryKey) })
    },
    dispose() {
      clearTimeout(timer)
      timer = undefined
      pending.clear()
    },
  }
}
