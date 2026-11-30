import { useEffect, useState, type RefObject } from 'react'

/**
 * The id (`data-spy-id`) of the part of the page the reader is in: the first one, in page order, that is inside the band
 * just under the sticky bars. When none is (a long chart between two headers) the last one stays current. `ids` is the page
 * order; the elements are looked up again whenever it changes.
 */
export function useScrollSpy(root: RefObject<HTMLElement | null>, ids: readonly string[], topPx: number): string | undefined {
  const [active, setActive] = useState<string | undefined>(undefined)
  const key = ids.join('\u0001')
  useEffect(() => {
    const host = root.current
    if (!host || typeof IntersectionObserver === 'undefined') return
    const order = key === '' ? [] : key.split('\u0001')
    const inView = new Set<string>()
    const pick = () => {
      const first = order.find((id) => inView.has(id))
      if (first !== undefined) setActive(first)
    }
    // The band: from just under the toolbar to 40 % of the viewport; a section whose top is in it is "current".
    const observer = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          const id = (e.target as HTMLElement).dataset.spyId
          if (id === undefined) continue
          if (e.isIntersecting) inView.add(id)
          else inView.delete(id)
        }
        pick()
      },
      { rootMargin: `-${String(Math.round(topPx))}px 0px -60% 0px`, threshold: 0 },
    )
    for (const el of host.querySelectorAll('[data-spy-id]')) observer.observe(el)
    return () => {
      observer.disconnect()
    }
  }, [root, key, topPx])
  return active
}
