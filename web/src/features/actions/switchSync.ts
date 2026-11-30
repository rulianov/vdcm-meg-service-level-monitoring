import type { QueryClient } from '@tanstack/react-query'
import { useSyncExternalStore } from 'react'
import { actionKeys, type RedundancyAction } from '@/api/actions'
import { pathKeys } from '@/api/path'

/*
 * After a confirmed switch the list of actions, the path and the shared path of the service are read again, with a back-off, until they say the
 * same thing about which leg carries (useActionsView.ts). The panel and the diagram can both start it, so what is pending lives here, outside
 * both: one record for each service id the switch touched.
 */

/** Gaps between two reads after a switch: 2 s, 4 s, 8 s, then every 16 s, until the window is over. */
export const SYNC_GAPS_MS = [2_000, 4_000, 8_000, 16_000] as const
/** How long after a switch (or after the first disagreement) the lists are chased; after it a disagreement is only said. */
export const SYNC_WINDOW_MS = 60_000
/** The gap between reads once the window is over and the two still disagree. */
export const SYNC_SLOW_MS = 30_000

/** The wait before read number `attempt` (0 is the first). */
export const syncGap = (attempt: number): number => SYNC_GAPS_MS[Math.min(attempt, SYNC_GAPS_MS.length - 1)] ?? 16_000

/** The three reads a switch makes stale, for each service id (the page's and the action's own can differ on a merged service). */
export function refreshSwitch(queryClient: QueryClient, ids: Iterable<string | undefined>): void {
  for (const id of new Set(ids)) {
    if (id === undefined || id === '') continue
    void queryClient.invalidateQueries({ queryKey: actionKeys.list(id) })
    void queryClient.invalidateQueries({ queryKey: pathKeys.detail(id) })
    void queryClient.invalidateQueries({ queryKey: pathKeys.shared(id) })
  }
}

/** A switch the monitor confirmed and the lists have not shown yet. */
export interface SwitchRecord {
  at: number
  action: RedundancyAction
}

const records = new Map<string, SwitchRecord>()
const listeners = new Set<() => void>()
const emit = () => { for (const l of listeners) l() }

/** Remembers a confirmed switch for every service id it touched. */
export function noteSwitch(ids: Iterable<string | undefined>, action: RedundancyAction, at = Date.now()): void {
  for (const id of new Set(ids)) if (id !== undefined && id !== '') records.set(id, { at, action })
  emit()
}

export function clearSwitch(id: string): void {
  if (records.delete(id)) emit()
}

/** Forgets every record (tests start clean). */
export function resetSwitches(): void {
  records.clear()
  emit()
}

const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => { listeners.delete(l) }
}

export function useSwitchRecord(serviceId: string): SwitchRecord | undefined {
  return useSyncExternalStore(subscribe, () => records.get(serviceId))
}
