import { act } from '@testing-library/react'

/*
 * IntersectionObserver for tests (jsdom has none). `installIntersectionObserver()` replaces the global with a stand-in
 * that records every observer; `intersect()` tells the live ones that their target is (or is not) in view, as the
 * browser does when the target scrolls into the root margin.
 */

export interface RecordedObserver {
  callback: IntersectionObserverCallback
  options: IntersectionObserverInit | undefined
  targets: Element[]
  disconnected: boolean
}

export function installIntersectionObserver() {
  const observers: RecordedObserver[] = []
  class Mock {
    private readonly record: RecordedObserver
    constructor(callback: IntersectionObserverCallback, options?: IntersectionObserverInit) {
      this.record = { callback, options, targets: [], disconnected: false }
      observers.push(this.record)
    }
    observe(target: Element) {
      this.record.targets.push(target)
    }
    unobserve() {}
    disconnect() {
      this.record.disconnected = true
    }
    takeRecords() {
      return []
    }
  }
  vi.stubGlobal('IntersectionObserver', Mock)
  return {
    observers,
    live: () => observers.filter((o) => !o.disconnected),
    /** Reports every live observer's targets as in view (or not). */
    intersect(isIntersecting = true) {
      act(() => {
        for (const o of observers.filter((x) => !x.disconnected)) {
          o.callback(
            o.targets.map((target) => ({ isIntersecting, target }) as IntersectionObserverEntry),
            {} as IntersectionObserver,
          )
        }
      })
    },
  }
}
