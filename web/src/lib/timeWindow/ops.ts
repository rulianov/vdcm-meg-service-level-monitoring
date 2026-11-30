import {
  WINDOW_MAX_SECONDS,
  absoluteSpec,
  isLive,
  liveSpec,
  resolveSpec,
  sinceSpec,
  type ResolvedWindow,
  type TimeSpec,
} from './spec'

/*
 * Navigation of the window. Pure functions of the current window and "now"; each returns the next window, or null when
 * the action does nothing (already live, already as wide as the maximum).
 */

/** Move by half the window's length, like the Grafana shift buttons. Forward past now ends in a live window of the same length. */
export function shiftSpec(spec: TimeSpec, direction: -1 | 1, nowMs: number): TimeSpec | null {
  const { fromMs, toMs } = resolveSpec(spec, nowMs)
  const length = toMs - fromMs
  const step = Math.round(length / 2000) * 1000
  if (direction > 0) {
    if (isLive(spec)) return null
    if (toMs + step >= nowMs) return liveSpec(length / 1000)
  }
  return absoluteSpec(fromMs + direction * step, toMs + direction * step)
}

/** Twice as long around the same middle. A live window stays live; a window that would end after now ends at now instead. */
export function zoomOutSpec(spec: TimeSpec, nowMs: number): TimeSpec | null {
  const { fromMs, toMs } = resolveSpec(spec, nowMs)
  const length = toMs - fromMs
  if (length >= WINDOW_MAX_SECONDS * 1000) return null
  const wider = Math.min(length * 2, WINDOW_MAX_SECONDS * 1000)
  if (isLive(spec)) return spec.from.kind === 'rel' ? liveSpec(wider / 1000) : sinceSpec(toMs - wider)
  const middle = (fromMs + toMs) / 2
  const end = Math.min(middle + wider / 2, nowMs)
  return absoluteSpec(end - wider, end)
}

/** Freeze a live window at what it shows now. */
export function makeAbsoluteSpec(spec: TimeSpec, nowMs: number): TimeSpec | null {
  if (!isLive(spec)) return null
  const { fromMs, toMs } = resolveSpec(spec, nowMs)
  return absoluteSpec(fromMs, toMs)
}

/** A frozen window as a live one of the same length. */
export function backToLiveSpec(spec: TimeSpec, nowMs: number): TimeSpec | null {
  if (isLive(spec)) return null
  const { fromMs, toMs } = resolveSpec(spec, nowMs)
  return liveSpec(Math.ceil((toMs - fromMs) / 1000))
}

export interface ClampResult extends ResolvedWindow {
  /** The window asked for was longer than the page can show; the start was moved up and the end kept. */
  clipped: boolean
}

/** Cut a window to the page maximum from the start side, so that the newest data stays. */
export function clampWindow(window: ResolvedWindow, maxSeconds: number | undefined): ClampResult {
  if (maxSeconds === undefined || (window.toMs - window.fromMs) / 1000 <= maxSeconds) return { ...window, clipped: false }
  return { fromMs: window.toMs - maxSeconds * 1000, toMs: window.toMs, clipped: true }
}
