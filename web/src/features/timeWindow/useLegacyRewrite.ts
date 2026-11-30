import { useRouter } from '@tanstack/react-router'
import { useEffect } from 'react'
import { formatWindow, type TimeSpec } from '@/lib/timeWindow/spec'

type Router = ReturnType<typeof useRouter>

export interface LegacyWindow {
  /** The page's own search keys that this old link used (`range`, `period`): removed. */
  drop: readonly string[]
  /** The window they stood for; written to `from` / `to`. Absent when the link already carries the window in `from` / `to`. */
  spec?: TimeSpec
}

/**
 * An old link names the period with a parameter the page used to own. The page reads it for now (see `usePageRange`'s
 * `legacy`) and this rewrites the address once, with a history replace so Back does not return to the old form.
 */
export function useLegacyWindowRewrite(legacy: LegacyWindow | undefined): void {
  const router = useRouter({ warn: false }) as Router | undefined
  const key = legacy === undefined ? null : JSON.stringify([legacy.drop, legacy.spec === undefined ? null : formatWindow(legacy.spec)])
  useEffect(() => {
    if (!router || key === null) return
    const [drop, params] = JSON.parse(key) as [string[], { from: string; to?: string } | null]
    void router.navigate({
      to: '.',
      search: ((prev: Record<string, unknown>) => {
        const next = Object.fromEntries(Object.entries(prev).filter(([name]) => !drop.includes(name)))
        return params === null ? next : { ...next, from: params.from, to: params.to }
      }) as never,
      replace: true,
      resetScroll: false,
    })
  }, [router, key])
}
