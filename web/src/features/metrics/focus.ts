import type { StripTarget } from './chainStrip'

/**
 * A click on a cell of the signal-chain strip: which block, and where to take the reader. The token changes on every
 * click, so clicking the same cell twice shows the block twice.
 */
export interface FocusRequest {
  token: number
  entityId: string
  target: StripTarget
}

/** How long the emphasis of the lines (and the outline of the chart or section) stays after a click. */
export const FOCUS_MS = 2500

/** Scrolls to an element, without animation for people who asked the system for less motion. */
export function scrollToElement(el: Element): void {
  const reduce = typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches
  el.scrollIntoView({ block: 'start', behavior: reduce ? 'auto' : 'smooth' })
}
