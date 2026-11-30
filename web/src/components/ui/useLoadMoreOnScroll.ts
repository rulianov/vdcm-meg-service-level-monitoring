import { useEffect, useEffectEvent, useState } from 'react'

interface LoadMoreOnScroll {
  /** More pages exist. */
  hasMore: boolean
  /** A request for this list is running (the next page, a refresh): nothing is asked for meanwhile. */
  loading: boolean
  /** Turn automatic loading off (the last request failed, the list is as long as it may get). The Load more button still works. */
  paused?: boolean
  /** Number of items loaded now. Observation starts over when it changes, so a list that is still shorter than the screen keeps filling. */
  itemCount: number
  onLoadMore: () => void
  /** How far before the end to start loading, in px. Default: the height of the scroll area (one screen). */
  prefetchPx?: number
}

/** The nearest ancestor that scrolls, or null for the page itself. */
function scrollParent(el: HTMLElement): HTMLElement | null {
  for (let p = el.parentElement; p; p = p.parentElement) {
    if (/(auto|scroll|overlay)/.test(getComputedStyle(p).overflowY)) return p
  }
  return null
}

/**
 * Loads the next page when the end of a scrolling list comes near. Pass the returned `watchEnd` as the `ref` of an empty element
 * at the end of the list, inside its scroll container (`DataTable`'s `scrollEnd`). The sentinel is watched with an
 * IntersectionObserver that looks one screen ahead, so the next page is there before the reader reaches the end.
 *
 * - Nothing is asked for while a request runs, and at most once per observation, so a fast scroll cannot pile up requests.
 * - Browsers without IntersectionObserver (and tests) get no automatic loading; the "Load more" button remains.
 * - The scroll position is not touched: rows are appended below it.
 */
export function useLoadMoreOnScroll({ hasMore, loading, paused = false, itemCount, onLoadMore, prefetchPx }: LoadMoreOnScroll) {
  const [sentinel, watchEnd] = useState<HTMLElement | null>(null)
  const load = useEffectEvent(onLoadMore)

  useEffect(() => {
    if (!sentinel || !hasMore || loading || paused || typeof IntersectionObserver === 'undefined') return
    const root = scrollParent(sentinel)
    const ahead = prefetchPx ?? root?.clientHeight ?? window.innerHeight
    let fired = false
    const observer = new IntersectionObserver(
      (entries) => {
        if (fired || !entries.some((e) => e.isIntersecting)) return
        fired = true
        load()
      },
      { root, rootMargin: `0px 0px ${String(ahead)}px 0px` },
    )
    observer.observe(sentinel)
    return () => {
      observer.disconnect()
    }
    // itemCount: a new page re-creates the observer, which reports the sentinel's state again even if it did not move.
  }, [sentinel, hasMore, loading, paused, itemCount, prefetchPx])

  return watchEnd
}
