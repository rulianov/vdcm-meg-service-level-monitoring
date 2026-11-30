import { MutationCache, QueryCache, QueryClient } from '@tanstack/react-query'
import { followLiveStatus } from '@/live/polling'
import { ApiError, isUnauthorized } from './client'

declare module '@tanstack/react-query' {
  interface Register {
    mutationMeta: {
      /** The login form handles its own 401 (wrong password) and must not trigger a redirect. */
      skipUnauthorizedRedirect?: boolean
    }
  }
}

/** `onUnauthorized` runs when any request is answered with 401 (session missing or expired). */
export function createQueryClient(onUnauthorized: () => void): QueryClient {
  // Queries that poll slow down while the live feed is healthy (live/polling.ts).
  return followLiveStatus(new QueryClient({
    queryCache: new QueryCache({
      onError: (error) => {
        if (isUnauthorized(error)) onUnauthorized()
      },
    }),
    mutationCache: new MutationCache({
      onError: (error, _variables, _onMutateResult, mutation) => {
        if (isUnauthorized(error) && mutation.meta?.skipUnauthorizedRedirect !== true) onUnauthorized()
      },
    }),
    defaultOptions: {
      queries: {
        // Client errors will not heal by retrying; server and network errors get two retries.
        retry: (failureCount, error) => !(error instanceof ApiError && error.status < 500) && failureCount < 2,
      },
    },
  }))
}
