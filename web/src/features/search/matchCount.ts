import { useEffect, useSyncExternalStore } from 'react'

/*
 * How many rows the list on the page shows for the text in the top-bar search. The top bar and the page are
 * siblings in the shell, so the page publishes the number here and the search box reads it.
 */

export interface MatchCount {
  total: number | undefined
  loading: boolean
  /** What the rows are, plural: "alarms". */
  noun: string
}

let current: MatchCount | null = null
const listeners = new Set<() => void>()

function publish(next: MatchCount | null) {
  if (current?.total === next?.total && current?.loading === next?.loading && current?.noun === next?.noun) return
  current = next
  for (const l of listeners) l()
}

const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

/** The number the page on screen has published, or null when there is none. */
export function useMatchCount(): MatchCount | null {
  return useSyncExternalStore(subscribe, () => current)
}

/** For a page whose list the top-bar search filters: publish the number of matching rows while the page is on screen. */
export function usePublishMatchCount(total: number | undefined, loading: boolean, noun: string) {
  useEffect(() => {
    publish({ total, loading, noun })
  }, [total, loading, noun])
  useEffect(
    () => () => {
      publish(null)
    },
    [],
  )
}
