/*
 * The shared cursor of a metrics page. The uPlot charts of one page share their crosshair through uPlot's own
 * sync (`cursor.sync.key`); this adds the one thing uPlot cannot do, a participant that is not a uPlot chart
 * (the alarm timeline, drawn as swim lanes). It speaks in time, not pixels, because the timeline and a chart
 * have different plot areas. Charts publish the time under their cursor, the timeline publishes the time under
 * the pointer, and every chart moves its crosshair there. The key is the chart group's `syncKey`.
 */

/** Unix seconds under the cursor, or null when the pointer left. `origin` tells charts to ignore each other (uPlot sync already links them). */
export type CursorListener = (time: number | null, origin: CursorOrigin) => void
export type CursorOrigin = 'chart' | 'timeline'

const channels = new Map<string, Set<CursorListener>>()

export function publishCursor(key: string, time: number | null, origin: CursorOrigin): void {
  const listeners = channels.get(key)
  if (!listeners) return
  for (const listener of [...listeners]) listener(time, origin)
}

/** Listens to a group; returns the unsubscribe function. */
export function subscribeCursor(key: string, listener: CursorListener): () => void {
  let listeners = channels.get(key)
  if (!listeners) {
    listeners = new Set()
    channels.set(key, listeners)
  }
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
    if (listeners.size === 0) channels.delete(key)
  }
}
