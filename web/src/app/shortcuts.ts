import { useEffect } from 'react'
import { NAV_ITEMS, type NavPath } from './nav'

export const SEARCH_INPUT_ID = 'global-search'
const CHORD_TIMEOUT_MS = 1000

function isTypingTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  if (target.isContentEditable) return true
  if (['INPUT', 'TEXTAREA', 'SELECT'].includes(target.tagName)) return true
  // Never act behind an open dialog or menu.
  return target.closest('[role="dialog"], [role="alertdialog"], [role="menu"]') !== null
}

/** What the `t` chord does to the shared time window (Grafana's keys). */
export interface TimeShortcutActions {
  zoomOut: () => void
  shift: (direction: -1 | 1) => void
  /** `t a`: a live window is frozen, a frozen one goes back to live. */
  toggleAbsolute: () => void
  /** `t t`: open the picker. */
  openPicker: () => void
}

/** What the recent-places trail (features/trail) offers the keyboard. */
export interface TrailShortcutActions {
  /** `alt+←` / `alt+→`: step to the previous / next place; false when there is none (the key then keeps its browser meaning). */
  step: (direction: -1 | 1) => boolean
  /** `g r`: open the list. */
  open: () => void
}

interface ShortcutActions {
  focusSearch: () => void
  go: (to: NavPath) => void
  time?: TimeShortcutActions
  trail?: TrailShortcutActions
}

/** Keyboard handler for `/`, `g o|s|a|d|r` (§2.1), the time chord `t z|←|→|a|t` and `alt+←|→` (recent places). Stateful: remembers a pending `g` or `t`. */
export function createShortcutHandler({ focusSearch, go, time, trail }: ShortcutActions) {
  let pendingG: number | undefined
  let pendingT: number | undefined

  const reset = () => {
    window.clearTimeout(pendingG)
    window.clearTimeout(pendingT)
    pendingG = undefined
    pendingT = undefined
  }

  const handler = (event: KeyboardEvent) => {
    // alt+arrow walks the trail. Alt is the one modifier allowed here, and only on its own.
    if (trail && event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey && (event.key === 'ArrowLeft' || event.key === 'ArrowRight')) {
      if (isTypingTarget(event.target)) return
      if (trail.step(event.key === 'ArrowLeft' ? -1 : 1)) event.preventDefault()
      return
    }
    if (event.ctrlKey || event.metaKey || event.altKey || isTypingTarget(event.target)) return

    if (pendingG !== undefined) {
      reset()
      const target = NAV_ITEMS.find((item) => 'goKey' in item && item.goKey === event.key)
      if (target) {
        event.preventDefault()
        go(target.to)
        return
      }
      if (event.key === 'r' && trail) {
        event.preventDefault()
        trail.open()
        return
      }
    }
    if (pendingT !== undefined) {
      reset()
      const run = time && {
        z: time.zoomOut,
        ArrowLeft: () => {
          time.shift(-1)
        },
        ArrowRight: () => {
          time.shift(1)
        },
        a: time.toggleAbsolute,
        t: time.openPicker,
      }[event.key]
      if (run) {
        event.preventDefault()
        run()
        return
      }
    }
    if (event.key === '/') {
      event.preventDefault()
      focusSearch()
    } else if (event.key === 'g') {
      pendingG = window.setTimeout(reset, CHORD_TIMEOUT_MS)
    } else if (event.key === 't' && time) {
      pendingT = window.setTimeout(reset, CHORD_TIMEOUT_MS)
    }
  }

  return Object.assign(handler, { dispose: reset })
}

export function focusSearch(): void {
  document.getElementById(SEARCH_INPUT_ID)?.focus()
}

export function useGlobalShortcuts(go: (to: NavPath) => void, time?: TimeShortcutActions, trail?: TrailShortcutActions): void {
  useEffect(() => {
    const handler = createShortcutHandler({ focusSearch, go, time, trail })
    window.addEventListener('keydown', handler)
    return () => {
      window.removeEventListener('keydown', handler)
      handler.dispose()
    }
  }, [go, time, trail])
}
