import { useSyncExternalStore } from 'react'
import type { LiveStatus } from '@/components/ui/LiveIndicator'

/*
 * State of the live WebSocket feed (/api/v1/ws), set by useLiveFeed from the client's real connection state.
 * Nothing is connected until the feed says so, so the honest default is "polling" (pages refresh on a timer).
 */

let current: LiveStatus = 'polling'
const listeners = new Set<() => void>()

export function setLiveStatus(next: LiveStatus): void {
  if (next === current) return
  current = next
  listeners.forEach((listener) => {
    listener()
  })
}

export function getLiveStatus(): LiveStatus {
  return current
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

export function useLiveStatus(): LiveStatus {
  return useSyncExternalStore(subscribe, getLiveStatus)
}
