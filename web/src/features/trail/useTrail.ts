import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { useRouter, useRouterState } from '@tanstack/react-router'
import { useCallback, useEffect, useMemo, useRef, useSyncExternalStore } from 'react'
import { serviceKeys, type ServiceDetail } from '@/api/services'
import { vdcmKeys, type Vdcm, type VdcmList } from '@/api/vdcms'
import type { Role } from '@/domain/roles'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { describePlace, type PlaceLookups } from './describePlace'
import { matchPlace, placeKey } from './routes'
import { neighbour, sanitizeUrl, type TrailEntry } from './store'
import { storageKey } from './storage'
import { createTrailStore } from './trailStore'

/** A visit is recorded this long after the last change of address, so that typing in a filter box makes one update. */
export const RECORD_DEBOUNCE_MS = 300

/** `g r`: the keyboard asks the bar (whatever its width) to open the list. */
export const TRAIL_OPEN_EVENT = 'vdcm:trail-open'

/** What the shortcuts need (app/shortcuts.ts); a stable object. */
export interface TrailShortcuts {
  /** Goes to the previous (-1) or next (+1) entry of the strip; false when there is none (the key is then left to the browser). */
  step: (direction: -1 | 1) => boolean
  open: () => void
}

export interface Trail {
  entries: readonly TrailEntry[]
  /** placeKey of the page on screen; undefined where the trail does not record (a 404). */
  currentId: string | undefined
  /** Opens the place with the filters, time window and tags it was saved with. */
  go: (entry: TrailEntry) => void
  remove: (id: string) => void
  clear: () => void
  shortcuts: TrailShortcuts
}

/** Names of services and devices that the cache already holds (their detail queries, and the device list the shell loads). */
function cacheLookups(queryClient: QueryClient, zone: PlaceLookups['zone']): PlaceLookups {
  return {
    zone,
    serviceName: (id) => queryClient.getQueryData<ServiceDetail>(serviceKeys.detail(id))?.service.name,
    deviceName: (id) =>
      queryClient.getQueryData<Vdcm>(vdcmKeys.detail(id))?.name ??
      queryClient.getQueryData<VdcmList>(vdcmKeys.list({}))?.items.find((v) => v.id === id)?.name,
  }
}

/**
 * The recent-places trail of the signed-in user: the store, the recorder that follows the router, and the actions of the
 * bar and the shortcuts. Mounted once, in the shell.
 */
export function useTrail(user: string, role: Role): Trail {
  const router = useRouter()
  const queryClient = useQueryClient()
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const store = useMemo(() => createTrailStore(user, role), [user, role])
  const entries = useSyncExternalStore(store.subscribe, store.getEntries, store.getEntries)
  const currentId = useRouterState({
    select: (s) => (matchPlace(s.location.pathname) ? placeKey(s.location.pathname, s.location.search) : undefined),
  })

  // The recorder. Changes of address are debounced (a redirect hop, typing in a filter) and are the only thing that can add a
  // place. Cache events (a service's name arriving) and trail changes only refresh a place that is in the trail already: a tab
  // that sits on a page while its data polls must not push that page back in after other tabs moved on. A record that
  // changes nothing writes nothing.
  const recorder = useRef<(restart: boolean, add: boolean) => void>(undefined)
  useEffect(() => {
    let timer: number | undefined
    let adding = false
    const fire = () => {
      const add = adding
      timer = undefined
      adding = false
      if (router.state.status !== 'idle') return // onResolved comes next
      const { pathname, search, href } = router.state.location
      const clean = sanitizeUrl(href)
      const described = clean && describePlace({ pathname, search }, cacheLookups(queryClient, zone))
      if (!clean || !described) return
      store.record({ id: described.key, url: clean.url, title: described.title, summary: described.summary, at: Date.now() }, { add })
    }
    const schedule = (restart: boolean, add: boolean) => {
      adding ||= add
      if (timer !== undefined) {
        if (!restart) return
        window.clearTimeout(timer)
      }
      timer = window.setTimeout(fire, RECORD_DEBOUNCE_MS)
    }
    recorder.current = schedule
    schedule(true, true)
    const offRouter = router.subscribe('onResolved', () => {
      schedule(true, true)
    })
    const offCache = queryClient.getQueryCache().subscribe(() => {
      schedule(false, false)
    })
    const onStorage = (event: StorageEvent) => {
      if (event.key === storageKey(user)) store.refresh()
    }
    window.addEventListener('storage', onStorage)
    return () => {
      window.clearTimeout(timer)
      recorder.current = undefined
      offRouter()
      offCache()
      window.removeEventListener('storage', onStorage)
    }
  }, [router, queryClient, store, user, zone])

  const go = useCallback(
    (entry: TrailEntry) => {
      // The saved address as it is: it carries its own `from`, `to` and `tags`, which become the current ones.
      router.history.push(entry.url)
    },
    [router],
  )

  const shortcuts = useMemo<TrailShortcuts>(
    () => ({
      step: (direction) => {
        const { pathname, search } = router.state.location
        const here = matchPlace(pathname) ? placeKey(pathname, search) : undefined
        const target = neighbour(store.getEntries(), here, direction)
        if (!target) return false
        router.history.push(target.url)
        return true
      },
      open: () => {
        window.dispatchEvent(new CustomEvent(TRAIL_OPEN_EVENT))
      },
    }),
    [router, store],
  )

  const clear = useCallback(() => {
    store.clear()
    recorder.current?.(true, true) // the place you are on stays
  }, [store])

  return useMemo(
    () => ({ entries, currentId, go, remove: store.remove, clear, shortcuts }),
    [entries, currentId, go, store, clear, shortcuts],
  )
}
