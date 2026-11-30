import { useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { createInvalidator } from './invalidation'
import { LiveClient } from './liveClient'
import { getLiveStatus, setLiveStatus } from './liveStatus'

/** ws:// or wss:// address of the feed on the host that served the page. */
export function liveUrl(loc: Pick<Location, 'protocol' | 'host'> = window.location): string {
  return `${loc.protocol === 'https:' ? 'wss' : 'ws'}://${loc.host}/api/v1/ws`
}

/**
 * The single WebSocket of the app, for the signed-in shell: events refresh the TanStack Query caches, the
 * status feeds the header indicator and the polling intervals (polling.ts). Without a WebSocket implementation
 * nothing starts and the status stays "polling".
 */
export function useLiveFeed(): void {
  const queryClient = useQueryClient()
  useEffect(() => {
    if (typeof WebSocket === 'undefined') return
    const invalidator = createInvalidator(queryClient)
    const client = new LiveClient({
      url: liveUrl(),
      onEvent: invalidator.handle,
      onResync: invalidator.invalidateAll,
      onStatus: (status) => {
        const wasLive = getLiveStatus() === 'live'
        setLiveStatus(status)
        if (wasLive && status !== 'live') invalidator.refreshActive()
      },
    })
    client.start()
    return () => {
      client.stop()
      invalidator.dispose()
      setLiveStatus('polling')
    }
  }, [queryClient])
}
