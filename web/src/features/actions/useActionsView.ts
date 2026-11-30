import { useQuery, useQueryClient, type UseQueryResult } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState } from 'react'
import { serviceActionsQuery, type ActionList, type RedundancyAction } from '@/api/actions'
import { servicePathQuery, sharedPathQuery, type ServicePath } from '@/api/path'
import { staleActions, switchOwner } from './liveActions'
import { SYNC_SLOW_MS, SYNC_WINDOW_MS, clearSwitch, refreshSwitch, syncGap, useSwitchRecord } from './switchSync'
import { actionKey } from './switchModel'

/*
 * The one reading of the actions list that the Redundancy actions panel and the Make active buttons of the diagram share, so that they never
 * disagree with each other or with the header: the list as the server computed it (from the stored path, which lags a switch), held against the
 * live state of the path, and against a switch the monitor confirmed that the list has not shown yet. An action whose answer cannot be trusted
 * yet is `stale`: nothing clickable is drawn for it, and `pending` says so in a note. After a confirmed switch, and while the two disagree, the
 * list, the path and the shared path are read again with a back-off (2 s, 4 s, 8 s, then every 16 s) for a minute; after that the note is
 * quiet (`overdue`) and the reads go on every 30 s until the two agree.
 */

export interface ActionsView {
  query: UseQueryResult<ActionList>
  items: readonly RedundancyAction[]
  /** Actions held back, by `actionKey` (relative to the page's service). */
  stale: ReadonlySet<string>
  /** The list and the live path disagree about which leg carries, or a confirmed switch is not in the list yet. */
  pending: boolean
  /** Pending for longer than the window: the note says the state is still updating and when the last inventory was. */
  overdue: boolean
  /** When the inventory the list is from was computed. */
  computedAt: string | undefined
}

/** The path as the diagram has it, from the cache: the page that shows the actions also shows the path, so nothing is fetched here. */
function useCachedPath(serviceId: string): ServicePath | undefined {
  const own = useQuery({ ...servicePathQuery(serviceId), enabled: false })
  const shared = useQuery({ ...sharedPathQuery(serviceId), enabled: false })
  return (shared.dataUpdatedAt >= own.dataUpdatedAt ? shared.data : own.data) ?? own.data ?? shared.data
}

/** Reads of one service are not made twice when the panel and the diagram both chase the same lists. */
const lastRead = new Map<string, number>()

export function useActionsView(serviceId: string, options: { enabled: boolean; path?: ServicePath }): ActionsView {
  const queryClient = useQueryClient()
  const query = useQuery({ ...serviceActionsQuery(serviceId), enabled: options.enabled })
  const cached = useCachedPath(serviceId)
  const path = options.path ?? cached
  const items = useMemo(() => query.data?.items ?? [], [query.data])
  const record = useSwitchRecord(serviceId)

  // A switch is in the list once its action shows as carrying (the list is from the stored path: it takes the next inventory).
  const reflected = record !== undefined && items.some((a) => a.id === record.action.id && (a.serviceId ?? serviceId) === (record.action.serviceId ?? serviceId) && a.currentlyActive)
  const waiting = record !== undefined && !reflected
  const [overdue, setOverdue] = useState(false)
  const listLiveAt = query.data?.liveAt
  const disagree = useMemo(() => staleActions(path, items, serviceId, listLiveAt), [path, items, serviceId, listLiveAt])
  // Held back: what the live path contradicts, and, for the minute after a switch, everything the switch touched (the list has not shown it yet).
  // A switch that never shows in the list while the path agrees with it is only said after the minute, the buttons come back.
  const stale = useMemo(() => {
    const held = new Set(disagree)
    if (record !== undefined && waiting && !overdue) {
      const owner = switchOwner(record.action, serviceId)
      for (const a of items) if (switchOwner(a, serviceId) === owner) held.add(actionKey(a, serviceId))
    }
    return held
  }, [disagree, items, serviceId, record, waiting, overdue])
  const pending = disagree.size > 0 || waiting

  // The record goes when the list and the path agree on it.
  useEffect(() => {
    if (record !== undefined && reflected && stale.size === 0) clearSwitch(serviceId)
  }, [record, reflected, stale.size, serviceId])

  const firstSeen = useRef<number | undefined>(undefined)
  const owner = record?.action.serviceId
  const recordAt = record?.at
  useEffect(() => {
    if (!options.enabled || !pending) {
      firstSeen.current = undefined
      return
    }
    firstSeen.current ??= Date.now()
    const since = recordAt ?? firstSeen.current
    let attempt = 0
    let timer: number | undefined
    // Reads with the back-off for the window; after it the note goes quiet and the reads go on slowly, so that the page recovers by itself.
    const arm = () => {
      const left = SYNC_WINDOW_MS - (Date.now() - since)
      const wait = left > 0 ? Math.min(syncGap(attempt), left) : attempt === 0 ? 0 : SYNC_SLOW_MS
      timer = window.setTimeout(() => {
        const now = Date.now()
        if (now - since >= SYNC_WINDOW_MS) setOverdue(true)
        if (now - (lastRead.get(serviceId) ?? 0) > 400) {
          lastRead.set(serviceId, now)
          refreshSwitch(queryClient, [serviceId, owner])
        }
        attempt += 1
        arm()
      }, wait)
    }
    arm()
    return () => {
      window.clearTimeout(timer)
      setOverdue(false)
    }
  }, [options.enabled, pending, recordAt, owner, serviceId, queryClient])

  return { query, items, stale, pending, overdue: pending && overdue, computedAt: query.data?.computedAt }
}
