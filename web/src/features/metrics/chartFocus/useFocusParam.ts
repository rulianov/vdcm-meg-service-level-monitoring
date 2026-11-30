import { useRouter, type RouterHistory } from '@tanstack/react-router'
import { useCallback, useRef, useState, useSyncExternalStore } from 'react'
import { validFocusId } from './validate'

type Router = ReturnType<typeof useRouter>

const readFocus = (router: Router): string | undefined => validFocusId((router.state.location.search as Record<string, unknown>).focus)

/** Position of the current entry in the browser history (TanStack Router numbers them), or -1 where it does not say. */
const historyIndex = (router: Router): number => ((router.history as RouterHistory).location.state as { __TSR_index?: number }).__TSR_index ?? -1

export interface FocusParam {
  /** The chart the address asks to show in the focus view (`?focus=`), or undefined. */
  id: string | undefined
  /** Opens a chart: a new history entry, so that the browser's Back button closes it again. */
  open: (id: string) => void
  /** Closes the focus view: Back when the entry is the one `open` pushed, else the parameter is removed in place. */
  close: () => void
}

/**
 * The focus state of the page, in the address. Without a router (a chart on its own: a test, the component catalogue) it is
 * plain local state, so the wrapper still works there, just without a link.
 *
 * `close` goes Back when the current entry is the one that `open` pushed, which leaves the history as it was before the
 * chart was opened. If the reader has done something in the focus view since (a drag-zoom pushes the zoomed window), Back would
 * undo that instead, and a page that was loaded with `?focus=` has no entry to go back to: both just drop the parameter.
 */
export function useFocusParam(): FocusParam {
  const router = useRouter({ warn: false }) as Router | undefined
  const [local, setLocal] = useState<string | undefined>(undefined)
  const subscribe = useCallback((notify: () => void) => (router ? router.subscribe('onResolved', notify) : () => undefined), [router])
  const urlId = useSyncExternalStore(
    subscribe,
    () => (router ? readFocus(router) : undefined),
    () => undefined,
  )
  const pushed = useRef<number | null>(null)

  const open = useCallback(
    (id: string) => {
      if (!router) {
        setLocal(id)
        return
      }
      pushed.current = historyIndex(router) + 1
      void router.navigate({ to: '.', search: ((prev: Record<string, unknown>) => ({ ...prev, focus: id })) as never, resetScroll: false })
    },
    [router],
  )
  const close = useCallback(() => {
    if (!router) {
      setLocal(undefined)
      return
    }
    const mine = pushed.current !== null && historyIndex(router) === pushed.current
    pushed.current = null
    if (mine) (router.history as RouterHistory).back()
    else void router.navigate({ to: '.', search: ((prev: Record<string, unknown>) => ({ ...prev, focus: undefined })) as never, replace: true, resetScroll: false })
  }, [router])

  return { id: router ? urlId : local, open, close }
}
