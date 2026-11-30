import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createContext, useContext, useEffect } from 'react'
import {
  fetchPidBitrates,
  pidBitratesQuery,
  pidFailure,
  pidKeys,
  pidSettingsQuery,
  pidsQuery,
  pidSupportQuery,
  type PidSupport,
} from '@/api/pids'

/*
 * The two reads of the PID window as TanStack hooks (docs/DESIGN_PID_LIST.md section 4). Both are fetched only while the window is
 * open; closing it stops them. The structure and the bit rates are separate requests, so the table can be drawn from the first
 * while the second is still on its way, and a failed second leaves the table as it is.
 */

/** The service the page is about (the Path tab, the Members tab), so the server can mark the programme of that service (`serviceId`). */
export const PidServiceContext = createContext<string | undefined>(undefined)
export const usePidService = (): string | undefined => useContext(PidServiceContext)

/** The structure: programmes, PMT, PCR, streams. Cached 30 s, like the server. A "no list here" answer is remembered per entity. */
export function usePids(entityId: string, enabled: boolean, serviceId?: string) {
  const queryClient = useQueryClient()
  const query = useQuery({ ...pidsQuery(entityId, serviceId), enabled })
  const error = query.error
  useEffect(() => {
    if (error === null) return
    const failure = pidFailure(error)
    // The icon reads this memory: after "not supported" or "not permitted" it is disabled with the reason, and a click does not ask again.
    if (failure.code === 'not_supported' || failure.code === 'not_permitted' || failure.code === 'disabled') {
      const support: PidSupport = { code: failure.code, message: failure.message }
      queryClient.setQueryData(pidKeys.support(entityId), support)
    }
  }, [error, entityId, queryClient])
  return query
}

/**
 * The bit rates (since the device's last reset). `refresh` asks the server for a new read (`fresh=1`) and puts the answer in place of
 * the old one: the table is never blanked, `refreshing` drives the spinner, `refreshError` says why an update did not arrive.
 */
export function usePidBitrates(entityId: string, enabled: boolean) {
  const queryClient = useQueryClient()
  const query = useQuery({ ...pidBitratesQuery(entityId), enabled })
  const refresh = useMutation({
    mutationFn: () => fetchPidBitrates(entityId, { fresh: true }),
    onSuccess: (data) => {
      queryClient.setQueryData(pidKeys.bitrates(entityId), data)
    },
  })
  return {
    query,
    refresh: () => { refresh.mutate() },
    refreshing: refresh.isPending,
    refreshError: refresh.isError ? refresh.error : undefined,
  }
}

/** What the page has learnt about one entity: `undefined` while a list is believed possible. */
export function usePidSupport(entityId: string): PidSupport | undefined {
  // The memory is "fresh" for 10 minutes; after that the icon asks again on the next click.
  const { data, isStale } = useQuery(pidSupportQuery(entityId))
  return data != null && !isStale ? data : undefined
}

/** The administrator's kill switch; on when the flag is absent or the setting cannot be read. */
export function usePidsEnabled(): boolean {
  const { data } = useQuery(pidSettingsQuery())
  return data?.enabled !== false
}
