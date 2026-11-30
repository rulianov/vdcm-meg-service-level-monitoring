import { parseInstant } from '@/lib/timeWindow/spec'

/*
 * The mark that "Jump to this alarm's time" leaves on the Metrics tab (`at` and `alarm` in the URL): a thin vertical line
 * with the word "alarm" on every chart and on the alarm timelines, and the bar of that alarm outlined in them.
 */

export interface AlarmMarker {
  /** When the alarm was raised, unix seconds. */
  at: number
  /** The alarm (the id the alarm list uses); its lane and bar are outlined. Absent: the line only. */
  alarmId?: string
}

/** The marker of the URL's `at` and `alarm`, or undefined when `at` is missing or not an instant. */
export function markerFromSearch(at: unknown, alarm: unknown): AlarmMarker | undefined {
  if (typeof at !== 'string') return undefined
  const ms = parseInstant(at.trim())
  if (ms === undefined || !Number.isFinite(ms)) return undefined
  const id = typeof alarm === 'string' && alarm.trim() !== '' ? alarm.trim() : undefined
  return { at: ms / 1000, ...(id !== undefined && { alarmId: id }) }
}

/** The marker is drawn only inside the window (a window moved away from it keeps the note, not the line). */
export function markerInside(marker: AlarmMarker | undefined, window: { from: number; to: number }): marker is AlarmMarker {
  return marker !== undefined && marker.at >= window.from && marker.at <= window.to
}

/** The word on the line. A word, not only a colour or a shape. */
export const MARKER_LABEL = 'alarm'
